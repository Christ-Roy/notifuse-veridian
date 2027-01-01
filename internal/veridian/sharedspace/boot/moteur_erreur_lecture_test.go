package boot_test

// Fiche 132 : reply_branch en erreur de lecture, joué par le VRAI moteur d'automations (AutomationExecutor), sur la vraie
// base. Seule la lecture du signal de réponse est coupée à volonté. Aucun mail n'est envoyé.

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// lectureCoupable : le vrai service de réponse, dont la lecture peut être coupée (base muette).
type lectureCoupable struct {
	vrai  service.ColdReplyChecker
	panne *bool
}

func (l lectureCoupable) Bloque(ctx context.Context, ws, email string) (bool, error) {
	if *l.panne {
		return true, errors.New("base muette")
	}
	return l.vrai.Bloque(ctx, ws, email)
}

// nœuds de la séquence : un aiguillage reply_branch vers deux délais distincts (la cible se lit sur current_node_id).
const noeudsAiguillage = `[
	{"id":"rb1","type":"reply_branch","config":{"replied_node_id":"relance_repondu","not_replied_node_id":"relance_pas_repondu"}},
	{"id":"relance_repondu","type":"delay","config":{"duration":1,"unit":"days"}},
	{"id":"relance_pas_repondu","type":"delay","config":{"duration":2,"unit":"days"}}
]`

// moteurAvec monte le vrai AutomationExecutor sur les dépôts réels de l'espace, avec une lecture coupable.
func moteurAvec(t *testing.T, m *monde, panne *bool) *service.AutomationExecutor {
	t.Helper()
	espace := m.espace
	log := logger.NewLogger()
	automations := repository.NewAutomationRepository(espace, nil, 0)
	contacts := repository.NewContactRepository(espace)
	messages := repository.NewMessageHistoryRepository(espace)
	timeline := repository.NewContactTimelineRepository(espace)
	exe := service.NewAutomationExecutor(automations, contacts, espace, repository.NewContactListRepository(espace),
		repository.NewListRepository(espace), repository.NewTemplateRepository(espace), repository.NewEmailQueueRepository(espace),
		messages, timeline, log, "http://exemple.test")
	vrai := service.NewVeridianReplyService(repository.NewVeridianContactReplyRepository(espace), messages, contacts, automations, timeline, log)
	exe.SetColdReplyChecker(lectureCoupable{vrai: vrai, panne: panne})
	return exe
}

// inscriptionAuNoeud met la séquence de semer en aiguillage, et l'inscription sur le nœud rb1, prête à exécuter.
func inscriptionAuNoeud(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`UPDATE automations SET nodes = $1::jsonb, root_node_id = 'rb1' WHERE id = 'sequence'`, noeudsAiguillage)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE contact_automations SET current_node_id = 'rb1', status = 'active', retry_count = 0, max_retries = 3,
		last_error = NULL, scheduled_at = now() - interval '1 minute' WHERE id = 'inscription'`)
	require.NoError(t, err)
}

// relire recharge l'inscription telle que la reprise la lirait (tentatives, échéance, nœud, statut).
func relire(t *testing.T, db *sql.DB) (*domain.ContactAutomation, string) {
	t.Helper()
	var ca domain.ContactAutomation
	var noeud sql.NullString
	var derniere sql.NullString
	var echeance sql.NullTime
	var statut string
	err := db.QueryRow(`SELECT id, automation_id, contact_email, current_node_id, status, scheduled_at, retry_count, max_retries, last_error
		FROM contact_automations WHERE id = 'inscription'`).Scan(&ca.ID, &ca.AutomationID, &ca.ContactEmail, &noeud, &statut,
		&echeance, &ca.RetryCount, &ca.MaxRetries, &derniere)
	require.NoError(t, err)
	if noeud.Valid {
		n := noeud.String
		ca.CurrentNodeID = &n
	}
	ca.Status = domain.ContactAutomationStatus(statut)
	if echeance.Valid {
		e := echeance.Time
		ca.ScheduledAt = &e
	}
	if derniere.Valid {
		d := derniere.String
		ca.LastError = &d
	}
	return &ca, statut
}

// Lecture en échec : l'inscription garde son nœud, les tentatives montent, l'échéance recule.
// Lecture revenue : la bonne branche est prise (ici « a répondu » : la personne a une réponse rangée).
func TestMoteur_LectureEnEchecPuisBonneBranche(t *testing.T) {
	m, db := espaceAvecReponse(t, "moteur-a")
	ctx := context.Background()
	inscriptionAuNoeud(t, db)
	panne := true
	exe := moteurAvec(t, m, &panne)

	ca, _ := relire(t, db)
	// Le nœud rend l'erreur ; handleError la traite (tentative comptée, échéance repoussée) et persiste : Execute
	// rend donc nil, comme pour tout échec de nœud traité. La reprise relira l'inscription à l'échéance.
	err := exe.Execute(ctx, "moteur-a", ca)
	require.NoError(t, err, "l'échec est traité et persisté")
	ca1, statut := relire(t, db)
	require.Equal(t, "active", statut, "l'inscription reste active")
	require.Equal(t, "rb1", *ca1.CurrentNodeID, "elle garde son nœud")
	require.Equal(t, 1, ca1.RetryCount, "la tentative est comptée")
	require.NotNil(t, ca1.ScheduledAt)
	require.True(t, ca1.ScheduledAt.After(time.Now().UTC()), "l'échéance recule dans le futur")
	require.NotNil(t, ca1.LastError)
	require.Contains(t, *ca1.LastError, "reply_branch")

	// Lecture revenue : la reprise prend la bonne branche, et personne n'a été rangé par erreur.
	panne = false
	err = exe.Execute(ctx, "moteur-a", ca1)
	require.NoError(t, err)
	// La branche prise se lit dans l'historique des passages (le nœud courant peut être vidé en fin de cadence).
	passes := passagesDe(t, db)
	require.Contains(t, passes, "relance_repondu", "la personne a répondu : branche « a répondu »")
	require.NotContains(t, passes, "relance_pas_repondu", "personne n'est rangé côté « pas répondu » par erreur")
}

// passagesDe rend les nœuds passés par l'inscription, dans l'ordre (historique d'exécution du moteur).
func passagesDe(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT node_id FROM automation_node_executions WHERE contact_automation_id = 'inscription' ORDER BY entered_at ASC`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		out = append(out, n)
	}
	require.NoError(t, rows.Err())
	return out
}

// Sans réponse, lecture revenue : la branche « pas répondu ».
func TestMoteur_LectureRevenueSansReponseBrancheNonRepondu(t *testing.T) {
	m, db := espaceAvecReponse(t, "moteur-b")
	ctx := context.Background()
	_, err := db.Exec(`DELETE FROM veridian_contact_reply WHERE contact_email = $1`, communMail)
	require.NoError(t, err)
	inscriptionAuNoeud(t, db)
	panne := false
	exe := moteurAvec(t, m, &panne)
	ca, _ := relire(t, db)
	require.NoError(t, exe.Execute(ctx, "moteur-b", ca))
	passes := passagesDe(t, db)
	require.Contains(t, passes, "relance_pas_repondu", "pas de réponse : branche « pas répondu »")
	require.NotContains(t, passes, "relance_repondu")
}

// Échecs répétés : à chaque tentative, l'état est celui de tout nœud en échec ; au maximum, l'échec définitif.
func TestMoteur_EchecsRepetesEtatFinalOrdinaire(t *testing.T) {
	m, db := espaceAvecReponse(t, "moteur-c")
	ctx := context.Background()
	inscriptionAuNoeud(t, db)
	panne := true
	exe := moteurAvec(t, m, &panne)

	var dernier time.Time
	for tentative := 1; tentative <= 3; tentative++ {
		ca, _ := relire(t, db)
		require.NoError(t, exe.Execute(ctx, "moteur-c", ca), "tentative %d traitée et persistée", tentative)
		ca2, statut := relire(t, db)
		require.Equal(t, tentative, ca2.RetryCount)
		require.Equal(t, "rb1", *ca2.CurrentNodeID, "toujours sur son nœud")
		if tentative < 3 {
			require.Equal(t, "active", statut)
			require.True(t, ca2.ScheduledAt.After(dernier), "l'échéance recule à chaque tentative")
			dernier = *ca2.ScheduledAt
		} else {
			require.Equal(t, "failed", statut, "après MaxRetries : échec ordinaire")
		}
	}
	var lignes int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM contact_automations WHERE id = 'inscription' AND status = 'failed'`).Scan(&lignes))
	require.Equal(t, 1, lignes)
}

