package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func espaceDeuxBoites() *Workspace {
	v := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	p := EmailProvider{Kind: EmailProviderKindSMTP, VeridianTransportVerifiedAt: &v}
	return &Workspace{ID: "ws", Settings: WorkspaceSettings{Timezone: "UTC"}, Integrations: []Integration{
		{ID: "a", Name: "a", Type: IntegrationTypeEmail, EmailProvider: p}, {ID: "b", Name: "b", Type: IntegrationTypeEmail, EmailProvider: p}}}
}

// Une boîte qui devient commerciale n'envoie jamais la nuit sans que quelqu'un l'ait voulu ; ce qui est choisi, ou déjà en service, ne bouge pas.
func TestVeridianDefaultWindow_UneBoiteDevenueCommerciale(t *testing.T) {
	w := espaceDeuxBoites()
	r, err := w.VeridianApplyUsage("a", VeridianUsageRequestCommercial)
	require.NoError(t, err)
	f := w.Integrations[0].EmailProvider.VeridianSendingWindow
	require.True(t, f.IsValid())
	require.Equal(t, f, r.DefaultSendingWindow, "la réponse dit ce qui a été posé")
	require.Equal(t, "Europe/Paris", f.Timezone)
	paris, err := time.LoadLocation("Europe/Paris")
	require.NoError(t, err)
	require.False(t, f.IsWithinWindow(time.Date(2027, 1, 5, 1, 30, 0, 0, paris), ""), "une heure du matin")
	require.False(t, f.IsWithinWindow(time.Date(2027, 1, 2, 11, 0, 0, 0, paris), ""), "samedi")
	require.True(t, f.IsWithinWindow(time.Date(2027, 1, 5, 9, 30, 0, 0, paris), ""))

	// Le propriétaire l'efface : elle ne revient pas, ni au même geste, ni quand une autre boîte arrive.
	w.Integrations[0].EmailProvider.VeridianSendingWindow = nil
	_, err = w.VeridianApplyUsage("a", VeridianUsageRequestCommercial)
	require.NoError(t, err)
	_, err = w.VeridianApplyUsage("b", VeridianUsageRequestCommercial)
	require.NoError(t, err)
	require.Nil(t, w.Integrations[0].EmailProvider.VeridianSendingWindow)
	require.True(t, w.Integrations[1].EmailProvider.VeridianSendingWindow.IsValid())
}

func TestVeridianDefaultWindow_CeQuiEstChoisiReste(t *testing.T) {
	choisie := &VeridianSendingWindow{Days: []int{1}, StartHour: 7, EndHour: 8, Timezone: "Indian/Reunion"}

	w := espaceDeuxBoites()
	w.Integrations[0].EmailProvider.VeridianSendingWindow = choisie
	r, err := w.VeridianApplyUsage("a", VeridianUsageRequestCommercial)
	require.NoError(t, err)
	require.Nil(t, r.DefaultSendingWindow)
	require.Equal(t, choisie, w.Integrations[0].EmailProvider.VeridianSendingWindow)

	w = espaceDeuxBoites()
	w.Settings.VeridianSendingWindow = choisie
	_, err = w.VeridianApplyUsage("a", VeridianUsageRequestCommercial)
	require.NoError(t, err)
	require.Nil(t, w.Integrations[0].EmailProvider.VeridianSendingWindow, "l'espace a ses heures : la boîte en hérite")

	w = espaceDeuxBoites()
	_, err = w.VeridianApplyUsage("a", VeridianUsageRequestCommercial, VeridianUsageConfirm{AlwaysOpen: true})
	require.NoError(t, err)
	require.Nil(t, w.Integrations[0].EmailProvider.VeridianSendingWindow, "jour et nuit, demandé")

	w = espaceDeuxBoites()
	_, err = w.VeridianApplyUsage("a", VeridianUsageRequestTransactional)
	require.NoError(t, err)
	require.Nil(t, w.Integrations[0].EmailProvider.VeridianSendingWindow, "un mail de service part à toute heure")

	w = espaceDeuxBoites()
	w.Settings.Timezone = "Indian/Reunion"
	require.Equal(t, "Indian/Reunion", w.VeridianDefaultSendingWindow().Timezone)
}
