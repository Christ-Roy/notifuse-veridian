package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/Notifuse/notifuse/pkg/pgdial"
)

// Base partagée (fiche 119, étape 4). Un espace placé là n'a pas de base à lui : il emprunte une connexion au pool commun.
// Éteint tant que VERIDIAN_SHARED_DB est vide : aucune requête de plus, aucun changement pour les bases dédiées.
const (
	sharedDBEnv       = "VERIDIAN_SHARED_DB"              // nom de la base, sur le même serveur
	sharedUserEnv     = "VERIDIAN_SHARED_DB_USER"         // rôle applicatif : ni propriétaire, ni superutilisateur, ni BYPASSRLS
	sharedPasswordEnv = "VERIDIAN_SHARED_DB_PASSWORD"     //
	sharedMaxEnv      = "VERIDIAN_SHARED_MAX_CONNECTIONS" // par exemplaire
	sharedNewEnv      = "VERIDIAN_SHARED_NEW"             // qui y naît : « on » = tous ; sinon une liste d'identifiants et de préfixes « x* »
	sharedReserveEnv  = "VERIDIAN_SHARED_RESERVE"         // « on » : réserve de la seconde connexion (éteinte par défaut, fiche 119)
	sharedMaxDefault  = 20
)

// VeridianSharedEnabled : la base partagée est branchée.
func VeridianSharedEnabled() bool { return os.Getenv(sharedDBEnv) != "" }

// VeridianSharedNew : cet espace naît-il dans la base partagée ? « on » = tous les nouveaux. Sinon une liste « id,prefixe* » : en production, un
// seul espace d'essai y naît avant l'ouverture à tous (02/01/2027). Vide, ou « * » seul : personne. « Tous » ne s'écrit que « on », pour
// qu'une liste mal saisie n'ouvre jamais à tout le monde.
func VeridianSharedNew(workspaceID string) bool {
	if !VeridianSharedEnabled() || workspaceID == "" {
		return false
	}
	reglage := strings.TrimSpace(os.Getenv(sharedNewEnv))
	if reglage == "on" {
		return true
	}
	for _, motif := range strings.Split(reglage, ",") {
		motif = strings.TrimSpace(motif)
		if prefixe, ok := strings.CutSuffix(motif, "*"); ok {
			if prefixe != "" && strings.HasPrefix(workspaceID, prefixe) {
				return true
			}
		} else if motif != "" && motif == workspaceID {
			return true
		}
	}
	return false
}

// VeridianSharedAppRole : le rôle applicatif, à qui la création du schéma donne ses droits.
func VeridianSharedAppRole() string { return os.Getenv(sharedUserEnv) }

func sharedDSN(cfg *config.DatabaseConfig, user, password string) string {
	u := url.URL{Scheme: "postgres", User: url.UserPassword(user, password), Host: fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		Path: "/" + os.Getenv(sharedDBEnv), RawQuery: "sslmode=" + url.QueryEscape(cfg.SSLMode)}
	return u.String()
}

// VeridianSharedOwner ouvre la base partagée en propriétaire : schéma, migrations, partitions. Jamais une requête d'espace.
func VeridianSharedOwner(cfg *config.DatabaseConfig) (*sql.DB, error) {
	if !VeridianSharedEnabled() {
		return nil, errors.New("base partagée non configurée")
	}
	// lock_timeout : un ALTER ne doit pas attendre derrière une requête de client et bloquer tous les autres (fiche 119, voisins).
	// La reprise est dans internal/veridian/sharedspace/boot. Posé sur le DSN : chaque nouvelle connexion le porte.
	db, err := pgdial.Open("postgres", sharedDSN(cfg, cfg.User, cfg.Password)+"&lock_timeout=3000")
	if err != nil {
		return nil, errors.New("base partagée : connexion du propriétaire impossible") // jamais le DSN dans l'erreur
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func init() {
	if VeridianSharedEnabled() {
		migrations.VeridianOpenShared = VeridianSharedOwner
	}
}

// sharedSide : le côté partagé du gestionnaire de connexions.
type sharedSide struct {
	places *sharedspace.Places
	pool   *tenantdb.Pool
	perWS  int

	mu  sync.Mutex
	dbs map[string]*sql.DB
}

func newSharedSide(cfg *config.DatabaseConfig, system *sql.DB) (*sharedSide, error) {
	tenantdb.ActiverReserve(os.Getenv(sharedReserveEnv) == "on")
	max := sharedMaxDefault
	if v := os.Getenv(sharedMaxEnv); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 2 {
			return nil, fmt.Errorf("%s : entier d'au moins 2 attendu", sharedMaxEnv)
		}
		max = n
	}
	if os.Getenv(sharedUserEnv) == "" || os.Getenv(sharedUserEnv) == cfg.User {
		return nil, fmt.Errorf("%s : rôle applicatif requis, différent du propriétaire", sharedUserEnv)
	}
	// Une transaction d'espace oubliée ouverte est coupée par le serveur au lieu de bloquer le nettoyage d'une table commune.
	c, err := pgdial.Connector(sharedDSN(cfg, os.Getenv(sharedUserEnv), os.Getenv(sharedPasswordEnv)) + "&idle_in_transaction_session_timeout=60000")
	if err != nil {
		return nil, errors.New("base partagée : réglages de connexion illisibles")
	}
	per := cfg.MaxConnectionsPerDB
	if per < 1 || per >= max {
		per = max / 2
	}
	return &sharedSide{
		places: sharedspace.NewPlaces(system), perWS: per, dbs: map[string]*sql.DB{},
		pool: tenantdb.NewPool(c, max, max/2, cfg.ConnectionMaxLifetime, cfg.ConnectionMaxIdleTime),
	}, nil
}

// get rend la base de l'espace s'il vit dans la base partagée, nil sinon. certain : ne pas se fier au cache (on s'apprête à
// ouvrir, donc peut-être à CRÉER, une base dédiée).
func (s *sharedSide) get(ctx context.Context, workspaceID string, certain bool) (*sql.DB, error) {
	if s == nil {
		return nil, nil
	}
	state, err := s.places.State(ctx, workspaceID, certain)
	if err != nil {
		return nil, fmt.Errorf("placement de l'espace %s : %w", workspaceID, err)
	}
	switch state {
	case sharedspace.Dedicated:
		return nil, nil
	case sharedspace.Erasing:
		s.forget(workspaceID)
		return nil, fmt.Errorf("%w: %s", ErrWorkspaceRecordMissing, workspaceID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if db, ok := s.dbs[workspaceID]; ok {
		return db, nil
	}
	db, err := s.pool.Workspace(workspaceID)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(s.perWS)
	db.SetMaxIdleConns(s.perWS)
	db.SetConnMaxIdleTime(time.Minute)
	s.dbs[workspaceID] = db
	return db, nil
}

func (s *sharedSide) forget(workspaceID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if db, ok := s.dbs[workspaceID]; ok {
		delete(s.dbs, workspaceID)
		_ = db.Close()
	}
}

func (s *sharedSide) close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, db := range s.dbs {
		delete(s.dbs, id)
		_ = db.Close()
	}
	return s.pool.Close()
}

// veridianShared rend le côté partagé, construit une fois. Une mauvaise configuration est une erreur à chaque appel, jamais
// un retour silencieux aux bases dédiées : un espace partagé se verrait créer une base vide.
func (cm *connectionManager) veridianShared() (*sharedSide, error) {
	if !VeridianSharedEnabled() {
		return nil, nil
	}
	cm.sharedOnce.Do(func() { cm.shared, cm.sharedErr = newSharedSide(&cm.config.Database, cm.systemDB) })
	return cm.shared, cm.sharedErr
}

func (cm *connectionManager) veridianSharedForget(workspaceID string) {
	if s, _ := cm.veridianShared(); s != nil {
		s.forget(workspaceID)
	}
}

func (cm *connectionManager) veridianSharedClose() error {
	s, _ := cm.veridianShared()
	return s.close()
}

// veridianSharedDB : la base de l'espace s'il est partagé, nil s'il a la sienne.
func (cm *connectionManager) veridianSharedDB(ctx context.Context, workspaceID string) (*sql.DB, error) {
	s, err := cm.veridianShared()
	if s == nil || err != nil {
		return nil, err
	}
	cm.mu.RLock()
	_, dedicated := cm.workspacePools[workspaceID]
	cm.mu.RUnlock()
	return s.get(ctx, workspaceID, !dedicated)
}

// VeridianIsShared dit si l'espace vit dans la base partagée.
func (cm *connectionManager) VeridianIsShared(ctx context.Context, workspaceID string) (bool, error) {
	s, err := cm.veridianShared()
	if s == nil || err != nil {
		return false, err
	}
	state, err := s.places.State(ctx, workspaceID, false)
	return state != sharedspace.Dedicated, err
}

// VeridianSharedStats : les vraies connexions du pool commun.
func (cm *connectionManager) VeridianSharedStats() (sql.DBStats, bool) {
	s, err := cm.veridianShared()
	if s == nil || err != nil {
		return sql.DBStats{}, false
	}
	return s.pool.Stats(), true
}

// VeridianSharedEraseRows efface les lignes d'un espace supprimé. Réservé à sharedspace.Sweep : la porte ordinaire refuse déjà toute
// connexion à cet espace. Passe par le rôle applicatif, sous le contexte de cet espace : elle ne PEUT pas toucher un autre.
func (cm *connectionManager) VeridianSharedEraseRows(ctx context.Context, workspaceID string) (int64, error) {
	s, err := cm.veridianShared()
	if err != nil {
		return 0, err
	}
	if s == nil {
		return 0, errors.New("base partagée non configurée")
	}
	state, err := s.places.State(ctx, workspaceID, true)
	if err != nil {
		return 0, err
	}
	if state != sharedspace.Erasing {
		return 0, fmt.Errorf("espace %s : pas marqué supprimé, rien n'est effacé", workspaceID)
	}
	db, err := s.pool.Workspace(workspaceID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	return sharedschema.Delete(ctx, db, workspaceID)
}

// VeridianSharedReady : la base partagée répond, ses tables sont là, et cet espace y est vide. Vérifié à chaque naissance : mieux vaut
// refuser un nouvel espace que l'ouvrir sur une base absente ou sur les lignes d'un autre.
func (cm *connectionManager) VeridianSharedReady(ctx context.Context, workspaceID string) error {
	s, err := cm.veridianShared()
	if err != nil {
		return err
	}
	if s == nil {
		return errors.New("base partagée non configurée")
	}
	db, err := s.pool.Workspace(workspaceID)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var used bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM contacts) OR EXISTS(SELECT 1 FROM message_history) OR EXISTS(SELECT 1 FROM lists)`).Scan(&used); err != nil {
		return fmt.Errorf("base partagée pas prête : %w", err)
	}
	if used {
		return fmt.Errorf("base partagée : l'espace %s porte déjà des lignes", workspaceID)
	}
	return nil
}

// ErrSharedNotConfigured : des espaces vivent dans la base partagée, et cette application n'y est pas branchée.
var ErrSharedNotConfigured = errors.New("base partagée non configurée alors que des espaces y vivent (VERIDIAN_SHARED_DB)")

// VeridianRequireDedicated refuse d'ouvrir, donc de créer, une base à un espace qui vit dans la base partagée quand celle-ci n'est pas
// branchée (réglage retiré, retour arrière) : il naîtrait une base VIDE, et le client croirait ses données perdues. workspaceID vide : un
// espace quelconque (contrôle du démarrage). Base branchée : le placement est déjà lu à chaque connexion.
func VeridianRequireDedicated(ctx context.Context, system *sql.DB, workspaceID string) error {
	if system == nil || VeridianSharedEnabled() {
		return nil
	}
	var known, placed bool
	if err := system.QueryRowContext(ctx, `SELECT to_regclass('veridian_espace_partage') IS NOT NULL`).Scan(&known); err != nil {
		return fmt.Errorf("placement des espaces : %w", err)
	}
	if !known {
		return nil
	}
	if err := system.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM veridian_espace_partage WHERE $1 = '' OR workspace_id = $1)`, workspaceID).Scan(&placed); err != nil {
		return fmt.Errorf("placement des espaces : %w", err)
	}
	if placed {
		return ErrSharedNotConfigured
	}
	return nil
}
