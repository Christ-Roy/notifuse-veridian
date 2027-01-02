package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func usageTestProfile(id string, verified bool) Integration {
	p := EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: "smtp." + id + ".example", Port: 587},
		Senders: []EmailSender{{ID: "s-" + id, Email: id + "@" + id + ".example", IsDefault: true}}}
	if verified {
		now := time.Now()
		p.VeridianTransportVerifiedAt = &now
	}
	return Integration{ID: id, Name: id, Type: IntegrationTypeEmail, EmailProvider: p}
}

func usageTestWorkspace(pool []string, marketing, transactional string, ids ...string) *Workspace {
	ws := &Workspace{ID: "ws"}
	for _, id := range ids {
		ws.Integrations = append(ws.Integrations, usageTestProfile(id, true))
	}
	ws.Settings.VeridianMarketingEmailProviderIDs = pool
	ws.Settings.MarketingEmailProviderID = marketing
	ws.Settings.TransactionalEmailProviderID = transactional
	return ws
}

func TestReservedTransactionalProfile(t *testing.T) {
	assert.Equal(t, "tx", usageTestWorkspace([]string{"a"}, "a", "tx", "a", "tx").VeridianReservedTransactionalProfileID())
	assert.Equal(t, "", usageTestWorkspace([]string{"a"}, "a", "", "a", "tx").VeridianReservedTransactionalProfileID(), "pas de profil transactionnel")
	assert.Equal(t, "", usageTestWorkspace([]string{"a"}, "a", "ghost", "a").VeridianReservedTransactionalProfileID(), "profil inconnu")
	assert.Equal(t, "", usageTestWorkspace([]string{"a", "tx"}, "a", "tx", "a", "tx").VeridianReservedTransactionalProfileID(), "dans le pool : violation, comportement inchange")
	assert.Equal(t, "", usageTestWorkspace(nil, "one", "one", "one").VeridianReservedTransactionalProfileID(), "singleton natif partage")
	assert.Equal(t, "tx", usageTestWorkspace([]string{"a"}, "tx", "tx", "a", "tx").VeridianReservedTransactionalProfileID(), "pool explicite sans lui : reserve")
}

func TestApplyUsage_TransactionalLeavesRotationAndReplacesPrevious(t *testing.T) {
	ws := usageTestWorkspace([]string{"a", "b"}, "a", "old", "a", "b", "old", "new")
	_, err := ws.VeridianApplyUsage("new", VeridianUsageRequestTransactional)
	require.Error(t, err, "old tient le rôle : refus sans confirmation")
	assert.Equal(t, "old", ws.Settings.TransactionalEmailProviderID, "rien n'a bougé après un refus")
	res, err := ws.VeridianApplyUsage("new", VeridianUsageRequestTransactional, VeridianUsageConfirm{ReplaceTransactional: true})
	require.NoError(t, err)
	assert.Equal(t, "new", ws.Settings.TransactionalEmailProviderID)
	assert.Equal(t, "old", res.PreviousTransactionalIntegrationID)
	assert.Equal(t, VeridianProfileUsageTransactional, res.Usage)
	assert.Equal(t, []string{"a", "b"}, res.Rotation)
	assert.Equal(t, VeridianProfileUsageUnassigned, ws.VeridianProfileUsageOf("old"))
}

func TestApplyUsage_CommercialProfileBecomingTransactionalLeavesPoolAndFixesMarketingDefault(t *testing.T) {
	ws := usageTestWorkspace([]string{"a", "b"}, "a", "", "a", "b")
	res, err := ws.VeridianApplyUsage("a", VeridianUsageRequestTransactional)
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, ws.Settings.VeridianMarketingEmailProviderIDs)
	assert.Equal(t, "b", ws.Settings.MarketingEmailProviderID, "le profil marketing par defaut reste membre de la rotation")
	assert.False(t, res.InRotation)
	assert.Equal(t, "a", ws.Settings.TransactionalEmailProviderID)
}

func TestApplyUsage_RefusesToEmptyTheCommercialRotation(t *testing.T) {
	ws := usageTestWorkspace([]string{"a"}, "a", "", "a", "tx")
	_, err := ws.VeridianApplyUsage("a", VeridianUsageRequestTransactional)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty the commercial rotation")
	_, err = ws.VeridianApplyUsage("a", VeridianUsageRequestUnassigned)
	require.Error(t, err)
	// Le singleton natif est aussi une rotation d'un membre.
	single := usageTestWorkspace(nil, "one", "", "one")
	_, err = single.VeridianApplyUsage("one", VeridianUsageRequestTransactional)
	require.Error(t, err)
}

func TestApplyUsage_CommercialNeedsVerifiedProfileAndKeepsSingletonInTheNewPool(t *testing.T) {
	ws := usageTestWorkspace(nil, "one", "", "one")
	ws.Integrations = append(ws.Integrations, usageTestProfile("raw", false), usageTestProfile("ok", true))
	_, err := ws.VeridianApplyUsage("raw", VeridianUsageRequestCommercial)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not verified")

	res, err := ws.VeridianApplyUsage("ok", VeridianUsageRequestCommercial)
	require.NoError(t, err)
	assert.Equal(t, []string{"one", "ok"}, ws.Settings.VeridianMarketingEmailProviderIDs, "le singleton historique reste le premier membre de la rotation nee de lui")
	assert.Equal(t, "one", ws.Settings.MarketingEmailProviderID)
	assert.True(t, res.InRotation)
}

func TestApplyUsage_CommercialClearsTransactionalAndFirstProfileBecomesDefault(t *testing.T) {
	ws := usageTestWorkspace(nil, "", "tx", "tx", "a")
	res, err := ws.VeridianApplyUsage("tx", VeridianUsageRequestCommercial)
	require.NoError(t, err)
	assert.Equal(t, "", ws.Settings.TransactionalEmailProviderID)
	assert.Equal(t, "tx", ws.Settings.MarketingEmailProviderID)
	assert.Equal(t, VeridianProfileUsageCommercial, res.Usage)
}

func TestApplyUsage_SingletonDualIsSplitWhenACommercialProfileJoins(t *testing.T) {
	ws := usageTestWorkspace(nil, "one", "one", "one", "a")
	_, err := ws.VeridianApplyUsage("a", VeridianUsageRequestCommercial)
	require.Error(t, err, "le défaut marketing 'one' passerait à 'a' : refus sans confirmation")
	assert.Contains(t, err.Error(), `"one"`)
	_, err = ws.VeridianApplyUsage("a", VeridianUsageRequestCommercial, VeridianUsageConfirm{ReplaceDefault: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, ws.Settings.VeridianMarketingEmailProviderIDs)
	assert.Equal(t, "a", ws.Settings.MarketingEmailProviderID)
	assert.Equal(t, "one", ws.VeridianReservedTransactionalProfileID(), "le profil partage devient le transactionnel reserve")
}

func TestApplyUsage_TransactionalClearsItsPauseAndUnknownProfileIsRefused(t *testing.T) {
	ws := usageTestWorkspace([]string{"a", "b"}, "a", "", "a", "b")
	ws.Integrations[1].EmailProvider.VeridianPaused = true
	_, err := ws.VeridianApplyUsage("b", VeridianUsageRequestTransactional)
	require.Error(t, err, "pause : refus sans reprise explicite")
	assert.Contains(t, err.Error(), "is paused")
	assert.True(t, ws.GetIntegrationByID("b").EmailProvider.VeridianPaused, "la pause n'est pas levée en silence")
	res, err := ws.VeridianApplyUsage("b", VeridianUsageRequestTransactional, VeridianUsageConfirm{Resume: true})
	require.NoError(t, err)
	assert.True(t, res.ClearedPause)
	assert.False(t, ws.GetIntegrationByID("b").EmailProvider.VeridianPaused)
	_, err = ws.VeridianApplyUsage("ghost", VeridianUsageRequestCommercial)
	require.Error(t, err)
	_, err = ws.VeridianApplyUsage("a", "weird")
	require.Error(t, err)
}

func TestApplyPause_TransactionalProfileCannotBePaused(t *testing.T) {
	ws := usageTestWorkspace([]string{"a"}, "a", "tx", "a", "tx")
	_, err := ws.VeridianApplyPause("tx", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be paused")
	res, err := ws.VeridianApplyPause("a", true)
	require.NoError(t, err)
	assert.True(t, res.Paused)
	assert.True(t, ws.GetIntegrationByID("a").EmailProvider.VeridianPaused)
	_, err = ws.VeridianApplyPause("a", false)
	require.NoError(t, err)
	assert.False(t, ws.GetIntegrationByID("a").EmailProvider.VeridianPaused)
	// Lever la pause d'un transactionnel reste permis (nettoyage).
	_, err = ws.VeridianApplyPause("tx", false)
	require.NoError(t, err)
}

func TestSetUsageRequestValidate(t *testing.T) {
	assert.NoError(t, (&VeridianSetUsageRequest{WorkspaceID: "w", IntegrationID: "i", Usage: "commercial"}).Validate())
	assert.Error(t, (&VeridianSetUsageRequest{WorkspaceID: "w", IntegrationID: "i", Usage: "x"}).Validate())
	assert.Error(t, (&VeridianSetUsageRequest{IntegrationID: "i", Usage: "commercial"}).Validate())
	assert.Error(t, (&VeridianPauseRequest{WorkspaceID: "w"}).Validate())
}

func TestVeridianProfileCarriesCommercial(t *testing.T) {
	assert.True(t, usageTestWorkspace([]string{" a "}, "", "", "a").VeridianProfileCarriesCommercial("a"), "pool")
	assert.True(t, usageTestWorkspace(nil, "a", "", "a").VeridianProfileCarriesCommercial("a"), "marketing sans pool")
	assert.True(t, usageTestWorkspace(nil, "a", "a", "a").VeridianProfileCarriesCommercial("a"), "profil mixte")
	assert.False(t, usageTestWorkspace(nil, "", "a", "a").VeridianProfileCarriesCommercial("a"), "réservé au transactionnel")
	assert.False(t, usageTestWorkspace([]string{"b"}, "a", "", "a", "b").VeridianProfileCarriesCommercial("a"), "un pool explicite prime")
	assert.False(t, usageTestWorkspace(nil, "a", "", "a").VeridianProfileCarriesCommercial(""))
	var nilWS *Workspace
	assert.False(t, nilWS.VeridianProfileCarriesCommercial("a"))
}

// Incident 02/12/2026 (animalsd) : set-usage transactional a déplacé le rôle de Brevo et levé une pause sans rien dire.
func TestApplyUsage_NamesTheHolderOfTheTransactionalRole(t *testing.T) {
	ws := usageTestWorkspace([]string{"log", "x"}, "log", "brevo", "log", "brevo", "x")
	ws.Integrations[1].Name = "Brevo"
	_, err := ws.VeridianApplyUsage("log", VeridianUsageRequestTransactional)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"Brevo" (brevo)`, "le refus nomme le profil qui tient le rôle")
	assert.Equal(t, "brevo", ws.Settings.TransactionalEmailProviderID, "Brevo garde le rôle")
	assert.Equal(t, []string{"log", "x"}, ws.Settings.VeridianMarketingEmailProviderIDs)
}

func TestApplyPause_TransactionalNeverLiftedSilently(t *testing.T) {
	ws := usageTestWorkspace([]string{"a", "b"}, "a", "", "a", "b")
	ws.Integrations[1].EmailProvider.VeridianPaused = true
	_, err := ws.VeridianApplyUsage("b", VeridianUsageRequestTransactional, VeridianUsageConfirm{ReplaceTransactional: true})
	require.Error(t, err, "confirmer le remplacement ne lève pas la pause")
	assert.True(t, ws.GetIntegrationByID("b").EmailProvider.VeridianPaused)
}

func TestSetUsageRequestConfirmMapping(t *testing.T) {
	r := VeridianSetUsageRequest{ReplaceTransactional: true, ReplaceDefault: true, Resume: true}
	assert.Equal(t, VeridianUsageConfirm{ReplaceTransactional: true, ReplaceDefault: true, Resume: true}, r.Confirm())
}

// Incident 02/12/2026 : un profil hors service ne doit plus émettre par un chemin automatique
// (entrée mise en file avant le passage, épingle d'automatisme, copie de redirection).
func TestProfileInService_UnassignedIsOutOfServiceOnlyInAVeridianConfig(t *testing.T) {
	native := usageTestWorkspace(nil, "", "", "x")
	assert.True(t, native.VeridianProfileInService("x"), "workspace natif : comportement d'avant le lot 4")

	ws := usageTestWorkspace([]string{"a"}, "a", "tx", "a", "tx", "hors")
	assert.True(t, ws.VeridianProfileInService("a"), "membre de la rotation")
	assert.True(t, ws.VeridianProfileInService("tx"), "profil transactionnel")
	assert.False(t, ws.VeridianProfileInService("hors"), "hors service : ne part plus")
	assert.False(t, ws.VeridianProfileInService("ghost"), "inconnu : hors service")
	var nilWS *Workspace
	assert.True(t, nilWS.VeridianProfileInService("a"))
}

// « Jour et nuit » se demande : la requête porte le choix jusqu'au profil, et rien d'autre ne l'accorde.
func TestVeridianSetUsageRequest_AlwaysOpen(t *testing.T) {
	for _, toujours := range []bool{true, false} {
		w := espaceDeuxBoites()
		req := &VeridianSetUsageRequest{WorkspaceID: "ws", IntegrationID: "a", Usage: VeridianUsageRequestCommercial, AlwaysOpen: toujours}
		r, err := w.VeridianApplyUsage(req.IntegrationID, req.Usage, req.Confirm())
		if err != nil {
			t.Fatal(err)
		}
		if posee := w.Integrations[0].EmailProvider.VeridianSendingWindow.IsValid(); posee == toujours || (r.DefaultSendingWindow != nil) != posee {
			t.Fatalf("always_open=%v : fenêtre posée %v, réponse %v", toujours, posee, r.DefaultSendingWindow)
		}
	}
}
