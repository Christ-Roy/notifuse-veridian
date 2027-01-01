package boot_test

// Fiche 132 : sans aucune levée ni opposition, Bloque répond EXACTEMENT comme HasReplied, pour chaque type de réponse.
// Ce code passe chez tous les clients : cet essai est ce qui permet de le fusionner.

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
)

const egalMail = "egal@exemple.fr"

func TestBloque_SansLeveeEgalHasReplied(t *testing.T) {
	cas := []struct {
		nom        string
		reponse    bool // une ligne du signal « a répondu »
		typeRep    domain.VeridianReplyType
		match      domain.VeridianReplyMatchType
		boiteSure  bool // un mail de confiance, rangé dans la boîte, sans ligne du signal
		boiteNonSu bool // un mail non fiable (expéditeur seul, port 25) dans la boîte
		attendu    bool // résultat attendu de HasReplied (et donc de Bloque)
	}{
		{"humaine", true, domain.VeridianReplyTypeHuman, domain.VeridianReplyMatchMessageID, false, false, true},
		{"humaine_expediteur_seul", true, domain.VeridianReplyTypeHuman, domain.VeridianReplyMatchSenderFallback, false, false, true},
		{"automatique", true, domain.VeridianReplyTypeAuto, domain.VeridianReplyMatchMessageID, false, false, false},
		{"challenge", true, domain.VeridianReplyTypeChallenge, domain.VeridianReplyMatchMessageID, false, false, false},
		{"ancienne_ligne_sans_type", true, "", domain.VeridianReplyMatchMessageID, false, false, false},
		{"rien", false, "", domain.VeridianReplyMatchNone, false, false, false},
		{"mail_de_confiance_sans_ligne_du_signal", false, "", domain.VeridianReplyMatchNone, true, false, false},
		{"mail_non_fiable_sans_ligne_du_signal", false, "", domain.VeridianReplyMatchNone, false, true, false},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			m := monter(t)
			ctx := context.Background()
			ws := "egal"
			m.naitre(t, ws)
			espace := m.espace
			if c.reponse {
				require.NoError(t, repository.NewVeridianContactReplyRepository(espace).MarkReplied(ctx, ws, &domain.VeridianContactReply{
					ContactEmail: egalMail, RepliedAt: time.Now().UTC().Add(-time.Hour), MatchType: c.match, ReplyType: c.typeRep}))
				if c.typeRep == "" {
					// MarkReplied range « vide » comme humain : l'ancienne ligne sans type n'existe que par écriture directe.
					db, err := espace.GetConnection(ctx, ws)
					require.NoError(t, err)
					_, err = db.ExecContext(ctx, `UPDATE veridian_contact_reply SET reply_type = '' WHERE contact_email = $1`, egalMail)
					require.NoError(t, err)
				}
			}
			if c.boiteSure || c.boiteNonSu {
				_, errIns := module.NewStore(espace).InsertInbound(ctx, &mailbox.Message{ID: "rm-" + c.nom, WorkspaceID: ws,
					Direction: mailbox.DirectionIn, Kind: mailbox.KindReplyHuman, MessageID: "<rm@exemple.fr>", ThreadID: "f",
					ContactEmail: egalMail, From: egalMail, Subject: "s", OccurredAt: time.Now().UTC()})
				require.NoError(t, errIns)
				db, err := espace.GetConnection(ctx, ws)
				require.NoError(t, err)
				match := "message_id"
				if c.boiteNonSu {
					match = "sender"
				}
				_, err = db.ExecContext(ctx, `UPDATE veridian_mail_message SET link = jsonb_build_object('match_type', $2::text), mailbox_integration_id = $3 WHERE id = $1`,
					"rm-"+c.nom, match, map[bool]string{true: "", false: "mx:port25"}[c.boiteSure])
				require.NoError(t, err)
			}
			repo := repository.NewVeridianContactReplyRepository(espace)
			hr, err := repo.HasReplied(ctx, ws, egalMail)
			require.NoError(t, err)
			bl, err := repo.Bloque(ctx, ws, egalMail)
			require.NoError(t, err)
			require.Equal(t, c.attendu, hr, "HasReplied (référence)")
			require.Equal(t, hr, bl, "Bloque doit répondre comme HasReplied sans levée ni opposition")
		})
	}
}
