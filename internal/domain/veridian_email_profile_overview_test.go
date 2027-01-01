package domain

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailProviderVeridianProfileType(t *testing.T) {
	cases := []struct {
		name     string
		provider *EmailProvider
		want     string
	}{
		{"nil", nil, ""},
		{"smtp générique", &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: "smtp.relai.example"}}, VeridianProfileTypeSMTP},
		{"gmail mot de passe d'application", &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: "smtp.gmail.com"}}, VeridianProfileTypeGmailAppPassword},
		{"gmail oauth", &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: "smtp.gmail.com", AuthType: "oauth2", OAuth2Provider: "google"}}, VeridianProfileTypeGmailOAuth},
		{"oauth google sur un autre hote", &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: "smtp.example.test", AuthType: "oauth2", OAuth2Provider: "google"}}, VeridianProfileTypeGmailOAuth},
		{"fournisseur API", &EmailProvider{Kind: EmailProviderKindSES}, "ses"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.provider.VeridianProfileType())
		})
	}
}

func TestVeridianBuildPlanObserved(t *testing.T) {
	rows := []VeridianPlanObservationRow{
		{ProfileID: "p1", SenderEmail: "Hello@Envoi.example", ProviderClass: "google", Accepted: 4},
		{ProfileID: "p1", SenderEmail: "hello@envoi.example", ProviderClass: "microsoft", Accepted: 2},
		{ProfileID: "p2", SenderEmail: "autre@envoi.example", ProviderClass: "google", Accepted: 3},
		{ProfileID: "", SenderEmail: "", ProviderClass: "google", Accepted: 9},
	}
	counters := []VeridianPlanCounterRow{
		{Kind: VeridianDailyQuotaKindProfile, Scope: "p1", Used: 7},
		{Kind: VeridianDailyQuotaKindProfile, Scope: "p2", Used: 99},
		{Kind: VeridianDailyQuotaKindWarmup, Scope: "envoi.example", Used: 11},
		{Kind: VeridianDailyQuotaKindProviderClass, Scope: "envoi.example", ProviderClass: "google", Used: 8},
	}
	obs := VeridianBuildPlanObserved("p1", rows, counters)
	assert.Equal(t, 6, obs.ProfileAccepted, "seulement les envois du profil")
	assert.Equal(t, 7, obs.ProfileReserved, "le compteur du profil, pas celui d'un autre")
	assert.Equal(t, 9, obs.DomainSent["envoi.example"], "le domaine compte tous les profils qui l'utilisent")
	assert.Equal(t, 6, obs.SenderSent["hello@envoi.example"], "adresses comptées en minuscules")
	assert.Equal(t, 7, obs.DomainClassSent["envoi.example"]["google"])
	assert.Equal(t, 11, obs.DomainReserved["envoi.example"])
	assert.Equal(t, 8, obs.DomainClassReserved["envoi.example"]["google"])
}

// Lot 4 (08/10/2026) : un mail transactionnel compte sur son profil, jamais dans les
// compteurs d'adresse, de domaine ou de classe de la chauffe et des plafonds.
func TestVeridianBuildPlanObservedKeepsTransactionalOutOfCommercialCounters(t *testing.T) {
	rows := []VeridianPlanObservationRow{
		{ProfileID: "nord", SenderEmail: "hello@nord.example", ProviderClass: "google", Accepted: 7},
		{ProfileID: "tx", SenderEmail: "no-reply@nord.example", ProviderClass: "google", MessageType: VeridianMessageTypeTransactional, Accepted: 40},
	}
	commercial := VeridianBuildPlanObserved("nord", rows, nil)
	assert.Equal(t, 7, commercial.ProfileAccepted)
	assert.Equal(t, 7, commercial.DomainSent["nord.example"], "le transactionnel du meme domaine ne gonfle pas la chauffe")
	assert.Equal(t, 7, commercial.DomainClassSent["nord.example"]["google"])
	transactional := VeridianBuildPlanObserved("tx", rows, nil)
	assert.Equal(t, 40, transactional.ProfileAccepted, "le volume transactionnel se lit sur son profil")
}

// Lot 5 : l'overview porte la surveillance du profil transactionnel. Contrat avec la console
// (transactional_watch, null sans profil transactionnel) : un renommage casse ici, pas en
// silence dans un bandeau qui n'apparaitrait plus.
func TestVeridianEmailProfilesOverview_TransactionalWatchJSONShape(t *testing.T) {
	without, err := json.Marshal(VeridianEmailProfilesOverview{})
	require.NoError(t, err)
	assert.Contains(t, string(without), `"transactional_watch":null`)

	watch := VeridianEvaluateTransactionalWatch("tx", "asd-transactionnel", VeridianTransactionalWatchInput{SentToday: 900, SentPrevious7Days: 70, Sent7d: 970})
	with, err := json.Marshal(VeridianEmailProfilesOverview{TransactionalWatch: &watch})
	require.NoError(t, err)
	var decoded struct {
		Watch struct {
			ProfileID string `json:"profile_id"`
			Level     string `json:"level"`
			Blocking  bool   `json:"blocking"`
			SentToday int    `json:"sent_today"`
			Alerts    []struct {
				Code string `json:"code"`
			} `json:"alerts"`
		} `json:"transactional_watch"`
	}
	require.NoError(t, json.Unmarshal(with, &decoded))
	assert.Equal(t, "tx", decoded.Watch.ProfileID)
	assert.Equal(t, VeridianWatchLevelAlert, decoded.Watch.Level)
	assert.False(t, decoded.Watch.Blocking)
	assert.Equal(t, 900, decoded.Watch.SentToday)
	require.Len(t, decoded.Watch.Alerts, 1)
	assert.Equal(t, VeridianWatchCodeVolume, decoded.Watch.Alerts[0].Code)
}

// Lot 6 : le stock dû se range par classe. Une étiquette canonique gagne ; une étiquette
// inconnue retombe sur la classification du domaine ; les lignes d'une classe s'additionnent.
func TestVeridianStockByClass(t *testing.T) {
	got := VeridianStockByClass([]VeridianStockRow{
		{Tag: "ovh", Domain: "exemple.fr", Count: 10},
		{Tag: " OVH ", Domain: "autre.fr", Count: 5},
		{Tag: "infomaniak", Domain: "x.ch", Count: 7},
		{Tag: "", Domain: "gmail.com", Count: 3},
		{Tag: "classe-inconnue", Domain: "gmail.com", Count: 4},
	})
	assert.Equal(t, 15, got["ovh"], "étiquette canonique, casse et espaces ignorés, lignes additionnées")
	assert.Equal(t, 7, got["infomaniak"], "classe fine du 10/10 reconnue")
	assert.Equal(t, 7, got[ProviderClassGoogle], "sans étiquette valide : classification du domaine")
	assert.Empty(t, VeridianStockByClass(nil))
}

// Scission de freemail_fr (22/10, fiche 69) : le stock tagué freemail_fr est rangé chez son FAI.
func TestVeridianStockByClass_LegacyFreemailTagSplitByFAI(t *testing.T) {
	got := VeridianStockByClass([]VeridianStockRow{
		{Tag: "freemail_fr", Domain: "orange.fr", Count: 5},
		{Tag: "freemail_fr", Domain: "wanadoo.fr", Count: 2},
		{Tag: "freemail_fr", Domain: "free.fr", Count: 3},
		{Tag: "freemail_fr", Domain: "cabinet-pro.fr", Count: 1},
		{Tag: "", Domain: "sfr.fr", Count: 4},
		{Tag: "google", Domain: "orange.fr", Count: 1},
	})
	assert.Equal(t, map[string]int{
		ProviderClassOrange: 7, ProviderClassFree: 3, ProviderClassFreemailFR: 1,
		ProviderClassSFRAltice: 4, ProviderClassGoogle: 1,
	}, got)
}

// Fiche 78 (11/11/2026) : le contrat JSON de l'overview porte le suivi de la redirection des reponses.
func TestVeridianEmailProfileOverview_ReplyForwardJSONContract(t *testing.T) {
	none, err := json.Marshal(VeridianEmailProfileOverview{IntegrationID: "p1"})
	require.NoError(t, err)
	assert.Contains(t, string(none), `"reply_forward":null`, "sans redirection ni historique : null, jamais un bloc de zeros")

	with, err := json.Marshal(VeridianEmailProfileOverview{IntegrationID: "p1", ReplyForward: &VeridianReplyForwardOverview{Enabled: true, DailyCap: 500, StatsKnown: true, Sent24h: 3, Waiting: 2, Failed7d: 1}})
	require.NoError(t, err)
	for _, key := range []string{`"enabled":true`, `"daily_cap":500`, `"stats_known":true`, `"sent_24h":3`, `"waiting":2`, `"failed_7d":1`, `"oldest_unsent_at":null`, `"oldest_unsent_age_seconds":0`} {
		assert.Contains(t, string(with), key)
	}
}

// Fiche 112 : l'écran distingue un Gmail relié au Hub (bouton Déconnecter) d'un Gmail par mot de passe d'application.
func TestVeridianProfileType_GmailHub(t *testing.T) {
	hub := &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: VeridianHubGmailHost}}
	assert.Equal(t, VeridianProfileTypeGmailHub, hub.VeridianProfileType())
	app := &EmailProvider{Kind: EmailProviderKindSMTP, SMTP: &SMTPSettings{Host: "smtp.gmail.com"}}
	assert.Equal(t, VeridianProfileTypeGmailAppPassword, app.VeridianProfileType())
	raw, err := json.Marshal(map[string]string{"type": hub.VeridianProfileType()})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"gmail_hub"}`, string(raw))
}

// Le contrat JSON lu par la console et la CLI (fiche 123) : `reading` est toujours présent, null quand rien n'est mesuré, et ne dit
// des mots de passe que « différents ou non ».
func TestVeridianOverviewInbox_ContratDeLecture(t *testing.T) {
	b, err := json.Marshal(VeridianOverviewInbox{IntegrationID: "i"})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"reading":null`)

	b, err = json.Marshal(VeridianOverviewInbox{IntegrationID: "i", Reading: &VeridianInboxReading{State: VeridianInboxReadingRefused, SendingProfileID: "p", PasswordDiffers: true}})
	require.NoError(t, err)
	var got struct {
		Reading map[string]any `json:"reading"`
	}
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, map[string]any{"state": "refused", "last_ok_at": nil, "sending_profile_id": "p", "password_differs": true}, got.Reading)
}

// Ce que le Hub lit : « jamais lue » est un null explicite, et un profil non mesuré n'affirme rien.
func TestVeridianEmailProfileOverview_RepliesEnJSON(t *testing.T) {
	lire := func(p VeridianEmailProfileOverview) map[string]any {
		b, err := json.Marshal(p)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(b, &m))
		return m
	}
	m := lire(VeridianEmailProfileOverview{Replies: VeridianRepliesRead})
	require.Equal(t, "read", m["replies"])
	require.Contains(t, m, "replies_checked_at")
	require.Nil(t, m["replies_checked_at"])
	require.NotContains(t, lire(VeridianEmailProfileOverview{}), "replies")
}
