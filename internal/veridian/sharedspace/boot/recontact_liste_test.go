package boot_test

// Fiche 132 : liste « À recontacter », comptage, date posée. Par la vraie base et les vraies fonctions. Un essai
// fait passer la date et fait tourner le moteur : il doit compter ZÉRO envoi. Aucun essai n'envoie de mail.

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/recontact"
)

func jourDe(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// dansLaListe rend vrai si l'email figure dans la liste donnée.
func dansLaListe(items []recontact.Item, email string) bool {
	for _, it := range items {
		if it.Email == email {
			return true
		}
	}
	return false
}

// reponseAvecTexte ajoute une réponse de confiance avec son texte, son motif d'intérêt et sa date de réception.
func reponseAvecTexte(t *testing.T, m *monde, ws, id, texte, interet string, quand time.Time) {
	t.Helper()
	ctx := context.Background()
	_, errIns := module.NewStore(m.espace).InsertInbound(ctx, &mailbox.Message{ID: id, WorkspaceID: ws, Direction: mailbox.DirectionIn,
		Kind: mailbox.KindReplyHuman, MessageID: "<" + id + "@exemple.fr>", ThreadID: "fil-" + id, ContactEmail: communMail,
		From: communMail, Subject: "Suite", BodyText: texte, OccurredAt: quand})
	require.NoError(t, errIns)
	db, err := m.espace.GetConnection(ctx, ws)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE veridian_mail_message SET link = '{"match_type":"message_id"}', received_at = $2, interest_label = $3 WHERE id = $1`,
		id, quand, interet)
	require.NoError(t, err)
}

func TestRecontact_DateEchueNEnvoieRien(t *testing.T) {
	m, db := espaceAvecReponse(t, "rc-echue")
	ctx := context.Background()
	box := module.NewStore(m.espace)
	require.NoError(t, recontact.PoseDate(ctx, db, communMail, jourDe(2026, time.December, 31), "admin@exemple.test", time.Now()))

	dues, sans, err := recontact.Candidats(ctx, db, "rc-echue", box, jourDe(2027, time.January, 1), true)
	require.NoError(t, err)
	require.True(t, dansLaListe(dues, communMail), "date passée : la personne est à recontacter")
	require.Empty(t, sans)

	compte, err := recontact.Comptage(ctx, db, "rc-echue", box, jourDe(2027, time.January, 1))
	require.NoError(t, err)
	require.Equal(t, recontact.Compte{Dues: 1, SansDate: 0}, compte, "le comptage suit le même filtre que la liste")

	// Le moteur tourne : la personne a répondu, elle n'est pas levée. Zéro envoi.
	envois, motif := envoyer(t, m, "rc-echue", true)
	require.Equal(t, 0, envois, "date échue sans levée : aucun envoi")
	require.Equal(t, "contact_replied", motif)
}

func TestRecontact_DateFutureNApparaitPas(t *testing.T) {
	m, db := espaceAvecReponse(t, "rc-future")
	ctx := context.Background()
	require.NoError(t, recontact.PoseDate(ctx, db, communMail, jourDe(2027, time.June, 1), "admin@exemple.test", time.Now()))
	box := module.NewStore(m.espace)
	dues, sans, err := recontact.Candidats(ctx, db, "rc-future", box, jourDe(2027, time.January, 1), true)
	require.NoError(t, err)
	require.Empty(t, dues)
	require.Empty(t, sans)
}

func TestRecontact_PlusTardSansDateEtSuggestion(t *testing.T) {
	m, db := espaceAvecReponse(t, "rc-sans")
	ctx := context.Background()
	reponseAvecTexte(t, m, "rc-sans", "rep-tard", "Rappelez-moi en mars, merci.", "plus_tard", time.Now().UTC().Add(-time.Minute))
	box := module.NewStore(m.espace)
	dues, sans, err := recontact.Candidats(ctx, db, "rc-sans", box, time.Now().UTC(), true)
	require.NoError(t, err)
	require.Empty(t, dues)
	require.Len(t, sans, 1)
	require.Equal(t, communMail, sans[0].Email)
	require.NotNil(t, sans[0].Suggestion, "« en mars » : la date est préremplie")
	require.NotNil(t, sans[0].Reponse, "texte visible pour qui peut lire")

	// Sans droit de lecture : ni texte, ni suggestion, ni identifiant.
	_, sans2, err := recontact.Candidats(ctx, db, "rc-sans", box, time.Now().UTC(), false)
	require.NoError(t, err)
	require.Len(t, sans2, 1, "la personne reste dans la liste")
	require.Nil(t, sans2[0].Reponse)
	require.Nil(t, sans2[0].Suggestion)
	require.Nil(t, sans2[0].ReponseID)

	compte, err := recontact.Comptage(ctx, db, "rc-sans", box, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, recontact.Compte{Dues: 0, SansDate: 1}, compte)
}

func TestRecontact_OpposeeExclueEtPoseRefusee(t *testing.T) {
	m, db := espaceAvecReponse(t, "rc-opp")
	ctx := context.Background()
	posee, err := opposition.Record(ctx, db, communMail, "recu", opposition.MotifNePlusEcrire, "phrase", time.Now())
	require.NoError(t, err)
	require.True(t, posee)
	box := module.NewStore(m.espace)
	err = recontact.PoseDate(ctx, db, communMail, jourDe(2026, time.December, 1), "admin@exemple.test", time.Now())
	require.ErrorIs(t, err, recontact.ErrOpposee)
	dues, _, err := recontact.Candidats(ctx, db, "rc-opp", box, jourDe(2027, time.January, 1), true)
	require.NoError(t, err)
	require.False(t, dansLaListe(dues, communMail), "une personne opposée n'est jamais dans la liste")
}

func TestRecontact_LeveeSortDeLaListe(t *testing.T) {
	m, db := espaceAvecReponse(t, "rc-levee")
	ctx := context.Background()
	require.NoError(t, recontact.PoseDate(ctx, db, communMail, jourDe(2026, time.December, 1), "admin@exemple.test", time.Now()))
	require.NoError(t, recontact.Lever(ctx, db, communMail, "admin@exemple.test", time.Now()))
	box := module.NewStore(m.espace)
	dues, _, err := recontact.Candidats(ctx, db, "rc-levee", box, jourDe(2027, time.January, 1), true)
	require.NoError(t, err)
	require.False(t, dansLaListe(dues, communMail), "une personne remise dans la séquence ne figure plus à recontacter")
}

func TestRecontact_RetraitDeLaDate(t *testing.T) {
	_, db := espaceAvecReponse(t, "rc-retrait")
	ctx := context.Background()
	require.NoError(t, recontact.PoseDate(ctx, db, communMail, jourDe(2026, time.December, 1), "admin@exemple.test", time.Now()))
	require.NoError(t, recontact.RetirePoseDate(ctx, db, communMail))
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM veridian_contact_recontact WHERE contact_email = $1`, communMail).Scan(&n))
	require.Equal(t, 0, n)
}

func TestRecontact_PoseSansReponseRefusee(t *testing.T) {
	_, db := espaceAvecReponse(t, "rc-noreply")
	ctx := context.Background()
	_, err := db.Exec(`DELETE FROM veridian_contact_reply WHERE contact_email = $1`, communMail)
	require.NoError(t, err)
	err = recontact.PoseDate(ctx, db, communMail, jourDe(2026, time.December, 1), "admin@exemple.test", time.Now())
	require.ErrorIs(t, err, recontact.ErrPasDeReponse)
}
