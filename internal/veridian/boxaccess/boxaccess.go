// Package boxaccess porte les accès d'une boîte louée (fiche 84) : un identifiant (l'adresse du profil) et un mot de
// passe propre à la boîte, créés et révoqués dans Notifuse, valables en IMAP et en SMTP. Jamais les accès de Notifuse
// vers le relais. Le mot de passe est aléatoire (160 bits), montré une seule fois ; la base n'en garde que l'empreinte.
package boxaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Bornes des accès.
const (
	MaxPerWorkspace = 200
	DefaultDailyCap = 200
	MaxDailyCap     = 1000
)

// Erreurs rendues à l'appelant.
var (
	// ErrAuth : identifiant ou mot de passe faux, accès révoqué, adresse retirée du profil. Une seule erreur pour tous les
	// cas : rien ne dit à un inconnu si l'adresse existe.
	ErrAuth     = errors.New("identifiants de boîte refusés")
	ErrNotFound = errors.New("accès introuvable")
	ErrTooMany  = fmt.Errorf("nombre maximal d'accès atteint (%d par workspace)", MaxPerWorkspace)
	ErrCap      = errors.New("plafond d'envoi du jour atteint pour cet accès")
)

// Access : un accès de boîte. Jamais le mot de passe ni son empreinte.
type Access struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspace_id"`
	ProfileID   string     `json:"profile_id"`
	Address     string     `json:"address"`
	Label       string     `json:"label"`
	CanSend     bool       `json:"can_send"`
	DailyCap    int        `json:"daily_cap"`
	CreatedBy   string     `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	// DisabledAt : désactivé (V81), se réactive avec le même mot de passe. La révocation, elle, est définitive.
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
	// Holder : compte de la personne à qui l'accès appartient (V80). Vide : accès d'espace (boîte partagée, outil), qui reste au départ des gens.
	Holder string `json:"holder_user_id,omitempty"`
	// Closed : accès non révoqué qui n'ouvre pourtant plus rien (titulaire parti ou gelé, espace fermé, adresse retirée). Posé par Guard.List.
	Closed       bool   `json:"closed,omitempty"`
	ClosedReason string `json:"closed_reason,omitempty"` // holder_gone, address_removed, workspace_closed
	// HolderEmail : adresse du titulaire, pour l'écran.
	HolderEmail string `json:"holder_email,omitempty"`
	// ReadOnly : espace suspendu, l'accès lit encore et n'envoie plus. Posé par Guard.
	ReadOnly bool `json:"-"`
	// CanReset : la personne qui lit peut régénérer le mot de passe de cet accès (titulaire, ou propriétaire/admin pour un accès d'espace).
	// Posé par la route de liste, selon l'acteur ; jamais stocké.
	CanReset bool `json:"can_reset,omitempty"`
}

// ResetAllowed dit qui peut régénérer le mot de passe d'un accès : la personne qui en est titulaire, et, pour un accès d'espace,
// le propriétaire ou un admin. Un admin ne touche pas à la boîte d'une autre personne. Un accès révoqué ne se rouvre pas.
func ResetAllowed(a Access, actorID string, administers bool) bool {
	if a.RevokedAt != nil || a.Closed {
		return false
	}
	if a.Holder != "" {
		return actorID != "" && a.Holder == actorID
	}
	return administers
}

// Store lit et écrit les accès (base système).
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// NewStore construit le dépôt.
func NewStore(db *sql.DB) *Store { return &Store{db: db, now: time.Now} }

// NewSecret rend un mot de passe de 32 caractères lisibles (base32, 160 bits).
func NewSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)), nil
}

// hashSecret : empreinte du mot de passe. SHA-256 suffit (secret aléatoire de 160 bits, pas un mot choisi par un humain) et
// ne donne pas prise à une saturation par essais répétés.
func hashSecret(s string) string {
	h := sha256.Sum256([]byte("veridian-box:" + s))
	return hex.EncodeToString(h[:])
}

// NormalizeAddress met l'adresse sous sa forme de comparaison.
func NormalizeAddress(a string) string { return strings.ToLower(strings.TrimSpace(a)) }

// Fingerprint désigne une boîte dans les journaux sans y écrire l'adresse : 12 caractères d'empreinte, stables, pour relier des
// refus entre eux. Jamais le mot de passe.
func Fingerprint(address string) string {
	h := sha256.Sum256([]byte("veridian-box-addr:" + NormalizeAddress(address)))
	return hex.EncodeToString(h[:6])
}

const columns = `id, workspace_id, profile_id, address, label, can_send, daily_cap, created_by, created_at, last_used_at, revoked_at, holder_user_id, disabled_at`

func scan(row interface{ Scan(...any) error }, extra ...any) (*Access, error) {
	var a Access
	var used, revoked, disabled sql.NullTime
	var holder sql.NullString
	if err := row.Scan(append([]any{&a.ID, &a.WorkspaceID, &a.ProfileID, &a.Address, &a.Label, &a.CanSend, &a.DailyCap, &a.CreatedBy, &a.CreatedAt, &used, &revoked, &holder, &disabled}, extra...)...); err != nil {
		return nil, err
	}
	if used.Valid {
		a.LastUsedAt = &used.Time
	}
	if revoked.Valid {
		a.RevokedAt = &revoked.Time
	}
	if disabled.Valid {
		a.DisabledAt = &disabled.Time
	}
	a.Holder = holder.String
	return &a, nil
}

// Create enregistre un accès et rend le mot de passe, montré une seule fois.
func (s *Store) Create(ctx context.Context, a Access) (*Access, string, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_box_access WHERE workspace_id = $1 AND revoked_at IS NULL`, a.WorkspaceID).Scan(&n); err != nil {
		return nil, "", err
	}
	if n >= MaxPerWorkspace {
		return nil, "", ErrTooMany
	}
	secret, err := NewSecret()
	if err != nil {
		return nil, "", err
	}
	a.ID, a.Address = uuid.NewString(), NormalizeAddress(a.Address)
	if a.DailyCap <= 0 {
		a.DailyCap = DefaultDailyCap
	}
	row := s.db.QueryRowContext(ctx, `INSERT INTO veridian_box_access (id, workspace_id, profile_id, address, label, secret_hash, can_send, daily_cap, created_by, holder_user_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,NULLIF($10,'')::uuid) RETURNING `+columns,
		a.ID, a.WorkspaceID, a.ProfileID, a.Address, a.Label, hashSecret(secret), a.CanSend, a.DailyCap, a.CreatedBy, a.Holder)
	out, err := scan(row)
	if err != nil {
		return nil, "", err
	}
	return out, secret, nil
}

// List rend les accès d'un workspace, les révoqués compris, du plus récent au plus ancien.
func (s *Store) List(ctx context.Context, ws string) ([]Access, error) {
	return s.query(ctx, `WHERE workspace_id = $1 ORDER BY created_at DESC, id LIMIT 500`, ws)
}

// Revoke coupe un accès. Idempotent ; un accès d'un autre workspace est introuvable.
func (s *Store) Revoke(ctx context.Context, ws, id string) (*Access, error) {
	row := s.db.QueryRowContext(ctx, `UPDATE veridian_box_access SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE workspace_id = $1 AND id = $2 RETURNING `+columns, ws, id)
	a, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// SetDisabled désactive ou réactive un accès non révoqué. Idempotent.
func (s *Store) SetDisabled(ctx context.Context, ws, id string, disabled bool) (*Access, error) {
	row := s.db.QueryRowContext(ctx, `UPDATE veridian_box_access SET disabled_at = CASE WHEN $3 THEN COALESCE(disabled_at, NOW()) END
		WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL RETURNING `+columns, ws, id, disabled)
	a, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// Reset remplace le mot de passe d'un accès non révoqué par un neuf, rendu une seule fois. L'ancien cesse à l'instant : la base
// ne garde que l'empreinte, rien à réafficher. Le réglage désactivé reste ce qu'il est.
func (s *Store) Reset(ctx context.Context, ws, id string) (*Access, string, error) {
	secret, err := NewSecret()
	if err != nil {
		return nil, "", err
	}
	row := s.db.QueryRowContext(ctx, `UPDATE veridian_box_access SET secret_hash = $3
		WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL RETURNING `+columns, ws, id, hashSecret(secret))
	a, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return a, secret, nil
}

// Get rend un accès d'un espace, quel que soit son état.
func (s *Store) Get(ctx context.Context, ws, id string) (*Access, error) {
	a, err := scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM veridian_box_access WHERE workspace_id = $1 AND id = $2`, ws, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// Match rend l'accès de CET espace dont le mot de passe est celui donné, révoqué ou désactivé compris : l'écran dit alors pourquoi il n'ouvre plus.
// nil : mot de passe inconnu. Un mot de passe faux n'apprend rien.
func (s *Store) Match(ctx context.Context, ws, address, secret string) (*Access, error) {
	a, err := scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM veridian_box_access WHERE workspace_id = $1 AND address = $2 AND secret_hash = $3`,
		ws, NormalizeAddress(address), hashSecret(strings.TrimSpace(secret))))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

// HolderEmails rend l'adresse des titulaires d'un espace, par compte.
func (s *Store) HolderEmails(ctx context.Context, ws string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT u.id::text, u.email FROM veridian_box_access b JOIN users u ON u.id = b.holder_user_id WHERE b.workspace_id = $1`, ws)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		out[id] = email
	}
	return out, rows.Err()
}

// Held rend les accès non révoqués dont cette personne est titulaire dans un espace.
func (s *Store) Held(ctx context.Context, ws, userID string) ([]Access, error) {
	if _, err := uuid.Parse(userID); err != nil || ws == "" {
		return nil, errors.New("espace et personne requis")
	}
	return s.query(ctx, `WHERE workspace_id = $1 AND holder_user_id = $2::uuid AND revoked_at IS NULL`, ws, userID)
}

func (s *Store) query(ctx context.Context, where string, args ...any) ([]Access, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM veridian_box_access `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Access{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// Verify retrouve l'accès vivant qui correspond à l'adresse et au mot de passe. Plusieurs accès par adresse (un par
// appareil) : tous sont comparés à temps constant.
func (s *Store) Verify(ctx context.Context, address, secret string) (*Access, error) {
	address = NormalizeAddress(address)
	if address == "" || secret == "" || len(secret) > 200 || len(address) > 255 {
		return nil, ErrAuth
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+`, secret_hash FROM veridian_box_access WHERE address = $1 AND revoked_at IS NULL AND disabled_at IS NULL LIMIT 1000`, address)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	want := []byte(hashSecret(strings.TrimSpace(secret)))
	var found *Access
	for rows.Next() {
		var h string
		a, err := scan(rows, &h)
		if err != nil {
			return nil, err
		}
		if subtle.ConstantTimeCompare(want, []byte(h)) == 1 {
			found = a
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if found == nil {
		return nil, ErrAuth
	}
	return found, nil
}

// Alive relit un accès : révoqué ou supprimé = ErrAuth (coupe une session IMAP déjà ouverte).
func (s *Store) Alive(ctx context.Context, id string) (*Access, error) {
	a, err := scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM veridian_box_access WHERE id = $1 AND revoked_at IS NULL AND disabled_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAuth
	}
	return a, err
}

// Touch note la dernière utilisation (au plus une écriture par minute).
func (s *Store) Touch(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE veridian_box_access SET last_used_at = NOW()
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < NOW() - INTERVAL '1 minute')`, id)
	return err
}

// ReserveSend prend n places sous le plafond du jour (UTC), de façon atomique. ErrCap si le plafond est atteint.
func (s *Store) ReserveSend(ctx context.Context, id string, n int) error {
	day := s.now().UTC().Format("2006-01-02")
	res, err := s.db.ExecContext(ctx, `UPDATE veridian_box_access
		SET sent_count = CASE WHEN sent_day = $2::date THEN sent_count ELSE 0 END + $3, sent_day = $2::date
		WHERE id = $1 AND revoked_at IS NULL AND disabled_at IS NULL AND can_send
		  AND CASE WHEN sent_day = $2::date THEN sent_count ELSE 0 END + $3 <= daily_cap`, id, day, n)
	if err != nil {
		return err
	}
	if c, _ := res.RowsAffected(); c == 0 {
		return ErrCap
	}
	return nil
}
