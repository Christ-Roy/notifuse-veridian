package service

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/veridian/boxaccess"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/golang/mock/gomock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type veridianServiceMocks struct {
	workspace     *mocks.MockWorkspaceServiceInterface
	workspaceRepo *mocks.MockWorkspaceRepository
	user          *mocks.MockUserServiceInterface
	userRepo      *mocks.MockUserRepository
	planRepo      *mocks.MockVeridianPlanRepository
	emitter       *mocks.MockWebhookEmitter
}

// adresseDeCleDeProvision reconnaît l'adresse de la clé d'API d'une provision (« veridian-api-…@… »).
type adresseDeCleDeProvision struct{}

func (adresseDeCleDeProvision) Matches(x interface{}) bool {
	s, ok := x.(string)
	return ok && strings.HasPrefix(s, "veridian-api-")
}
func (adresseDeCleDeProvision) String() string {
	return "adresse de clé de provision (veridian-api-…)"
}

// newVeridianService : le montage commun. La provision cherche si l'adresse de sa clé d'API est déjà prise
// (freeProvisionAPIKeyPrefix, 25/12/2026) : par défaut elle est libre. Les essais de ce cas utilisent
// newVeridianServiceSansCleLibre.
func newVeridianService(t *testing.T) (*veridianService, *veridianServiceMocks) {
	t.Helper()
	svc, m := newVeridianServiceSansCleLibre(t)
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), adresseDeCleDeProvision{}).
		Return(nil, &domain.ErrUserNotFound{Message: "user not found"}).AnyTimes()
	return svc, m
}

func newVeridianServiceSansCleLibre(t *testing.T) (*veridianService, *veridianServiceMocks) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	m := &veridianServiceMocks{
		workspace:     mocks.NewMockWorkspaceServiceInterface(ctrl),
		workspaceRepo: mocks.NewMockWorkspaceRepository(ctrl),
		user:          mocks.NewMockUserServiceInterface(ctrl),
		userRepo:      mocks.NewMockUserRepository(ctrl),
		planRepo:      mocks.NewMockVeridianPlanRepository(ctrl),
		emitter:       mocks.NewMockWebhookEmitter(ctrl),
	}

	// V39 — TouchHubSync est best-effort dans toutes les mutations : les tests
	// existants ne doivent pas être cassés par son ajout. On déclare une
	// expectation AnyTimes() par défaut qui peut être surchargée par un test
	// spécifique qui veut Times(1) / Times(0).
	m.planRepo.EXPECT().TouchHubSync(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	svc := &veridianService{
		workspaceService: m.workspace,
		workspaceRepo:    m.workspaceRepo,
		userService:      m.user,
		userRepo:         m.userRepo,
		planRepo:         newTestProvisionLockingPlanRepo(m.planRepo),
		emitter:          m.emitter,
		defaultPlan:      "free",
		rootEmail:        "root@veridian.site",
		apiEndpoint:      "https://notifuse.app.veridian.site",
		hubSecret:        "test-hub-secret-32chars-min-len-ok-padding",
		logger:           logger.NewLogger(),
	}
	return svc, m
}

func TestVeridianService_New_DefaultsPlanToFree(t *testing.T) {
	svc := NewVeridianService(nil, nil, nil, nil, nil, nil, "", "root@x", "http://x", "test-hub-secret", logger.NewLogger())
	require.NotNil(t, svc)
	concrete := svc.(*veridianService)
	assert.Equal(t, "free", concrete.defaultPlan)
}

// === Veridian patch — 2026-05-23 === Garde-fou de back-compat : les
// nouveaux champs templateService + transactionalNotificationService ajoutés
// pour le seed du template invitation-prospection (cf.
// veridian_seed_templates.go) doivent rester nil par défaut au sortir de
// NewVeridianService. C'est ce qui permet à tous les tests Provision
// existants (TestVeridianService_Provision_*) de ne pas avoir à stub le
// seed — il est skippé silencieusement quand non câblé.
//
// Si ce test casse, c'est qu'on a réintégré les services dans le
// constructeur — alors il faut soit refaire tous les mocks Provision, soit
// garder le pattern setter post-construction
// (ConfigureSeedTemplatesSupport).
func TestVeridianService_New_SeedServicesUnconfigured(t *testing.T) {
	svc := NewVeridianService(nil, nil, nil, nil, nil, nil, "free", "root@x", "http://x", "test-hub-secret", logger.NewLogger())
	concrete := svc.(*veridianService)
	assert.Nil(t, concrete.templateService, "templateService doit rester nil sortie constructor (seed opt-in via ConfigureSeedTemplatesSupport)")
	assert.Nil(t, concrete.transactionalNotificationService, "transactionalNotificationService doit rester nil sortie constructor")
}

func TestVeridianService_Provision_NewTenant(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	// Tenant inexistant : workspace + plan absents
	// === Veridian patch === GetWorkspace est appele avec ctx root (lookup idempotence)
	m.workspace.EXPECT().GetWorkspace(gomock.Any(), "ws-new").Return(nil, errors.New("not found")).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-new").Return(nil, sql.ErrNoRows).Times(1)

	// Owner pas trouve par UserService
	m.user.EXPECT().GetUserByEmail(ctx, "owner@example.com").
		Return(nil, &domain.ErrUserNotFound{Message: "not found"}).Times(1)

	// Creation owner user
	m.userRepo.EXPECT().CreateUser(ctx, gomock.Any()).Return(nil).Times(1)

	// 2 ctxAsRoot : 1 pour le lookup d'idempotence, 1 pour les operations workspace.
	// Plus 1 ctxAsUser (tenant owner) pour retirer root du workspace apres transfer.
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(2)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(3)

	// Workspace creation
	m.workspace.EXPECT().CreateWorkspace(
		gomock.Any(), "ws-new", "ws-new",
		gomock.Any(), gomock.Any(), gomock.Any(),
		"UTC", gomock.Any(), "en", gomock.Any(),
	).Return(&domain.Workspace{ID: "ws-new"}, nil).Times(1)

	// === Veridian patch === Owner natif via TransferOwnership :
	// 1) AddUserToWorkspace(role=member) — TransferOwnership exige newOwner=member
	// 2) TransferOwnership(workspaceID, tenantUserID, rootUserID)
	// 3) RemoveUserFromWorkspace(rootUserID) depuis ctx tenant user
	m.workspace.EXPECT().AddUserToWorkspace(
		gomock.Any(), "ws-new", gomock.Any(), "member", gomock.Any(),
	).Return(nil).Times(1)
	m.workspace.EXPECT().TransferOwnership(
		gomock.Any(), "ws-new", gomock.Any(), rootUser.ID,
	).Return(nil).Times(1)
	m.workspace.EXPECT().RemoveUserFromWorkspace(
		gomock.Any(), "ws-new", rootUser.ID,
	).Return(nil).Times(1)

	// CreateAPIKey — prefix unique par tenant (sinon conflit user already exists)
	m.workspace.EXPECT().CreateAPIKey(gomock.Any(), "ws-new", "veridian-api-ws-new").
		Return("sk_test_apikey", "veridian-api-ws-new@ws-new.notifuse", nil).Times(1)

	// === Veridian patch === Mark le user api_key freshly created comme
	// veridian-managed pour bloquer Team Settings -> Remove member dessus.
	m.userRepo.EXPECT().MarkVeridianManaged(ctx, "veridian-api-ws-new@ws-new.notifuse").
		Return(nil).Times(1)

	// Upsert plan
	m.planRepo.EXPECT().Upsert(ctx, gomock.AssignableToTypeOf(&domain.VeridianPlan{})).
		DoAndReturn(func(_ context.Context, p *domain.VeridianPlan) error {
			assert.Equal(t, "ws-new", p.WorkspaceID)
			assert.Equal(t, "pro", p.Plan)
			assert.Equal(t, domain.PlanStatusActive, p.Status)
			// 2026-05-20 : tous plans en quota=-1 (BYO sending — pas de limite Notifuse)
			assert.Equal(t, int64(-1), p.MonthlyEmailQuota)
			return nil
		}).Times(1)

	// === Veridian patch === Magic link self-contained : code en clair retourne
	// systematiquement (prod ET dev), pas d'envoi email par cette voie privilegiee.
	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, "owner@example.com", "ws-new").
		Return("magic-code-123", time.Now().Add(15*time.Minute), nil).Times(1)

	// Webhook emit
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantProvisioned, "ws-new", gomock.Any()).Times(1)

	// Réglages de naissance : posés une fois, sur cet espace (veridian_birth.go).
	var nes []string
	svc.ConfigureBirthDefaults(func(_ context.Context, id string) error {
		nes = append(nes, id)
		return errors.New("base occupée") // un échec ne défait pas l'inscription
	})
	defer func() { assert.Equal(t, []string{"ws-new"}, nes) }()

	// Cleanup session : 3 (lookup idempotence + ops workspace + tenant ctx pour
	// retirer root via RemoveUserFromWorkspace).
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(3)

	resp, err := svc.Provision(ctx, domain.ProvisionInput{
		TenantID:   "ws-new",
		OwnerEmail: "owner@example.com",
		Plan:       "pro",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "ws-new", resp.WorkspaceID)
	assert.Equal(t, "sk_test_apikey", resp.APIKey)
	assert.Equal(t, "veridian-api-ws-new@ws-new.notifuse", resp.APIKeyEmail)
	assert.Equal(t, "pro", resp.Plan)
	assert.True(t, resp.Created)
	assert.Contains(t, resp.MagicLink, "https://notifuse.app.veridian.site/console/signin")
	assert.Contains(t, resp.MagicLink, "code=magic-code-123")
	assert.Contains(t, resp.MagicLink, "email=owner%40example.com")
}

// TestVeridianService_Provision_QuotasOverrideHardcoded verifie que
// input.Quotas.MonthlyEmails ecrase le hardcoded QuotaForPlan(plan)
// au moment du Upsert veridian_plan (CONTRAT-HUB sec. 5.17). Le test
// se base sur la meme machinerie que Provision_NewTenant mais avec
// un quota custom de 42 au lieu de 10000 pour le plan "pro".
func TestVeridianService_Provision_QuotasOverrideHardcoded(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	m.workspace.EXPECT().GetWorkspace(gomock.Any(), "ws-quota").Return(nil, errors.New("not found")).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-quota").Return(nil, sql.ErrNoRows).Times(1)
	m.user.EXPECT().GetUserByEmail(ctx, "owner@example.com").
		Return(nil, &domain.ErrUserNotFound{Message: "not found"}).Times(1)
	m.userRepo.EXPECT().CreateUser(ctx, gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(2)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(3)
	m.workspace.EXPECT().CreateWorkspace(
		gomock.Any(), "ws-quota", "ws-quota",
		gomock.Any(), gomock.Any(), gomock.Any(),
		"UTC", gomock.Any(), "en", gomock.Any(),
	).Return(&domain.Workspace{ID: "ws-quota"}, nil).Times(1)
	m.workspace.EXPECT().AddUserToWorkspace(gomock.Any(), "ws-quota", gomock.Any(), "member", gomock.Any()).Return(nil).Times(1)
	m.workspace.EXPECT().TransferOwnership(gomock.Any(), "ws-quota", gomock.Any(), rootUser.ID).Return(nil).Times(1)
	m.workspace.EXPECT().RemoveUserFromWorkspace(gomock.Any(), "ws-quota", rootUser.ID).Return(nil).Times(1)
	m.workspace.EXPECT().CreateAPIKey(gomock.Any(), "ws-quota", "veridian-api-ws-quota").
		Return("sk_test_apikey", "veridian-api-ws-quota@ws-quota.notifuse", nil).Times(1)
	m.userRepo.EXPECT().MarkVeridianManaged(ctx, "veridian-api-ws-quota@ws-quota.notifuse").Return(nil).Times(1)

	// Cœur du test : Upsert recoit le quota custom (42) ET le plan_source envoye.
	m.planRepo.EXPECT().Upsert(ctx, gomock.AssignableToTypeOf(&domain.VeridianPlan{})).
		DoAndReturn(func(_ context.Context, p *domain.VeridianPlan) error {
			assert.Equal(t, "ws-quota", p.WorkspaceID)
			assert.Equal(t, "pro", p.Plan)
			assert.Equal(t, int64(42), p.MonthlyEmailQuota, "quota Hub override doit ecraser le hardcoded 10000")
			assert.Equal(t, domain.PlanSourceLifetimePartner, p.PlanSource, "plan_source envoye doit etre persiste")
			return nil
		}).Times(1)

	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, "owner@example.com", "ws-quota").
		Return("magic-code", time.Now().Add(15*time.Minute), nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantProvisioned, "ws-quota", gomock.Any()).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(3)

	customQuota := int64(42)
	resp, err := svc.Provision(ctx, domain.ProvisionInput{
		TenantID:   "ws-quota",
		OwnerEmail: "owner@example.com",
		Plan:       "pro",
		PlanSource: domain.PlanSourceLifetimePartner,
		Quotas:     &domain.PlanQuotasInput{MonthlyEmails: &customQuota},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "ws-quota", resp.WorkspaceID)
}

func TestVeridianService_Provision_Idempotent(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	humanOwner := &domain.User{ID: "user-1", Email: "owner@example.com", Type: domain.UserTypeUser}

	// === Veridian patch === Lookup idempotence : ctxAsRoot + GetWorkspace + DeleteSession
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	// Tenant existe deja : workspace + plan presents
	m.workspace.EXPECT().GetWorkspace(gomock.Any(), "ws-existing").
		Return(&domain.Workspace{ID: "ws-existing"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-existing").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-existing",
		Plan:        "pro",
		Status:      domain.PlanStatusActive,
	}, nil).Times(1)

	// === Veridian patch === Owner-check : lookup members + verifie type=user.
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-existing").
		Return([]*domain.UserWorkspaceWithEmail{
			{
				UserWorkspace: domain.UserWorkspace{UserID: "user-1", WorkspaceID: "ws-existing", Role: "owner"},
				Email:         "owner@example.com",
				Type:          domain.UserTypeUser,
			},
		}, nil).Times(1)
	// lookupUserType -> userRepo.GetUserByID pour confirmer type=user.
	m.userRepo.EXPECT().GetUserByID(ctx, "user-1").Return(humanOwner, nil).Times(1)

	// === Veridian patch === Magic link FRAIS regenere dans la response idempotente.
	expiresAt := time.Now().Add(15 * time.Minute)
	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, "owner@example.com", "ws-existing").
		Return("fresh-magic-code", expiresAt, nil).Times(1)

	resp, err := svc.Provision(ctx, domain.ProvisionInput{
		TenantID:   "ws-existing",
		OwnerEmail: "owner@example.com",
		Plan:       "pro",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.False(t, resp.Created, "should be idempotent")
	assert.Equal(t, "ws-existing", resp.WorkspaceID)
	assert.Equal(t, "user-1", resp.OwnerUserID)
	assert.Equal(t, "pro", resp.Plan)
	assert.Empty(t, resp.APIKey, "must NOT regenerate API key on idempotent call")
	assert.Empty(t, resp.APIKeyEmail, "must NOT regenerate API key email on idempotent call")
	// === Veridian patch === Contrat §5.1 : magic link DOIT etre regenere.
	assert.Contains(t, resp.MagicLink, "https://notifuse.app.veridian.site/console/signin")
	assert.Contains(t, resp.MagicLink, "code=fresh-magic-code")
	assert.Contains(t, resp.MagicLink, "email=owner%40example.com")
	assert.NotEmpty(t, resp.AutoLoginURL, "auto_login_url must be regenerated on idempotent call")
}

// === Veridian patch === Idempotent + owner mismatch : refuse 409 plutot que
// silencieusement generer un magic link valide vers un workspace que le
// caller ne controle pas (contrat §5.1, ticket Hub 2026-05-18).
func TestVeridianService_Provision_OwnerMismatch_Returns409(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	realOwner := &domain.User{ID: "user-real", Email: "alice@x.test", Type: domain.UserTypeUser}

	// Lookup idempotence
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	// Workspace + plan existent
	m.workspace.EXPECT().GetWorkspace(gomock.Any(), "ws-shared").
		Return(&domain.Workspace{ID: "ws-shared"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-shared").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-shared",
		Plan:        "pro",
		Status:      domain.PlanStatusActive,
	}, nil).Times(1)

	// Owner REEL = alice@x.test (type=user, role=owner)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-shared").
		Return([]*domain.UserWorkspaceWithEmail{
			{
				UserWorkspace: domain.UserWorkspace{UserID: "user-real", WorkspaceID: "ws-shared", Role: "owner"},
				Email:         "alice@x.test",
				Type:          domain.UserTypeUser,
			},
		}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "user-real").Return(realOwner, nil).Times(1)

	// Aucun GenerateMagicCodeForVeridian attendu — on doit fail AVANT.

	resp, err := svc.Provision(ctx, domain.ProvisionInput{
		TenantID:   "ws-shared",
		OwnerEmail: "mallory@x.test", // <- email different de l'owner reel
		Plan:       "pro",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrOwnerMismatch)
	assert.Nil(t, resp)
}

// === Veridian patch === Case-insensitivity du owner match (defensive : un
// retry Hub avec un casing different ne doit pas declencher un faux 409).
func TestVeridianService_Provision_Idempotent_OwnerEmailCaseInsensitive(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	humanOwner := &domain.User{ID: "user-1", Email: "Owner@Example.COM", Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.workspace.EXPECT().GetWorkspace(gomock.Any(), "ws-case").
		Return(&domain.Workspace{ID: "ws-case"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-case").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-case",
		Plan:        "free",
		Status:      domain.PlanStatusActive,
	}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-case").
		Return([]*domain.UserWorkspaceWithEmail{
			{
				UserWorkspace: domain.UserWorkspace{UserID: "user-1", WorkspaceID: "ws-case", Role: "owner"},
				Email:         "Owner@Example.COM",
				Type:          domain.UserTypeUser,
			},
		}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "user-1").Return(humanOwner, nil).Times(1)
	// Le lien est celui de l'adresse DE L'ESPACE (celle du Hub a pu changer), pas de celle de l'appel.
	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, "Owner@Example.COM", "ws-case").
		Return("code-ci", time.Now().Add(15*time.Minute), nil).Times(1)

	resp, err := svc.Provision(ctx, domain.ProvisionInput{
		TenantID:   "ws-case",
		OwnerEmail: "owner@example.com", // lowercase vs DB "Owner@Example.COM"
		Plan:       "free",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.False(t, resp.Created)
	assert.Contains(t, resp.MagicLink, "code=code-ci")
}

func TestVeridianService_Provision_RejectsEmptyInput(t *testing.T) {
	svc, _ := newVeridianService(t)
	ctx := context.Background()

	_, err := svc.Provision(ctx, domain.ProvisionInput{TenantID: "", OwnerEmail: "x@y.z"})
	assert.ErrorContains(t, err, "tenant_id required")

	_, err = svc.Provision(ctx, domain.ProvisionInput{TenantID: "ws-1", OwnerEmail: ""})
	assert.ErrorContains(t, err, "owner_email required")
}

func TestVeridianService_Suspend_EmitsEvent(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Suspend(ctx, "ws-1", "non-payment").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantSuspended, "ws-1", gomock.Any()).
		Do(func(_ context.Context, _ domain.VeridianEvent, _ string, data map[string]interface{}) {
			assert.Equal(t, "non-payment", data["reason"])
		}).Times(1)

	err := svc.Suspend(ctx, domain.SuspendInput{TenantID: "ws-1", Reason: "non-payment"})
	require.NoError(t, err)
}

func TestVeridianService_Resume_EmitsEvent(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Resume(ctx, "ws-1").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantResumed, "ws-1", gomock.Nil()).Times(1)

	err := svc.Resume(ctx, domain.ResumeInput{TenantID: "ws-1"})
	require.NoError(t, err)
}

func TestVeridianService_SoftDelete_EmitsEvent(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().SoftDelete(ctx, "ws-1", "").Return(nil).Times(1)
	// 2 events emis : nouveau tenant.soft_deleted (sec. 5.7-5.8) + legacy
	// tenant.deleted (back-compat). Voir service.SoftDelete.
	// === Lot I (V40) === Payloads RFC3339 strings — on assert sur la présence
	// du champ deleted_at + format string, pas sur l'égalité time.Time.
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantSoftDeleted, "ws-1", gomock.Any()).
		Do(func(_ context.Context, _ domain.VeridianEvent, _ string, data map[string]interface{}) {
			deletedAtStr, ok := data["deleted_at"].(string)
			require.True(t, ok, "deleted_at doit être un string RFC3339")
			_, parseErr := time.Parse(time.RFC3339, deletedAtStr)
			assert.NoError(t, parseErr, "deleted_at parseable en RFC3339")
			purgeStr, ok := data["purge_eligible_at"].(string)
			require.True(t, ok, "purge_eligible_at doit être un string RFC3339")
			_, parseErr = time.Parse(time.RFC3339, purgeStr)
			assert.NoError(t, parseErr)
		}).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantDeleted, "ws-1", gomock.Any()).
		Do(func(_ context.Context, _ domain.VeridianEvent, _ string, data map[string]interface{}) {
			deletedAtStr, ok := data["deleted_at"].(string)
			require.True(t, ok, "back-compat deleted_at en RFC3339 string")
			_, parseErr := time.Parse(time.RFC3339, deletedAtStr)
			assert.NoError(t, parseErr)
		}).Times(1)

	resp, err := svc.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws-1"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "ws-1", resp.TenantID)
	assert.Equal(t, "deleted", resp.Status)
	assert.False(t, resp.DeletedAt.IsZero())
	// purge_eligible_at = deleted_at + 30j
	assert.True(t, resp.PurgeEligibleAt.After(resp.DeletedAt))
}

// === Lifecycle (CONTRAT-HUB sec. 5.7-5.8) — Restore/Purge/Touch/UsageSummary ===

func TestVeridianService_SoftDelete_WithReason(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().SoftDelete(ctx, "ws-1", "GDPR request").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantSoftDeleted, "ws-1", gomock.Any()).
		Do(func(_ context.Context, _ domain.VeridianEvent, _ string, data map[string]interface{}) {
			assert.Equal(t, "GDPR request", data["reason"])
			// === Lot I (V40) === purge_eligible_at est désormais string RFC3339.
			purgeStr, ok := data["purge_eligible_at"].(string)
			require.True(t, ok, "purge_eligible_at doit être string RFC3339")
			_, parseErr := time.Parse(time.RFC3339, purgeStr)
			assert.NoError(t, parseErr)
		}).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantDeleted, "ws-1", gomock.Any()).Times(1)

	resp, err := svc.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws-1", Reason: "GDPR request"})
	require.NoError(t, err)
	assert.Equal(t, "deleted", resp.Status)
}

func TestVeridianService_SoftDelete_RejectsEmptyTenantID(t *testing.T) {
	svc, _ := newVeridianService(t)
	_, err := svc.SoftDelete(context.Background(), domain.SoftDeleteInput{})
	assert.ErrorContains(t, err, "tenant_id required")
}

func TestVeridianService_Restore_OK(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	now := time.Now().UTC()
	deletedAt := now.Add(-7 * 24 * time.Hour)

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-1",
		DeletedAt:   &deletedAt,
	}, nil).Times(1)
	m.planRepo.EXPECT().Restore(ctx, "ws-1", "support ticket #42").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantRestored, "ws-1", gomock.Any()).Times(1)

	resp, err := svc.Restore(ctx, domain.RestoreInput{TenantID: "ws-1", Reason: "support ticket #42"})
	require.NoError(t, err)
	assert.Equal(t, "active", resp.Status)
	assert.False(t, resp.RestoredAt.IsZero())
}

// Un espace suspendu puis supprimé revient suspendu : ses envois ne repartent pas parce qu'on l'a restauré.
func TestVeridianService_Restore_SuspenduLeReste(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx, avant := context.Background(), time.Now().UTC().Add(-time.Hour)
	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{WorkspaceID: "ws-1", DeletedAt: &avant, SuspendedAt: &avant}, nil)
	m.planRepo.EXPECT().Restore(ctx, "ws-1", "").Return(nil)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantRestored, "ws-1", gomock.Any())
	resp, err := svc.Restore(ctx, domain.RestoreInput{TenantID: "ws-1"})
	require.NoError(t, err)
	assert.Equal(t, "suspended", resp.Status)
}

// Un espace que l'effacement a sauté ou raté n'est pas « purgé » : ni réponse, ni évènement au Hub.
func TestVeridianService_Purge_NonFaiteNestPasAnnoncee(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx, hier := context.Background(), time.Now().UTC().Add(-24*time.Hour)
	m.planRepo.EXPECT().Get(ctx, "canarypro").Return(&domain.VeridianPlan{WorkspaceID: "canarypro", DeletedAt: &hier, PurgeEligibleAt: &hier}, nil)
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(&domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	resp, err := svc.Purge(ctx, domain.PurgeInput{TenantID: "canarypro", Reason: "essai", Confirm: "PURGE"})
	assert.Nil(t, resp)
	assert.ErrorContains(t, err, "not wiped")
}

func TestVeridianService_Restore_RejectsIfNotSoftDeleted(t *testing.T) {
	// Garde-fou : on ne restore que ce qui est soft-deleted.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-active").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-active",
		DeletedAt:   nil, // pas soft-delete
	}, nil).Times(1)

	resp, err := svc.Restore(ctx, domain.RestoreInput{TenantID: "ws-active"})
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, ErrTenantNotSoftDeleted)
}

func TestVeridianService_Purge_RejectsBeforeEligibleDate(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	tomorrow := time.Now().UTC().Add(24 * time.Hour)

	m.planRepo.EXPECT().Get(ctx, "ws-vip").Return(&domain.VeridianPlan{
		WorkspaceID:     "ws-vip",
		PurgeEligibleAt: &tomorrow,
	}, nil).Times(1)

	resp, err := svc.Purge(ctx, domain.PurgeInput{
		TenantID: "ws-vip",
		Reason:   "GDPR",
		Confirm:  "PURGE",
	})
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, ErrPurgeNotEligible)
}

func TestVeridianService_Purge_RejectsIfNotSoftDeleted(t *testing.T) {
	// Tenant actif (purge_eligible_at == nil) ne peut pas etre purge.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-active").Return(&domain.VeridianPlan{
		WorkspaceID:     "ws-active",
		PurgeEligibleAt: nil,
	}, nil).Times(1)

	resp, err := svc.Purge(ctx, domain.PurgeInput{
		TenantID: "ws-active",
		Reason:   "test",
		Confirm:  "PURGE",
	})
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, ErrPurgeNotEligible)
}

func TestVeridianService_Purge_RejectsWithoutConfirm(t *testing.T) {
	// Safeguard : confirm doit valoir exactement "PURGE".
	svc, _ := newVeridianService(t)
	ctx := context.Background()

	_, err := svc.Purge(ctx, domain.PurgeInput{TenantID: "ws-1", Reason: "test", Confirm: "purge"})
	assert.ErrorContains(t, err, "confirm must equal")

	_, err = svc.Purge(ctx, domain.PurgeInput{TenantID: "ws-1", Reason: "test", Confirm: ""})
	assert.ErrorContains(t, err, "confirm must equal")
}

func TestVeridianService_Purge_RejectsWithoutReason(t *testing.T) {
	// GDPR : reason obligatoire.
	svc, _ := newVeridianService(t)
	_, err := svc.Purge(context.Background(), domain.PurgeInput{TenantID: "ws-1", Confirm: "PURGE"})
	assert.ErrorContains(t, err, "reason required")
}

func TestVeridianService_Touch_FreshTenantEmitsEvent(t *testing.T) {
	// Tenant jamais touche : Touch ecrit + emet l'event.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID:   "ws-1",
		LastTouchedAt: nil,
	}, nil).Times(1)
	m.planRepo.EXPECT().Touch(ctx, "ws-1").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantTouched, "ws-1", gomock.Any()).Times(1)

	resp, err := svc.Touch(ctx, "ws-1")
	require.NoError(t, err)
	assert.False(t, resp.Debounced)
	assert.False(t, resp.TouchedAt.IsZero())
}

func TestVeridianService_Touch_DebouncedWithin24h(t *testing.T) {
	// Touche il y a 1h : debounce, no-op silencieux, pas d'event.
	svc, m := newVeridianService(t)
	ctx := context.Background()
	recent := time.Now().UTC().Add(-1 * time.Hour)

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID:   "ws-1",
		LastTouchedAt: &recent,
	}, nil).Times(1)
	// PAS d'appel Touch ni d'Emit attendu.

	resp, err := svc.Touch(ctx, "ws-1")
	require.NoError(t, err)
	assert.True(t, resp.Debounced)
	assert.Equal(t, recent.Unix(), resp.TouchedAt.Unix(), "TouchedAt = last_touched_at preserve")
}

func TestVeridianService_Touch_ExpiredDebounceTouchesAgain(t *testing.T) {
	// Touche il y a 25h : > 24h, on touche a nouveau.
	svc, m := newVeridianService(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-25 * time.Hour)

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID:   "ws-1",
		LastTouchedAt: &old,
	}, nil).Times(1)
	m.planRepo.EXPECT().Touch(ctx, "ws-1").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantTouched, "ws-1", gomock.Any()).Times(1)

	resp, err := svc.Touch(ctx, "ws-1")
	require.NoError(t, err)
	assert.False(t, resp.Debounced)
}

func TestVeridianService_UsageSummary_OK(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	lastTouch := time.Now().UTC().Add(-2 * time.Hour)

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID:         "ws-1",
		Plan:                "pro",
		Status:              domain.PlanStatusActive,
		EmailsSentThisMonth: 1234,
		LastTouchedAt:       &lastTouch,
	}, nil).Times(1)

	resp, err := svc.UsageSummary(ctx, "ws-1")
	require.NoError(t, err)
	assert.Equal(t, "ws-1", resp.TenantID)
	assert.Equal(t, "pro", resp.Plan)
	assert.Equal(t, domain.PlanStatusActive, resp.Status)
	assert.Equal(t, int64(1234), resp.MessagesSent30d)
	require.NotNil(t, resp.LastActivityAt)
	assert.Equal(t, lastTouch.Unix(), resp.LastActivityAt.Unix())
	assert.Equal(t, int64(0), resp.ContactsCount, "MVP : non implemente")
}

func TestVeridianService_UsageSummary_TenantNotFound(t *testing.T) {
	svc, m := newVeridianService(t)
	m.planRepo.EXPECT().Get(gomock.Any(), "ghost").Return(nil, sql.ErrNoRows).Times(1)

	resp, err := svc.UsageSummary(context.Background(), "ghost")
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestVeridianService_UpdatePlan_EmitsEventWithQuota(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-1",
		Plan:        "free",
		PlanSource:  domain.PlanSourceStripe,
	}, nil).Times(1)
	// 2026-05-20 : business = -1 (BYO sending)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-1", "business", int64(-1), domain.PlanSource("")).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantPlanChanged, "ws-1", gomock.Any()).
		Do(func(_ context.Context, _ domain.VeridianEvent, _ string, data map[string]interface{}) {
			assert.Equal(t, "business", data["plan"])
			assert.Equal(t, "free", data["previous_plan"])
			assert.Equal(t, int64(-1), data["quota"])
			assert.Equal(t, "stripe", data["plan_source"])
		}).Times(1)

	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{TenantID: "ws-1", Plan: "business"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "ws-1", resp.TenantID)
	assert.Equal(t, "business", resp.Plan)
	assert.Equal(t, "free", resp.PreviousPlan)
	assert.Equal(t, domain.PlanSourceStripe, resp.PlanSource)
	assert.False(t, resp.AppliedAt.IsZero())
}

func TestVeridianService_UpdatePlan_RejectsEmptyInput(t *testing.T) {
	svc, _ := newVeridianService(t)
	ctx := context.Background()

	_, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{TenantID: "", Plan: "pro"})
	assert.ErrorContains(t, err, "tenant_id required")

	_, err = svc.UpdatePlan(ctx, domain.UpdatePlanInput{TenantID: "ws-1", Plan: ""})
	assert.ErrorContains(t, err, "plan required")
}

func TestVeridianService_UpdatePlan_RejectsInvalidPlanSource(t *testing.T) {
	svc, _ := newVeridianService(t)
	ctx := context.Background()

	_, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID:   "ws-1",
		Plan:       "pro",
		PlanSource: domain.PlanSource("garbage"),
	})
	assert.ErrorContains(t, err, "invalid plan_source")
}

func TestVeridianService_UpdatePlan_ImmuneRejectsStripeDowngrade(t *testing.T) {
	// Cas critique sec. 3.3 : un plan offert (lifetime_partner) ne doit pas
	// pouvoir etre ecrase par un webhook Stripe.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-vip").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-vip",
		Plan:        "business",
		PlanSource:  domain.PlanSourceLifetimePartner,
	}, nil).Times(1)
	// PAS d'appel UpdatePlan attendu : on doit court-circuiter avant.

	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID:   "ws-vip",
		Plan:       "free",
		PlanSource: domain.PlanSourceStripe,
	})
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, ErrPlanImmune)
}

func TestVeridianService_UpdatePlan_ImmuneAllowsManualOverride(t *testing.T) {
	// Transition entre sources immunes (lifetime -> manual) autorisee.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-vip").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-vip",
		Plan:        "business",
		PlanSource:  domain.PlanSourceLifetimePartner,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-vip", "enterprise", int64(-1), domain.PlanSourceManual).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantPlanChanged, "ws-vip", gomock.Any()).Times(1)

	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID:   "ws-vip",
		Plan:       "enterprise",
		PlanSource: domain.PlanSourceManual,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.PlanSourceManual, resp.PlanSource)
}

func TestVeridianService_UpdatePlan_StripeToLifetimeAllowed(t *testing.T) {
	// Robert offre un plan a un user Stripe -> autorise (transition entrante).
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-stripe").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-stripe",
		Plan:        "pro",
		PlanSource:  domain.PlanSourceStripe,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-stripe", "enterprise", int64(-1), domain.PlanSourceLifetimePartner).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantPlanChanged, "ws-stripe", gomock.Any()).Times(1)

	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID:   "ws-stripe",
		Plan:       "enterprise",
		PlanSource: domain.PlanSourceLifetimePartner,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.PlanSourceLifetimePartner, resp.PlanSource)
}

func TestVeridianService_UpdatePlan_EmptySourcePreservesExisting(t *testing.T) {
	// Sec compat : appel Hub legacy sans plan_source ne doit pas changer la
	// source existante (cf. repo COALESCE). On verifie le comportement du
	// service via la response : effectiveSource = existing.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-vip").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-vip",
		Plan:        "business",
		PlanSource:  domain.PlanSourceLifetimePartner,
	}, nil).Times(1)
	// PlanSource passe = "" -> repo COALESCE preserve la valeur existante.
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-vip", "enterprise", int64(-1), domain.PlanSource("")).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantPlanChanged, "ws-vip", gomock.Any()).Times(1)

	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-vip",
		Plan:     "enterprise",
		// PlanSource laisse vide
	})
	require.NoError(t, err)
	assert.Equal(t, domain.PlanSourceLifetimePartner, resp.PlanSource, "doit refleter l'existant preserve, pas 'stripe'")
}

func TestVeridianService_UpdatePlan_QuotasOverrideHardcoded(t *testing.T) {
	// CONTRAT-HUB sec. 5.17 : si le Hub envoie input.Quotas.MonthlyEmails,
	// utiliser cette valeur plutot que le hardcoded QuotaForPlan(plan).
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-1",
		Plan:        "free",
		PlanSource:  domain.PlanSourceStripe,
	}, nil).Times(1)
	// Le quota envoyé (999) doit etre passe au repo, pas le hardcoded 10000 pour "pro".
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-1", "pro", int64(999), domain.PlanSource("")).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

	customQuota := int64(999)
	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-1",
		Plan:     "pro",
		Quotas:   &domain.PlanQuotasInput{MonthlyEmails: &customQuota},
	})
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestVeridianService_UpdatePlan_QuotasNilFallsBackToHardcoded(t *testing.T) {
	// Si input.Quotas est nil, on utilise QuotaForPlan(plan).
	// 2026-05-20 : tous plans = -1 (BYO sending).
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-1",
		Plan:        "free",
		PlanSource:  domain.PlanSourceStripe,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-1", "pro", int64(-1), domain.PlanSource("")).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

	_, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{TenantID: "ws-1", Plan: "pro"})
	require.NoError(t, err)
}

func TestVeridianService_UpdatePlan_QuotasMonthlyEmailsNilFallsBack(t *testing.T) {
	// Cas particulier : input.Quotas non-nil mais MonthlyEmails nil (le Hub
	// envoie une struct vide en preparation de futurs quotas) → fallback hardcoded.
	// 2026-05-20 : tous plans = -1 (BYO sending).
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-1",
		Plan:        "free",
		PlanSource:  domain.PlanSourceStripe,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-1", "pro", int64(-1), domain.PlanSource("")).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

	_, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-1",
		Plan:     "pro",
		Quotas:   &domain.PlanQuotasInput{}, // struct vide
	})
	require.NoError(t, err)
}

func TestVeridianService_UpdatePlan_QuotasMonthlyEmailsUnlimited(t *testing.T) {
	// Cas illimite : Hub envoie -1 explicitement.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-vip").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-vip",
		Plan:        "business",
		PlanSource:  domain.PlanSourceLifetimePartner,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-vip", "enterprise", int64(-1), domain.PlanSourceLifetimePartner).Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)

	unlimited := int64(-1)
	_, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID:   "ws-vip",
		Plan:       "enterprise",
		PlanSource: domain.PlanSourceLifetimePartner,
		Quotas:     &domain.PlanQuotasInput{MonthlyEmails: &unlimited},
	})
	require.NoError(t, err)
}

func TestVeridianService_UpdatePlan_NotFoundProsRepo(t *testing.T) {
	// Si le Get retourne sql.ErrNoRows, le service propage tel quel.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ghost").Return(nil, sql.ErrNoRows).Times(1)

	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{TenantID: "ghost", Plan: "pro"})
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestVeridianService_GetStatus(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	// 2026-05-20 : tous plans = -1 (BYO sending → quota_remaining = -1 unlimited).
	m.planRepo.EXPECT().Get(ctx, "ws-1").Return(&domain.VeridianPlan{
		WorkspaceID:         "ws-1",
		Plan:                "pro",
		Status:              domain.PlanStatusActive,
		MonthlyEmailQuota:   -1,
		EmailsSentThisMonth: 250,
	}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-1").Return(&domain.Workspace{ID: "ws-1"}, nil).Times(1)

	resp, err := svc.GetStatus(ctx, "ws-1")
	require.NoError(t, err)
	assert.Equal(t, "ws-1", resp.TenantID)
	assert.Equal(t, domain.PlanStatusActive, resp.Status)
	assert.Equal(t, "pro", resp.Plan)
	assert.Equal(t, int64(-1), resp.MonthlyEmailQuota)
	assert.Equal(t, int64(250), resp.EmailsSentThisMonth) // compteur conserve pour stats
	assert.Equal(t, int64(-1), resp.QuotaRemaining)       // unlimited
}

func TestVeridianService_GetStatus_RejectsEmpty(t *testing.T) {
	svc, _ := newVeridianService(t)
	_, err := svc.GetStatus(context.Background(), "")
	assert.ErrorContains(t, err, "tenant_id required")
}

func TestVeridianService_GenerateMagicLink(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.user.EXPECT().GetUserByEmail(ctx, "user@example.com").
		Return(&domain.User{ID: "u-1", Email: "user@example.com"}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "u-1", "ws-1").Return(&domain.UserWorkspace{UserID: "u-1", WorkspaceID: "ws-1", Role: "owner"}, nil)
	// === Veridian patch === code en clair retourne en prod ET dev (privilegied path).
	expiresAt := time.Now().Add(15 * time.Minute)
	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, "user@example.com", "ws-1").
		Return("code-xyz", expiresAt, nil).Times(1)

	resp, err := svc.GenerateMagicLink(ctx, "ws-1", "", "user@example.com")
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Contains(t, resp.MagicLink, "https://notifuse.app.veridian.site/console/signin")
	assert.Contains(t, resp.MagicLink, "code=code-xyz")
	assert.Contains(t, resp.MagicLink, "email=user%40example.com")
	assert.False(t, resp.ExpiresAt.IsZero())
}

func TestVeridianService_GenerateMagicLink_OpensThePersonAndOnlyAMember(t *testing.T) {
	ctx := context.Background()
	svc, m, w := newHubWorld(t)
	m.user.EXPECT().GenerateMagicCodeForVeridian(gomock.Any(), newMail, "ws-1").Return("123456", time.Now(), nil).Times(1)
	out, err := svc.GenerateMagicLink(ctx, "ws-1", idAlice, oldMail)
	require.NoError(t, err)
	assert.Contains(t, out.MagicLink, "new%40")
	assert.NotContains(t, out.MagicLink, "old%40")

	var notFound *domain.ErrUserNotFound
	_, err = svc.GenerateMagicLink(ctx, "ws-1", idNobody, oldMail)
	assert.ErrorAs(t, err, &notFound, "identifiant inconnu : jamais un repli sur l'adresse")
	delete(w.members, "u-alice")
	_, err = svc.GenerateMagicLink(ctx, "ws-1", idAlice, newMail)
	assert.ErrorAs(t, err, &notFound, "retirée : plus aucun lien de cet espace")
	_, err = svc.GenerateMagicLink(ctx, "ws-1", "", oldMail)
	assert.ErrorIs(t, err, ErrHubUserIDRequired, "l'adresse seule ne désigne plus une personne du Hub")
	_, err = svc.GenerateMagicLink(ctx, "ws-1", "", "avant@example.test")
	assert.ErrorAs(t, err, &notFound, "une clé d'espace n'ouvre pas quelqu'un d'un autre espace")
}

func TestVeridianService_GenerateMagicLink_RejectsEmpty(t *testing.T) {
	svc, _ := newVeridianService(t)
	_, err := svc.GenerateMagicLink(context.Background(), "", "", "x@y.z")
	assert.ErrorContains(t, err, "workspace_id required")

	_, err = svc.GenerateMagicLink(context.Background(), "ws-1", "", "")
	assert.ErrorContains(t, err, "hub_user_id required")
}

func TestVeridianService_Suspend_PropagatesRepoError(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Suspend(ctx, "ws-1", "x").Return(errors.New("not found")).Times(1)
	// Pas d'event si erreur

	err := svc.Suspend(ctx, domain.SuspendInput{TenantID: "ws-1", Reason: "x"})
	assert.ErrorContains(t, err, "not found")
}

// === Veridian patch === AttachOwner tests
//
// AttachOwner répare un workspace existant en attachant un user humain comme
// owner. Les tests couvrent :
//   1. RejectsEmpty : validation input
//   2. AlreadyOwner : idempotence si user est déjà owner
//   3. NotAttached_TransferFromRoot : cas nominal de réparation prod
//   4. CreatesUserIfMissing : si owner_email pas dans users, on crée le user
//   5. NotAttached_NoExistingOwner : workspace orphelin → fallback root

func TestVeridianService_AttachOwner_RejectsEmpty(t *testing.T) {
	svc, _ := newVeridianService(t)
	_, err := svc.AttachOwner(context.Background(), domain.AttachOwnerInput{TenantID: "", OwnerEmail: "x@y.z"})
	assert.ErrorContains(t, err, "tenant_id required")

	_, err = svc.AttachOwner(context.Background(), domain.AttachOwnerInput{TenantID: "ws-1", OwnerEmail: ""})
	assert.ErrorContains(t, err, "owner_email required")
}

func TestVeridianService_AttachOwner_AlreadyOwner(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	humanUser := &domain.User{ID: "human-id", Email: "owner@x.test", Type: domain.UserTypeUser}

	// Step 0 : workspace existe (check 404 préliminaire).
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-1").Return(&domain.Workspace{ID: "ws-1"}, nil).Times(1)

	// User humain existe déjà.
	m.user.EXPECT().GetUserByEmail(ctx, "owner@x.test").Return(humanUser, nil).Times(1)

	// État actuel : user est déjà owner du workspace → idempotent, on sort.
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "human-id", "ws-1").Return(&domain.UserWorkspace{
		UserID:      "human-id",
		WorkspaceID: "ws-1",
		Role:        "owner",
	}, nil).Times(1)

	// Lecture des propriétaires avant tout (garde owner_exists) : lui seul est propriétaire, rien à refuser.
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-1").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "human-id", WorkspaceID: "ws-1", Role: "owner"}, Email: "owner@x.test", Type: domain.UserTypeUser},
	}, nil).Times(1)

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-1", OwnerEmail: "owner@x.test"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Attached)
	assert.True(t, resp.AlreadyAttached)
	assert.False(t, resp.OwnerTransferred, "no transfer when already owner")
	assert.Equal(t, "human-id", resp.UserID)
}

func TestVeridianService_AttachOwner_NotAttached_TransferFromRoot(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	humanUser := &domain.User{ID: "human-id", Email: "alice@x.test", Type: domain.UserTypeUser}
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-orphan").Return(&domain.Workspace{ID: "ws-orphan"}, nil).Times(1)
	m.user.EXPECT().GetUserByEmail(ctx, "alice@x.test").Return(humanUser, nil).Times(1)

	// État : human pas attaché au workspace.
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "human-id", "ws-orphan").Return(nil, sql.ErrNoRows).Times(1)

	// Step 3 : list members pour identifier owner courant (root ici).
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-orphan").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "root-id", WorkspaceID: "ws-orphan", Role: "owner"}, Email: "root@veridian.site"},
	}, nil).Times(1)

	// Step 4 : ctxAsUser(currentOwner=root) — 1 CreateSession/DeleteSession.
	// Step 7 : ctxAsUser(new owner=human) pour remove root — 1 second pair.
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	// Step 5 : AddUserToWorkspace via callerCtx (root, current owner).
	m.workspace.EXPECT().AddUserToWorkspace(
		gomock.Any(), "ws-orphan", "human-id", "member", gomock.Any(),
	).Return(nil).Times(1)

	// Step 6 : TransferOwnership(workspaceID, newOwner=human, currentOwner=root).
	m.workspace.EXPECT().TransferOwnership(
		gomock.Any(), "ws-orphan", "human-id", "root-id",
	).Return(nil).Times(1)

	// Step 7 : check si currentOwner == root → GetUserByEmail(root) 1×.
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)

	// Step 7 : RemoveUserFromWorkspace(root) depuis ctx tenant user.
	m.workspace.EXPECT().RemoveUserFromWorkspace(
		gomock.Any(), "ws-orphan", "root-id",
	).Return(nil).Times(1)

	// Step 8 : tenant.owner_changed event émis sur transfer réussi.
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantOwnerChanged, "ws-orphan", gomock.Any()).Times(1)

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-orphan", OwnerEmail: "alice@x.test", Transfer: true})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Attached)
	assert.False(t, resp.AlreadyAttached, "human was not attached before this call")
	assert.True(t, resp.OwnerTransferred)
	assert.Equal(t, "human-id", resp.UserID)
}

func TestVeridianService_AttachOwner_CreatesUserIfMissing(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-x").Return(&domain.Workspace{ID: "ws-x"}, nil).Times(1)
	// User humain inconnu → CreateUser.
	m.user.EXPECT().GetUserByEmail(ctx, "newhuman@x.test").
		Return(nil, &domain.ErrUserNotFound{Message: "not found"}).Times(1)
	m.userRepo.EXPECT().CreateUser(ctx, gomock.Any()).Return(nil).Times(1)

	// État : pas attaché (utilise un userID généré dynamiquement, on accepte n'importe quoi).
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, gomock.Any(), "ws-x").Return(nil, sql.ErrNoRows).Times(1)

	// Step 3 : list members → root est owner courant.
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-x").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "root-id", WorkspaceID: "ws-x", Role: "owner"}},
	}, nil).Times(1)

	// Step 4 + Step 7 : 2 paires session (callerCtx=root + tenantCtx=human).
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	// Step 7 only : GetUserByEmail(root) pour check si current owner == root.
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)

	m.workspace.EXPECT().AddUserToWorkspace(
		gomock.Any(), "ws-x", gomock.Any(), "member", gomock.Any(),
	).Return(nil).Times(1)

	m.workspace.EXPECT().TransferOwnership(
		gomock.Any(), "ws-x", gomock.Any(), "root-id",
	).Return(nil).Times(1)

	m.workspace.EXPECT().RemoveUserFromWorkspace(
		gomock.Any(), "ws-x", "root-id",
	).Return(nil).Times(1)

	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantOwnerChanged, "ws-x", gomock.Any()).Times(1)

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-x", OwnerEmail: "newhuman@x.test", Transfer: true})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Attached)
	assert.False(t, resp.AlreadyAttached)
	assert.True(t, resp.OwnerTransferred)
	assert.NotEmpty(t, resp.UserID, "user_id must be set even when user is freshly created")
}

func TestVeridianService_AttachOwner_AttachedButNotOwner_TransferOnly(t *testing.T) {
	// Cas : human est déjà member du workspace (peut-être ajouté manuellement
	// dans le passé) mais role=member, pas owner. AttachOwner doit skipper
	// le AddUserToWorkspace et juste promote via TransferOwnership.
	svc, m := newVeridianService(t)
	ctx := context.Background()

	humanUser := &domain.User{ID: "human-id", Email: "bob@x.test", Type: domain.UserTypeUser}
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-1").Return(&domain.Workspace{ID: "ws-1"}, nil).Times(1)
	m.user.EXPECT().GetUserByEmail(ctx, "bob@x.test").Return(humanUser, nil).Times(1)

	// Human est déjà member (mais pas owner).
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "human-id", "ws-1").Return(&domain.UserWorkspace{
		UserID: "human-id", WorkspaceID: "ws-1", Role: "member",
	}, nil).Times(1)

	// Step 3 : list members → root est owner courant.
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-1").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "root-id", WorkspaceID: "ws-1", Role: "owner"}},
		{UserWorkspace: domain.UserWorkspace{UserID: "human-id", WorkspaceID: "ws-1", Role: "member"}},
	}, nil).Times(1)

	// Step 4 + Step 7 sessions (callerCtx=root + tenantCtx=human).
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	// PAS de AddUserToWorkspace : human déjà attaché.

	m.workspace.EXPECT().TransferOwnership(
		gomock.Any(), "ws-1", "human-id", "root-id",
	).Return(nil).Times(1)

	// Step 7 : GetUserByEmail(root) pour check si current owner == root.
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)

	m.workspace.EXPECT().RemoveUserFromWorkspace(
		gomock.Any(), "ws-1", "root-id",
	).Return(nil).Times(1)

	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantOwnerChanged, "ws-1", gomock.Any()).Times(1)

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-1", OwnerEmail: "bob@x.test", Transfer: true})
	require.NoError(t, err)
	assert.True(t, resp.AlreadyAttached, "human was already a member")
	assert.True(t, resp.OwnerTransferred)
}

// ----- Health (livrable 3) -----

func TestVeridianService_Health_RejectsEmpty(t *testing.T) {
	svc, _ := newVeridianService(t)
	_, err := svc.Health(context.Background(), "")
	assert.ErrorContains(t, err, "tenant_id required")
}

func TestVeridianService_Health_TenantNotFound(t *testing.T) {
	// 404 réservé au cas "workspace absent" depuis 2026-05-18.
	// Plan absent seul = legacy workspace, pas une 404 (cf TestVeridianService_Health_LegacyWorkspaceWithoutPlan).
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ghost").Return(nil, sql.ErrNoRows).Times(1)
	_, err := svc.Health(ctx, "ghost")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// TestVeridianService_Health_LegacyWorkspaceWithoutPlan couvre le bug 2026-05-18 :
// 9 workspaces prod existent dans `workspaces` mais n'ont pas de row dans
// `veridian_plan` (créés avant la table). Avant le fix, Health renvoyait 404
// alors que le tenant est fonctionnel. Maintenant : 200 avec plan/status vides.
func TestVeridianService_Health_LegacyWorkspaceWithoutPlan(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-legacy").Return(&domain.Workspace{ID: "ws-legacy"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-legacy").Return(nil, sql.ErrNoRows).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-legacy").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "owner-id", WorkspaceID: "ws-legacy", Role: "owner"}, Email: "owner@x.test"},
		{UserWorkspace: domain.UserWorkspace{UserID: "key-id", WorkspaceID: "ws-legacy", Role: "member"}, Email: "key@x.test"},
	}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "owner-id").Return(&domain.User{ID: "owner-id", Type: domain.UserTypeUser}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "key-id").Return(&domain.User{ID: "key-id", Type: domain.UserTypeAPIKey}, nil).Times(1)

	resp, err := svc.Health(ctx, "ws-legacy")
	require.NoError(t, err, "legacy workspace must NOT return 404")
	assert.Equal(t, "", resp.Plan, "plan vide → Hub interprète comme legacy à enroller")
	assert.Equal(t, domain.PlanStatus(""), resp.Status, "status vide quand plan absent")
	assert.True(t, resp.OwnerAttached, "owner humain présent → attached")
	assert.True(t, resp.APIKeyValid, "api key présente → valid")
	// Legacy workspace : owner humain + api key présents → magic link OK
	// même sans plan. C'est l'invariant business validé pour les 9 tenants prod
	// (cf ticket todo/2026-05-18-health-404-sur-workspace-sans-plan.md) :
	// le flow user marchait DÉJÀ malgré le 404 fantôme, il continue de marcher.
	assert.True(t, resp.MagicLinkCapable, "legacy workspace avec owner + api key reste magic-link-capable")
	assert.Equal(t, 2, resp.MembersCount)
}

func TestVeridianService_Health_HealthyTenant(t *testing.T) {
	// Workspace sain : owner humain + api key + status=active → magic_link_capable=true.
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-h").Return(&domain.Workspace{ID: "ws-h"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-h").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-h", Plan: "free", Status: domain.PlanStatusActive,
	}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-h").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "owner-id", WorkspaceID: "ws-h", Role: "owner"}, Email: "owner@x.test"},
		{UserWorkspace: domain.UserWorkspace{UserID: "key-id", WorkspaceID: "ws-h", Role: "member"}, Email: "key@x.test"},
	}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "owner-id").Return(&domain.User{ID: "owner-id", Type: domain.UserTypeUser}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "key-id").Return(&domain.User{ID: "key-id", Type: domain.UserTypeAPIKey}, nil).Times(1)

	resp, err := svc.Health(ctx, "ws-h")
	require.NoError(t, err)
	assert.Equal(t, domain.PlanStatusActive, resp.Status)
	assert.True(t, resp.OwnerAttached)
	assert.Equal(t, "owner@x.test", resp.OwnerEmail)
	assert.True(t, resp.APIKeyValid)
	assert.True(t, resp.MagicLinkCapable)
	assert.Equal(t, 2, resp.MembersCount)
	assert.Equal(t, "free", resp.Plan)
}

func TestVeridianService_Health_NoHumanOwner_DetectsBug(t *testing.T) {
	// Exactement le bug 2026-05-17 : workspace avec api_key + owner non-humain
	// (le user root historique) → owner_attached=false → magic_link_capable=false.
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-bug").Return(&domain.Workspace{ID: "ws-bug"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-bug").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-bug", Plan: "free", Status: domain.PlanStatusActive,
	}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-bug").Return([]*domain.UserWorkspaceWithEmail{
		// Owner: api_key (cas du bug) — pas un user humain.
		{UserWorkspace: domain.UserWorkspace{UserID: "key-id", WorkspaceID: "ws-bug", Role: "owner"}, Email: "api@x.test"},
	}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "key-id").Return(&domain.User{ID: "key-id", Type: domain.UserTypeAPIKey}, nil).Times(1)

	resp, err := svc.Health(ctx, "ws-bug")
	require.NoError(t, err)
	assert.False(t, resp.OwnerAttached, "no human owner → bug detected")
	assert.False(t, resp.MagicLinkCapable, "without human owner the magic link flow is broken")
}

func TestVeridianService_Health_Suspended_NotCapable(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-susp").Return(&domain.Workspace{ID: "ws-susp"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-susp").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-susp", Plan: "free", Status: domain.PlanStatusSuspended,
	}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-susp").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "owner-id", WorkspaceID: "ws-susp", Role: "owner"}, Email: "owner@x.test"},
		{UserWorkspace: domain.UserWorkspace{UserID: "key-id", WorkspaceID: "ws-susp", Role: "member"}, Email: "key@x.test"},
	}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "owner-id").Return(&domain.User{ID: "owner-id", Type: domain.UserTypeUser}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "key-id").Return(&domain.User{ID: "key-id", Type: domain.UserTypeAPIKey}, nil).Times(1)

	resp, err := svc.Health(ctx, "ws-susp")
	require.NoError(t, err)
	assert.True(t, resp.OwnerAttached)
	assert.False(t, resp.MagicLinkCapable, "suspended tenant must not be magic-link-capable")
	assert.Equal(t, domain.PlanStatusSuspended, resp.Status)
}

func TestVeridianService_Health_SoftDeleted(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	deletedAt := time.Now().UTC().Add(-24 * time.Hour)
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-del").Return(&domain.Workspace{ID: "ws-del"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-del").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-del", Plan: "free", Status: domain.PlanStatusActive, DeletedAt: &deletedAt,
	}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-del").Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)

	resp, err := svc.Health(ctx, "ws-del")
	require.NoError(t, err)
	assert.Equal(t, domain.PlanStatusDeleted, resp.Status, "deleted_at non-nil overrides status")
	assert.False(t, resp.MagicLinkCapable)
}

// TestVeridianService_AttachOwner_TenantNotFound vérifie que AttachOwner
// renvoie sql.ErrNoRows (→ HTTP 404) quand le workspace n'existe pas.
// Sans le Step 0 (GetByID préliminaire), le code tombait sur
// GetUserWorkspace qui retourne "is not a member" → HTTP 500.
// Bug flag par l'agent Hub 2026-05-18, fixé même jour.
func TestVeridianService_AttachOwner_TenantNotFound(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ghost-tenant").Return(nil, sql.ErrNoRows).Times(1)

	_, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ghost-tenant", OwnerEmail: "anyone@x.test"})
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows, "ghost tenant must return sql.ErrNoRows → 404")
}

// TestVeridianService_AttachOwner_TenantNotFoundUpstreamMessage couvre la
// variante où GetByID upstream wrap ErrNoRows dans un message ("not found",
// "no rows"). On doit aussi mapper vers ErrNoRows.
func TestVeridianService_AttachOwner_TenantNotFoundUpstreamMessage(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ghost-2").Return(nil, errors.New("workspace not found in database")).Times(1)

	_, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ghost-2", OwnerEmail: "anyone@x.test"})
	require.Error(t, err)
	assert.ErrorIs(t, err, sql.ErrNoRows, "wrapped 'not found' must also map to 404")
}

// TestVeridianService_AttachOwner_NotAttached_UpstreamMembershipError teste
// que l'erreur upstream "user is not a member of the workspace" (vue en
// staging 2026-05-18) est bien interprétée comme "pas attaché" et non
// comme une erreur DB. Sans ce parsing, AttachOwner remontait HTTP 500
// pour tous les tenants où l'owner humain n'existait pas encore.
func TestVeridianService_AttachOwner_NotAttached_UpstreamMembershipError(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	humanUser := &domain.User{ID: "human-id", Email: "carol@x.test", Type: domain.UserTypeUser}
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-real").Return(&domain.Workspace{ID: "ws-real"}, nil).Times(1)
	m.user.EXPECT().GetUserByEmail(ctx, "carol@x.test").Return(humanUser, nil).Times(1)

	// Notifuse upstream renvoie cette erreur (au lieu de sql.ErrNoRows) quand
	// le user n'est pas dans user_workspaces. On doit l'accepter.
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "human-id", "ws-real").
		Return(nil, errors.New("user is not a member of the workspace")).Times(1)

	// Step 3 : list members → root est owner courant.
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-real").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "root-id", WorkspaceID: "ws-real", Role: "owner"}, Email: "root@veridian.site"},
	}, nil).Times(1)

	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	m.workspace.EXPECT().AddUserToWorkspace(
		gomock.Any(), "ws-real", "human-id", "member", gomock.Any(),
	).Return(nil).Times(1)

	m.workspace.EXPECT().TransferOwnership(
		gomock.Any(), "ws-real", "human-id", "root-id",
	).Return(nil).Times(1)

	// Step 7 : GetUserByEmail(root) pour check si current owner == root.
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)
	m.workspace.EXPECT().RemoveUserFromWorkspace(gomock.Any(), "ws-real", "root-id").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantOwnerChanged, "ws-real", gomock.Any()).Times(1)

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-real", OwnerEmail: "carol@x.test", Transfer: true})
	require.NoError(t, err, "upstream 'is not a member' must be parsed as not-attached, not as a DB error")
	assert.False(t, resp.AlreadyAttached)
	assert.True(t, resp.OwnerTransferred)
}

// TestVeridianService_AttachOwner_AdditiveOnlyWhenHumanOwnerExists garantit
// le comportement "additif uniquement" exigé par le README intégrations Hub :
// si un user humain est déjà owner du workspace et qu'on attache un 2e owner
// humain, le 1er ne doit PAS être retiré (cleanup root logic ne s'applique
// qu'à l'ancien owner == user root). Le 2e devient owner ; le 1er reste
// member après TransferOwnership.
func TestVeridianService_AttachOwner_AdditiveOnlyWhenHumanOwnerExists(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	newOwner := &domain.User{ID: "bob-id", Email: "bob@x.test", Type: domain.UserTypeUser}
	existingHumanOwner := &domain.User{ID: "alice-id", Email: "alice@x.test", Type: domain.UserTypeUser}
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-multi").Return(&domain.Workspace{ID: "ws-multi"}, nil).Times(1)
	m.user.EXPECT().GetUserByEmail(ctx, "bob@x.test").Return(newOwner, nil).Times(1)
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "bob-id", "ws-multi").Return(nil, sql.ErrNoRows).Times(1)

	// Step 3 : alice est l'owner actuel (pas root). On transfere bob → owner.
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-multi").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "alice-id", WorkspaceID: "ws-multi", Role: "owner"}, Email: "alice@x.test"},
	}, nil).Times(1)

	// Step 4 : ctxAsUser(alice) — 1 paire CreateSession/DeleteSession.
	// Pas de tenant session pour Step 7 car alice est human (pas root).
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	m.workspace.EXPECT().AddUserToWorkspace(
		gomock.Any(), "ws-multi", "bob-id", "member", gomock.Any(),
	).Return(nil).Times(1)

	m.workspace.EXPECT().TransferOwnership(
		gomock.Any(), "ws-multi", "bob-id", "alice-id",
	).Return(nil).Times(1)

	// Step 7 : GetUserByEmail(root) appelé pour comparer current owner.
	// alice-id != root-id donc cleanup root skip → pas de RemoveUserFromWorkspace.
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)

	// Event émis avec old_owner_email=alice (validation explicite que le
	// payload contient bien l'ancien owner, pas root).
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantOwnerChanged, "ws-multi",
		gomock.AssignableToTypeOf(map[string]interface{}{})).
		Do(func(_ context.Context, _ domain.VeridianEvent, _ string, data map[string]interface{}) {
			assert.Equal(t, "alice@x.test", data["old_owner_email"])
			assert.Equal(t, "bob@x.test", data["new_owner_email"])
		}).Times(1)

	// ⚠️ CRITICAL : pas de RemoveUserFromWorkspace appelé sur alice (additive only).
	_ = existingHumanOwner

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-multi", OwnerEmail: "bob@x.test", Transfer: true})
	require.NoError(t, err)
	assert.False(t, resp.AlreadyAttached)
	assert.True(t, resp.OwnerTransferred)
	assert.Equal(t, "bob-id", resp.UserID)
}

// === Veridian patch 2026-05-20 — e2e-cleanup-discipline-canary-safety ===
//
// defaultSafetyClientPrefixes est la dernière ligne de défense contre un wipe
// accidentel d'un tenant légitime (client réel, canary witness, workspace
// personnel de Robert). Toute régression sur cette slice = risque de
// suppression irréversible d'un tenant prod.
//
// Ce test vérifie 3 invariants :
//  1. Tous les prefixes connus sont déclarés (clients réels + canary + Robert).
//  2. Aucune entrée doublon (qui serait du bruit).
//  3. Aucune entrée trop courte (< 3 chars) qui ferait match trop large
//     (ex: "rb" matcherait "rbrunon" mais aussi "rbtest123").
func TestVeridianService_DefaultSafetyClientPrefixes_ContainsCriticalEntries(t *testing.T) {
	required := []string{
		// Clients réels staging + prod
		"apicalinfo", "robinix", "lyon", "loyer", "veridiansite",
		"antjacquet", "darysisowath", "guilhemjacquet", "ismailelmouaddab",
		// Canary witness tenants (long-lived, utilisés pour détecter régressions)
		"canary",
		// Workspaces personnels Robert
		"robertbrunon", "robertstagingtest", "brunon5robert", "rbrunon", "truy",
	}

	have := make(map[string]int, len(defaultSafetyClientPrefixes))
	for _, p := range defaultSafetyClientPrefixes {
		have[p]++
		assert.GreaterOrEqual(t, len(p), 3,
			"prefix %q trop court (< 3 chars) → risque de match trop large", p)
	}

	for _, r := range required {
		assert.True(t, have[r] == 1 || clientProtege(r) && clientProtege(r+"42"),
			"prefix %q manquant dans defaultSafetyClientPrefixes ou prefixesClientsProteges (tenant risque d'être wipé)", r)
	}

	for p, count := range have {
		assert.Equal(t, 1, count, "prefix %q est dupliqué (count=%d)", p, count)
	}
	for _, libre := range []string{"", "lyo", "tst12", "e2e9", "xlyon", "canary"} { // début incomplet, ailleurs que au début, témoins : pas un client
		assert.False(t, clientProtege(libre), libre)
	}
}

// Vérifie que WipeTestTenants skip bien les tenants matchant la prefix-list
// par défaut. Test fonctionnel : on passe explicitement TenantIDs pour
// éviter de mocker planRepo.ListByPrefix (le but est de tester le filtre
// safety, pas la resolution prefix → ids).
//
// Comportement attendu : tous les tenants matchant un safety prefix
// atterrissent dans resp.Skipped, aucun dans resp.Wiped, aucune erreur.
// Aucun appel à wipeOneTenant ne doit avoir lieu (pas d'EXPECT sur
// workspace.DeleteWorkspace ou planRepo.HardDelete).
func TestVeridianService_WipeTestTenants_SkipsCanaryAndClientPrefixes(t *testing.T) {
	svc, m := newVeridianService(t)

	// Setup minimal ctxAsRoot mock (called once at the start of WipeTestTenants).
	// ctxAsRoot fait : GetUserByEmail(rootEmail) → CreateSession → defer DeleteSession.
	// On stub les 3 méthodes du userRepo, c'est suffisant — pas de wipe réel
	// déclenché car tous les tids matchent un safety prefix.
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").
		Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	candidates := []string{
		"canaryfree",         // canary witness → MUST skip
		"canarypro",          // canary witness → MUST skip
		"canaryenterprise",   // canary witness → MUST skip
		"robertbrunon42",     // Robert perso → MUST skip
		"apicalinfoclient1",  // client réel → MUST skip
		"antjacquet-staging", // client réel → MUST skip
	}

	resp, err := svc.WipeTestTenants(context.Background(), domain.WipeTestTenantsInput{
		TenantIDs: candidates,
	})

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.ElementsMatch(t, candidates, resp.Skipped,
		"tous les tenants matchant un safety prefix doivent être skippés")
	assert.Empty(t, resp.Wiped, "aucun tenant safety ne doit avoir été wipé")
	assert.Empty(t, resp.Errors, "aucune erreur attendue, juste des skips")
}

// === Veridian patch 2026-06-18 — DROP FORCE de rattrapage dans wipeOneTenant ===
//
// Prouve que wipeOneTenant, après le DeleteWorkspace upstream, déclenche le DROP
// DATABASE ... WITH (FORCE) de rattrapage (qui rattrape les bases orphelines que
// le DROP upstream sans FORCE laisse derrière lui sur la race de connexions
// worker). On wrappe le mock repo gomock avec la capacité VeridianForceDropDatabase
// + on configure dbPrefix ; on vérifie que le drop est appelé exactement 1× pour
// le tenant wipé.

// workspaceRepoWithDropCapability embed le mock gomock (toute l'interface
// WorkspaceRepository) et ajoute VeridianForceDropDatabase + VeridianWorkspaceDBExists
// → satisfait l'interface du champ ET les capacités veridianForceDropper +
// veridianDBExistenceChecker (type-assertion).
type workspaceRepoWithDropCapability struct {
	*mocks.MockWorkspaceRepository
	dropCalls   int
	droppedWSID []string
	dropErr     error
	// dbStillExists pilote la réponse de VeridianWorkspaceDBExists (post-rattrapage).
	dbStillExists bool
	dbExistsErr   error
	dbExistsCalls int
	// === 2026-06-19 wipe record-first ===
	recordDeleteCalls int
	recordDeletedWSID []string
	recordDeleteErr   error
	// callOrder trace l'ORDRE des opérations clés pour prouver le record-first :
	// "record" (suppression system) doit précéder "drop" (force-drop).
	callOrder []string
}

func (w *workspaceRepoWithDropCapability) VeridianForceDropDatabase(ctx context.Context, workspaceID string, log logger.Logger) error {
	w.dropCalls++
	w.droppedWSID = append(w.droppedWSID, workspaceID)
	w.callOrder = append(w.callOrder, "drop")
	return w.dropErr
}

func (w *workspaceRepoWithDropCapability) VeridianWorkspaceDBExists(ctx context.Context, workspaceID string) (bool, error) {
	w.dbExistsCalls++
	return w.dbStillExists, w.dbExistsErr
}

func (w *workspaceRepoWithDropCapability) VeridianDeleteWorkspaceSystemRecord(ctx context.Context, workspaceID string) error {
	w.recordDeleteCalls++
	w.recordDeletedWSID = append(w.recordDeletedWSID, workspaceID)
	w.callOrder = append(w.callOrder, "record")
	return w.recordDeleteErr
}

func TestVeridianService_WipeTestTenants_TriggersForceDropWhenConfigured(t *testing.T) {
	svc, m := newVeridianService(t)

	// Remplace le workspaceRepo par le wrapper capable de DROP FORCE.
	wrapped := &workspaceRepoWithDropCapability{MockWorkspaceRepository: m.workspaceRepo}
	svc.workspaceRepo = wrapped
	svc.ConfigureWorkspaceDBCleanup("notifuse") // active le rattrapage

	ctx := context.Background()

	// ctxAsRoot : GetUserByEmail(root) → CreateSession → DeleteSession.
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	// wipeOneTenant : pas d'owner résolu (liste vide) → fallback root ctx.
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstwipe1").
		Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
	// DeleteWorkspace upstream → succès (DROP upstream sans FORCE, peut laisser la base).
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstwipe1").Return(nil).Times(1)
	// HardDelete plan row.
	m.planRepo.EXPECT().HardDelete(ctx, "tstwipe1").Return(nil).Times(1)
	// emitter best-effort.
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tstwipe1", gomock.Any()).AnyTimes()

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstwipe1"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tstwipe1"}, resp.Wiped)

	// Le coeur de l'assertion : le DROP FORCE de rattrapage a été déclenché 1×.
	assert.Equal(t, 1, wrapped.dropCalls, "wipe doit déclencher le DROP FORCE de rattrapage")
	assert.Equal(t, []string{"tstwipe1"}, wrapped.droppedWSID)
}

func TestVeridianService_WipeTestTenants_NoForceDropWhenPrefixUnset(t *testing.T) {
	// Non-régression : sans ConfigureWorkspaceDBCleanup, aucun DROP de rattrapage
	// (comportement upstream seul). Le wipe réussit quand même.
	svc, m := newVeridianService(t)
	wrapped := &workspaceRepoWithDropCapability{MockWorkspaceRepository: m.workspaceRepo}
	svc.workspaceRepo = wrapped
	// PAS de ConfigureWorkspaceDBCleanup → dbPrefix vide.

	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstwipe2").
		Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstwipe2").Return(nil).Times(1)
	m.planRepo.EXPECT().HardDelete(ctx, "tstwipe2").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tstwipe2", gomock.Any()).AnyTimes()

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstwipe2"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tstwipe2"}, resp.Wiped)
	assert.Equal(t, 0, wrapped.dropCalls, "sans dbPrefix configuré, aucun DROP de rattrapage")
}

// Edge case CRITIQUE (vu en logs staging 2026-06-18) : DeleteWorkspace upstream
// échoue sur la RACE ("being accessed by other users") — c'est exactement le cas
// que le DROP FORCE de rattrapage doit couvrir. Le rattrapage DOIT s'exécuter
// MALGRÉ l'erreur upstream, et si la base a disparu, le wipe réussit.
func TestVeridianService_WipeTestTenants_ForceDropRescuesRaceError(t *testing.T) {
	svc, m := newVeridianService(t)
	wrapped := &workspaceRepoWithDropCapability{
		MockWorkspaceRepository: m.workspaceRepo,
		dbStillExists:           false, // après rattrapage, la base a disparu
	}
	svc.workspaceRepo = wrapped
	svc.ConfigureWorkspaceDBCleanup("notifuse")

	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstrace1").
		Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
	// DeleteWorkspace upstream ÉCHOUE sur la race (DROP nu sans FORCE).
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstrace1").
		Return(errors.New(`pq: database "notifuse_ws_tstrace1" is being accessed by other users`)).Times(1)
	m.planRepo.EXPECT().HardDelete(ctx, "tstrace1").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tstrace1", gomock.Any()).AnyTimes()

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstrace1"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tstrace1"}, resp.Wiped, "le wipe réussit : DROP FORCE a rattrapé la race")
	assert.Equal(t, 1, wrapped.dropCalls, "le rattrapage DOIT s'exécuter MALGRÉ l'erreur upstream")
	assert.Equal(t, 1, wrapped.dbExistsCalls, "on vérifie que la base a bien disparu")
}

// Si le rattrapage échoue AUSSI (base toujours présente après FORCE), le wipe
// remonte l'erreur (échec réel, pas un faux succès).
func TestVeridianService_WipeTestTenants_ForceDropFailsBaseStillThere(t *testing.T) {
	svc, m := newVeridianService(t)
	wrapped := &workspaceRepoWithDropCapability{
		MockWorkspaceRepository: m.workspaceRepo,
		dbStillExists:           true, // le rattrapage n'a PAS supprimé la base
	}
	svc.workspaceRepo = wrapped
	svc.ConfigureWorkspaceDBCleanup("notifuse")

	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstrace2").
		Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstrace2").
		Return(errors.New(`pq: database "notifuse_ws_tstrace2" is being accessed by other users`)).Times(1)
	// HardDelete NE doit PAS être appelé (on remonte avant).
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, gomock.Any(), gomock.Any()).Times(0)

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstrace2"}})
	require.NoError(t, err) // WipeTestTenants n'erreure pas globalement, il collecte par tenant
	assert.Empty(t, resp.Wiped, "le tenant n'est PAS wipé si la base subsiste")
	assert.Contains(t, resp.Errors, "tstrace2", "erreur enregistrée pour ce tenant")
}

// (Les tests unitaires de workspaceDBStillExists vivent dans le fichier colocalisé
// veridian_workspace_db_cleanup_test.go, où la méthode est définie.)

// === Veridian patch 2026-06-19 — WIPE RECORD-FIRST ===
//
// Bug : le force-drop droppe la base mais le worker la RECRÉE dans la seconde car
// le record `notifuse_system.workspaces` SURVIT (le DROP upstream rate sur la race
// AVANT d'atteindre le DELETE du record) → le worker round-robin ré-élit le ws et
// une task segment-queue en vol recrée la base. Fix : supprimer le record system
// EN PREMIER (coupe la ré-élection), force-drop EN DERNIER (plus rien ne recrée).

// Prouve l'ORDRE : suppression du record system AVANT le force-drop.
func TestVeridianService_WipeTestTenants_RecordFirst_OrderRecordThenDrop(t *testing.T) {
	svc, m := newVeridianService(t)
	wrapped := &workspaceRepoWithDropCapability{MockWorkspaceRepository: m.workspaceRepo}
	svc.workspaceRepo = wrapped
	svc.ConfigureWorkspaceDBCleanup("notifuse")

	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstrf1").
		Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstrf1").Return(nil).Times(1)
	m.planRepo.EXPECT().HardDelete(ctx, "tstrf1").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tstrf1", gomock.Any()).AnyTimes()

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstrf1"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tstrf1"}, resp.Wiped)

	assert.Equal(t, 1, wrapped.recordDeleteCalls, "le record system doit être supprimé 1×")
	assert.Equal(t, []string{"tstrf1"}, wrapped.recordDeletedWSID)
	require.GreaterOrEqual(t, len(wrapped.callOrder), 2)
	assert.Equal(t, "record", wrapped.callOrder[0], "record-first : suppression du record AVANT le drop")
	assert.Contains(t, wrapped.callOrder, "drop")
	// L'index du record doit être strictement avant celui du drop.
	recordIdx, dropIdx := -1, -1
	for i, op := range wrapped.callOrder {
		if op == "record" && recordIdx == -1 {
			recordIdx = i
		}
		if op == "drop" && dropIdx == -1 {
			dropIdx = i
		}
	}
	assert.Less(t, recordIdx, dropIdx, "le force-drop doit être la DERNIÈRE opération (après le record-first)")
}

// Une erreur résiduelle bénigne de DeleteWorkspace (ex. ErrWorkspaceNotFound car le
// record-first l'a déjà supprimé, ou auth owner échouée) NE doit PAS faire échouer
// le wipe : le record est déjà coupé + la base force-dropée.
func TestVeridianService_WipeTestTenants_RecordFirst_BenignDeleteWorkspaceError(t *testing.T) {
	svc, m := newVeridianService(t)
	wrapped := &workspaceRepoWithDropCapability{
		MockWorkspaceRepository: m.workspaceRepo,
		dbStillExists:           false,
	}
	svc.workspaceRepo = wrapped
	svc.ConfigureWorkspaceDBCleanup("notifuse")

	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstrf2").
		Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
	// DeleteWorkspace upstream remonte une erreur générique (auth owner échouée) :
	// ce n'est NI "not found" NI "being accessed" → sans record-first ça ferait
	// échouer le wipe. Avec record-first réussi (recordCut), c'est bénin.
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstrf2").
		Return(errors.New("failed to authenticate user: owner session unavailable")).Times(1)
	m.planRepo.EXPECT().HardDelete(ctx, "tstrf2").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tstrf2", gomock.Any()).AnyTimes()

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstrf2"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tstrf2"}, resp.Wiped, "record-first coupé + force-drop fait → wipe réussit malgré l'erreur bénigne")
	assert.Equal(t, 1, wrapped.recordDeleteCalls)
	assert.Equal(t, 1, wrapped.dropCalls)
}

// Si le record-first échoue (capacité présente mais DELETE en erreur), le wipe NE
// doit PAS planter : on continue (force-drop tenté). DeleteWorkspace réussit ici →
// le wipe réussit. recordCut=false donc une erreur générique de DeleteWorkspace
// resterait fatale (testé séparément ci-dessus avec recordCut=true).
func TestVeridianService_WipeTestTenants_RecordFirstError_StillWipesViaUpstream(t *testing.T) {
	svc, m := newVeridianService(t)
	wrapped := &workspaceRepoWithDropCapability{
		MockWorkspaceRepository: m.workspaceRepo,
		recordDeleteErr:         errors.New("system db hiccup"),
	}
	svc.workspaceRepo = wrapped
	svc.ConfigureWorkspaceDBCleanup("notifuse")

	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstrf3").
		Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstrf3").Return(nil).Times(1)
	m.planRepo.EXPECT().HardDelete(ctx, "tstrf3").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tstrf3", gomock.Any()).AnyTimes()

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstrf3"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tstrf3"}, resp.Wiped, "record-first en erreur best-effort : DeleteWorkspace upstream nettoie")
	assert.Equal(t, 1, wrapped.recordDeleteCalls)
	assert.Equal(t, 1, wrapped.dropCalls, "force-drop tenté quand même")
}

// === V37 — GetLimits (lot 3 pricing-plans) ===

func TestVeridianService_GetLimits_RejectsEmpty(t *testing.T) {
	svc, _ := newVeridianService(t)
	_, err := svc.GetLimits(context.Background(), "")
	assert.ErrorContains(t, err, "tenant_id required")
}

func TestVeridianService_GetLimits_NotFound(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ghost").Return(nil, sql.ErrNoRows).Times(1)

	resp, err := svc.GetLimits(ctx, "ghost")
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, sql.ErrNoRows, "sql.ErrNoRows propage pour mapping 404 handler")
}

func TestVeridianService_GetLimits_ReadsV37Dimensions(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	// Tenant pro post-pivot 2026-05-21 : tout illimite.
	m.planRepo.EXPECT().Get(ctx, "ws-pro").Return(&domain.VeridianPlan{
		WorkspaceID:            "ws-pro",
		Plan:                   "pro",
		PlanSource:             domain.PlanSourceStripe,
		Status:                 domain.PlanStatusActive,
		MonthlyEmailQuota:      -1,
		MaxContacts:            -1,
		MaxSeats:               -1,
		MaxOAuthAccounts:       -1,
		MaxCustomDomains:       -1,
		MaxActiveSequences:     -1,
		FeatureABTesting:       true,
		FeatureBrandingRemoved: true,
		FeatureWhiteLabel:      false,
		HistoryRetentionDays:   -1,
	}, nil).Times(1)

	resp, err := svc.GetLimits(ctx, "ws-pro")
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "ws-pro", resp.TenantID)
	assert.Equal(t, "pro", resp.Plan)
	assert.Equal(t, domain.PlanSourceStripe, resp.PlanSource)
	assert.Equal(t, domain.PlanStatusActive, resp.Status)
	assert.Equal(t, int64(-1), resp.Limits.MaxContacts)
	assert.Equal(t, -1, resp.Limits.MaxSeats)
	assert.Equal(t, -1, resp.Limits.MaxActiveSequences)
	assert.True(t, resp.Limits.FeatureABTesting)
	assert.True(t, resp.Limits.FeatureBrandingRemoved)
	assert.False(t, resp.Limits.FeatureWhiteLabel, "Pro != Business (white-label seul differenciant)")
	assert.Equal(t, -1, resp.Limits.HistoryRetentionDays)
	assert.False(t, resp.GeneratedAt.IsZero(), "GeneratedAt set pour cache TTL caller")
}

// TestVeridianService_GetLimits_LegacyZeroFallsBackToPlanDefaults verifie
// le fallback safe : row antedeluvien dont toutes les dimensions V37 sont
// a zero (cas tenant cree pre-V37 ou backfill rate sur ce tenant) — on
// retombe sur LimitsForPlan(p.Plan) au lieu d'exposer des 0 absurdes.
func TestVeridianService_GetLimits_LegacyZeroFallsBackToPlanDefaults(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	// Row "antedeluvien" : Plan = pro mais TOUTES les dimensions a zero.
	// Cas reel : tenant cree avant V37 et jamais re-upsert depuis.
	m.planRepo.EXPECT().Get(ctx, "ws-legacy").Return(&domain.VeridianPlan{
		WorkspaceID:       "ws-legacy",
		Plan:              "pro",
		PlanSource:        domain.PlanSourceStripe,
		Status:            domain.PlanStatusActive,
		MonthlyEmailQuota: -1,
		// Toutes les dimensions V37 implicitement a zero/false
	}, nil).Times(1)

	resp, err := svc.GetLimits(ctx, "ws-legacy")
	require.NoError(t, err)
	require.NotNil(t, resp)
	// Fallback applique : pivot 2026-05-21, Pro = tout illimite.
	assert.Equal(t, int64(-1), resp.Limits.MaxContacts, "fallback Pro post-pivot = illimite")
	assert.Equal(t, -1, resp.Limits.MaxSeats)
	assert.True(t, resp.Limits.FeatureABTesting, "fallback Pro = A/B testing on")
}

// TestVeridianService_GetLimits_UnknownPlanFallsBackToFree — un row avec
// plan inexistant doit retomber sur Free strict via LimitsForPlan.
// Post-pivot 2026-05-21 : Free = tout illimite aussi, donc fallback safe.
func TestVeridianService_GetLimits_UnknownPlanFallsBackToFree(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.planRepo.EXPECT().Get(ctx, "ws-mystery").Return(&domain.VeridianPlan{
		WorkspaceID:       "ws-mystery",
		Plan:              "tier-from-the-future",
		PlanSource:        domain.PlanSourceManual,
		Status:            domain.PlanStatusActive,
		MonthlyEmailQuota: -1,
		// Dimensions V37 a zero → trigger fallback → Plan inconnu → Free
	}, nil).Times(1)

	resp, err := svc.GetLimits(ctx, "ws-mystery")
	require.NoError(t, err)
	assert.Equal(t, "tier-from-the-future", resp.Plan, "plan preserve dans la reponse")
	// Fallback Free post-pivot = tout illimite y compris pour plan inconnu.
	// La SEULE chose qui distingue Free vs paid = white-label (false) +
	// la deadline temps geree cote Hub.
	assert.Equal(t, int64(-1), resp.Limits.MaxContacts)
	assert.Equal(t, -1, resp.Limits.MaxSeats)
	assert.True(t, resp.Limits.FeatureBrandingRemoved, "pivot : branding optionnel meme pour Free")
	assert.False(t, resp.Limits.FeatureWhiteLabel, "Free n'a PAS white-label custom (Business+ only)")
}

// TestLookupByEmail_ServiceExposed : compile-time check que LookupByEmail est
// bien dans le contrat veridianService (Constitution §1 mapping 1-pour-1).
// Le contenu fonctionnel est couvert par veridian_discovery_service_test.go.
func TestLookupByEmail_ServiceExposed(t *testing.T) {
	// Verify the service implements LookupByEmail via the domain.VeridianService interface.
	// If LookupByEmail is removed from the interface or service, this test file won't compile.
	var _ func(svc *veridianService) interface{} = func(svc *veridianService) interface{} {
		return svc.LookupByEmail
	}
	assert.True(t, true, "compile-time check passed: LookupByEmail exists on veridianService")
}

// TestAttachMember_ServiceExposed : compile-time check que AttachMember est
// bien dans le contrat veridianService (Constitution §1 mapping 1-pour-1).
// Le contenu fonctionnel est couvert par veridian_attach_member_service_test.go.
func TestAttachMember_ServiceExposed(t *testing.T) {
	var _ func(svc *veridianService) interface{} = func(svc *veridianService) interface{} {
		return svc.AttachMember
	}
	assert.True(t, true, "compile-time check passed: AttachMember exists on veridianService")
}

// TestListTenants_ServiceExposed : compile-time check que ListTenants est bien
// dans le contrat veridianService (Constitution §1 mapping 1-pour-1). Le
// contenu fonctionnel est couvert par veridian_admin_list_tenants_test.go
// (9 cas listing + 3 cas wipe avec orphelins, total 12 tests).
func TestListTenants_ServiceExposed(t *testing.T) {
	var _ func(svc *veridianService) interface{} = func(svc *veridianService) interface{} {
		return svc.ListTenants
	}
	assert.True(t, true, "compile-time check passed: ListTenants exists on veridianService")
}

// TestVeridianService_CollectPlanIDs_NoPrefixScansAllPlans verrouille la
// correction du bug d'incoherence listing (2026-06-15) AU NIVEAU de
// collectPlanIDs (logique vivant dans veridian_service.go) :
//   - AVEC prefix → planRepo.ListByPrefix(prefix) (chemin historique inchange)
//   - SANS prefix → planRepo.ListAllIDs(cap) au lieu de retourner nil
//
// Avant le fix, le cas sans prefix retournait nil → bucket "managed" vide
// alors que des tenants manages existaient. Ce test echoue si quelqu'un
// re-casse collectPlanIDs pour le cas prefix=="".
func TestVeridianService_CollectPlanIDs_NoPrefixScansAllPlans(t *testing.T) {
	ctx := context.Background()

	t.Run("sans prefix → ListAllIDs (cap mémoire passé)", func(t *testing.T) {
		svc, m := newVeridianService(t)
		m.planRepo.EXPECT().ListAllIDs(ctx, veridianListAllPlansCap).
			Return([]string{"coldtunnel", "canaryfree"}, nil).Times(1)

		ids, err := svc.collectPlanIDs(ctx, "")
		require.NoError(t, err)
		assert.Equal(t, []string{"coldtunnel", "canaryfree"}, ids,
			"sans prefix on doit scanner TOUTE la table veridian_plan (bucket managed cohérent)")
	})

	t.Run("avec prefix → ListByPrefix (chemin historique)", func(t *testing.T) {
		svc, m := newVeridianService(t)
		m.planRepo.EXPECT().ListByPrefix(ctx, "cold").
			Return([]string{"coldtunnel"}, nil).Times(1)

		ids, err := svc.collectPlanIDs(ctx, "cold")
		require.NoError(t, err)
		assert.Equal(t, []string{"coldtunnel"}, ids)
	})

	t.Run("cap mémoire raisonnable (≤ 1000, > 0)", func(t *testing.T) {
		// Garde-fou : le cap passé à ListAllIDs ne doit ni être nul (sinon
		// fallback repo silencieux) ni démesuré (protection mémoire).
		assert.Greater(t, veridianListAllPlansCap, 0)
		assert.LessOrEqual(t, veridianListAllPlansCap, 1000)
	})
}

// === Veridian patch — Lot K (2026-05-21) ===

// TestRotateAPIKey_ServiceExposed : compile-time check que RotateAPIKey est
// bien dans le contrat veridianService. Contenu fonctionnel couvert par
// veridian_rotate_transfer_service_test.go.
func TestRotateAPIKey_ServiceExposed(t *testing.T) {
	var _ func(svc *veridianService) interface{} = func(svc *veridianService) interface{} {
		return svc.RotateAPIKey
	}
	assert.True(t, true, "compile-time check passed: RotateAPIKey exists on veridianService")
}

// TestTransferOwner_ServiceExposed : compile-time check pour TransferOwner.
func TestTransferOwner_ServiceExposed(t *testing.T) {
	var _ func(svc *veridianService) interface{} = func(svc *veridianService) interface{} {
		return svc.TransferOwner
	}
	assert.True(t, true, "compile-time check passed: TransferOwner exists on veridianService")
}

// TestAttachMember_GeneratesUUIDNotHubUserID — régression-guard du bug
// 2026-05-22 : AttachMember mettait input.HubUserID (ex "user_abc123",
// non-UUID) directement dans users.id (colonne UUID stricte Postgres) →
// "pq: invalid input syntax for type uuid" → 500.
//
// Le fix génère un uuid.New() Notifuse natif. Ce test CAPTURE le user
// passé à CreateUser et assert que son ID est un UUID valide ET différent
// du HubUserID non-UUID fourni. C'est exactement le check que les mocks
// gomock.Any() ne faisaient pas (d'où le bug passé en E2E only).
func TestAttachMember_GeneratesUUIDNotHubUserID(t *testing.T) {
	svc, m := newVeridianService(t)
	m.userRepo.EXPECT().GetUserByHubUserID(gomock.Any(), gomock.Any()).Return(nil, &domain.ErrUserNotFound{Message: "not found"}).AnyTimes()
	ctx := context.Background()

	const nonUUIDHubID = "hub-user-not-a-uuid-123"

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-uuid").Return(&domain.Workspace{ID: "ws-uuid"}, nil)
	m.planRepo.EXPECT().Get(ctx, "ws-uuid").Return(nil, sql.ErrNoRows)
	m.user.EXPECT().GetUserByEmail(ctx, "newmember@example.com").
		Return(nil, &domain.ErrUserNotFound{Message: "not found"})

	// CAPTURE le user créé : son ID doit être un UUID, PAS le HubUserID.
	var createdUserID string
	m.userRepo.EXPECT().CreateUser(ctx, gomock.Any()).
		DoAndReturn(func(_ context.Context, u *domain.User) error {
			createdUserID = u.ID
			assert.Equal(t, "fr", u.Language, "un client créé par le Hub ouvre la console en français")
			return nil
		})

	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, gomock.Any(), "ws-uuid").
		Return(nil, sql.ErrNoRows)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-uuid").
		Return([]*domain.UserWorkspaceWithEmail{ownerMemberWithEmail("owner-x", "owner@ws.test")}, nil)
	m.userRepo.EXPECT().CreateSession(systemCall{}, gomock.Any()).Return(nil)
	m.workspace.EXPECT().AddUserToWorkspace(gomock.Any(), "ws-uuid", gomock.Any(), "member", gomock.Any()).
		Return(nil)
	// Webhook tenant.member_added emit sur new attach (§7.1).
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantMemberAdded, "ws-uuid", gomock.Any()).Times(1)
	m.userRepo.EXPECT().DeleteSession(ctx, gomock.Any()).Return(nil)

	_, err := svc.AttachMember(ctx, domain.AttachMemberInput{
		TenantID:     "ws-uuid",
		HubUserID:    nonUUIDHubID,
		HubUserEmail: "newmember@example.com",
		Role:         domain.AttachMemberRoleMember,
		InvitationID: "inv-uuid-test",
	})
	require.NoError(t, err)

	assert.NotEqual(t, nonUUIDHubID, createdUserID,
		"le user créé NE doit PAS reprendre le HubUserID non-UUID")
	_, parseErr := uuid.Parse(createdUserID)
	assert.NoError(t, parseErr, "users.id doit être un UUID valide (colonne UUID stricte Postgres)")
}

// TestAttachMember_RoleAdminMappedToMember — régression-guard du bug
// 2026-05-22 : AttachMember passait input.Role direct à AddUserToWorkspace.
// Notifuse upstream n'a QUE owner|member en role workspace (workspace_service
// refuse 'admin') → role 'admin' Hub provoquait un 500 "role must be either
// owner or member". Le fix mappe TOUT invité vers 'member' (CONTRAT-HUB §3.5
// — le Hub n'est pas autoritatif sur les rôles internes app).
//
// Ce test assert que AddUserToWorkspace reçoit bien "member" même quand
// l'input demande "admin", et que la réponse reflète "member".
func TestAttachMember_RoleAdminMappedToMember(t *testing.T) {
	svc, m := newVeridianService(t)
	m.userRepo.EXPECT().GetUserByHubUserID(gomock.Any(), gomock.Any()).Return(nil, &domain.ErrUserNotFound{Message: "not found"}).AnyTimes()
	ctx := context.Background()

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-rolemap").Return(&domain.Workspace{ID: "ws-rolemap"}, nil)
	m.planRepo.EXPECT().Get(ctx, "ws-rolemap").Return(nil, sql.ErrNoRows)
	m.user.EXPECT().GetUserByEmail(ctx, "admin-invitee@example.com").
		Return(nil, &domain.ErrUserNotFound{Message: "not found"})
	m.userRepo.EXPECT().CreateUser(ctx, gomock.Any()).Return(nil)
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, gomock.Any(), "ws-rolemap").
		Return(nil, sql.ErrNoRows)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-rolemap").
		Return([]*domain.UserWorkspaceWithEmail{ownerMemberWithEmail("owner-rm", "owner@ws.test")}, nil)
	m.userRepo.EXPECT().CreateSession(systemCall{}, gomock.Any()).Return(nil)

	// Le cœur du test : AddUserToWorkspace DOIT recevoir "member", pas "admin".
	m.workspace.EXPECT().
		AddUserToWorkspace(gomock.Any(), "ws-rolemap", gomock.Any(), "member", gomock.Any()).
		Return(nil)
	// Webhook tenant.member_added emit sur new attach (§7.1).
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantMemberAdded, "ws-rolemap", gomock.Any()).Times(1)
	m.userRepo.EXPECT().DeleteSession(ctx, gomock.Any()).Return(nil)

	resp, err := svc.AttachMember(ctx, domain.AttachMemberInput{
		TenantID:     "ws-rolemap",
		HubUserID:    "hub-admin-x",
		HubUserEmail: "admin-invitee@example.com",
		Role:         domain.AttachMemberRoleAdmin, // input = admin
		InvitationID: "inv-rolemap",
	})
	require.NoError(t, err)
	assert.Equal(t, "member", resp.Role, "role Hub 'admin' doit être mappé vers 'member' Notifuse")
}

// === Veridian patch — Couche 4 Bounce OAuth Hub (CONTRAT-HUB §6bis.8.3) ===
// Tests unitaires de veridianService.IssueMagicLinkForHub.
// Couvre :
//   - User connu + 1 workspace → 200 magic_link_url
//   - User connu + 2 workspaces → pick MAX(UpdatedAt)
//   - User inconnu sql.ErrNoRows → ErrUserNotInApp
//   - User inconnu message "not found" → ErrUserNotInApp
//   - User de type api_key → ErrUserNotInApp
//   - User connu + 0 workspace → ErrUserNotInApp
//   - Email vide / hub_user_id vide → erreur validation
//   - hubSecret vide → erreur "build auto-login url"
//   - GetUserWorkspaces erreur → erreur propagee

func TestIssueMagicLinkForHub_FoundOneWorkspace(t *testing.T) {
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "alice@example.com"
	userID := "user-alice-uuid"
	user := &domain.User{ID: userID, Email: email, Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(user, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, userID).Return([]*domain.UserWorkspace{
		{UserID: userID, WorkspaceID: "ws-alice", Role: "owner", UpdatedAt: time.Now()},
	}, nil)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid-1",
		Email:     email,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Contains(t, resp.MagicLinkURL, "https://notifuse.app.veridian.site/veridian/auto-login?token=",
		"magic_link_url doit pointer sur le host veridian.site avec token HMAC self-contained")
}

func TestIssueMagicLinkForHub_PicksLatestWorkspace(t *testing.T) {
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "multi@example.com"
	userID := "user-multi-uuid"
	user := &domain.User{ID: userID, Email: email, Type: domain.UserTypeUser}

	now := time.Now()
	older := now.Add(-30 * 24 * time.Hour) // 30j plus vieux
	newer := now.Add(-1 * 24 * time.Hour)  // 1j plus vieux (= dernier actif)

	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(user, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, userID).Return([]*domain.UserWorkspace{
		{UserID: userID, WorkspaceID: "ws-old", Role: "member", UpdatedAt: older},
		{UserID: userID, WorkspaceID: "ws-recent", Role: "owner", UpdatedAt: newer},
	}, nil)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid-2",
		Email:     email,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Contains(t, resp.MagicLinkURL, "token=", "URL doit contenir un token")
	// Le workspace_id est embedde dans le payload base64 du token.
	payload, perr := decodeAutoLoginPayload(t, resp.MagicLinkURL)
	require.NoError(t, perr)
	assert.Equal(t, "ws-recent", payload.WorkspaceID, "doit picker le workspace avec UpdatedAt le plus recent")
	u, err := url.Parse(resp.MagicLinkURL)
	require.NoError(t, err)
	assert.Equal(t, "/console?rebond=1", u.Query().Get("next"), "plusieurs espaces, aucun demande : on demande, on ne choisit pas a sa place")
	assert.Equal(t, domain.ConsoleChooseSpacePath, domain.ConsoleNextPath("", u.Query().Get("next")), "l'auto-login doit suivre ce chemin")
}

// Plusieurs espaces et un espace demande : il est suivi, meme si un role vient de changer ailleurs. Un seul espace : on y va droit.
func TestIssueMagicLinkForHub_AskedSpaceWins_SingleSpaceDirect(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	bound := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser, HubUserID: &hubID}
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(bound, nil).AnyTimes()
	next := func(spaces []*domain.UserWorkspace, asked string) string {
		m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, "u1").Return(spaces, nil)
		resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test", Next: asked})
		require.NoError(t, err)
		u, err := url.Parse(resp.MagicLinkURL)
		require.NoError(t, err)
		return u.Query().Get("next")
	}
	mine := &domain.UserWorkspace{UserID: "u1", WorkspaceID: "a-moi", UpdatedAt: time.Now().Add(-time.Hour)}
	client := &domain.UserWorkspace{UserID: "u1", WorkspaceID: "client", UpdatedAt: time.Now()}
	assert.Equal(t, "/console/workspace/a-moi", next([]*domain.UserWorkspace{mine, client}, "/console/workspace/a-moi"))
	assert.Equal(t, domain.ConsoleChooseSpacePath, next([]*domain.UserWorkspace{mine, client}, ""))
	assert.Equal(t, domain.ConsoleChooseSpacePath, next([]*domain.UserWorkspace{mine, client}, "https://evil.example/console/workspace/client"))
	assert.Equal(t, "", next([]*domain.UserWorkspace{mine}, ""))
}

func TestIssueMagicLinkForHub_UserNotFound_ErrNoRows(t *testing.T) {
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "ghost@example.com"
	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(nil, sql.ErrNoRows)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid-ghost",
		Email:     email,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrUserNotInApp))
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_UserNotFound_MessageNotFound(t *testing.T) {
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "ghost@example.com"
	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(nil, errors.New("user not found in db"))

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid-ghost",
		Email:     email,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrUserNotInApp))
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_APIKeyUser_Rejected(t *testing.T) {
	svc, m := newVeridianServiceSansCleLibre(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "veridian-api-tenant@notifuse.app"
	apiKeyUser := &domain.User{ID: "apikey-uuid", Email: email, Type: domain.UserTypeAPIKey}
	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(apiKeyUser, nil)
	// GetUserWorkspaces ne doit PAS etre appele (user api_key rejete avant).

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid-x",
		Email:     email,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrUserNotInApp))
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_ZeroWorkspaces_ErrUserNotInApp(t *testing.T) {
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "solo@example.com"
	userID := "user-solo-uuid"
	user := &domain.User{ID: userID, Email: email, Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(user, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, userID).Return([]*domain.UserWorkspace{}, nil)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid-solo",
		Email:     email,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrUserNotInApp))
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_EmptyEmail_Validation(t *testing.T) {
	svc, _ := newVeridianService(t)

	resp, err := svc.IssueMagicLinkForHub(context.Background(), domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid",
		Email:     "",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "email")
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_EmptyHubUserID_Validation(t *testing.T) {
	svc, _ := newVeridianService(t)

	resp, err := svc.IssueMagicLinkForHub(context.Background(), domain.IssueMagicLinkInput{
		HubUserID: "",
		Email:     "alice@example.com",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hub_user_id")
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_HubSecretEmpty_BuildAutoLoginFails(t *testing.T) {
	// Si hubSecret est vide, BuildAutoLoginURL retourne une erreur (cf.
	// veridian_token.go). Le service propage en erreur infra (handler => 500).
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	svc.hubSecret = "" // override post-construction
	ctx := context.Background()

	email := "alice@example.com"
	userID := "user-alice-uuid"
	user := &domain.User{ID: userID, Email: email, Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(user, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, userID).Return([]*domain.UserWorkspace{
		{UserID: userID, WorkspaceID: "ws-alice", Role: "owner", UpdatedAt: time.Now()},
	}, nil)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid",
		Email:     email,
	})
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrUserNotInApp),
		"hubSecret vide doit etre une erreur infra, pas user_not_in_app")
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_GetUserWorkspacesError_Propagated(t *testing.T) {
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "bob@example.com"
	userID := "user-bob-uuid"
	user := &domain.User{ID: userID, Email: email, Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(user, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, userID).Return(nil, errors.New("db timeout"))

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid-bob",
		Email:     email,
	})
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrUserNotInApp),
		"erreur DB doit etre propagee (500), pas mappe en user_not_in_app")
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_DBError_Propagated(t *testing.T) {
	// Erreur DB sur GetUserByEmail (autre que sql.ErrNoRows / "not found")
	// doit etre propagee, pas mappee en ErrUserNotInApp.
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()

	email := "alice@example.com"
	m.userRepo.EXPECT().GetUserByEmail(ctx, email).Return(nil, errors.New("connection refused"))

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-uuid",
		Email:     email,
	})
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrUserNotInApp))
	assert.Nil(t, resp)
}

// decodeAutoLoginPayload extrait le segment base64 du token URL et le decode
// en AutoLoginPayload. Utilitaire de test pour verifier que le bon workspace_id
// est embarque dans le token genere.
func decodeAutoLoginPayload(t *testing.T, urlStr string) (*domain.AutoLoginPayload, error) {
	t.Helper()
	idx := strings.Index(urlStr, "token=")
	if idx < 0 {
		return nil, errors.New("no token= in url")
	}
	token, _, _ := strings.Cut(urlStr[idx+len("token="):], "&")
	return domain.VerifyAutoLoginToken(token, "test-hub-secret-32chars-min-len-ok-padding")
}

// === CONTRAT-BILLING v2 §3.4.4 — immunite plan offert (couverture etendue) ===

func TestVeridianService_UpdatePlan_V2_ImmuneRejectsStripeTrial(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.planRepo.EXPECT().Get(ctx, "ws-lifetime").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-lifetime", Plan: "business", PlanSource: domain.PlanSourceLifetimePartner,
	}, nil).Times(1)
	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-lifetime", Plan: "pro", PlanSource: domain.PlanSourceStripeTrial,
	})
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, ErrPlanImmune)
}

func TestVeridianService_UpdatePlan_V2_ImmuneRejectsDowngradeAuto(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.planRepo.EXPECT().Get(ctx, "ws-grant").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-grant", Plan: "enterprise", PlanSource: domain.PlanSourceGrantManual,
	}, nil).Times(1)
	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-grant", Plan: "free", PlanSource: domain.PlanSourceDowngradeAuto,
	})
	assert.Nil(t, resp)
	assert.ErrorIs(t, err, ErrPlanImmune)
}

func TestVeridianService_UpdatePlan_V2_GrantManualOverridesLifetime(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.planRepo.EXPECT().Get(ctx, "ws-lifetime").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-lifetime", Plan: "business", PlanSource: domain.PlanSourceLifetimePartner,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-lifetime", "enterprise", int64(-1), domain.PlanSourceGrantManual).
		Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantPlanChanged, "ws-lifetime", gomock.Any()).Times(1)
	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-lifetime", Plan: "enterprise", PlanSource: domain.PlanSourceGrantManual,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.PlanSourceGrantManual, resp.PlanSource)
}

func TestVeridianService_UpdatePlan_V2_StripeTrialOnFreeAllowed(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.planRepo.EXPECT().Get(ctx, "ws-free").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-free", Plan: "free", PlanSource: domain.PlanSourceStripe,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-free", "pro", int64(-1), domain.PlanSourceStripeTrial).
		Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantPlanChanged, "ws-free", gomock.Any()).Times(1)
	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-free", Plan: "pro", PlanSource: domain.PlanSourceStripeTrial,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.PlanSourceStripeTrial, resp.PlanSource)
}

func TestVeridianService_UpdatePlan_V2_DowngradeAutoOnStripeAllowed(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.planRepo.EXPECT().Get(ctx, "ws-expired").Return(&domain.VeridianPlan{
		WorkspaceID: "ws-expired", Plan: "pro", PlanSource: domain.PlanSourceStripe,
	}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(ctx, "ws-expired", "free", int64(-1), domain.PlanSourceDowngradeAuto).
		Return(nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantPlanChanged, "ws-expired", gomock.Any()).Times(1)
	resp, err := svc.UpdatePlan(ctx, domain.UpdatePlanInput{
		TenantID: "ws-expired", Plan: "free", PlanSource: domain.PlanSourceDowngradeAuto,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.PlanSourceDowngradeAuto, resp.PlanSource)
}

// === Veridian patch — v15-sync part 2/2 (2026-05-23) ===
// AttachMember refactor §5.22.4 + §3.7 — sanity checks colocalises sur
// veridian_service.go pour la regle 1-pour-1 du mapping CI. Les scenarios
// complets vivent dans veridian_attach_member_service_test.go (file
// dedie historique du lot B 2026-05-21).

// TestAttachMember_NoDowngradeOnRoleConflict — garde-fou colocalise du
// nouveau comportement §5.22.4 : si un user est deja membre d'un workspace
// avec un role DIFFERENT (typiquement 'admin' local promu via Team
// Settings), une nouvelle invitation Hub demandant 'member' NE DOIT PAS
// le downgrader. Le service retourne 200 already_member=true en
// conservant le role local intact, et N'INVOQUE NI RemoveUserFromWorkspace
// NI AddUserToWorkspace (gomock leverait un "Unexpected call").
func TestAttachMember_NoDowngradeOnRoleConflict(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-nodown").
		Return(&domain.Workspace{ID: "ws-nodown"}, nil)
	m.planRepo.EXPECT().Get(ctx, "ws-nodown").Return(nil, sql.ErrNoRows)

	existingUser := &domain.User{
		ID:    "user-local-x",
		Email: "promoted@example.com",
		Type:  domain.UserTypeUser,
	}
	// La personne est son hub_user_id (fiche 89) : ni recherche par adresse, ni lien a poser.
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, testHubUID).Return(existingUser, nil)

	// Deja "admin" local souverain (promu via UI Team Settings).
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "user-local-x", "ws-nodown").
		Return(&domain.UserWorkspace{
			UserID:      "user-local-x",
			WorkspaceID: "ws-nodown",
			Role:        "admin",
		}, nil)

	// AUCUNE expectation sur AddUserToWorkspace / RemoveUserFromWorkspace /
	// CreateSession / DeleteSession : si le service les invoquait, gomock
	// echouerait avec "Unexpected call" → assertion comportementale forte.

	resp, err := svc.AttachMember(ctx, domain.AttachMemberInput{
		TenantID:     "ws-nodown",
		HubUserID:    testHubUID,
		HubUserEmail: "promoted@example.com",
		Role:         domain.AttachMemberRoleMember,
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Attached, "attach reussi (idempotent)")
	assert.True(t, resp.AlreadyMember, "already_member=true §5.22.4")
	assert.Equal(t, "admin", resp.Role, "role LOCAL souverain conserve, JAMAIS ecrase par Hub (§5.22.4)")
}

// TestAttachMember_BackfillMismatch_ConflictNoAdd — garde-fou colocalise (fiche 89, CONTRAT-HUB 5.19.7) : l'adresse est
// portee par un compte sans lien et attestee, mais BackfillHubUserID refuse le lien (ErrHubUserIDMismatch : un autre lien
// a ete pose entre-temps). Le service refuse en ErrHubUserIDConflict et n'ajoute RIEN a l'espace (gomock echoue sur
// GetUserWorkspace, AddUserToWorkspace, CreateSession non attendus). L'ancien comportement (log et continue) est supprime :
// un compte qu'on ne sait pas relier ne devient pas membre.
func TestAttachMember_BackfillMismatch_ConflictNoAdd(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-bf-mis").
		Return(&domain.Workspace{ID: "ws-bf-mis"}, nil)
	m.planRepo.EXPECT().Get(ctx, "ws-bf-mis").Return(nil, sql.ErrNoRows)

	existingUser := &domain.User{
		ID:    "user-local-bf",
		Email: "bf@example.com",
		Type:  domain.UserTypeUser,
	}
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, testHubUID).Return(nil, &domain.ErrUserNotFound{Message: "not found"})
	m.user.EXPECT().GetUserByEmail(ctx, "bf@example.com").Return(existingUser, nil)
	m.userRepo.EXPECT().BackfillHubUserID(ctx, "user-local-bf", testHubUID).
		Return(domain.ErrHubUserIDMismatch)

	_, err := svc.AttachMember(ctx, domain.AttachMemberInput{
		TenantID:     "ws-bf-mis",
		HubUserID:    testHubUID,
		HubUserEmail: "bf@example.com",
		EmailProven:  true,
		Role:         domain.AttachMemberRoleMember,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrHubUserIDConflict), "attendu ErrHubUserIDConflict, recu: %v", err)
}

// TestVeridianService_Provision_SeedReceivesOwnerID couvre le bug runtime
// 2026-05-23 (todo/2026-05-23-seed-templates-fail-silent-staging.md). Avant
// le fix, Provision appelait `seedInvitationProspectionTemplate(ctx, tenantID)`
// qui passait par `ctxAsRoot` — or root n'est plus membre du workspace après
// l'étape 6 (transferOwnershipToTenant) donc AuthenticateUserForWorkspace côté
// TemplateService échouait silencieusement et le template n'était jamais créé.
//
// Le fix : passer owner.ID au seed, qui utilise ctxAsUser(owner) — l'owner
// EST membre du workspace donc l'auth passe.
//
// Ce test prouve l'invariant en câblant un templateService mock et en
// vérifiant que GetTemplateByID/CreateTemplate sont bien appelés (preuve
// que le ctx d'auth a passé). Si on régresse vers ctxAsRoot un jour, le mock
// recevrait un ctx sans session owner valide → test fail.
func TestVeridianService_Provision_SeedReceivesOwnerID(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	// === Setup Provision classique (workspace inexistant) ===
	m.workspace.EXPECT().GetWorkspace(gomock.Any(), "ws-seed").Return(nil, errors.New("not found")).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-seed").Return(nil, sql.ErrNoRows).Times(1)
	m.user.EXPECT().GetUserByEmail(ctx, "owner@example.com").
		Return(nil, &domain.ErrUserNotFound{Message: "not found"}).Times(1)

	// On capture l'ID owner créé pour pouvoir asserter l'égalité avec ce qui
	// sera passé au seed (proxy : le ctx UserIDKey lors des appels mock).
	var capturedOwnerID string
	m.userRepo.EXPECT().CreateUser(ctx, gomock.Any()).
		DoAndReturn(func(_ context.Context, u *domain.User) error {
			capturedOwnerID = u.ID
			return nil
		}).Times(1)

	// 2 ctxAsRoot (idempotence + ops workspace) + 1 ctxAsUser(owner) pour
	// remove root post-transfer + 1 ctxAsUser(owner) pour le seed. Total
	// CreateSession = 4 (2 root, 2 owner).
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(2)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(4)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(4)

	m.workspace.EXPECT().CreateWorkspace(
		gomock.Any(), "ws-seed", "ws-seed",
		gomock.Any(), gomock.Any(), gomock.Any(),
		"UTC", gomock.Any(), "en", gomock.Any(),
	).Return(&domain.Workspace{ID: "ws-seed"}, nil).Times(1)
	m.workspace.EXPECT().AddUserToWorkspace(
		gomock.Any(), "ws-seed", gomock.Any(), "member", gomock.Any(),
	).Return(nil).Times(1)
	m.workspace.EXPECT().TransferOwnership(
		gomock.Any(), "ws-seed", gomock.Any(), rootUser.ID,
	).Return(nil).Times(1)
	m.workspace.EXPECT().RemoveUserFromWorkspace(
		gomock.Any(), "ws-seed", rootUser.ID,
	).Return(nil).Times(1)
	m.workspace.EXPECT().CreateAPIKey(gomock.Any(), "ws-seed", "veridian-api-ws-seed").
		Return("sk_test", "veridian-api-ws-seed@ws-seed.notifuse", nil).Times(1)
	m.userRepo.EXPECT().MarkVeridianManaged(ctx, gomock.Any()).Return(nil).Times(1)
	m.planRepo.EXPECT().Upsert(ctx, gomock.AssignableToTypeOf(&domain.VeridianPlan{})).Return(nil).Times(1)
	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, "owner@example.com", "ws-seed").
		Return("magic-code", time.Now().Add(15*time.Minute), nil).Times(1)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantProvisioned, "ws-seed", gomock.Any()).Times(1)

	// === Cœur du test : câbler le seed et vérifier qu'il reçoit owner.ID ===
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	mockTemplateSvc := mocks.NewMockTemplateService(ctrl)
	txSvc, txMocks := buildTxService(t, ctrl, mockTemplateSvc)
	require.NoError(t, ConfigureSeedTemplatesSupport(svc, mockTemplateSvc, txSvc))

	// Le seed va appeler GetTemplateByID puis CreateTemplate. On capture le
	// ctx pour vérifier que UserIDKey == owner.ID (et NON root.ID).
	// Si on régressait vers ctxAsRoot, UserIDKey serait "root-id" → fail.
	var seedCtxUserID string
	mockTemplateSvc.EXPECT().
		GetTemplateByID(gomock.Any(), "ws-seed", SeedInvitationProspectionTemplateID, int64(0)).
		DoAndReturn(func(seedCtx context.Context, _, _ string, _ int64) (*domain.Template, error) {
			if uid, ok := seedCtx.Value(domain.UserIDKey).(string); ok {
				seedCtxUserID = uid
			}
			return nil, errors.New("not found")
		}).Times(1)
	mockTemplateSvc.EXPECT().
		CreateTemplate(gomock.Any(), "ws-seed", gomock.Any()).Return(nil).Times(1)

	// Notification path : auth OK + repo.Get not found + repo.Create OK.
	txMocks.authSvc.EXPECT().
		AuthenticateUserForWorkspace(gomock.Any(), "ws-seed").
		DoAndReturn(func(c context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return c, &domain.User{ID: capturedOwnerID, Type: domain.UserTypeUser},
				&domain.UserWorkspace{UserID: capturedOwnerID, WorkspaceID: "ws-seed", Role: "owner", Permissions: domain.FullPermissions}, nil
		}).AnyTimes()
	txMocks.repo.EXPECT().Get(gomock.Any(), "ws-seed", SeedInvitationProspectionTemplateID).
		Return(nil, errors.New("not found")).Times(1)
	// CreateNotification va re-checker l'existence du template via templateSvc.
	mockTemplateSvc.EXPECT().
		GetTemplateByID(gomock.Any(), "ws-seed", SeedInvitationProspectionTemplateID, int64(0)).
		Return(&domain.Template{ID: SeedInvitationProspectionTemplateID}, nil).Times(1)
	txMocks.repo.EXPECT().Create(gomock.Any(), "ws-seed", gomock.Any()).Return(nil).Times(1)

	resp, err := svc.Provision(ctx, domain.ProvisionInput{
		TenantID:   "ws-seed",
		OwnerEmail: "owner@example.com",
		Plan:       "pro",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)

	// Invariant central : le ctx du seed contient l'ID de l'owner, pas celui
	// du root. Si quelqu'un re-régresse en ctxAsRoot, seedCtxUserID == "root-id".
	require.NotEmpty(t, capturedOwnerID, "owner.ID doit être capturé dans CreateUser")
	assert.Equal(t, capturedOwnerID, seedCtxUserID,
		"le seed doit s'authentifier avec owner.ID (et non root.ID) — sinon AuthenticateUserForWorkspace échoue car root n'est plus membre du workspace post-transferOwnership")
	assert.NotEqual(t, rootUser.ID, seedCtxUserID, "le seed NE doit PAS utiliser root.ID")
}

// === Veridian patch — Freeze member per-user (CONTRAT-HUB §5.21, 2026-05-25) ===

// TestVeridianService_New_FrozenMemberRepoUnconfigured : garde-fou back-compat
// du constructor NewVeridianService. Le nouveau champ frozenMemberRepo doit
// rester nil par defaut — c'est le pattern setter post-construction
// (ConfigureFrozenMemberSupport) qui l'injecte. Si on casse ça, tous les
// tests Provision/Suspend/Resume existants devraient stub un mock repo
// frozen — non maintenable.
//
// Equivalent du TestVeridianService_New_SeedServicesUnconfigured pour le
// freeze repo : meme rationale.
func TestVeridianService_New_FrozenMemberRepoUnconfigured(t *testing.T) {
	svc := NewVeridianService(nil, nil, nil, nil, nil, nil, "free", "root@x", "http://x", "test-hub-secret", logger.NewLogger())
	concrete := svc.(*veridianService)
	assert.Nil(t, concrete.frozenMemberRepo, "frozenMemberRepo doit rester nil sortie constructor (freeze opt-in via ConfigureFrozenMemberSupport)")
}

// === Durcissement 2026-10-04 (audit sécurité, race wipe/recréation) ===
//
// fakeWipeLockFailingRepo embed WorkspaceRepository (nil) et implémente
// UNIQUEMENT VeridianAcquireWorkspaceLock (échec forcé) + un espion sur
// GetWorkspaceUsersWithEmail (le tout premier appel destructeur après le
// verrou dans wipeOneTenant). Prouve que l'étape 0 (acquisition du verrou)
// coupe TOUT le reste quand elle échoue : aucune résolution d'owner,
// aucune suppression de record, aucun DROP.
type fakeWipeLockFailingRepo struct {
	domain.WorkspaceRepository
	lockErr        error
	getUsersCalled bool
}

func (f *fakeWipeLockFailingRepo) VeridianAcquireWorkspaceLock(ctx context.Context, workspaceID string) (func(), error) {
	return nil, f.lockErr
}

func (f *fakeWipeLockFailingRepo) GetWorkspaceUsersWithEmail(ctx context.Context, workspaceID string) ([]*domain.UserWorkspaceWithEmail, error) {
	f.getUsersCalled = true
	return nil, nil
}

func TestWipeOneTenant_LockAcquisitionFails_AbortsBeforeAnyDestructiveOp(t *testing.T) {
	repo := &fakeWipeLockFailingRepo{lockErr: errors.New("system db unreachable")}
	s := &veridianService{workspaceRepo: repo, logger: logger.NewLogger()}

	ctx := context.Background()
	err := s.wipeOneTenant(ctx, ctx, "tst123")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "system db unreachable")
	assert.False(t, repo.getUsersCalled,
		"wipeOneTenant must abort at the lock step — no owner resolution, no record delete, no DROP — when the wipe lock cannot be acquired")
}

// TestWipeOneTenant_LockCapabilityAbsent_ProceedsAsBefore proves a
// workspaceRepo that does NOT implement veridianWorkspaceLocker (e.g. test
// doubles across the existing wipe test suite above, all built on
// *mocks.MockWorkspaceRepository) is unaffected by this hardening: the
// lock step is a no-op and wipeOneTenant proceeds exactly as pre-fix.
func TestWipeOneTenant_LockCapabilityAbsent_ProceedsAsBefore(t *testing.T) {
	svc, m := newVeridianService(t)

	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(gomock.Any(), "tst123").
		Return(nil, errors.New("no members")).AnyTimes()
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tst123").
		Return(errors.New("not found")).AnyTimes()
	m.planRepo.EXPECT().HardDelete(gomock.Any(), "tst123").Return(nil).AnyTimes()
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tst123", gomock.Any()).AnyTimes()

	ctx := context.Background()
	err := svc.wipeOneTenant(ctx, ctx, "tst123")
	require.NoError(t, err, "a repo without the lock capability must behave exactly as before this hardening")
}

// === Veridian patch — co-owner par defaut (2026-10-30) ===
// --- Provision idempotent avec plusieurs owners -----------------------------

func twoOwnersFixture(t *testing.T, m *veridianServiceMocks, ctx context.Context, wsID string, getByIDTimes map[string]int) {
	t.Helper()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).Times(1)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.workspace.EXPECT().GetWorkspace(gomock.Any(), wsID).Return(&domain.Workspace{ID: wsID}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, wsID).Return(&domain.VeridianPlan{
		WorkspaceID: wsID, Plan: "pro", Status: domain.PlanStatusActive,
	}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, wsID).
		Return([]*domain.UserWorkspaceWithEmail{
			{
				UserWorkspace: domain.UserWorkspace{UserID: "client-id", WorkspaceID: wsID, Role: "owner"},
				Email:         "client@x.test", Type: domain.UserTypeUser,
			},
			{
				UserWorkspace: domain.UserWorkspace{UserID: "robert-id", WorkspaceID: wsID, Role: "owner"},
				Email:         testCoOwnerEmail, Type: domain.UserTypeUser,
			},
		}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "client-id").
		Return(&domain.User{ID: "client-id", Email: "client@x.test", Type: domain.UserTypeUser}, nil).Times(getByIDTimes["client-id"])
	m.userRepo.EXPECT().GetUserByID(ctx, "robert-id").
		Return(&domain.User{ID: "robert-id", Email: testCoOwnerEmail, Type: domain.UserTypeUser}, nil).Times(getByIDTimes["robert-id"])
}

func TestVeridianService_Provision_Idempotent_TwoOwners_MatchesFirstOwner(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	twoOwnersFixture(t, m, ctx, "ws-two", map[string]int{"client-id": 1, "robert-id": 0})
	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, "client@x.test", "ws-two").
		Return("code-client", time.Now().Add(15*time.Minute), nil).Times(1)

	resp, err := svc.Provision(ctx, domain.ProvisionInput{TenantID: "ws-two", OwnerEmail: "client@x.test", Plan: "pro"})
	require.NoError(t, err)
	assert.False(t, resp.Created)
	assert.Equal(t, "client-id", resp.OwnerUserID)
	assert.Contains(t, resp.MagicLink, "email=client%40x.test")
	assert.Contains(t, resp.MagicLink, "code=code-client")
}

// Le cas qui cassait : l'email du SECOND owner (ou du premier) ne doit plus
// donner 409. Le magic link reste celui de input.OwnerEmail.
func TestVeridianService_Provision_Idempotent_TwoOwners_MatchesSecondOwner(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	twoOwnersFixture(t, m, ctx, "ws-two", map[string]int{"client-id": 1, "robert-id": 1})
	// Le lien est celui de l'adresse DE L'ESPACE pour cet owner (testCoOwnerEmail), pas de la casse de l'appel.
	m.user.EXPECT().GenerateMagicCodeForVeridian(ctx, testCoOwnerEmail, "ws-two").
		Return("code-robert", time.Now().Add(15*time.Minute), nil).Times(1)

	resp, err := svc.Provision(ctx, domain.ProvisionInput{TenantID: "ws-two", OwnerEmail: "Robert@Veridian.TEST", Plan: "pro"})
	require.NoError(t, err)
	assert.False(t, resp.Created)
	assert.Equal(t, "robert-id", resp.OwnerUserID, "OwnerUserID = celui de l'owner qui correspond")
	assert.Contains(t, resp.MagicLink, "code=code-robert")
	assert.NotEmpty(t, resp.AutoLoginURL)
}

func TestVeridianService_Provision_Idempotent_TwoOwners_NeitherMatches_Returns409(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	twoOwnersFixture(t, m, ctx, "ws-two", map[string]int{"client-id": 1, "robert-id": 1})
	// Aucun GenerateMagicCodeForVeridian attendu.

	resp, err := svc.Provision(ctx, domain.ProvisionInput{TenantID: "ws-two", OwnerEmail: "mallory@x.test", Plan: "pro"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrOwnerMismatch)
	assert.Nil(t, resp)
}

// --- AttachOwner garde le co-owner ------------------------------------------

func attachOwnerBase(m *veridianServiceMocks, ctx context.Context) *domain.User {
	bob := &domain.User{ID: "bob-id", Email: "bob@x.test", Type: domain.UserTypeUser}
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-1").Return(&domain.Workspace{ID: "ws-1"}, nil).Times(1)
	m.user.EXPECT().GetUserByEmail(ctx, "bob@x.test").Return(bob, nil).Times(1)
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "bob-id", "ws-1").Return(&domain.UserWorkspace{
		UserID: "bob-id", WorkspaceID: "ws-1", Role: "member",
	}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").
		Return(&domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}, nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantOwnerChanged, "ws-1", gomock.Any()).Times(1)
	return bob
}

// Le co-owner est listé en premier : l'ancien code l'aurait choisi comme
// currentOwner et démoté. On démote le client à la place ; le co-owner reste
// owner et n'est pas réécrit.
func TestVeridianService_AttachOwner_KeepsDefaultCoOwner_DemotesOtherOwner(t *testing.T) {
	svc, m := newVeridianService(t)
	svc.ConfigureDefaultCoOwner(testCoOwnerEmail)
	ctx := context.Background()
	attachOwnerBase(m, ctx)

	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-1").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "robert-id", WorkspaceID: "ws-1", Role: "owner"}, Email: testCoOwnerEmail, Type: domain.UserTypeUser},
		{UserWorkspace: domain.UserWorkspace{UserID: "client-id", WorkspaceID: "ws-1", Role: "owner"}, Email: "client@x.test", Type: domain.UserTypeUser},
		{UserWorkspace: domain.UserWorkspace{UserID: "bob-id", WorkspaceID: "ws-1", Role: "member"}, Email: "bob@x.test", Type: domain.UserTypeUser},
	}, nil).Times(1)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.workspace.EXPECT().TransferOwnership(gomock.Any(), "ws-1", "bob-id", "client-id").Return(nil).Times(1)

	// ensureDefaultCoOwner : déjà owner → aucune écriture.
	m.user.EXPECT().GetUserByEmail(ctx, testCoOwnerEmail).
		Return(&domain.User{ID: "robert-id", Email: testCoOwnerEmail, Type: domain.UserTypeUser}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "robert-id", "ws-1").
		Return(&domain.UserWorkspace{UserID: "robert-id", WorkspaceID: "ws-1", Role: "owner"}, nil).Times(1)

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-1", OwnerEmail: "bob@x.test", Transfer: true})
	require.NoError(t, err)
	assert.True(t, resp.OwnerTransferred)
}

// Le co-owner est le SEUL owner : le transfert le démote (comportement
// upstream), il est immédiatement repromu owner.
func TestVeridianService_AttachOwner_KeepsDefaultCoOwner_RepromotesIfDemoted(t *testing.T) {
	svc, m := newVeridianService(t)
	svc.ConfigureDefaultCoOwner(testCoOwnerEmail)
	ctx := context.Background()
	attachOwnerBase(m, ctx)

	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-1").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "robert-id", WorkspaceID: "ws-1", Role: "owner"}, Email: testCoOwnerEmail, Type: domain.UserTypeUser},
		{UserWorkspace: domain.UserWorkspace{UserID: "bob-id", WorkspaceID: "ws-1", Role: "member"}, Email: "bob@x.test", Type: domain.UserTypeUser},
	}, nil).Times(1)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.workspace.EXPECT().TransferOwnership(gomock.Any(), "ws-1", "bob-id", "robert-id").Return(nil).Times(1)

	m.user.EXPECT().GetUserByEmail(ctx, testCoOwnerEmail).
		Return(&domain.User{ID: "robert-id", Email: testCoOwnerEmail, Type: domain.UserTypeUser}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetUserWorkspace(ctx, "robert-id", "ws-1").
		Return(&domain.UserWorkspace{UserID: "robert-id", WorkspaceID: "ws-1", Role: "member"}, nil).Times(1)
	m.workspaceRepo.EXPECT().AddUserToWorkspace(ctx, gomock.Any()).
		DoAndReturn(func(_ context.Context, uw *domain.UserWorkspace) error {
			assert.Equal(t, "robert-id", uw.UserID)
			assert.Equal(t, "owner", uw.Role)
			return nil
		}).Times(1)

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-1", OwnerEmail: "bob@x.test", Transfer: true})
	require.NoError(t, err)
	assert.True(t, resp.OwnerTransferred)
}

// Le co-owner n'était PAS owner (simple member) : AttachOwner ne le promeut
// pas (pas de rattrapage implicite d'espaces existants).
func TestVeridianService_AttachOwner_DoesNotPromoteCoOwnerWhoWasNotOwner(t *testing.T) {
	svc, m := newVeridianService(t)
	svc.ConfigureDefaultCoOwner(testCoOwnerEmail)
	ctx := context.Background()
	attachOwnerBase(m, ctx)

	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-1").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "client-id", WorkspaceID: "ws-1", Role: "owner"}, Email: "client@x.test", Type: domain.UserTypeUser},
		{UserWorkspace: domain.UserWorkspace{UserID: "robert-id", WorkspaceID: "ws-1", Role: "member"}, Email: testCoOwnerEmail, Type: domain.UserTypeUser},
		{UserWorkspace: domain.UserWorkspace{UserID: "bob-id", WorkspaceID: "ws-1", Role: "member"}, Email: "bob@x.test", Type: domain.UserTypeUser},
	}, nil).Times(1)
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.workspace.EXPECT().TransferOwnership(gomock.Any(), "ws-1", "bob-id", "client-id").Return(nil).Times(1)
	// Aucun appel co-owner attendu (GetUserByEmail(co-owner), AddUserToWorkspace…).

	resp, err := svc.AttachOwner(ctx, domain.AttachOwnerInput{TenantID: "ws-1", OwnerEmail: "bob@x.test", Transfer: true})
	require.NoError(t, err)
	assert.True(t, resp.OwnerTransferred)
}

// Health avec co-owner par defaut : l'owner rapporte est le client, quel que
// soit l'ordre de la liste (regression E2E hub-contract du 30/10/2026).
func TestVeridianService_Health_ReportsClientOwnerNotCoOwner(t *testing.T) {
	for name, order := range map[string][]string{"co-owner en dernier": {"client", "robert"}, "co-owner en premier": {"robert", "client"}} {
		t.Run(name, func(t *testing.T) {
			svc, m := newVeridianService(t)
			svc.ConfigureDefaultCoOwner(testCoOwnerEmail)
			ctx := context.Background()
			m.workspaceRepo.EXPECT().GetByID(ctx, "ws-h").Return(&domain.Workspace{ID: "ws-h"}, nil).Times(1)
			m.planRepo.EXPECT().Get(ctx, "ws-h").Return(&domain.VeridianPlan{WorkspaceID: "ws-h", Plan: "free", Status: domain.PlanStatusActive}, nil).Times(1)
			rows := map[string]*domain.UserWorkspaceWithEmail{
				"client": {UserWorkspace: domain.UserWorkspace{UserID: "client-id", WorkspaceID: "ws-h", Role: "owner"}, Email: "client@x.test"},
				"robert": {UserWorkspace: domain.UserWorkspace{UserID: "robert-id", WorkspaceID: "ws-h", Role: "owner"}, Email: testCoOwnerEmail},
			}
			m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-h").Return([]*domain.UserWorkspaceWithEmail{
				rows[order[0]], rows[order[1]],
				{UserWorkspace: domain.UserWorkspace{UserID: "key-id", WorkspaceID: "ws-h", Role: "member"}, Email: "key@x.test"},
			}, nil).Times(1)
			m.userRepo.EXPECT().GetUserByID(ctx, "client-id").Return(&domain.User{ID: "client-id", Type: domain.UserTypeUser}, nil).Times(1)
			m.userRepo.EXPECT().GetUserByID(ctx, "robert-id").Return(&domain.User{ID: "robert-id", Type: domain.UserTypeUser}, nil).Times(1)
			m.userRepo.EXPECT().GetUserByID(ctx, "key-id").Return(&domain.User{ID: "key-id", Type: domain.UserTypeAPIKey}, nil).Times(1)

			resp, err := svc.Health(ctx, "ws-h")
			require.NoError(t, err)
			assert.True(t, resp.OwnerAttached)
			assert.Equal(t, "client@x.test", resp.OwnerEmail)
			assert.Equal(t, "client-id", resp.OwnerUserID)
		})
	}
}

// Co-owner seul owner humain : il est rapporte (pas de champ vide).
func TestVeridianService_Health_CoOwnerAloneIsReported(t *testing.T) {
	svc, m := newVeridianService(t)
	svc.ConfigureDefaultCoOwner(testCoOwnerEmail)
	ctx := context.Background()
	m.workspaceRepo.EXPECT().GetByID(ctx, "ws-h").Return(&domain.Workspace{ID: "ws-h"}, nil).Times(1)
	m.planRepo.EXPECT().Get(ctx, "ws-h").Return(&domain.VeridianPlan{WorkspaceID: "ws-h", Plan: "free", Status: domain.PlanStatusActive}, nil).Times(1)
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "ws-h").Return([]*domain.UserWorkspaceWithEmail{
		{UserWorkspace: domain.UserWorkspace{UserID: "robert-id", WorkspaceID: "ws-h", Role: "owner"}, Email: testCoOwnerEmail},
	}, nil).Times(1)
	m.userRepo.EXPECT().GetUserByID(ctx, "robert-id").Return(&domain.User{ID: "robert-id", Type: domain.UserTypeUser}, nil).Times(1)

	resp, err := svc.Health(ctx, "ws-h")
	require.NoError(t, err)
	assert.Equal(t, testCoOwnerEmail, resp.OwnerEmail)
}

// expectHubUserIDMiss : aucun user deja lie, le lookup retombe sur l'email (§3.7).
func expectHubUserIDMiss(m *veridianServiceMocks) {
	m.userRepo.EXPECT().GetUserByHubUserID(gomock.Any(), gomock.Any()).
		Return(nil, &domain.ErrUserNotFound{Message: "not found"}).AnyTimes()
	m.userRepo.EXPECT().BackfillHubUserID(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
}

func TestIssueMagicLinkForHub_BackfillsHubUserIDOnFirstContact(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	user := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(nil, &domain.ErrUserNotFound{Message: "not found"})
	m.userRepo.EXPECT().GetUserByEmail(ctx, "a@x.test").Return(user, nil)
	m.userRepo.EXPECT().BackfillHubUserID(ctx, "u1", hubID).Return(nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, "u1").Return([]*domain.UserWorkspace{{UserID: "u1", WorkspaceID: "ws", UpdatedAt: time.Now()}}, nil)

	_, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test", EmailProven: true})
	require.NoError(t, err)
}

// Sans attestation du Hub, le repli par email connecte mais n'ecrit aucun lien :
// gomock echoue si BackfillHubUserID est appele.
func TestIssueMagicLinkForHub_UnprovenEmail_LogsInWithoutBinding(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	user := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(nil, &domain.ErrUserNotFound{Message: "not found"})
	m.userRepo.EXPECT().GetUserByEmail(ctx, "a@x.test").Return(user, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, "u1").Return([]*domain.UserWorkspace{{UserID: "u1", WorkspaceID: "ws", UpdatedAt: time.Now()}}, nil)

	_, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test"})
	require.NoError(t, err)
}

// Compte local deja lie a un AUTRE hub_user_id : refus, aucun lien emis.
func TestIssueMagicLinkForHub_EmailBoundToOtherHubID_Refused(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	other := "99999999-2222-3333-4444-555555555555"
	user := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser, HubUserID: &other}

	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(nil, &domain.ErrUserNotFound{Message: "not found"}).Times(2)
	m.userRepo.EXPECT().GetUserByEmail(ctx, "a@x.test").Return(user, nil).Times(2)
	// Ni workspaces ni backfill : gomock echoue si on va plus loin.

	for _, proven := range []bool{false, true} {
		resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test", EmailProven: proven})
		require.ErrorIs(t, err, ErrHubUserIDConflict)
		assert.Nil(t, resp)
	}
}

// Course : le lien est pose entre la lecture et l'ecriture, le repo refuse.
func TestIssueMagicLinkForHub_BackfillMismatch_Refused(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	user := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser}

	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(nil, &domain.ErrUserNotFound{Message: "not found"})
	m.userRepo.EXPECT().GetUserByEmail(ctx, "a@x.test").Return(user, nil)
	m.userRepo.EXPECT().BackfillHubUserID(ctx, "u1", hubID).Return(domain.ErrHubUserIDMismatch)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test", EmailProven: true})
	require.ErrorIs(t, err, ErrHubUserIDConflict)
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_ResolvesByHubUserIDWhenEmailChanged(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	bound := &domain.User{ID: "u1", Email: "ancien@x.test", Type: domain.UserTypeUser, HubUserID: &hubID}

	// Aucun appel a GetUserByEmail : gomock echoue si le code retombe sur l'email.
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(bound, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, "u1").Return([]*domain.UserWorkspace{{UserID: "u1", WorkspaceID: "ws", UpdatedAt: time.Now()}}, nil)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "nouveau@x.test"})
	require.NoError(t, err)
	payload, perr := decodeAutoLoginPayload(t, resp.MagicLinkURL)
	require.NoError(t, perr)
	assert.Equal(t, "ancien@x.test", payload.Email, "la session se retrouve par l'email LOCAL")
}

func TestIssueMagicLinkForHub_HubLookupError_Propagated(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(nil, errors.New("db down"))

	_, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test"})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrUserNotInApp, "une panne n'est pas un user absent")
}

func TestBindHubUserID_SkipsWithoutID(t *testing.T) {
	svc, _ := newVeridianService(t)
	// Aucun EXPECT : gomock echoue si le repo est appele.
	svc.bindHubUserID(context.Background(), "u1", "", "test")
	svc.bindHubUserID(context.Background(), "", "x", "test")
}

func TestHubUserIDFromProvision(t *testing.T) {
	assert.Equal(t, "", hubUserIDFromProvision(domain.ProvisionInput{}))
	assert.Equal(t, "abc", hubUserIDFromProvision(domain.ProvisionInput{Metadata: &domain.ProvisionMetadata{HubUserID: " abc "}}))
}

func provisionBindInput(proven bool) domain.ProvisionInput {
	return domain.ProvisionInput{
		TenantID: "t1", OwnerEmail: "a@x.test", EmailProven: proven,
		Metadata: &domain.ProvisionMetadata{HubUserID: "11111111-2222-3333-4444-555555555555"},
	}
}

// Compte existant trouve par email, Hub sans attestation : aucun lien (gomock echoue sur un appel).
func TestBindProvisionOwner_ExistingUnproven_NoLink(t *testing.T) {
	svc, _ := newVeridianService(t)
	svc.bindProvisionOwner(context.Background(), "u1", false, provisionBindInput(false), "provision")
}

func TestBindProvisionOwner_ExistingProven_Links(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.userRepo.EXPECT().BackfillHubUserID(ctx, "u1", "11111111-2222-3333-4444-555555555555").Return(nil)
	svc.bindProvisionOwner(ctx, "u1", false, provisionBindInput(true), "provision")
}

// Owner cree par provision : rien a detourner, lien pose meme sans attestation.
func TestBindProvisionOwner_CreatedUnproven_Links(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.userRepo.EXPECT().BackfillHubUserID(ctx, "u1", "11111111-2222-3333-4444-555555555555").Return(nil)
	svc.bindProvisionOwner(ctx, "u1", true, provisionBindInput(false), "provision")
}

// Compte supprime cote Hub (users.hub_deleted_at) : aucun lien de connexion, comme un compte absent.
func TestIssueMagicLinkForHub_AccountDeletedAtHub_NoLink(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	bound := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser, HubUserID: &hubID}
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(bound, nil)
	// Ni GetUserWorkspaces ni lien : gomock echoue sinon.
	svc.ConfigureAccountGate(func(_ context.Context, userID string) (bool, error) {
		assert.Equal(t, "u1", userID)
		return true, nil
	})
	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test"})
	assert.ErrorIs(t, err, ErrUserNotInApp)
	assert.Nil(t, resp)
}

func TestIssueMagicLinkForHub_AccountGateError_FailsClosed(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	bound := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser, HubUserID: &hubID}
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(bound, nil)
	svc.ConfigureAccountGate(func(context.Context, string) (bool, error) { return false, errors.New("db down") })
	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test"})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrUserNotInApp)
	assert.Nil(t, resp)
}

// next (page demandee avant le rebond) suit le lien de connexion, mais seulement s'il est sur l'origine de l'app.
func TestIssueMagicLinkForHub_NextOnlyOnAppOrigin(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	hubID := "11111111-2222-3333-4444-555555555555"
	bound := &domain.User{ID: "u1", Email: "a@x.test", Type: domain.UserTypeUser, HubUserID: &hubID}
	m.userRepo.EXPECT().GetUserByHubUserID(ctx, hubID).Return(bound, nil).Times(2)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, "u1").Return([]*domain.UserWorkspace{{UserID: "u1", WorkspaceID: "ws", UpdatedAt: time.Now()}}, nil).Times(2)

	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test",
		Next: "https://notifuse.app.veridian.site/console/workspace/ws/contacts?a=1"})
	require.NoError(t, err)
	assert.Contains(t, resp.MagicLinkURL, "&next=%2Fconsole%2Fworkspace%2Fws%2Fcontacts%3Fa%3D1")

	resp, err = svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{HubUserID: hubID, Email: "a@x.test",
		Next: "https://evil.example/console/workspace/ws"})
	require.NoError(t, err)
	assert.NotContains(t, resp.MagicLinkURL, "next=", "une autre origine ne suit jamais le lien")
}

// Un CreateWorkspace qui echoue (ex. "too many clients" entre la base et son schema) declenche le
// nettoyage de la base laissee sans record (07/11/2026: 5 bases sans table). Sans ce nettoyage,
// GetByID n'est jamais interroge et la base reste orpheline.
func TestVeridianService_Provision_CreateWorkspaceFails_CleansLeftoverDB(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}

	m.workspace.EXPECT().GetWorkspace(gomock.Any(), "ws-fail").Return(nil, errors.New("not found")).AnyTimes()
	m.planRepo.EXPECT().Get(ctx, "ws-fail").Return(nil, sql.ErrNoRows).AnyTimes()
	m.user.EXPECT().GetUserByEmail(ctx, "owner@example.com").Return(nil, &domain.ErrUserNotFound{Message: "not found"}).AnyTimes()
	m.userRepo.EXPECT().CreateUser(ctx, gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.workspace.EXPECT().CreateWorkspace(gomock.Any(), "ws-fail", gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
		"UTC", gomock.Any(), "en", gomock.Any()).Return(nil, errors.New("failed to create workspace database: too many clients")).Times(1)

	// Le nettoyage verifie qu'aucun record n'existe avant de toucher a la base.
	m.workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws-fail").Return(nil, &domain.ErrWorkspaceNotFound{WorkspaceID: "ws-fail"}).Times(1)

	resp, err := svc.Provision(ctx, domain.ProvisionInput{TenantID: "ws-fail", OwnerEmail: "owner@example.com", Plan: "free"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create workspace")
	assert.Nil(t, resp)
}

// Un wipe retire aussi le compte local du proprietaire de test quand il n'a plus aucun workspace
// (07/11/2026: 79 comptes locaux sans workspace laisses par les batteries). Le co-owner par defaut et le
// membre encore rattache a un autre workspace restent.
func TestVeridianService_WipeTestTenants_PrunesOrphanedOwner(t *testing.T) {
	svc, m := newVeridianService(t)
	svc.defaultCoOwnerEmail = "robert@veridian.site"
	ctx := context.Background()

	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().GetUserByID(gomock.Any(), gomock.Any()).Return(&domain.User{ID: "x", Type: domain.UserTypeUser}, nil).AnyTimes()

	owner := &domain.UserWorkspaceWithEmail{UserWorkspace: domain.UserWorkspace{UserID: "u-owner", WorkspaceID: "tstprune", Role: "owner"}, Email: "e2e-sso-z-a@veridian.site", Type: domain.UserTypeUser}
	coOwner := &domain.UserWorkspaceWithEmail{UserWorkspace: domain.UserWorkspace{UserID: "u-co", WorkspaceID: "tstprune", Role: "member"}, Email: "robert@veridian.site", Type: domain.UserTypeUser}
	m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, "tstprune").
		Return([]*domain.UserWorkspaceWithEmail{owner, coOwner}, nil).Times(1)
	m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), "tstprune").Return(nil).Times(1)
	m.planRepo.EXPECT().HardDelete(ctx, "tstprune").Return(nil).Times(1)
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, "tstprune", gomock.Any()).AnyTimes()

	// Le proprietaire n'a plus aucun workspace: compte et sessions partent. Le co-owner: jamais lu ni supprime.
	m.workspaceRepo.EXPECT().GetUserWorkspaces(gomock.Any(), "u-owner").Return(nil, nil).Times(1)
	m.userRepo.EXPECT().DeleteAllSessionsByUserID(gomock.Any(), "u-owner").Return(nil).Times(1)
	m.userRepo.EXPECT().Delete(gomock.Any(), "u-owner").Return(nil).Times(1)

	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"tstprune"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tstprune"}, resp.Wiped)
}

// fakeTrialStore : stocke en memoire, pour prouver ce que UpdatePlan ecrit et ce que la decouverte rend.
type fakeTrialStore struct {
	set     map[string]domain.TenantTrial
	setErr  error
	getErr  error
	setCall int
}

func (f *fakeTrialStore) SetTrial(_ context.Context, ws, status string, endsAt *time.Time) error {
	f.setCall++
	if f.setErr != nil {
		return f.setErr
	}
	if f.set == nil {
		f.set = map[string]domain.TenantTrial{}
	}
	f.set[ws] = domain.TenantTrial{Status: status, EndsAt: endsAt}
	return nil
}

func (f *fakeTrialStore) GetTrials(_ context.Context, ids []string) (map[string]domain.TenantTrial, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	out := map[string]domain.TenantTrial{}
	for _, id := range ids {
		if t, ok := f.set[id]; ok {
			out[id] = t
		}
	}
	return out, nil
}

func expectUpdatePlanOK(m *veridianServiceMocks, ws string, source domain.PlanSource) {
	m.planRepo.EXPECT().Get(gomock.Any(), ws).Return(&domain.VeridianPlan{WorkspaceID: ws, Plan: "free", PlanSource: source}, nil).Times(1)
	m.planRepo.EXPECT().UpdatePlan(gomock.Any(), ws, "pro", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantPlanChanged, ws, gomock.Any()).AnyTimes()
}

// Le statut d'essai du Hub est STOCKE avec le plan (CONTRAT-BILLING v2 §3).
func TestUpdatePlan_StockeLeStatutDEssai(t *testing.T) {
	svc, m := newVeridianService(t)
	store := &fakeTrialStore{}
	svc.ConfigureTrialStore(store)
	expectUpdatePlanOK(m, "ws-trial", "")

	ends := "2026-11-20T10:00:00Z"
	_, err := svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{
		TenantID: "ws-trial", Plan: "pro", TrialStatus: "trial_active", TrialEndsAt: &ends,
	})
	require.NoError(t, err)
	got := store.set["ws-trial"]
	assert.Equal(t, "trial_active", got.Status)
	require.NotNil(t, got.EndsAt)
	assert.Equal(t, "2026-11-20T10:00:00Z", got.EndsAt.Format(time.RFC3339))
}

// Un plan sans statut d'essai (Hub ancien) n'ecrit rien : le statut deja stocke reste.
func TestUpdatePlan_SansStatutDEssai_NEcritRien(t *testing.T) {
	svc, m := newVeridianService(t)
	store := &fakeTrialStore{}
	svc.ConfigureTrialStore(store)
	expectUpdatePlanOK(m, "ws-old", "")
	_, err := svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{TenantID: "ws-old", Plan: "pro"})
	require.NoError(t, err)
	assert.Equal(t, 0, store.setCall)
}

// Un statut hors enum ou une date illisible est refuse, rien n'est ecrit.
func TestUpdatePlan_StatutOuDateInvalide_Refuse(t *testing.T) {
	svc, m := newVeridianService(t)
	store := &fakeTrialStore{}
	svc.ConfigureTrialStore(store)
	m.planRepo.EXPECT().Get(gomock.Any(), gomock.Any()).Return(&domain.VeridianPlan{}, nil).AnyTimes()

	_, err := svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{TenantID: "w", Plan: "pro", TrialStatus: "gratuit"})
	require.Error(t, err)
	bad := "demain"
	_, err = svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{TenantID: "w", Plan: "pro", TrialStatus: "trial_active", TrialEndsAt: &bad})
	require.Error(t, err)
	assert.Equal(t, 0, store.setCall)
}

// Plan offert (immune): le plan reste protege (409), mais le statut d'essai, lui, est enregistre.
func TestUpdatePlan_PlanImmune_StockeQuandMemeLeStatut(t *testing.T) {
	svc, m := newVeridianService(t)
	store := &fakeTrialStore{}
	svc.ConfigureTrialStore(store)
	m.planRepo.EXPECT().Get(gomock.Any(), "ws-gift").Return(&domain.VeridianPlan{WorkspaceID: "ws-gift", Plan: "pro", PlanSource: domain.PlanSourceLifetimePartner}, nil).Times(1)

	_, err := svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{
		TenantID: "ws-gift", Plan: "free", PlanSource: domain.PlanSourceDowngradeAuto, TrialStatus: "expired",
	})
	assert.ErrorIs(t, err, ErrPlanImmune)
	assert.Equal(t, "expired", store.set["ws-gift"].Status)
}

type fakeHubTenantStore struct {
	got map[string]string
	err error
}

func (f *fakeHubTenantStore) SetHubTenant(_ context.Context, ws, hub string) error {
	if f.err != nil {
		return f.err
	}
	if f.got == nil {
		f.got = map[string]string{}
	}
	f.got[ws] = hub
	return nil
}

func (f *fakeHubTenantStore) HubTenantOf(_ context.Context, ws string) (string, error) {
	return f.got[ws], nil
}

// La découverte by-email et admin/tenants rendent le lien par espace (null sans lien) ; un store non câblé rend null, jamais une erreur.
func TestVeridianService_HubTenantOf_PourLesLectures(t *testing.T) {
	svc, _ := newVeridianService(t)
	assert.Nil(t, svc.hubTenantOf(context.Background(), "ws"), "store non câblé")
	svc.ConfigureHubTenantStore(&fakeHubTenantStore{got: map[string]string{"ws": "t-1"}})
	require.NotNil(t, svc.hubTenantOf(context.Background(), "ws"))
	assert.Equal(t, "t-1", *svc.hubTenantOf(context.Background(), "ws"))
	assert.Nil(t, svc.hubTenantOf(context.Background(), "autre"))
}

// 26/11 01:08Z : le ménage de la CI (préfixe « e2e ») a supprimé l'espace d'essai du CRM, relié au Hub, en plein essai. Un espace
// relié n'est jamais emporté par un préfixe ; nommé dans tenant_ids, il part comme avant.
func TestVeridianService_WipeTestTenants_PrefixeEpargneLesEspacesReliesAuHub(t *testing.T) {
	svc, m := newVeridianService(t)
	svc.ConfigureHubTenantStore(&fakeHubTenantStore{got: map[string]string{"e2ecrm": "3108142a"}})
	ctx := context.Background()
	rootUser := &domain.User{ID: "root-id", Email: "root@veridian.site", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), "root@veridian.site").Return(rootUser, nil).AnyTimes()
	m.userRepo.EXPECT().CreateSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.userRepo.EXPECT().DeleteSession(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	m.emitter.EXPECT().Emit(gomock.Any(), domain.EventTenantDeleted, gomock.Any(), gomock.Any()).AnyTimes()
	wipes := func(ws string) {
		m.workspaceRepo.EXPECT().GetWorkspaceUsersWithEmail(ctx, ws).Return([]*domain.UserWorkspaceWithEmail{}, nil).Times(1)
		m.workspace.EXPECT().DeleteWorkspace(gomock.Any(), ws).Return(nil).Times(1)
		m.planRepo.EXPECT().HardDelete(ctx, ws).Return(nil).Times(1)
	}

	m.planRepo.EXPECT().ListByPrefix(ctx, "e2e").Return([]string{"e2ecrm", "e2eresidu"}, nil)
	wipes("e2eresidu")
	resp, err := svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{Prefix: "e2e"})
	require.NoError(t, err)
	assert.Equal(t, []string{"e2eresidu"}, resp.Wiped)
	assert.Equal(t, []string{"e2ecrm"}, resp.HubLinked)
	assert.Contains(t, resp.Skipped, "e2ecrm")

	wipes("e2ecrm")
	resp, err = svc.WipeTestTenants(ctx, domain.WipeTestTenantsInput{TenantIDs: []string{"e2ecrm"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"e2ecrm"}, resp.Wiped, "nommé, il part")
	assert.Empty(t, resp.HubLinked)
}

// L'id de tenant du Hub (V73) est appris par update-plan, pour que le MCP relie son claim tenant_id au workspace.
func TestUpdatePlan_ApprendLIdDeTenantDuHub(t *testing.T) {
	svc, m := newVeridianService(t)
	store := &fakeHubTenantStore{}
	svc.ConfigureHubTenantStore(store)
	expectUpdatePlanOK(m, "ws-hub", "")
	_, err := svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{TenantID: "ws-hub", Plan: "pro", HubTenantID: "359b76d5-aaaa"})
	require.NoError(t, err)
	assert.Equal(t, "359b76d5-aaaa", store.got["ws-hub"])

	expectUpdatePlanOK(m, "ws-hub", "")
	_, err = svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{TenantID: "ws-hub", Plan: "pro", HubTenantID: "x;drop"})
	assert.Error(t, err, "id invalide refuse")
}

// Un lien qui contredit celui en place n'est pas écrit, mais un changement de plan (payé) ne se bloque pas pour autant : le plan
// s'applique et le conflit revient dans la réponse. Une autre panne du stockage, elle, reste une erreur.
func TestUpdatePlan_ConflitDeLien_PlanAppliqueConflitRendu(t *testing.T) {
	svc, m := newVeridianService(t)
	conflict := &domain.HubTenantConflict{WorkspaceID: "ws-hub", HubTenantID: "t-neuf", LinkedTenant: "t-ancien"}
	svc.ConfigureHubTenantStore(&fakeHubTenantStore{err: conflict})
	expectUpdatePlanOK(m, "ws-hub", "")
	resp, err := svc.UpdatePlan(context.Background(), domain.UpdatePlanInput{TenantID: "ws-hub", Plan: "pro", HubTenantID: "t-neuf"})
	require.NoError(t, err)
	assert.Equal(t, "pro", resp.Plan)
	assert.Same(t, conflict, resp.HubTenantConflict)

	svc2, m2 := newVeridianService(t)
	svc2.ConfigureHubTenantStore(&fakeHubTenantStore{err: errors.New("base coupée")})
	m2.planRepo.EXPECT().Get(gomock.Any(), "ws-hub").Return(&domain.VeridianPlan{WorkspaceID: "ws-hub", Plan: "free"}, nil)
	_, err = svc2.UpdatePlan(context.Background(), domain.UpdatePlanInput{TenantID: "ws-hub", Plan: "pro", HubTenantID: "t-neuf"})
	assert.ErrorContains(t, err, "store hub tenant id")
}

// Le cablage (veridian_wiring.go) passe par cette interface : si la methode changeait de forme, la coupure des acces de boite (fiche 91)
// disparaitrait sans bruit. Non cablee, remove-member ne compte rien et ne dit jamais zero.
func TestConfigureMailAccess_WiringShapeAndAbsence(t *testing.T) {
	svc, _ := newVeridianService(t)
	var asWired domain.VeridianService = svc
	cut, ok := asWired.(interface{ ConfigureMailAccess(MailAccessCutter) })
	require.True(t, ok)
	resp := &domain.RemoveMemberResponse{TenantID: "ws", AppUserID: "u"}
	svc.cutMailAccesses(context.Background(), resp)
	assert.Nil(t, resp.ClosedMailAccesses)
	assert.Nil(t, resp.ActiveMailAccesses)
	cut.ConfigureMailAccess(&mailAccessDouble{closed: 1})
	svc.cutMailAccesses(context.Background(), resp)
	require.NotNil(t, resp.ClosedMailAccesses)
	assert.Equal(t, 1, *resp.ClosedMailAccesses)
}

// Ce que le cablage branche vraiment : la garde des acces de boite remplit le contrat (une signature qui change casse la compilation ici, pas
// en silence dans l'assertion de type de veridian_wiring.go).
func TestConfigureMailAccess_GuardIsTheCutter(t *testing.T) {
	var cutter MailAccessCutter = &boxaccess.Guard{}
	svc, _ := newVeridianService(t)
	svc.ConfigureMailAccess(cutter)
	assert.Same(t, cutter, svc.mailAccess)
}

// === Mon IA (VER-203, CONTRAT-HUB §5.24, fiche 99) : le fil suit le sort de l'organisation et du membre ===

type iaFilsDouble struct {
	espaces []string
	membres []string
	n       int
	err     error
}

func (d *iaFilsDouble) DeleteWorkspace(_ context.Context, ws string) (int, error) {
	d.espaces = append(d.espaces, ws)
	return d.n, d.err
}

func (d *iaFilsDouble) DeleteMember(_ context.Context, ws, user string) (int, error) {
	d.membres = append(d.membres, ws+"/"+user)
	return d.n, d.err
}

// Le câblage (veridian_wiring.go) passe par cette interface : si la méthode changeait de forme, les fils ne seraient plus supprimés, sans bruit.
func TestConfigureIAFils_FormeDuCablage(t *testing.T) {
	svc, _ := newVeridianService(t)
	var asWired domain.VeridianService = svc
	c, ok := asWired.(interface{ ConfigureIAFils(IAFilsCleaner) })
	require.True(t, ok)
	d := &iaFilsDouble{}
	c.ConfigureIAFils(d)
	assert.Same(t, d, svc.iaFils)
}

func TestSoftDelete_SupprimeLesFilsDeLOrganisation(t *testing.T) {
	ctx := context.Background()
	svc, m := newVeridianService(t)
	d := &iaFilsDouble{n: 3}
	svc.ConfigureIAFils(d)
	m.planRepo.EXPECT().SoftDelete(ctx, "ws-1", "").Return(nil)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantSoftDeleted, "ws-1", gomock.Any())
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantDeleted, "ws-1", gomock.Any())
	_, err := svc.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws-1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ws-1"}, d.espaces)
}

func TestSoftDelete_EchecDeLaPlanche_SupprimeRien_EtUneSuppressionEnPanneNeBloquePas(t *testing.T) {
	ctx := context.Background()
	svc, m := newVeridianService(t)
	d := &iaFilsDouble{}
	svc.ConfigureIAFils(d)
	m.planRepo.EXPECT().SoftDelete(ctx, "ws-1", "").Return(errors.New("base"))
	_, err := svc.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws-1"})
	require.Error(t, err)
	assert.Empty(t, d.espaces, "l'organisation n'est pas supprimée : ses fils restent")

	svc2, m2 := newVeridianService(t)
	svc2.ConfigureIAFils(&iaFilsDouble{err: errors.New("base coupée")})
	m2.planRepo.EXPECT().SoftDelete(ctx, "ws-1", "").Return(nil)
	m2.emitter.EXPECT().Emit(ctx, gomock.Any(), "ws-1", gomock.Any()).Times(2)
	_, err = svc2.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws-1"})
	require.NoError(t, err, "un échec de suppression des fils ne défait jamais la suppression de l'organisation")
}

func TestSoftDelete_SansCablage_Fonctionne(t *testing.T) {
	ctx := context.Background()
	svc, m := newVeridianService(t)
	m.planRepo.EXPECT().SoftDelete(ctx, "ws-1", "").Return(nil)
	m.emitter.EXPECT().Emit(ctx, gomock.Any(), "ws-1", gomock.Any()).Times(2)
	_, err := svc.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws-1"})
	require.NoError(t, err)
}

// Emprunt (§6bis.8.3) : le lien émis porte la fin d'emprunt, signée ; une entrée sans emprunt n'en porte pas.
func TestIssueMagicLinkForHub_EmpruntBorneLeLien(t *testing.T) {
	svc, m := newVeridianService(t)
	expectHubUserIDMiss(m)
	ctx := context.Background()
	user := &domain.User{ID: "u-c", Email: "c@x.test", Type: domain.UserTypeUser}
	m.userRepo.EXPECT().GetUserByEmail(ctx, "c@x.test").Return(user, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(ctx, "u-c").Return([]*domain.UserWorkspace{
		{UserID: "u-c", WorkspaceID: "ws-c", Role: "owner", UpdatedAt: time.Now()},
	}, nil)

	fin := time.Now().Add(30 * time.Minute)
	resp, err := svc.IssueMagicLinkForHub(ctx, domain.IssueMagicLinkInput{
		HubUserID: "hub-c", Email: "c@x.test", Emprunt: &domain.AutoLoginEmprunt{Until: fin, ID: "j1", Par: "adm"},
	})
	require.NoError(t, err)
	tok := resp.MagicLinkURL[strings.Index(resp.MagicLinkURL, "token=")+6:]
	p, err := domain.VerifyAutoLoginToken(tok, svc.hubSecret)
	require.NoError(t, err)
	assert.Equal(t, fin.UnixMilli(), p.SessionUntil)
	assert.Equal(t, "j1", p.EmpruntID)
}

// Un espace en suppression douce n'est plus rendu au Hub (fiche 114). 22/12/2026 : ant.jacquet et guilhem.jacquet1,
// retirés par le Hub le 29/11, ressortaient encore dans son relevé (tenant_extra_app, workspaces:2).
func TestLookupByEmail_EspaceSupprimeNonRendu(t *testing.T) {
	svc, m := newVeridianService(t)

	email := "ant@example.com"
	userID := "user-ant"
	m.userRepo.EXPECT().GetUserByEmail(gomock.Any(), email).Return(&domain.User{ID: userID, Email: email, Type: domain.UserTypeUser}, nil)
	m.workspaceRepo.EXPECT().GetUserWorkspaces(gomock.Any(), userID).Return([]*domain.UserWorkspace{
		{UserID: userID, WorkspaceID: "ws-retire", Role: "owner"},
		{UserID: userID, WorkspaceID: "ws-plomberie", Role: "admin"},
	}, nil)
	supprime := time.Date(2026, 11, 29, 19, 12, 4, 0, time.UTC)
	m.planRepo.EXPECT().Get(gomock.Any(), "ws-retire").Return(&domain.VeridianPlan{WorkspaceID: "ws-retire", Plan: "free", DeletedAt: &supprime}, nil)
	m.planRepo.EXPECT().Get(gomock.Any(), "ws-plomberie").Return(&domain.VeridianPlan{WorkspaceID: "ws-plomberie", Plan: "free"}, nil)
	m.workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws-plomberie").Return(&domain.Workspace{ID: "ws-plomberie", Name: "La Maison de la Plomberie"}, nil)

	resp, err := svc.LookupByEmail(context.Background(), email)
	require.NoError(t, err)
	assert.True(t, resp.Found, "la personne existe toujours ici")
	require.Len(t, resp.Workspaces, 1, "l'espace supprimé ne doit plus être rendu")
	assert.Equal(t, "ws-plomberie", resp.Workspaces[0].WorkspaceID)
	assert.Equal(t, "admin", resp.Workspaces[0].Role)
}

// Une suppression venue du Hub garde son message : ni origine, ni personne.
func TestVeridianService_SoftDelete_FromHub_HasNoOrigin(t *testing.T) {
	svc, m := newVeridianService(t)
	ctx := context.Background()
	m.planRepo.EXPECT().SoftDelete(ctx, "ws1", "").Return(nil)
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantSoftDeleted, "ws1", gomock.Any()).Do(func(_ context.Context, _ domain.VeridianEvent, _ string, d map[string]interface{}) {
		require.NotContains(t, d, "origin")
		require.NotContains(t, d, "hub_user_id")
	})
	m.emitter.EXPECT().Emit(ctx, domain.EventTenantDeleted, "ws1", gomock.Any())
	_, err := svc.SoftDelete(ctx, domain.SoftDeleteInput{TenantID: "ws1"})
	require.NoError(t, err)
}

// L'attestation du Hub est gardée pour l'adresse qu'il a présentée ; sans attestation, rien ne s'écrit.
func TestNoterAdresse_SeulementCeQueLeHubAtteste(t *testing.T) {
	db, sm, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	svc, _ := newVeridianService(t)
	ctx := context.Background()
	require.False(t, svc.noterAdresse(ctx, "u", "a@societe.example", true), "effacement non configuré : sans effet")
	svc.effacement = &effacement.Registre{DB: db}
	sm.ExpectExec("veridian_adresse_prouvee").WillReturnResult(sqlmock.NewResult(0, 1))
	require.False(t, svc.noterAdresse(ctx, "u", "a@societe.example", false), "le Hub n'atteste pas : rien ne s'écrit")
	require.True(t, svc.noterAdresse(ctx, "u", "a@societe.example", true))
	sm.ExpectExec("veridian_adresse_prouvee").WillReturnError(errors.New("base muette"))
	require.False(t, svc.noterAdresse(ctx, "u", "a@societe.example", true), "un échec se journalise et ne bloque pas la naissance de l'espace")
	require.NoError(t, sm.ExpectationsWereMet())
}
