package activerboite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
)

const (
	secret  = "hub-secret-test"
	tenant  = "aaaaaaaa-0000-0000-0000-000000000001"
	patron  = "11111111-0000-0000-0000-000000000001"
	membre  = "11111111-0000-0000-0000-000000000002"
	inconnu = "11111111-0000-0000-0000-000000000009"
)

// memoire : un espace relu et réécrit en JSON, comme en base.
type memoire struct {
	brut      []byte
	ecritures int
}

func (m *memoire) GetByID(context.Context, string) (*domain.Workspace, error) {
	w := &domain.Workspace{}
	return w, json.Unmarshal(m.brut, w)
}
func (m *memoire) Update(_ context.Context, w *domain.Workspace) (err error) {
	m.ecritures++
	m.brut, err = json.Marshal(w)
	return err
}

func boite(id string, f func(p *domain.EmailProvider)) domain.Integration {
	vu := time.Now()
	p := domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, VeridianTransportVerifiedAt: &vu,
		Senders: []domain.EmailSender{{ID: "a", Email: "autre@client.fr"}, {ID: "b", Email: id + "@client.fr", IsDefault: true}}}
	if f != nil {
		f(&p)
	}
	return domain.Integration{ID: id, Name: id, Type: domain.IntegrationTypeEmail, EmailProvider: p}
}

func lecture(id, adresse string) domain.Integration {
	return domain.Integration{ID: id, Name: id, Type: domain.IntegrationTypeIMAP, IMAPSettings: &domain.IMAPSettings{Host: "imap.client.fr", Username: adresse}}
}

// releves : chaque boîte de lecture, relevée à l'instant, sauf celle qui est refusée.
type releves struct{}

func (releves) InboxSyncs(context.Context, string) (map[string]domain.VeridianInboxSync, error) {
	t, vieux := time.Now(), time.Now().Add(-48*time.Hour)
	ok := domain.VeridianInboxSync{LastRunAt: &t, LastOKAt: &t}
	return map[string]domain.VeridianInboxSync{"r-neuve": ok, "r-voisine": ok, "r-service": ok,
		"r-muette": {LastRunAt: &t, LastOKAt: &vieux, LastError: "authentification IMAP: imap: NO [AUTHENTICATIONFAILED]"}}, nil
}

func monter(t *testing.T) (*sql.DB, *memoire, func(tenant, personne, boite string) (int, Reponse, string)) {
	t.Helper()
	db := testpg.System(t, func(db *sql.DB) error {
		if err := database.InitializeDatabase(db, ""); err != nil {
			return err
		}
		_, err := veridianmig.Default.ApplySystem(context.Background(), db)
		return err
	})
	for _, q := range []string{
		`INSERT INTO workspaces (id,name,created_at,updated_at) VALUES ('ws','ws',NOW(),NOW())`,
		`INSERT INTO veridian_plan (workspace_id, hub_tenant_id) VALUES ('ws','` + tenant + `')`,
		`INSERT INTO users (id,type,email,name,hub_user_id,created_at,updated_at) VALUES
			('00000000-0000-0000-0000-000000000001','user','p@x.test','p','` + patron + `',NOW(),NOW()),
			('00000000-0000-0000-0000-000000000002','user','m@x.test','m','` + membre + `',NOW(),NOW())`,
		`INSERT INTO user_workspaces (user_id,workspace_id,role,permissions,created_at,updated_at) VALUES
			('00000000-0000-0000-0000-000000000001','ws','owner','{}',NOW(),NOW()),
			('00000000-0000-0000-0000-000000000002','ws','member','{"workspace":{"read":true,"write":true}}',NOW(),NOW())`,
	} {
		_, err := db.Exec(q)
		require.NoError(t, err, q)
	}
	w := &domain.Workspace{ID: "ws", Name: "ws", Integrations: domain.Integrations{
		boite("neuve", func(p *domain.EmailProvider) { p.VeridianProfileDailyCap = 30 }),
		boite("voisine", nil),
		boite("brute", func(p *domain.EmailProvider) { p.VeridianTransportVerifiedAt = nil }),
		boite("pause", func(p *domain.EmailProvider) { p.VeridianPaused = true }),
		boite("service", nil),
		boite("sans-lecture", nil), boite("muette", nil), boite("jamais-relevee", nil),
		lecture("r-neuve", "neuve@client.fr"), lecture("r-voisine", "voisine@client.fr"), lecture("r-muette", "muette@client.fr"),
		lecture("r-jamais", "jamais-relevee@client.fr"),
	}}
	w.Settings.Timezone = "Europe/Paris"
	w.Settings.TransactionalEmailProviderID = "service"
	m := &memoire{}
	require.NoError(t, m.Update(context.Background(), w))
	m.ecritures = 0
	mux := http.NewServeMux()
	Mount(mux, &Handler{DB: db, Repo: m, Releves: releves{}, Log: logger.NewLoggerWithLevel("error")}, secret)
	return db, m, func(tenant, personne, boite string) (int, Reponse, string) {
		corps := `{"hub_tenant_id":"` + tenant + `","hub_user_id":"` + personne + `","integration_id":"` + boite + `"}`
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + "." + corps))
		r := httptest.NewRequest("POST", "/api/hub/emailProfiles.activer", strings.NewReader(corps))
		r.Header.Set("X-Veridian-Timestamp", ts)
		r.Header.Set("X-Veridian-Hub-Signature", hex.EncodeToString(mac.Sum(nil)))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		var rep Reponse
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &rep)
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		return rec.Code, rep, e.Error
	}
}

func TestActiver_LaBoiteAfficheeEtElleSeule(t *testing.T) {
	_, m, lancer := monter(t)
	code, rep, _ := lancer(tenant, patron, "neuve")
	require.Equal(t, 200, code)
	trente := 30
	require.Equal(t, Reponse{IntegrationID: "neuve", Adresse: "neuve@client.fr", Usage: "commercial", LimiteJour: &trente,
		Fenetre: Fenetre{Debut: "09:00", Fin: "18:00", Jours: []int{1, 2, 3, 4, 5}, Fuseau: "Europe/Paris"}}, rep)
	w, err := m.GetByID(context.Background(), "ws")
	require.NoError(t, err)
	require.Equal(t, "commercial", w.VeridianProfileUsageOf("neuve"))
	require.Equal(t, "transactional", w.VeridianProfileUsageOf("service"))
	for _, autre := range []string{"voisine", "brute", "pause"} {
		require.Equal(t, "unassigned", w.VeridianProfileUsageOf(autre), autre)
		require.Nil(t, w.GetIntegrationByID(autre).EmailProvider.VeridianSendingWindow, autre)
	}

	// Rejouée : même réponse, rien de réécrit.
	code, encore, _ := lancer(tenant, patron, "neuve")
	require.Equal(t, 200, code)
	require.True(t, encore.DejaActive)
	encore.DejaActive = false
	require.Equal(t, rep, encore)
	require.Equal(t, 1, m.ecritures)
}

func TestActiver_HeuresDeLEspaceRespectees(t *testing.T) {
	_, m, lancer := monter(t)
	w, _ := m.GetByID(context.Background(), "ws")
	w.Settings.VeridianSendingWindow = &domain.VeridianSendingWindow{StartHour: 10, StartMinute: 30, EndHour: 12}
	require.NoError(t, m.Update(context.Background(), w))
	code, rep, _ := lancer(tenant, patron, "voisine")
	require.Equal(t, 200, code)
	require.Equal(t, Fenetre{Debut: "10:30", Fin: "12:00", Jours: []int{}, Fuseau: "Europe/Paris"}, rep.Fenetre)
	require.Nil(t, rep.LimiteJour)
	w, _ = m.GetByID(context.Background(), "ws")
	require.Nil(t, w.GetIntegrationByID("voisine").EmailProvider.VeridianSendingWindow, "la boîte suit l'espace")
}

func TestActiver_Refus(t *testing.T) {
	db, m, lancer := monter(t)
	for _, c := range []struct {
		tenant, personne, boite, code string
		statut                        int
	}{
		{inconnu, patron, "neuve", "tenant_not_found", 404},
		{"pas-un-uuid", patron, "neuve", "tenant_not_found", 404},
		{tenant, patron, "absente", "profil_inconnu", 404},
		{tenant, membre, "neuve", "not_an_admin", 403},
		{tenant, inconnu, "neuve", "not_an_admin", 403},
		{tenant, patron, "brute", "profil_non_verifie", 409},
		{tenant, patron, "pause", "profil_en_pause", 409},
		{tenant, patron, "service", "profil_transactionnel", 409},
		{tenant, patron, "sans-lecture", "reponses_non_lues", 409},
		{tenant, patron, "muette", "reponses_non_lues", 409},
		{tenant, patron, "jamais-relevee", "reponses_non_lues", 409},
	} {
		statut, _, code := lancer(c.tenant, c.personne, c.boite)
		require.Equal(t, c.statut, statut, c.code)
		require.Equal(t, c.code, code)
	}
	_, err := db.Exec(`UPDATE veridian_plan SET status = 'suspended', suspended_reason = 'admin_action'`)
	require.NoError(t, err)
	statut, _, code := lancer(tenant, patron, "neuve")
	require.Equal(t, 423, statut)
	require.Equal(t, "workspace_suspended", code)
	_, err = db.Exec(`UPDATE veridian_plan SET status = 'active', deleted_at = NOW()`)
	require.NoError(t, err)
	statut, _, _ = lancer(tenant, patron, "neuve")
	require.Equal(t, 404, statut)
	require.Zero(t, m.ecritures, "un refus n'écrit rien")
}

func TestActiver_SansSignatureRienNePasse(t *testing.T) {
	_, m, _ := monter(t)
	mux := http.NewServeMux()
	Mount(mux, &Handler{Repo: m, Log: logger.NewLoggerWithLevel("error")}, secret)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/hub/emailProfiles.activer", strings.NewReader(`{}`)))
	require.Equal(t, 401, rec.Code)
}

// Deux clics en même temps : une seule activation, l'autre lit « déjà active ».
func TestActiver_DoubleClic(t *testing.T) {
	_, m, lancer := monter(t)
	var wg sync.WaitGroup
	deja := make([]bool, 8)
	for i := range deja {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, rep, _ := lancer(tenant, patron, "neuve")
			assert.Equal(t, 200, code)
			deja[i] = rep.DejaActive
		}()
	}
	wg.Wait()
	premiers := 0
	for _, d := range deja {
		if !d {
			premiers++
		}
	}
	require.Equal(t, 1, premiers)
	require.Equal(t, 1, m.ecritures)
}
