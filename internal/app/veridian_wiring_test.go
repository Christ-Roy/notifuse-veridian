package app

import (
	"context"
	"errors"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/accountgate"
	"github.com/Notifuse/notifuse/internal/veridian/bounces"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/config"
	domainmocks "github.com/Notifuse/notifuse/internal/domain/mocks"
	httpHandler "github.com/Notifuse/notifuse/internal/http"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newWiringApp() *App {
	ctx, cancel := context.WithCancel(context.Background())
	return &App{
		config:         &config.Config{},
		logger:         logger.NewLoggerWithLevel("error"),
		mux:            http.NewServeMux(),
		shutdownCtx:    ctx,
		shutdownCancel: cancel,
	}
}

func TestWireVeridian_NoCapabilityNoMigrationIsNoop(t *testing.T) {
	a := newWiringApp()
	require.NoError(t, wireVeridian(a, veridianmig.NewRegistry(), platform.NewRegistry()))
}

func TestWireVeridian_WiresInNameOrderWithHost(t *testing.T) {
	a := newWiringApp()
	caps := platform.NewRegistry()
	var order []string
	for _, n := range []string{"b", "a", "c"} {
		n := n
		require.NoError(t, caps.Register(platform.Capability{Name: n, Wire: func(h platform.Host) error {
			order = append(order, n)
			assert.Same(t, a.config, h.Config())
			assert.Same(t, a.mux, h.Mux())
			h.Mux().HandleFunc("/veridian-test/"+n, func(http.ResponseWriter, *http.Request) {})
			return nil
		}}))
	}
	require.NoError(t, wireVeridian(a, veridianmig.NewRegistry(), caps))
	assert.Equal(t, []string{"a", "b", "c"}, order)
}

func TestWireVeridian_WireErrorAndPanicAreFatal(t *testing.T) {
	for name, wire := range map[string]func(platform.Host) error{
		"error": func(platform.Host) error { return errors.New("boom") },
		"panic": func(platform.Host) error { panic("kaboom") },
	} {
		caps := platform.NewRegistry()
		require.NoError(t, caps.Register(platform.Capability{Name: "bad", Wire: wire}))
		err := wireVeridian(newWiringApp(), veridianmig.NewRegistry(), caps)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), `"bad"`, name)
	}
}

func TestWireVeridian_StartAfterServerCreatedStopOnShutdown(t *testing.T) {
	a := newWiringApp()
	var mu sync.Mutex
	started, stopped := false, false
	caps := platform.NewRegistry()
	require.NoError(t, caps.Register(platform.Capability{
		Name: "loop",
		Wire: func(platform.Host) error { return nil },
		Start: func(ctx context.Context, _ platform.Host) error {
			mu.Lock()
			started = true
			mu.Unlock()
			return nil
		},
		Stop: func(context.Context) error { mu.Lock(); stopped = true; mu.Unlock(); return nil },
	}))
	require.NoError(t, wireVeridian(a, veridianmig.NewRegistry(), caps))

	time.Sleep(500 * time.Millisecond)
	mu.Lock()
	assert.False(t, started, "Start ne doit pas tourner avant la création du serveur")
	mu.Unlock()

	a.serverMu.Lock()
	a.server = &http.Server{}
	a.serverMu.Unlock()
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return started }, 3*time.Second, 50*time.Millisecond)

	a.shutdownCancel()
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return stopped }, 3*time.Second, 50*time.Millisecond)
}

func TestVeridianHost_JWTSecretFailsWhenUnset(t *testing.T) {
	a := newWiringApp()
	h := &veridianHost{a: a}
	_, err := h.JWTSecret()()
	require.Error(t, err)
	a.config.Security.JWTSecret = []byte("0123456789abcdef0123456789abcdef")
	s, err := h.JWTSecret()()
	require.NoError(t, err)
	assert.Equal(t, a.config.Security.JWTSecret, s)
}

// L0 jalon 2 : veridianInitRepositories construit les dépôts Veridian et décore l'historique de messages
// (le décorateur incrémente le quota du plan ; sans lui le paywall ne bloque jamais, bug du 20/05/2026).
func TestVeridianInitRepositories_BuildsReposAndDecoratesMessageHistory(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	a := newWiringApp()
	a.db = db
	original := domainmocks.NewMockMessageHistoryRepository(ctrl)
	a.messageHistoryRepo = original
	contacts := domainmocks.NewMockContactRepository(ctrl)
	a.contactRepo = contacts

	a.veridianInitRepositories()

	assert.NotNil(t, a.veridianPlanRepo)
	assert.NotNil(t, a.veridianIdempotencyRepo)
	assert.NotNil(t, a.veridianAPIKeyGraceRepo)
	assert.NotNil(t, a.agentInstallTokenRepo)
	assert.NotNil(t, a.veridianFrozenMemberRepo)
	assert.NotNil(t, a.veridianIMAPUIDSeenRepo)
	assert.NotNil(t, a.veridianContactReplyRepo)
	assert.NotSame(t, original, a.messageHistoryRepo, "l'historique doit être décoré (quota)")
	_, guarded := a.contactRepo.(*repository.VeridianContactEmailGuard)
	assert.True(t, guarded, "VER-220 : toute écriture de contact passe par le garde d'adresse")
}

// Une migration enregistrée ne doit pas faire paniquer un assemblage sans base système (tests d'assemblage).
func TestWireVeridian_RegisteredMigrationWithoutDBDoesNotPanic(t *testing.T) {
	migs := veridianmig.NewRegistry()
	require.NoError(t, migs.Register(veridianmig.Spec{Number: 63, Lot: "L1", Name: "t", Workspace: []string{"CREATE TABLE IF NOT EXISTS t (id INT)"}}))
	a := newWiringApp()
	a.db = nil
	require.NoError(t, wireVeridian(a, migs, platform.NewRegistry()))
}

// WithMockDB : les tests d'assemblage (sqlmock sans attente) ne doivent exécuter aucune requête de migration.
func TestWireVeridian_MockDBRunsNoMigrationQuery(t *testing.T) {
	migs := veridianmig.NewRegistry()
	require.NoError(t, migs.Register(veridianmig.Spec{Number: 63, Lot: "L1", Name: "t", Workspace: []string{"CREATE TABLE IF NOT EXISTS t (id INT)"}}))
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	a := newWiringApp()
	WithMockDB(db)(a)
	require.True(t, a.veridianMockDB)
	require.NoError(t, wireVeridian(a, migs, platform.NewRegistry()))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// La sonde dediee de /healthz n'est cablee que sur une vraie base, pas dans l'assemblage de test.
func TestVeridianWireHealth_PasEnAssemblageDeTest(t *testing.T) {
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	a := newWiringApp()
	a.db, a.veridianMockDB = db, true
	a.veridianWireHealth()
	assert.False(t, httpHandler.HealthProbeConfigured(), "WithMockDB : aucune sonde")

	a.veridianMockDB = false
	a.config.Database = config.DatabaseConfig{Host: "127.0.0.1", Port: 1, User: "u", Password: "p", DBName: "x", SSLMode: "disable"}
	a.veridianWireHealth()
	assert.True(t, httpHandler.HealthProbeConfigured(), "vraie base : sonde dediee cablee")
}

// VER-220 : l'hôte de l'application fournit la chaîne des rebonds à la boîte unifiée. Une méthode
// renommée ferait taire la chaîne sans erreur (FromHost rendrait nil) : ce test l'interdit.
func TestVeridianHost_ProvidesTheBounceChain(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	a := newWiringApp()
	a.workspaceRepo = domainmocks.NewMockWorkspaceRepository(ctrl)
	a.automationRepo = domainmocks.NewMockAutomationRepository(ctrl)
	a.inboundWebhookEventService = &service.InboundWebhookEventService{}
	ap := bounces.FromHost(&veridianHost{a: a})
	require.NotNil(t, ap, "la boîte unifiée doit recevoir la chaîne des rebonds")
	assert.Same(t, a.inboundWebhookEventService, ap.Webhooks)
}

func TestVeridianSystemTransport(t *testing.T) {
	if veridianSystemTransport(config.SMTPConfig{Host: "smtp.service.example"}) != nil || veridianSystemTransport(config.SMTPConfig{FromEmail: "a@b.fr"}) != nil {
		t.Fatal("transport incomplet rendu")
	}
	p := veridianSystemTransport(config.SMTPConfig{Host: "smtp.service.example", Port: 587, Username: "u", Password: "p", FromEmail: "notifications@service.example", UseTLS: true})
	if p == nil || p.SMTP.Host != "smtp.service.example" || p.SMTP.Username != "u" || !p.SMTP.UseTLS || p.Senders[0].Email != "notifications@service.example" {
		t.Fatalf("%+v", p)
	}
}

// Fiche 91 : sans ces deux enveloppes, un compte supprimé au Hub rouvrait une session.
func TestVeridianInitRepositories_DeletedAccountsAreGated(t *testing.T) {
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	a := newWiringApp()
	a.db = db
	a.userRepo = repository.NewUserRepository(db)
	a.authRepo = repository.NewSQLAuthRepository(db)
	a.veridianInitRepositories()
	assert.IsType(t, &accountgate.Users{}, a.userRepo)
	assert.IsType(t, &accountgate.Auth{}, a.authRepo)
}

// RequireAuth reste l'authentification de l'application : un JWT ES256 du Hub n'y est pas traduit (la traduction est au
// niveau du mux, hubapi.Gate.Mux). Preuve : la réponse vient de l'authentification upstream, pas du garde du Hub.
func TestVeridianHostRequireAuth_EstLAuthentificationDeLApplication(t *testing.T) {
	cfg := &config.Config{}
	cfg.Security.JWTSecret = []byte("secret-de-test-application")
	h := &veridianHost{a: &App{config: cfg}}
	fin := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	handler := h.RequireAuth()(fin)
	jeton := "eyJhbGciOiJFUzI1NiIsImtpZCI6ImsxIn0.eyJzdWIiOiJ4In0.c2ln"
	req := httptest.NewRequest(http.MethodGet, "/api/contacts.count", nil)
	req.Header.Set("Authorization", "Bearer "+jeton)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("attendu 401 de l'authentification upstream, reçu %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "signing method") {
		t.Fatalf("la réponse ne vient pas de l'authentification upstream : %s", rec.Body.String())
	}
}

// Un espace restauré reçoit les migrations sautées pendant sa suppression ; sa base injoignable, l'erreur remonte et il reste supprimé.
func TestVeridianMigrateWorkspace(t *testing.T) {
	ctrl := gomock.NewController(t)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	repo := domainmocks.NewMockWorkspaceRepository(ctrl)
	a := newWiringApp()
	a.workspaceRepo = repo
	migs := veridianmig.NewRegistry()
	require.NoError(t, migs.Register(veridianmig.Spec{Number: 106, Lot: "Lecture", Name: "t", Workspace: []string{"CREATE TABLE IF NOT EXISTS t (id INT)"}}))
	migrate := a.veridianMigrateWorkspace(migs)

	repo.EXPECT().GetConnection(gomock.Any(), "ws").Return(db, nil)
	mock.ExpectExec("CREATE TABLE IF NOT EXISTS veridian_migrations").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectExec("pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT EXISTS").WithArgs(106).WillReturnRows(sqlmock.NewRows([]string{"e"}).AddRow(false))
	mock.ExpectExec("CREATE TABLE IF NOT EXISTS t").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO veridian_migrations").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, migrate(context.Background(), "ws"))
	require.NoError(t, mock.ExpectationsWereMet())

	repo.EXPECT().GetConnection(gomock.Any(), "ws").Return(nil, errors.New("base injoignable"))
	require.ErrorContains(t, migrate(context.Background(), "ws"), "base injoignable")
}
