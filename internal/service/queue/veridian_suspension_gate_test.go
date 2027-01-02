package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

type suspensionFactice struct {
	suspendu bool
	err      error
}

func (s suspensionFactice) Suspended(context.Context, string) (bool, error) { return s.suspendu, s.err }

func TestSuspensionGate(t *testing.T) {
	t.Cleanup(func() { SetVeridianSuspensionReader(nil) })
	for nom, c := range map[string]struct {
		lecteur VeridianSuspensionReader
		passe   bool
	}{
		"sans lecteur":   {nil, true},
		"espace ouvert":  {suspensionFactice{}, true},
		"suspendu":       {suspensionFactice{suspendu: true}, false},
		"état illisible": {suspensionFactice{err: errors.New("base")}, false},
	} {
		for _, source := range []domain.EmailQueueSourceType{domain.EmailQueueSourceAutomation, domain.EmailQueueSourceBroadcast} {
			t.Run(nom+"/"+string(source), func(t *testing.T) {
				w, repo, ws, e := bancPlafond(t, nil)
				e.SourceType = source
				SetVeridianSuspensionReader(c.lecteur)
				if !c.passe { // l'entrée attend : ni essai, ni échec, ni suppression (tout autre appel au dépôt ferait échouer l'essai)
					repo.EXPECT().SetNextRetry(gomock.Any(), "ws", "e", gomock.Any()).DoAndReturn(func(_ context.Context, _, _ string, at time.Time) error {
						attente(t, at, veridianSuspensionRetry)
						return nil
					})
				}
				if c.passe {
					require.True(t, w.veridianSuspensionGate(ws, e))
					return
				}
				// Par la chaîne entière : aucune autre porte n'est consultée, donc rien ne peut partir avant celle-ci.
				require.False(t, (&veridianSendPipeline{w: w}).Pre(&SendContext{Workspace: ws, Entry: e}))
			})
		}
	}
}
