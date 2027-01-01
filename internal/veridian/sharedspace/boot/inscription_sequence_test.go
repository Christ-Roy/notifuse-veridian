package boot_test

// automations.enroll dit la vérité sur ce que la fonction SQL automation_enroll_contact a fait, sur la vraie base. Aucun mail n'est envoyé.

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
)

func TestInscription_LeStatutDitCeQuiAEteCree(t *testing.T) {
	const ws = "inscription-vraie"
	m, db := espaceAvecReponse(t, ws)
	ctx := context.Background()
	auth := mocks.NewMockAuthService(gomock.NewController(t))
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), ws).Return(ctx, &domain.User{}, &domain.UserWorkspace{Role: "member",
		Permissions: domain.UserPermissions{domain.PermissionResourceAutomations: {Read: true, Write: true}}}, nil).AnyTimes()
	svc := service.NewVeridianAutomationEnrollService(repository.NewAutomationRepository(m.espace, nil, 0), auth, logger.NewLogger())
	inscrire := func() string {
		t.Helper()
		r, err := svc.Enroll(ctx, ws, "sequence", []string{communMail})
		require.NoError(t, err)
		require.Len(t, r.Results, 1)
		return r.Results[0].Status
	}
	passages := func() (n int) {
		t.Helper()
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM contact_automations WHERE automation_id = 'sequence' AND contact_email = $1`, communMail).Scan(&n))
		return n
	}
	poser := func(q string) {
		t.Helper()
		_, err := db.Exec(q)
		require.NoError(t, err)
	}

	// Une seule fois : le premier passage se crée, le second non, et la réponse le dit.
	poser(`UPDATE automations SET trigger_config = jsonb_set(trigger_config, '{frequency}', '"once"') WHERE id = 'sequence'`)
	poser(`DELETE FROM contact_automations WHERE automation_id = 'sequence'`)
	poser(`DELETE FROM automation_trigger_log WHERE automation_id = 'sequence'`)
	require.Equal(t, "enrolled", inscrire())
	require.Equal(t, 1, passages())
	require.Equal(t, "already_active", inscrire())
	poser(`UPDATE contact_automations SET status = 'exited' WHERE automation_id = 'sequence'`)
	require.Equal(t, "already_done", inscrire(), "rien n'a été créé : ne pas annoncer une inscription")
	require.Equal(t, 1, passages())

	// À chaque fois : un mail en attente dans la file compte comme en cours ; un passage fini se refait.
	poser(`UPDATE automations SET trigger_config = jsonb_set(trigger_config, '{frequency}', '"every_time"') WHERE id = 'sequence'`)
	poser(`UPDATE contact_automations SET status = 'sending' WHERE automation_id = 'sequence'`)
	require.Equal(t, "already_active", inscrire(), "jamais deux passages en même temps")
	require.Equal(t, 1, passages())
	poser(`UPDATE contact_automations SET status = 'completed' WHERE automation_id = 'sequence'`)
	require.Equal(t, "enrolled", inscrire())
	require.Equal(t, 2, passages())
}
