package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
)

// Le chemin complet, sur de vraies bases, est dans sharedspace/boot/effacement_immediat_test.go. Ici : ce qui ne doit toucher à rien. Les dépôts
// factices refusent tout appel non annoncé.
func TestEffacerEspace_RefuseSansRienToucher(t *testing.T) {
	svc, _ := newVeridianService(t)
	ctx, efface := context.Background(), effacement.Signal{Cause: effacement.CompteEfface, Effacement: "immediat"}
	require.ErrorContains(t, svc.EffacerEspace(ctx, "ws", efface), "non configuré", "sans registre, jamais un faux « effacé »")
	svc.effacement = &effacement.Registre{}
	for _, ws := range []string{"canarypro", "robertbrunon", "rbrunon", "brunon5robert"} {
		require.ErrorIs(t, svc.EffacerEspace(ctx, ws, efface), effacement.ErrProtege, ws)
	}
	require.ErrorIs(t, svc.EffacerEspace(ctx, "ws", effacement.Signal{Cause: effacement.EspaceSupprime, Effacement: "differe"}), effacement.ErrCouple)
	require.ErrorIs(t, svc.EffacerEspace(ctx, "", efface), effacement.ErrCouple)
}

// Nos deux comptes d'office, racine et co-propriétaire, ne font pas d'un espace un espace partagé. Branché avant le co-propriétaire, l'effacement le
// prendrait pour un autre membre et refuserait tous les comptes.
func TestConfigureEffacement_ConnaitNosComptesDOffice(t *testing.T) {
	svc, _ := newVeridianService(t)
	svc.ConfigureDefaultCoOwner("robert@veridian.site")
	svc.ConfigureEffacement(nil)
	require.Equal(t, []string{"root@veridian.site", "robert@veridian.site"}, svc.effacement.Maison)
}

// Le Hub rappelle tant qu'il n'a pas sa confirmation : la fenêtre de 30 jours ne repart pas de zéro à chaque rappel.
func TestSupprimerDiffere_RejoueGardeLaPremiereDate(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx, s := context.Background(), effacement.Signal{Cause: effacement.EspaceSupprime, Effacement: "differe"}
	le, fin := time.Now().UTC().Add(-72*time.Hour), time.Now().UTC().Add(27*24*time.Hour)
	m.planRepo.EXPECT().Get(ctx, "ws").Return(&domain.VeridianPlan{WorkspaceID: "ws", DeletedAt: &le, PurgeEligibleAt: &fin}, nil)
	r, err := svc.SupprimerDiffere(ctx, "ws", s)
	require.NoError(t, err)
	require.Equal(t, []time.Time{le, fin}, []time.Time{r.DeletedAt, r.PurgeEligibleAt})

	m.planRepo.EXPECT().Get(ctx, "neuf").Return(&domain.VeridianPlan{WorkspaceID: "neuf"}, nil)
	m.planRepo.EXPECT().SoftDelete(ctx, "neuf", effacement.EspaceSupprime).Return(nil)
	m.emitter.EXPECT().Emit(ctx, gomock.Any(), "neuf", gomock.Any()).Times(2)
	r, err = svc.SupprimerDiffere(ctx, "neuf", s)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(30*24*time.Hour), r.PurgeEligibleAt, time.Minute)
}

// Les refus des prospects sont copiés AVANT l'effacement : une copie impossible l'arrête. Un espace dont l'enregistrement est déjà parti a passé cette
// étape lors d'un appel précédent, arrêté plus loin : la suite peut reprendre.
func TestGarderRefus_UnEchecArreteLEffacement(t *testing.T) {
	svc, m := newVeridianService(t)
	svc.effacement = &effacement.Registre{}
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "parti").Return(nil, &domain.ErrWorkspaceNotFound{WorkspaceID: "parti"})
	require.NoError(t, svc.garderRefus(ctx, "parti"))
	m.workspaceRepo.EXPECT().GetByID(ctx, "muet").Return(nil, errors.New("base muette"))
	require.ErrorContains(t, svc.garderRefus(ctx, "muet"), "base muette")
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws").Return(&domain.Workspace{ID: "ws"}, nil)
	m.workspaceRepo.EXPECT().GetConnection(ctx, "ws").Return(nil, errors.New("plus de connexion"))
	require.ErrorContains(t, svc.garderRefus(ctx, "ws"), "plus de connexion")
}
