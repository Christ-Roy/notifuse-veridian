package adressesmortes

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Connector ouvre la base d'un espace.
type Connector interface {
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// rebondsSQL : chaque rebond de l'espace avec le rapport complet du serveur (la boîte unifiée), à défaut le résumé de l'historique, que la
// base coupe. Un rapport qui parle d'une AUTRE adresse (redirection chez le destinataire) ne dit rien du contact : écarté.
const rebondsSQL = `
	SELECT DISTINCT ON (h.id) h.contact_email, h.bounced_at, COALESCE(m.dsn->>'code', ''), COALESCE(NULLIF(m.dsn->>'diagnostic', ''), h.status_info, ''),
	       COALESCE(NULLIF(m.dsn->>'remote_mta', ''), substring(m.raw_eml FROM '(?i)remote-mta:\s*dns;\s*([^\s;]+)'), ''),
	       COALESCE(NULLIF(m.dsn->>'reporting_mta', ''), substring(m.raw_eml FROM '(?i)reporting-mta:\s*dns;\s*([^\s;]+)'), '')
	  FROM message_history h
	  LEFT JOIN veridian_mail_message m ON m.direction = 'in' AND m.dsn IS NOT NULL AND m.link->>'sent_message_id' = h.id
	 WHERE (h.bounced_at > $1 OR (h.bounce_type = 'PolicyBounce' AND h.updated_at > $1))
	   AND h.bounced_at IS NOT NULL
	   AND (COALESCE(m.dsn->>'recipient', '') = '' OR lower(m.dsn->>'recipient') = lower(h.contact_email))
	 ORDER BY h.id, m.occurred_at DESC NULLS LAST`

// Rebonds rend les adresses que cet espace a apprises mortes depuis `depuis`, et la date du dernier rebond lu.
func Rebonds(ctx context.Context, db *sql.DB, depuis time.Time) ([]Entree, time.Time, error) {
	dernier := depuis
	rows, err := db.QueryContext(ctx, rebondsSQL, depuis)
	if err != nil {
		return nil, dernier, fmt.Errorf("lire les rebonds : %w", err)
	}
	defer rows.Close()
	var out []Entree
	for rows.Next() {
		var email, code, diag, remote, reporting string
		var at time.Time
		if err := rows.Scan(&email, &at, &code, &diag, &remote, &reporting); err != nil {
			return nil, dernier, err
		}
		if at.After(dernier) {
			dernier = at
		}
		if domain.VeridianIsRelayAccessDenied(code, diag) {
			diag = domain.VeridianAnnotateRelayOrigin(diag, domain.VeridianRelayOriginFrom(remote, reporting, nil), remote)
		}
		switch m := domain.VeridianBounceReasonOf(code, diag); m {
		case domain.VeridianBounceReasonNoMailbox, domain.VeridianBounceReasonNoDomain:
			out = append(out, Entree{Empreinte: Empreinte(email), Motif: string(m), Constate: at})
		}
	}
	return out, dernier, rows.Err()
}

// viesSQL : la personne a répondu, ou a ouvert ou cliqué un mail. Un mail simplement parti n'est pas une preuve : le rebond peut manquer.
const viesSQL = `
	SELECT contact_email, max(at) FROM (
		SELECT contact_email, replied_at AS at FROM veridian_contact_reply WHERE reply_type = 'human' AND replied_at > $1
		UNION ALL
		SELECT contact_email, sent_at FROM message_history WHERE GREATEST(opened_at, clicked_at) > $1 AND bounced_at IS NULL
	) v WHERE at IS NOT NULL GROUP BY 1`

// Vies rend les empreintes des personnes qui ont donné signe de vie depuis `depuis`, avec la date de la preuve.
func Vies(ctx context.Context, db *sql.DB, depuis time.Time) ([]string, []time.Time, error) {
	rows, err := db.QueryContext(ctx, viesSQL, depuis)
	if err != nil {
		return nil, nil, fmt.Errorf("lire les signes de vie : %w", err)
	}
	defer rows.Close()
	var emp []string
	dates := []time.Time{}
	for rows.Next() {
		var email string
		var at time.Time
		if err := rows.Scan(&email, &at); err != nil {
			return nil, nil, err
		}
		emp, dates = append(emp, Empreinte(email)), append(dates, at.UTC())
	}
	return emp, dates, rows.Err()
}

// Fermer passe à « bounced » les inscriptions ACTIVES de ces adresses si elles sont dans la liste commune. Rend le compte par motif.
func (s *Store) Fermer(ctx context.Context, db *sql.DB, adresses []string) (map[string]int, error) {
	mortes, err := s.Mortes(ctx, adresses)
	if err != nil || len(mortes) == 0 {
		return nil, err
	}
	emails := make([]string, 0, len(mortes))
	compte := map[string]int{}
	for a, m := range mortes {
		emails = append(emails, a)
		compte[PublicMotif(m)]++
	}
	_, err = db.ExecContext(ctx, `UPDATE contact_lists SET status = 'bounced', updated_at = now()
		WHERE email = ANY($1) AND status = 'active' AND deleted_at IS NULL`, pq.Array(emails))
	if err != nil {
		return nil, fmt.Errorf("fermer les inscriptions : %w", err)
	}
	return compte, nil
}

// inscritsSQL : inscriptions actives arrivées depuis $1, par n'importe quelle voie (API, console, CLI, automation, autre app).
const inscritsSQL = `SELECT DISTINCT email FROM contact_lists WHERE status = 'active' AND deleted_at IS NULL AND created_at > $1`

// rouvrablesSQL : inscriptions « bounced » que l'espace n'explique pas par un rebond à lui : c'est la liste commune qui les a fermées.
const rouvrablesSQL = `
	SELECT DISTINCT cl.email FROM contact_lists cl WHERE cl.status = 'bounced' AND cl.deleted_at IS NULL
	   AND NOT EXISTS (SELECT 1 FROM message_history h WHERE h.contact_email = cl.email AND h.bounced_at IS NOT NULL)`

func emails(ctx context.Context, db *sql.DB, q string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return lire(rows)
}

// Sorties : ce qui vient de quitter la liste, adresses (empreintes) et domaines.
type Sorties struct{ empreintes, domaines map[string]bool }

func (x Sorties) vide() bool { return len(x.empreintes) == 0 && len(x.domaines) == 0 }

// Rouvrir remet « active » les inscriptions fermées par la liste commune pour ce qui vient d'en sortir, sauf ce qu'un autre motif ferme encore.
func (s *Store) Rouvrir(ctx context.Context, db *sql.DB, sorties Sorties) (int64, error) {
	// Une adresse qui donne signe de vie ne garde pas non plus son rebond d'avant l'effacement de sa fiche (fiche 136).
	vivantes := make([]string, 0, len(sorties.empreintes))
	for e := range sorties.empreintes {
		vivantes = append(vivantes, e)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM veridian_refus WHERE motif = 'rebond' AND empreinte = ANY($1)`, pq.Array(vivantes)); err != nil {
		return 0, fmt.Errorf("rebonds gardés : %w", err)
	}
	candidats, err := emails(ctx, db, rouvrablesSQL)
	if err != nil {
		return 0, fmt.Errorf("inscriptions à rouvrir : %w", err)
	}
	var sortis, vises []string
	for _, e := range candidats {
		if sorties.empreintes[Empreinte(e)] || dansUn(sorties.domaines, e) {
			sortis = append(sortis, e)
		}
	}
	encore, err := s.Mortes(ctx, sortis)
	if err != nil {
		return 0, err
	}
	for _, e := range sortis {
		if encore[e] == "" {
			vises = append(vises, e)
		}
	}
	if len(vises) == 0 {
		return 0, nil
	}
	res, err := db.ExecContext(ctx, `UPDATE contact_lists SET status = 'active', updated_at = now() WHERE email = ANY($1) AND status = 'bounced' AND deleted_at IS NULL`, pq.Array(vises))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Worker fait le tour des espaces : il apprend les adresses mortes, retire celles qui donnent signe de vie, ferme les inscriptions
// neuves et rouvre celles qui sortent.
type Worker struct {
	Store *Store
	WS    Connector
	List  func(ctx context.Context) ([]*domain.Workspace, error)
	Leads func() bool // deux copies : une seule écrit (fiche 101)
	Log   logger.Logger
	Every time.Duration

	repere   map[string]time.Time // dernier rebond lu, par espace
	dernier  time.Time            // dernier tour complet
	rouvrirA time.Time            // sorties déjà traitées jusqu'à cette date
}

const (
	recouvrement    = 48 * time.Hour // un rebond peut porter une date antérieure à sa lecture
	margeInscrits   = 10 * time.Minute
	cadenceDefaut   = 2 * time.Minute
	remonteePremier = time.Hour
)

// Run tourne jusqu'à l'arrêt de l'application.
func (w *Worker) Run(ctx context.Context) {
	every := w.Every
	if every <= 0 {
		every = cadenceDefaut
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if w.Leads == nil || w.Leads() {
			w.Pass(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Pass fait un tour. Un espace en échec n'arrête pas les autres ; son repère n'avance pas, il est repris au tour suivant.
func (w *Worker) Pass(ctx context.Context) {
	debut := time.Now()
	if w.repere == nil {
		w.repere, w.dernier, w.rouvrirA = map[string]time.Time{}, debut.Add(-remonteePremier), debut.Add(-remonteePremier)
	}
	wss, err := w.List(ctx)
	if err != nil {
		w.Log.WithField("error", err.Error()).Error("Adresses mortes : lecture des espaces impossible")
		return
	}
	sorties, err := w.sorties(ctx)
	if err != nil {
		w.Log.WithField("error", err.Error()).Error("Adresses mortes : lecture des sorties impossible")
		return
	}
	complet := true
	for _, ws := range wss {
		if ctx.Err() != nil {
			return
		}
		if ws == nil || ws.ID == "" {
			continue
		}
		if err := w.espace(ctx, ws.ID, sorties); err != nil {
			complet = false
			w.Log.WithFields(map[string]interface{}{"workspace_id": ws.ID, "error": err.Error()}).Error("Adresses mortes : espace non traité, repris au prochain tour")
		}
	}
	if complet {
		w.dernier, w.rouvrirA = debut, debut
	}
}

func (w *Worker) sorties(ctx context.Context) (Sorties, error) {
	out := Sorties{map[string]bool{}, map[string]bool{}}
	for q, m := range map[string]map[string]bool{
		`SELECT empreinte FROM veridian_adresse_morte WHERE retiree AND maj_le >= $1`: out.empreintes,
		`SELECT domaine FROM veridian_domaine_piege WHERE retiree AND maj_le >= $1`:   out.domaines,
	} {
		l, err := emails(ctx, w.Store.DB, q, w.rouvrirA)
		if err != nil {
			return out, err
		}
		for _, x := range l {
			m[x] = true
		}
	}
	return out, nil
}

func (w *Worker) espace(ctx context.Context, ws string, sorties Sorties) error {
	db, err := w.WS.GetConnection(ctx, ws)
	if err != nil {
		return err
	}
	log := w.Log.WithField("workspace_id", ws)
	depuis := w.repere[ws]
	if !depuis.IsZero() {
		depuis = depuis.Add(-recouvrement)
	}
	entrees, dernier, err := Rebonds(ctx, db, depuis)
	if err != nil {
		return err
	}
	neuves, err := w.Store.Inscrire(ctx, entrees, "rebond")
	if err != nil {
		return err
	}
	if len(neuves) > 0 {
		log.WithField("count", len(neuves)).Info("Adresses mortes : apprises")
	}
	// Au premier tour, tout l'historique : une personne qui a répondu depuis son rebond n'entre pas durablement.
	vues := w.repere[ws]
	if !vues.IsZero() {
		vues = w.dernier.Add(-margeInscrits)
	}
	emp, preuves, err := Vies(ctx, db, vues)
	if err != nil {
		return err
	}
	vivantes, err := w.Store.Retirer(ctx, emp, preuves, "signe_de_vie")
	if err != nil {
		return err
	}
	if len(vivantes) > 0 {
		log.WithField("count", len(vivantes)).Info("Adresses mortes : retirées, la personne a donné signe de vie")
	}
	inscrits, err := emails(ctx, db, inscritsSQL, w.dernier.Add(-margeInscrits))
	if err != nil {
		return err
	}
	fermees, err := w.Store.Fermer(ctx, db, inscrits)
	if err != nil {
		return err
	}
	if len(fermees) > 0 {
		log.WithField("motifs", fermees).Info("Adresses mortes : inscriptions neuves fermées")
	}
	if !sorties.vide() {
		n, err := w.Store.Rouvrir(ctx, db, sorties)
		if err != nil {
			return err
		}
		if n > 0 {
			log.WithField("count", n).Info("Adresses mortes : inscriptions rouvertes")
		}
	}
	if dernier.IsZero() {
		dernier = time.Unix(1, 0)
	}
	w.repere[ws] = dernier
	return nil
}
