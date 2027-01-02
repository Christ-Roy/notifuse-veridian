// Package effacement porte le signal d'effacement du Hub (contrat §5.8.7, fiche 139) : ce qu'il demande, qui reste membre, ce qu'un espace ou une
// personne laisse dans la base système, et la preuve qu'il n'en reste rien. « Effacé » n'est jamais annoncé sans cette relecture.
package effacement

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	CompteEfface   = "compte_efface"   // la personne supprime son compte
	CompteEpreuve  = "compte_epreuve"  // compte d'essai de la batterie du Hub
	EspaceSupprime = "espace_supprime" // tout le reste : récupérable

	immediat = "immediat"
	differe  = "differe"
)

var (
	// ErrCouple : cause et effacement hors du tableau du contrat. Rien n'est écrit.
	ErrCouple = errors.New("couple cause / effacement inconnu")
	// ErrPartage : un autre membre vivant reste dans l'espace. Rien n'est écrit.
	ErrPartage = errors.New("espace partagé")
	// ErrCompteReel : « compte d'essai » annoncé sur un espace où une adresse n'est pas une adresse d'essai. Rien n'est écrit.
	ErrCompteReel = errors.New("espace d'un compte réel")
	// ErrProtege : espace jamais effaçable par ce chemin.
	ErrProtege = errors.New("espace protégé")
	// ErrEnCours : fermé, mais ses lignes de la base partagée partent encore. Le Hub rappelle.
	ErrEnCours = errors.New("effacement en cours")
	// ErrAbsent : ni espace, ni plan, ni trace.
	ErrAbsent = errors.New("espace absent")
)

// Signal : le corps de DELETE /api/tenants/<espace>.
type Signal struct {
	Cause      string `json:"cause"`
	Effacement string `json:"effacement"`
	HubUserID  string `json:"hub_user_id"` // qui l'a demandé ; null : inconnu
}

// Immediat : tout part dans l'appel. Sinon l'espace est marqué et gardé.
func (s Signal) Immediat() bool { return s.Effacement == immediat }

// Lire lit le corps. present = false : corps vide, comportement d'avant. Un corps présent mais illisible ou hors tableau est refusé : un effacement
// ne se devine pas, et un signal mal lu ne doit pas non plus passer pour une suppression ordinaire.
func Lire(corps []byte) (s Signal, present bool, err error) {
	if len(bytes.TrimSpace(corps)) == 0 {
		return s, false, nil
	}
	if err := json.Unmarshal(corps, &s); err != nil {
		return s, true, ErrCouple
	}
	s.HubUserID = strings.TrimSpace(s.HubUserID)
	switch [2]string{s.Cause, s.Effacement} {
	case [2]string{CompteEfface, immediat}, [2]string{CompteEpreuve, immediat}, [2]string{EspaceSupprime, differe}:
		return s, true, nil
	}
	return s, true, ErrCouple
}

// AdresseEpreuve : les adresses que les batteries du Hub et de Mail créent, et elles seules.
var AdresseEpreuve = regexp.MustCompile(`^(e2e-sso-[a-z0-9-]+@veridian\.site|r\.brunon\+e2e[a-z0-9-]*@veridian\.site|[^@]+@test\.veridian\.site)$`)

// Registre lit et nettoie la base système.
type Registre struct {
	DB *sql.DB
	// Maison : nos comptes, membres d'office des espaces. Ils ne font pas d'un espace un espace partagé.
	Maison []string
}

// Juger dit si l'espace peut être effacé pour cette cause. Les membres gelés comptent : ils reviennent au dégel.
func (r *Registre) Juger(ctx context.Context, ws string, s Signal) error {
	rows, err := r.DB.QueryContext(ctx, `SELECT lower(u.email), COALESCE(u.hub_user_id::text, '') FROM users u
		WHERE u.type = 'user' AND u.hub_deleted_at IS NULL AND u.id::text IN (
			SELECT user_id::text FROM user_workspaces WHERE workspace_id = $1
			UNION SELECT user_id::text FROM veridian_frozen_members WHERE workspace_id = $1)`, ws)
	if err != nil {
		return fmt.Errorf("membres : %w", err)
	}
	defer func() { _ = rows.Close() }()
	maison := map[string]bool{}
	for _, m := range r.Maison {
		maison[strings.ToLower(strings.TrimSpace(m))] = true
	}
	autres, inconnus := 0, 0
	for rows.Next() {
		var email, hub string
		if err := rows.Scan(&email, &hub); err != nil {
			return err
		}
		switch {
		case maison[email]:
		case s.Cause == CompteEpreuve && !AdresseEpreuve.MatchString(email):
			return ErrCompteReel
		case s.HubUserID == "":
			inconnus++
		case !strings.EqualFold(hub, s.HubUserID):
			autres++
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Demandeur inconnu : une seule personne, c'est la sienne ; deux, on ne sait pas laquelle.
	if s.Cause == CompteEfface && (autres > 0 || inconnus > 1) {
		return ErrPartage
	}
	return nil
}

// horsTraces : tables qu'un effacement ne vide pas ici. veridian_plan part en dernier, sa présence permet de rejouer. Les quatre suivantes sont la
// marche même de l'effacement dans la base partagée : son balai les retire quand les lignes sont parties.
var horsTraces = map[string]bool{"veridian_plan": true, "veridian_espace_partage": true, "veridian_espace_residu": true,
	"veridian_espace_retour": true, "veridian_espace_bail": true}

type colonne struct{ table, nom string }

// tables : toute table système qui porte un espace, lue dans le catalogue. Une table ajoutée demain est couverte sans qu'on y pense.
func (r *Registre) tables(ctx context.Context) ([]colonne, error) {
	rows, err := r.DB.QueryContext(ctx, `SELECT c.table_name, c.column_name FROM information_schema.columns c
		JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
		WHERE c.table_schema = current_schema() AND c.column_name IN ('workspace_id', 'tenant_id') ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []colonne
	for rows.Next() {
		var c colonne
		if err := rows.Scan(&c.table, &c.nom); err != nil {
			return nil, err
		}
		if !nomSQL.MatchString(c.table) || !nomSQL.MatchString(c.nom) {
			return nil, fmt.Errorf("nom de table refusé : %q.%q", c.table, c.nom)
		}
		if !horsTraces[c.table] {
			out = append(out, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) < 5 {
		return nil, fmt.Errorf("catalogue illisible : %d tables portent un espace", len(out))
	}
	return out, nil
}

// nomSQL : les seuls noms collés dans une requête d'ici, lus dans le catalogue et contrôlés avant usage.
var nomSQL = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func cite(s string) string { return `"` + s + `"` }

// FermerCles retire les comptes machine qui n'ont que cet espace. Avant tout le reste : une clé encore vivante écrirait pendant l'effacement, et la
// liste des membres disparaît avec l'espace.
func (r *Registre) FermerCles(ctx context.Context, ws string) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT u.id::text FROM users u WHERE u.type <> 'user'
		AND EXISTS (SELECT 1 FROM user_workspaces x WHERE x.user_id = u.id AND x.workspace_id = $1)
		AND NOT EXISTS (SELECT 1 FROM user_workspaces x WHERE x.user_id = u.id AND x.workspace_id <> $1)`, ws)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if err := retirerCompte(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func retirerCompte(ctx context.Context, tx *sql.Tx, id string) error {
	for _, q := range []string{`DELETE FROM user_sessions WHERE user_id = $1`, `DELETE FROM user_workspaces WHERE user_id = $1`, `DELETE FROM users WHERE id = $1`} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}

// Traces retire tout ce que la base système garde d'un espace, sauf horsTraces.
func (r *Registre) Traces(ctx context.Context, ws string) error {
	cols, err := r.tables(ctx)
	if err != nil {
		return err
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range cols {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+cite(c.table)+` WHERE `+cite(c.nom)+`::text = $1`, ws); err != nil {
			return fmt.Errorf("%s : %w", c.table, err)
		}
	}
	return tx.Commit()
}

// Reste nomme ce qui subsiste d'un espace dans la base système : vide, il n'y a plus rien.
func (r *Registre) Reste(ctx context.Context, ws string) ([]string, error) {
	cols, err := r.tables(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range append(cols, colonne{"veridian_plan", "workspace_id"}, colonne{"workspaces", "id"}) {
		var n int64
		if err := r.DB.QueryRowContext(ctx, `SELECT count(*) FROM `+cite(c.table)+` WHERE `+cite(c.nom)+`::text = $1`, ws).Scan(&n); err != nil {
			return nil, fmt.Errorf("%s : %w", c.table, err)
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("%s=%d", c.table, n))
		}
	}
	sort.Strings(out)
	return out, nil
}

// EnCours : des lignes de cet espace sont encore à effacer dans la base partagée.
func (r *Registre) EnCours(ctx context.Context, ws string) (bool, error) {
	var b bool
	err := r.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM veridian_espace_partage WHERE workspace_id = $1)
		OR EXISTS (SELECT 1 FROM veridian_espace_residu WHERE workspace_id = $1)`, ws).Scan(&b)
	return b, err
}

// ErrEncoreMembre : la personne est encore membre d'un espace. Rien n'est effacé.
var ErrEncoreMembre = errors.New("encore membre d'un espace")

// Personne efface ce qui n'est qu'à une personne qui supprime son compte : ses fils Mon IA, les clés qu'elle a fait créer, ses accès nommés aux
// boîtes, ses sessions, puis sa fiche. Ce qu'elle a fait dans l'espace d'un autre (campagnes, contacts) reste à cet espace.
func (r *Registre) Personne(ctx context.Context, userID, hubUserID string) error {
	if userID == "" || hubUserID == "" {
		return errors.New("personne sans identifiant")
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var email string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = $1 AND hub_user_id::text = $2 AND type = 'user' FOR UPDATE`, userID, hubUserID).Scan(&email); err != nil {
		return err
	}
	var membre bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_workspaces x JOIN workspaces w ON w.id = x.workspace_id WHERE x.user_id::text = $1)
		OR EXISTS (SELECT 1 FROM veridian_frozen_members x JOIN workspaces w ON w.id = x.workspace_id WHERE x.user_id::text = $1)`, userID).Scan(&membre); err != nil {
		return err
	}
	if membre {
		return ErrEncoreMembre
	}
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT u.id::text FROM users u JOIN agent_install_tokens t ON t.api_key_user_id = u.id::text
		WHERE u.type <> 'user' AND (t.created_by = $1 OR lower(t.created_by) = lower($2))`, userID, email)
	if err != nil {
		return err
	}
	var cles []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		cles = append(cles, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range cles {
		if err := retirerCompte(ctx, tx, id); err != nil {
			return err
		}
	}
	for _, e := range []struct {
		q string
		a []any
	}{
		{`DELETE FROM agent_install_tokens WHERE created_by = $1 OR lower(created_by) = lower($2)`, []any{userID, email}},
		{`DELETE FROM veridian_box_access WHERE holder_user_id::text = $1`, []any{userID}},
		{`DELETE FROM veridian_ia_fils WHERE lower(hub_user_id) = lower($1)`, []any{hubUserID}},
		{`DELETE FROM veridian_action_done WHERE lower(hub_user_id) = lower($1)`, []any{hubUserID}},
		{`DELETE FROM veridian_workspace_admin_events WHERE lower(hub_user_id) = lower($1)`, []any{hubUserID}},
		{`DELETE FROM veridian_frozen_members WHERE user_id::text = $1`, []any{userID}},
		{`DELETE FROM workspace_invitations WHERE lower(email) = lower($1)`, []any{email}},
	} {
		if _, err := tx.ExecContext(ctx, e.q, e.a...); err != nil {
			return err
		}
	}
	if err := retirerCompte(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}
