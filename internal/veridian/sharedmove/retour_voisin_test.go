package sharedmove

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Un voisin écrit sans arrêt pendant le retour d'un autre espace : aucune erreur pour lui, et le retour aboutit.
func TestVoisinEcritPendantLeRetour(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	srcA := dedie(t)
	canonA := allerEtNeDansLaPartagee(t, m, srcA, "vsa1")
	require.NoError(t, srcA.Close())
	srcB := dedie(t)
	allerEtNeDansLaPartagee(t, m, srcB, "vsb1")
	require.NoError(t, srcB.Close())

	voisin, err := m.pool.Workspace("vsb1")
	require.NoError(t, err)
	stop := make(chan struct{})
	done := make(chan struct{})
	var erreurs, ecritures int64
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_, werr := voisin.ExecContext(ctx, `UPDATE veridian_mail_message SET thread_id = $3 WHERE workspace_id = $1 AND id = $2`,
				"vsb1", "msg-vsb1", fmt.Sprintf("v%d", i))
			if werr != nil {
				atomic.AddInt64(&erreurs, 1)
			} else {
				atomic.AddInt64(&ecritures, 1)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	_, err = Ramener(ctx, retourDe(t, m, "vsa1", canonA, nil))
	close(stop)
	<-done
	require.NoError(t, err)
	require.Zero(t, atomic.LoadInt64(&erreurs), "le voisin n'a subi aucune erreur pendant le retour")
	require.Greater(t, atomic.LoadInt64(&ecritures), int64(0), "le voisin a bien écrit pendant le retour")
}

// Le bail est pris par un autre pendant le retour : la bascule est refusée, rien n'est retiré, le gel n'est pas levé.
func TestRetourBailPerduNeBasculePas(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "bpx1"
	canon := allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, src.Close())

	r := retourDe(t, m, ws, canon, func(nom string) bool {
		if nom == "avant_bascule" {
			_, err := m.sys.ExecContext(ctx, `UPDATE veridian_espace_bail SET outil = 'un-autre', echeance = now() + interval '5 minutes' WHERE workspace_id = $1`, ws)
			require.NoError(t, err)
		}
		return false
	})
	_, err := Ramener(ctx, r)
	require.ErrorIs(t, err, ErrBailPerdu)
	require.True(t, placeEncore(t, m, ws), "bail perdu : le placement reste")
	require.True(t, gelPose(t, m, ws), "bail perdu : le gel n'est pas levé par celui qui a perdu le bail")
	require.True(t, etatRetourPresent(t, m, ws), "bail perdu : l'état reste, la reprise le trouvera")
}
