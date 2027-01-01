// Package mxpause met en pause les envois commerciaux d'un espace vers un hébergeur destinataire, désigné par le
// suffixe de ses MX (fiche 116, 24/12/2026). La porte vit dans la file (queue.SetVeridianMXPauseChecker) : elle
// REPORTE, elle ne supprime rien, et le transactionnel n'est jamais retenu.
//
// Routes (JWT ou clé API de l'espace) :
//
//	GET|POST /api/veridian/mxPause.list    (workspace:read)
//	POST     /api/veridian/mxPause.set     (workspace:write) suffix, reason
//	POST     /api/veridian/mxPause.delete  (workspace:write) suffix
package mxpause

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Connector ouvre la base d'un espace.
type Connector interface {
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// Pause : un suffixe de MX en pause.
type Pause struct {
	Suffix    string    `json:"suffix"`
	Reason    string    `json:"reason"`
	By        string    `json:"by"`
	CreatedAt time.Time `json:"created_at"`
}

// Store lit et écrit la table veridian_mx_pause de l'espace (V97).
type Store struct{ WS Connector }

// List rend les pauses de l'espace, par suffixe.
func (s Store) List(ctx context.Context, workspaceID string) ([]Pause, error) {
	db, err := s.WS.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT mx_suffix, raison, par, cree_le FROM veridian_mx_pause ORDER BY mx_suffix`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pause{}
	for rows.Next() {
		var p Pause
		if err := rows.Scan(&p.Suffix, &p.Reason, &p.By, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Set pose (ou met à jour) une pause et rend sa date de création.
func (s Store) Set(ctx context.Context, workspaceID string, p Pause) (time.Time, error) {
	db, err := s.WS.GetConnection(ctx, workspaceID)
	if err != nil {
		return time.Time{}, err
	}
	var created time.Time
	err = db.QueryRowContext(ctx, `INSERT INTO veridian_mx_pause (mx_suffix, raison, par) VALUES ($1, $2, $3)
		ON CONFLICT ON CONSTRAINT veridian_mx_pause_pkey DO UPDATE SET raison = EXCLUDED.raison, par = EXCLUDED.par
		RETURNING cree_le`, p.Suffix, p.Reason, p.By).Scan(&created)
	return created, err
}

// Delete lève une pause ; false si elle n'existait pas.
func (s Store) Delete(ctx context.Context, workspaceID, suffix string) (bool, error) {
	db, err := s.WS.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM veridian_mx_pause WHERE mx_suffix = $1`, suffix)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

var suffixRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// NormalizeSuffix : minuscules, sans point initial ni final ; au moins deux étiquettes (un TLD seul est refusé).
func NormalizeSuffix(s string) (string, error) {
	n := strings.Trim(strings.ToLower(strings.TrimSpace(s)), ".")
	if !suffixRe.MatchString(n) {
		return "", fmt.Errorf("suffixe de MX invalide %q (ex. serviciodecorreo.es)", s)
	}
	return n, nil
}

// MatchSuffix : le MX (nom d'hôte) finit-il par le suffixe, étiquette entière ?
func MatchSuffix(mx, suffix string) bool {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(mx)), ".")
	return h == suffix || strings.HasSuffix(h, "."+suffix)
}

// LookupMX résout les MX d'un domaine. Variable pour les tests.
var LookupMX = func(ctx context.Context, domainName string) ([]string, error) {
	recs, err := net.DefaultResolver.LookupMX(ctx, domainName)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Host)
	}
	return out, nil
}

const (
	pausesTTL = time.Minute    // une pause posée ou levée est vue en moins d'une minute
	mxTTL     = 6 * time.Hour  // les MX changent rarement
	mxFailTTL = 10 * time.Minute
)

// Checker est le vérificateur branché dans la file. Aucune pause dans l'espace = aucune résolution DNS.
type Checker struct {
	store  Store
	now    func() time.Time
	mu     sync.Mutex
	pauses map[string]cachedPauses // espace -> suffixes
	mx     map[string]cachedMX     // domaine -> MX
}

type cachedPauses struct {
	suffixes []string
	until    time.Time
}

type cachedMX struct {
	hosts []string
	until time.Time
}

// NewChecker crée le vérificateur.
func NewChecker(store Store) *Checker {
	return &Checker{store: store, now: time.Now, pauses: map[string]cachedPauses{}, mx: map[string]cachedMX{}}
}

// Invalidate oublie les pauses en cache d'un espace (après set/delete).
func (c *Checker) Invalidate(workspaceID string) {
	c.mu.Lock()
	delete(c.pauses, workspaceID)
	c.mu.Unlock()
}

func (c *Checker) suffixes(ctx context.Context, workspaceID string) ([]string, error) {
	c.mu.Lock()
	e, ok := c.pauses[workspaceID]
	c.mu.Unlock()
	if ok && c.now().Before(e.until) {
		return e.suffixes, nil
	}
	ps, err := c.store.List(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Suffix)
	}
	c.mu.Lock()
	c.pauses[workspaceID] = cachedPauses{suffixes: out, until: c.now().Add(pausesTTL)}
	c.mu.Unlock()
	return out, nil
}

func (c *Checker) mxOf(ctx context.Context, domainName string) []string {
	c.mu.Lock()
	e, ok := c.mx[domainName]
	c.mu.Unlock()
	if ok && c.now().Before(e.until) {
		return e.hosts
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	hosts, err := LookupMX(lctx, domainName)
	ttl := mxTTL
	if err != nil {
		hosts, ttl = nil, mxFailTTL
	}
	c.mu.Lock()
	c.mx[domainName] = cachedMX{hosts: hosts, until: c.now().Add(ttl)}
	c.mu.Unlock()
	return hosts
}

// PausedMX implémente queue.VeridianMXPauseChecker. Un domaine dont les MX sont introuvables n'est pas retenu :
// la pause vise un hébergeur connu, pas une panne DNS (le rebond la traitera).
func (c *Checker) PausedMX(ctx context.Context, workspaceID, recipientDomain string) (string, string, error) {
	sfx, err := c.suffixes(ctx, workspaceID)
	if err != nil || len(sfx) == 0 {
		return "", "", err
	}
	d := strings.TrimRight(strings.ToLower(strings.TrimSpace(recipientDomain)), ".")
	for _, mx := range c.mxOf(ctx, d) {
		for _, s := range sfx {
			if MatchSuffix(mx, s) {
				return s, strings.TrimRight(strings.ToLower(mx), "."), nil
			}
		}
	}
	return "", "", nil
}

// ValidationError : requête refusée (400).
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

// ErrNotFound : pause absente (404).
var ErrNotFound = errors.New("aucune pause pour ce suffixe")

// Authenticator est la part de domain.AuthService dont le module a besoin.
type Authenticator interface {
	AuthenticateUserForWorkspace(ctx context.Context, workspaceID string) (context.Context, *domain.User, *domain.UserWorkspace, error)
}

// Service : cas d'usage, chaque méthode authentifie et vérifie les droits AVANT tout accès.
type Service struct {
	auth    Authenticator
	store   Store
	checker *Checker
}

// NewService crée le service.
func NewService(auth Authenticator, store Store, checker *Checker) *Service {
	return &Service{auth: auth, store: store, checker: checker}
}

func (s *Service) authorize(ctx context.Context, workspaceID string, kind domain.PermissionType) (context.Context, *domain.User, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return ctx, nil, &ValidationError{Msg: "workspace_id est requis"}
	}
	ctx, user, membership, err := s.auth.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return ctx, nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if !membership.HasPermission(domain.PermissionResourceWorkspace, kind) {
		return ctx, nil, domain.NewPermissionError(domain.PermissionResourceWorkspace, kind,
			fmt.Sprintf("Insufficient permissions: %s access to %s required", kind, domain.PermissionResourceWorkspace))
	}
	return ctx, user, nil
}

// List rend les pauses de l'espace.
func (s *Service) List(ctx context.Context, workspaceID string) ([]Pause, error) {
	ctx, _, err := s.authorize(ctx, workspaceID, domain.PermissionTypeRead)
	if err != nil {
		return nil, err
	}
	return s.store.List(ctx, workspaceID)
}

// Set pose une pause.
func (s *Service) Set(ctx context.Context, workspaceID, suffix, reason string) (*Pause, error) {
	ctx, user, err := s.authorize(ctx, workspaceID, domain.PermissionTypeWrite)
	if err != nil {
		return nil, err
	}
	n, err := NormalizeSuffix(suffix)
	if err != nil {
		return nil, &ValidationError{Msg: err.Error()}
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 300 {
		return nil, &ValidationError{Msg: "reason est limité à 300 caractères"}
	}
	p := Pause{Suffix: n, Reason: reason}
	if user != nil {
		p.By = user.Email
	}
	created, err := s.store.Set(ctx, workspaceID, p)
	if err != nil {
		return nil, err
	}
	p.CreatedAt = created
	s.checker.Invalidate(workspaceID)
	return &p, nil
}

// Delete lève une pause.
func (s *Service) Delete(ctx context.Context, workspaceID, suffix string) error {
	ctx, _, err := s.authorize(ctx, workspaceID, domain.PermissionTypeWrite)
	if err != nil {
		return err
	}
	n, err := NormalizeSuffix(suffix)
	if err != nil {
		return &ValidationError{Msg: err.Error()}
	}
	ok, err := s.store.Delete(ctx, workspaceID, n)
	if err != nil {
		return err
	}
	s.checker.Invalidate(workspaceID)
	if !ok {
		return ErrNotFound
	}
	return nil
}
