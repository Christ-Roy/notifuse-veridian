package boot_test

// Fiche 132 : le nombre de requêtes ne dépend pas du nombre de personnes, et l'index de V113 sert aux requêtes
// « Bloque », liste et comptage, dans une base dédiée et dans la base partagée (rôle applicatif, RLS active).

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/recontact"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
)

// compteur enveloppe une base et compte les requêtes lancées.
type compteur struct {
	db *sql.DB
	n  *int
}

func (c compteur) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	*c.n++
	return c.db.QueryContext(ctx, q, args...)
}

func (c compteur) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	*c.n++
	return c.db.QueryRowContext(ctx, q, args...)
}

func (c compteur) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	*c.n++
	return c.db.ExecContext(ctx, q, args...)
}

// reponsePour ajoute une réponse humaine de confiance pour une adresse donnée (texte, motif, date de réception).
func reponsePour(t *testing.T, m *monde, ws, email, id, texte, interet string, quand time.Time) {
	t.Helper()
	ctx := context.Background()
	_, err := module.NewStore(m.espace).InsertInbound(ctx, &mailbox.Message{ID: id, WorkspaceID: ws, Direction: mailbox.DirectionIn,
		Kind: mailbox.KindReplyHuman, MessageID: "<" + id + "@exemple.fr>", ThreadID: "fil-" + id, ContactEmail: email,
		From: email, Subject: "Suite", BodyText: texte, OccurredAt: quand})
	require.NoError(t, err)
	db, err := m.espace.GetConnection(ctx, ws)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE veridian_mail_message SET link = '{"match_type":"message_id"}', received_at = $2, interest_label = $3 WHERE id = $1`,
		id, quand, interet)
	require.NoError(t, err)
}

// Le nombre de requêtes de la liste et du comptage est le même pour 1 personne et pour 41.
func TestRequetes_NombreIndependantDesPersonnes(t *testing.T) {
	m, db := espaceAvecReponse(t, "req-n")
	ctx := context.Background()
	jour := jourDe(2027, time.January, 1)

	mesure := func() (liste, compte int) {
		n := 0
		c := compteur{db: db, n: &n}
		_, err := recontact.Candidats(ctx, c, "req-n", nil, jour, false, 0)
		require.NoError(t, err)
		liste = n
		n = 0
		_, err = recontact.Comptage(ctx, c, jour)
		require.NoError(t, err)
		return liste, n
	}
	liste1, compte1 := mesure()

	for i := 0; i < 40; i++ {
		email := fmt.Sprintf("foule-%d@exemple.fr", i)
		require.NoError(t, repository.NewVeridianContactReplyRepository(m.espace).MarkReplied(ctx, "req-n", &domain.VeridianContactReply{
			ContactEmail: email, RepliedAt: time.Now().UTC().Add(-time.Hour), MatchType: domain.VeridianReplyMatchMessageID, ReplyType: domain.VeridianReplyTypeHuman}))
		if i%2 == 0 {
			require.NoError(t, recontact.PoseDate(ctx, db, email, jourDe(2026, time.December, 1), "admin@exemple.test", "personne", time.Now()))
		} else {
			reponsePour(t, m, "req-n", email, fmt.Sprintf("tard-%d", i), "Rappelez-moi.", "plus_tard", time.Now().UTC().Add(-time.Minute))
		}
	}
	liste41, compte41 := mesure()

	require.Equal(t, liste1, liste41, "requêtes de la liste : indépendant du nombre de personnes")
	require.Equal(t, compte1, compte41, "requêtes du comptage : indépendant du nombre de personnes")
	require.Equal(t, 1, liste41, "la liste tient en une requête")
	require.Equal(t, 1, compte41, "le comptage tient en une requête")

	// Et le résultat est complet : 20 dues, 20 sans date (le total n'est pas tronqué par la limite).
	res, err := recontact.Candidats(ctx, db, "req-n", nil, jour, false, 0)
	require.NoError(t, err)
	require.Equal(t, 20, res.Compte.Dues)
	require.Equal(t, 20, res.Compte.SansDate)
}

// insererMessages pose 100 000 messages, la moitié de réponses humaines, sur 50 000 adresses.
func insererMessages(t *testing.T, db *sql.DB, ws string) {
	t.Helper()
	q := `INSERT INTO veridian_mail_message (id, seq, thread_id, direction, kind, contact_email, occurred_at, received_at, link, from_addr, subject)
		SELECT 'm' || g, g, 'f', CASE WHEN g % 2 = 0 THEN 'in' ELSE 'out' END, CASE WHEN g % 2 = 0 THEN 'reply_human' ELSE 'other' END,
		       'p' || (g % 50000) || '@exemple.fr', now() - (g || ' seconds')::interval, now() - (g || ' seconds')::interval,
		       '{"match_type":"message_id"}'::jsonb, '', ''
		FROM generate_series(1, 100000) g`
	if ws != "" {
		q = strings.Replace(q, "INSERT INTO veridian_mail_message (id, seq,", "INSERT INTO veridian_mail_message (workspace_id, id, seq,", 1)
		q = strings.Replace(q, "SELECT 'm' || g, g,", "SELECT $1::text, 'm' || g, g,", 1)
		_, err := db.Exec(q, ws)
		require.NoError(t, err)
	} else {
		_, err := db.Exec(q)
		require.NoError(t, err)
	}
	_, err := db.Exec(`ANALYZE veridian_mail_message`)
	require.NoError(t, err)
}

// planDe rend le plan d'exécution texte d'une requête, paramètres remplacés par des littéraux.
func planDe(t *testing.T, db interface {
	Query(query string, args ...any) (*sql.Rows, error)
}, requete string, litteraux ...string) string {
	t.Helper()
	q := requete
	for i := len(litteraux); i >= 1; i-- {
		q = strings.ReplaceAll(q, fmt.Sprintf("$%d", i), litteraux[i-1])
	}
	rows, err := db.Query("EXPLAIN " + q)
	require.NoError(t, err)
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var l string
		require.NoError(t, rows.Scan(&l))
		b.WriteString(l + "\n")
	}
	require.NoError(t, rows.Err())
	return b.String()
}

// verifierPlan : les trois requêtes passent par l'index de V113, sans parcours séquentiel de la table des messages.
func verifierPlan(t *testing.T, db interface {
	Query(query string, args ...any) (*sql.Rows, error)
}, nom string) {
	t.Helper()
	bloque := planDe(t, db, repository.RequeteBloque(), "'p7@exemple.fr'")
	// Le nom d'un index dans le plan ne suffit pas : en base partagée, il ne servait qu'à trouver l'espace, et toutes ses réponses étaient lues.
	// L'adresse doit être dans la condition de recherche, pour chacune des trois lectures des messages.
	require.Regexp(t, `Index Cond: .*from_addr = 'p7@exemple.fr'`, bloque, "%s : Bloque cherche l'expéditeur par l'index", nom)
	require.NotRegexp(t, `Filter: .*(from_addr|contact_email) = 'p7@exemple.fr'`, bloque, "%s : Bloque ne lit pas tout l'espace : %s", nom, bloque)
	require.NotContains(t, bloque, "Seq Scan on veridian_mail_message", "%s : Bloque sans parcours séquentiel", nom)

	liste := planDe(t, db, recontact.RequeteListe(), "'2027-01-01'", "200")
	require.Regexp(t, `Index Cond: .*\(contact_email = `, liste, "%s : la liste cherche chaque personne par l'index : %s", nom, liste)
	require.NotContains(t, liste, "Seq Scan on veridian_mail_message", "%s : la liste sans parcours séquentiel", nom)

	compte := planDe(t, db, recontact.RequeteComptage(), "'2027-01-01'")
	require.Regexp(t, `Index Cond: .*\(contact_email = `, compte, "%s : le comptage cherche chaque personne par l'index : %s", nom, compte)
	require.NotContains(t, compte, "Seq Scan on veridian_mail_message", "%s : le comptage sans parcours séquentiel", nom)
}

// Base dédiée : schéma de Mail complet (V113 compris).
func TestIndex_PlanBaseDediee(t *testing.T) {
	ctx := context.Background()
	db := testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeWorkspaceDatabase(db); err != nil {
			return err
		}
		_, err := veridianmig.Default.ApplyWorkspace(ctx, db, "ws")
		return err
	})
	insererMessages(t, db, "")
	verifierPlan(t, db, "base dédiée")
}

// Base partagée : la même requête, lue par le rôle applicatif (RLS active, réglage de l'espace).
func TestIndex_PlanBaseePartagee(t *testing.T) {
	m := monter(t)
	const ws = "plan-partage"
	m.naitre(t, ws)
	insererMessages(t, m.admin, ws)
	// Hors de la porte, qui refuse EXPLAIN : même rôle, même espace, donc même plan, séparation comprise.
	tx, err := m.admin.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	for _, reglage := range []string{`SET LOCAL ROLE ` + pq.QuoteIdentifier(os.Getenv("VERIDIAN_SHARED_DB_USER")), `SET LOCAL app.workspace_id = '` + ws + `'`} {
		_, err := tx.Exec(reglage)
		require.NoError(t, err)
	}
	require.Contains(t, planDe(t, tx, recontact.RequeteListe(), "'2027-01-01'", "200"), "app.workspace_id", "la séparation entre dans le plan")
	verifierPlan(t, tx, "base partagée")
}
