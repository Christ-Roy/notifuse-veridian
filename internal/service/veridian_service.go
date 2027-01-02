package service

// === Veridian patch ===
// VeridianService implemente les operations Hub-driven : provisioning,
// suspension, reprise, soft-delete, lecture de status, generation de magic
// link cross-app, hard wipe (test/admin).
//
// Le Hub appelle ces operations via les endpoints /api/tenants/* proteges
// par middleware HMAC (voir veridian_hmac.go). Le service coordonne :
//   - WorkspaceServiceInterface (CRUD workspace, transfer ownership)
//   - WorkspaceRepository       (lecture members sans check auth — utilise
//                                par WipeTestTenants pour resoudre l'owner
//                                a partir d'un workspace owner-natif)
//   - UserServiceInterface       (signin pour magic code, lookup user)
//   - UserRepository             (creation user owner si absent, sessions
//                                  pour bypass des guards d'auth)
//   - VeridianPlanRepository     (persistance plan + status + quota)
//   - WebhookEmitter             (events tenant.* pousses vers le Hub)
//
// Sessions virtuelles (ctxAsRoot / ctxAsUser) :
//
//	Plusieurs ops upstream (CreateWorkspace, AddUserToWorkspace, CreateAPIKey,
//	TransferOwnership, RemoveUserFromWorkspace, DeleteWorkspace) exigent un
//	user authentifie + permissions specifiques (root, owner, member). Le Hub
//	signe HMAC mais n'a pas de session humaine. On contourne en creant des
//	sessions courtes (rootSessionTTL=5min) :
//	  - ctxAsRoot   : session pour ROOT_EMAIL — utilise pour creer un
//	                  workspace fraichement (root devient owner par defaut
//	                  via CreateWorkspace), AddUserToWorkspace, CreateAPIKey,
//	                  TransferOwnership.
//	  - ctxAsUser   : session pour un user arbitraire (utilise pour le
//	                  tenant user owner apres TransferOwnership : appel
//	                  RemoveUserFromWorkspace pour virer root, et
//	                  DeleteWorkspace dans WipeTestTenants).
//	Sessions nettoyees via cleanupSession(sessionID) en defer.
//
// Owner-natif : depuis le commit f43ce239, chaque tenant Veridian-managed a
// un seul owner (le tenant user) — root est retire post-CreateWorkspace via
// TransferOwnership + RemoveUserFromWorkspace. Voir transferOwnershipToTenant.
//
// Voir veridian-platform/notifuse/README.md.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/adresseprouvee"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/google/uuid"
)

// rootSessionTTL est la duree de vie d'une session root virtuelle creee
// pour bypasser les guards d'auth pendant un appel Veridian. Court pour
// limiter le risque si une operation crashe avant cleanup.
const rootSessionTTL = 5 * time.Minute

// veridianPurgeDelay est la duree apres laquelle un tenant soft-deleted
// est purge definitivement par cron. Pendant cette fenetre, toute tentative
// de re-provisioning du meme tenant_id est rejetee (ErrTenantSoftDeleted)
// pour eviter qu'un re-signup accidentel n'herite des donnees du precedent
// owner. Decision produit Veridian — voir veridian-platform/notifuse/README.md.
const veridianPurgeDelay = 30 * 24 * time.Hour

// === Veridian patch ===
// ErrTenantSoftDeleted est retourne par Provision si le tenant_id correspond
// a une ligne veridian_plan avec deleted_at != NULL. Le handler doit mapper
// ce sentinel vers HTTP 409 Conflict.
var ErrTenantSoftDeleted = errors.New("tenant is soft-deleted, awaiting purge — re-provisioning blocked")

// === Veridian patch ===
// ErrOwnerMismatch est retourne par Provision quand un workspace existe deja
// pour le tenant_id donne mais que l'owner humain enregistre dans
// user_workspaces (role=owner, type=user) a un email different de
// input.OwnerEmail. Le handler doit mapper ce sentinel vers HTTP 409 Conflict.
//
// Pourquoi : contrat §5.1 exige "Conflit owner : si tenant_id existe avec un
// owner_email different → 409 Conflict, jamais d'ecrasement silencieux".
// Sans ce check, un attaquant connaissant un tenant_id pourrait re-provisionner
// avec son propre email et recevoir un magic_link valide vers le workspace
// (apres regeneration du magic_link cote idempotent, cf. ticket Hub
// 2026-05-18-confirm-provision-idempotence).
var ErrOwnerMismatch = errors.New("workspace exists with different owner")

// === Veridian patch ===
// ErrPlanImmune est retourne par UpdatePlan quand le plan existant a un
// plan_source immunise (lifetime_site_vitrine, lifetime_partner, internal,
// manual) et que l'appelant Hub essaie de le passer en plan_source=stripe.
// Protection contre les downgrades automatiques venant des webhooks Stripe :
// un cron Stripe ne doit jamais ecraser un plan offert a la main.
//
// Le handler mappe ce sentinel vers HTTP 409 Conflict + code plan_locked
// (CONTRAT-HUB sec. 3.3 + sec. 5.10).
//
// Note : on autorise les transitions inverses (stripe → lifetime_*) et les
// transitions entre sources immunes (lifetime_* → manual, etc.) — c'est
// uniquement la collision "automation Stripe ecrase un plan offert" qu'on
// bloque.
var ErrPlanImmune = errors.New("plan is immune to automatic downgrades (lifetime/manual/internal)")

// === Veridian patch ===
// ErrPurgeNotEligible est retourne par Purge quand la condition
// purge_eligible_at < NOW n'est pas remplie (soit tenant pas soft-deleted,
// soit fenetre 30j pas encore ecoulee). Le handler mappe ce sentinel vers
// HTTP 409 Conflict + code purge_not_eligible. CONTRAT-HUB sec. 5.8.
var ErrPurgeNotEligible = errors.New("tenant not yet eligible for purge")

// === Veridian patch — Couche 4 Bounce OAuth Hub (CONTRAT-HUB §6bis.8.3) ===
// ErrUserNotInApp est retourne par IssueMagicLinkForHub quand l'user existe
// cote Hub mais n'a aucun workspace dans cette app Notifuse. Le handler mappe
// ce sentinel vers HTTP 400 + {"error": "user_not_in_app", "hint": "..."}.
// Le Hub redirige alors vers /dashboard?app=notifuse&hint=signup. PAS
// d'auto-creation cote app (anti-pattern §6bis.2).
var ErrUserNotInApp = errors.New("user has no workspace in this app")

// ErrHubUserIDConflict : le compte local trouve par email est deja lie a un autre
// hub_user_id. Refus 400, aucun lien emis (CONTRAT-HUB 3.7, jamais reecrire un lien).
var ErrHubUserIDConflict = errors.New("local account is bound to a different hub_user_id")

// veridianService est l'implementation par defaut de domain.VeridianService.
type veridianService struct {
	workspaceService domain.WorkspaceServiceInterface
	workspaceRepo    domain.WorkspaceRepository // === Veridian patch === acces direct sans check auth (utilise par WipeTestTenants pour resoudre l'owner d'un workspace post-feature owner-natif, ou root n'est plus member)
	userService      domain.UserServiceInterface
	userRepo         domain.UserRepository
	planRepo         domain.VeridianPlanRepository
	emitter          domain.WebhookEmitter
	defaultPlan      string
	rootEmail        string
	apiEndpoint      string
	hubSecret        string // === Veridian patch === pour signer les auto_login_url
	logger           logger.Logger
	// === Veridian patch — Lot K (2026-05-21) ===
	// apiKeyGraceRepo est OPTIONNEL : si nil, RotateAPIKey retourne
	// ErrAPIKeyGraceRepoNotConfigured. Injecté post-construction via
	// ConfigureAPIKeyGraceSupport (cf. veridian_rotate_transfer_service.go).
	apiKeyGraceRepo domain.VeridianAPIKeyGraceRepository

	// === Veridian patch — Freeze member per-user (2026-05-25) ===
	// frozenMemberRepo est OPTIONNEL : si nil, FreezeMember/UnfreezeMember
	// retournent ErrFrozenMemberRepoNotConfigured. Injecté post-construction
	// via ConfigureFrozenMemberSupport (cf. veridian_freeze_service.go).
	frozenMemberRepo domain.VeridianFrozenMemberRepository

	// === Veridian patch — 2026-05-23 ===
	// templateService + transactionalNotificationService sont OPTIONNELS :
	// si nil, le seed du template invitation-prospection au Provision() est
	// silencieusement skippé (best-effort, jamais bloquant). Injectés
	// post-construction via ConfigureSeedTemplatesSupport
	// (cf. veridian_seed_templates.go).
	templateService                  domain.TemplateService
	transactionalNotificationService *TransactionalNotificationService

	// === Veridian patch — 2026-06-18 — DROP FORCE de rattrapage ===
	// dbPrefix est le préfixe des bases workspace (config.Database.Prefix, ex
	// "notifuse" → bases "notifuse_ws_<id>"). Injecté post-construction via
	// ConfigureWorkspaceDBCleanup. S'il est non vide, wipeOneTenant DROP la base
	// physique avec FORCE en rattrapage après DeleteWorkspace (couvre la race du
	// DROP upstream sans FORCE + le cas record-absent/base-restante). Vide =
	// rattrapage désactivé (non-régression : comportement upstream seul).
	dbPrefix string

	// effacement : effacement immédiat demandé par le Hub (fiche 139). nil : la route refuse, et l'effacement garde ses anciennes traces.
	effacement *effacement.Registre

	// === Veridian patch — 2026-10-30 — co-owner par defaut ===
	// defaultCoOwnerEmail : email du user (Robert) qui doit etre owner de chaque
	// espace. Injecte via ConfigureDefaultCoOwner (veridian_co_owner.go). Vide =
	// fonctionnalite desactivee.
	defaultCoOwnerEmail string
	// trialStore : statut d'essai du Hub (V72), stocke et rendu, jamais applique. Nil = non cable.
	trialStore domain.TrialStore
	// hubTenantStore : id de tenant du Hub (V73), pour le MCP. Nil = non cable.
	hubTenantStore domain.HubTenantStore
	// accountGate : vrai si le Hub a supprime ce compte (users.hub_deleted_at, V71). Nil = pas de garde.
	accountGate func(ctx context.Context, userID string) (deleted bool, err error)
	// freeAddress : un compte supprime au Hub rend son adresse a la nouvelle personne (fiche 89). Nil = l'adresse reste prise.
	freeAddress func(ctx context.Context, hubUserID, email string) error
	// birthDefaults : reglages d'un espace neuf (veridian_birth.go).
	birthDefaults func(ctx context.Context, workspaceID string) error
	// mailAccess : acces de boite (IMAP, SMTP), coupes au retrait de leur auteur (fiche 91). Nil = non cable.
	mailAccess MailAccessCutter
	// iaFils : fils de « Mon IA » rangés dans l'app, supprimes avec leur organisation ou leur membre (fiche 99). Nil = non cable.
	iaFils IAFilsCleaner
}

// IAFilsCleaner supprime les fils de « Mon IA » (CONTRAT-HUB §5.24 : un fil suit le sort de l'organisation et du membre).
type IAFilsCleaner interface {
	DeleteWorkspace(ctx context.Context, workspaceID string) (int, error)
	DeleteMember(ctx context.Context, workspaceID, hubUserID string) (int, error)
}

// ConfigureIAFils branche la suppression des fils de « Mon IA ». Cablage : veridian_wiring.go.
func (s *veridianService) ConfigureIAFils(c IAFilsCleaner) {
	s.iaFils = c
}

// deleteIAFilsOfWorkspace : l'organisation est supprimee, ses fils partent. Un echec est journalise, jamais bloquant : la porte des fils relit
// l'espace (supprime = 404), la donnee n'est plus servie meme si la ligne reste jusqu'a la purge (cascade).
func (s *veridianService) deleteIAFilsOfWorkspace(ctx context.Context, workspaceID string) {
	if s.iaFils == nil {
		return
	}
	n, err := s.iaFils.DeleteWorkspace(ctx, workspaceID)
	s.logIAFils(workspaceID, "", n, err)
}

// deleteIAFilsOfMember : le membre est retire (ou deja absent : rejoue), ses fils dans cet espace partent.
func (s *veridianService) deleteIAFilsOfMember(ctx context.Context, workspaceID, hubUserID string) {
	if s.iaFils == nil || hubUserID == "" {
		return
	}
	hubUserID = strings.ToLower(strings.TrimSpace(hubUserID))
	n, err := s.iaFils.DeleteMember(ctx, workspaceID, hubUserID)
	s.logIAFils(workspaceID, hubUserID, n, err)
}

func (s *veridianService) logIAFils(workspaceID, hubUserID string, n int, err error) {
	if s.logger == nil {
		return
	}
	l := s.logger.WithFields(map[string]interface{}{"tenant_id": workspaceID, "hub_user_id": hubUserID, "deleted": n})
	if err != nil {
		l.WithField("error", err.Error()).Warn("veridian: fils de Mon IA non supprimes")
		return
	}
	if n > 0 {
		l.Info("veridian: fils de Mon IA supprimes")
	}
}

// NewVeridianService construit un VeridianService.
// rootEmail doit correspondre a config.RootEmail (le user root cote Notifuse).
// apiEndpoint est l'URL publique de Notifuse (ex https://notifuse.app.veridian.site)
// utilisee pour construire l'URL de magic link.
func NewVeridianService(
	workspaceService domain.WorkspaceServiceInterface,
	workspaceRepo domain.WorkspaceRepository,
	userService domain.UserServiceInterface,
	userRepo domain.UserRepository,
	planRepo domain.VeridianPlanRepository,
	emitter domain.WebhookEmitter,
	defaultPlan string,
	rootEmail string,
	apiEndpoint string,
	hubSecret string,
	log logger.Logger,
) domain.VeridianService {
	if defaultPlan == "" {
		defaultPlan = "free"
	}
	return &veridianService{
		workspaceService: workspaceService,
		workspaceRepo:    workspaceRepo,
		userService:      userService,
		userRepo:         userRepo,
		planRepo:         planRepo,
		emitter:          emitter,
		defaultPlan:      defaultPlan,
		rootEmail:        rootEmail,
		apiEndpoint:      apiEndpoint,
		hubSecret:        hubSecret,
		logger:           log,
	}
}

// ctxAsRoot cree une session courte pour le user root et retourne un ctx
// portant les claims (UserIDKey, UserTypeKey, SessionIDKey) attendus par
// AuthService.AuthenticateUserFromContext. La session ID retournee doit
// etre passee a cleanupSession en defer pour supprimer la session.
//
// Conserve pour compat : etait utilise avant la factorisation ctxAsUser.
// Returns (ctx, sessionID, rootUserID, error) — rootUserID utile aux callers
// qui veulent transferer l'ownership a un autre user (TransferOwnership exige
// l'ID du current owner, qui est root pour les workspaces qu'on cree nous-memes).
func (s *veridianService) ctxAsRoot(ctx context.Context) (context.Context, string, string, error) {
	if s.rootEmail == "" {
		return ctx, "", "", errors.New("veridian: ROOT_EMAIL not configured")
	}
	rootUser, err := s.userRepo.GetUserByEmail(ctx, s.rootEmail)
	if err != nil {
		return ctx, "", "", fmt.Errorf("veridian: get root user (%s): %w", s.rootEmail, err)
	}
	newCtx, sessionID, err := s.ctxAsUser(ctx, rootUser.ID)
	return newCtx, sessionID, rootUser.ID, err
}

// ctxAsUser cree une session courte pour un user arbitraire (root ou tenant
// owner) et retourne un ctx pre-rempli avec les claims requis par
// AuthService.AuthenticateUserFromContext + AuthenticateUserForWorkspace.
// Le ctx contient SystemCallKey pour bypass les guards Veridian-managed dans
// les services internes (notamment WorkspaceService.CreateWorkspace).
//
// La session ID retournee doit etre passee a cleanupSession en defer pour
// supprimer la session apres usage.
func (s *veridianService) ctxAsUser(ctx context.Context, userID string) (context.Context, string, error) {
	session := &domain.Session{
		ID:        uuid.New().String(),
		UserID:    userID,
		ExpiresAt: time.Now().UTC().Add(rootSessionTTL),
		CreatedAt: time.Now().UTC(),
	}
	// Session interne : marquee avant sa creation, la garde des comptes supprimes (accountgate) la laisse passer.
	if err := s.userRepo.CreateSession(context.WithValue(ctx, domain.SystemCallKey, true), session); err != nil {
		return ctx, "", fmt.Errorf("veridian: create user session for %s: %w", userID, err)
	}

	userCtx := context.WithValue(ctx, domain.UserIDKey, userID)
	userCtx = context.WithValue(userCtx, domain.UserTypeKey, string(domain.UserTypeUser))
	userCtx = context.WithValue(userCtx, domain.SessionIDKey, session.ID)
	// === Veridian patch ===
	// Mark this as a system-internal call so guards in WorkspaceService
	// (block interactive workspace creation in Veridian-managed mode) skip
	// us. Only legitimate HTTP callers — which never have this key — are
	// refused.
	userCtx = context.WithValue(userCtx, domain.SystemCallKey, true)
	return userCtx, session.ID, nil
}

func (s *veridianService) cleanupSession(ctx context.Context, sessionID string) {
	if sessionID == "" {
		return
	}
	if err := s.userRepo.DeleteSession(ctx, sessionID); err != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"session_id": sessionID,
			"error":      err.Error(),
		}).Warn("veridian: failed to delete session")
	}
}

// Provision cree (ou reutilise) le workspace, l'owner, l'API key et le plan
// veridian pour un nouveau tenant. Idempotent : si le tenant existe deja
// (workspace + plan presents), retourne {created: false} avec les valeurs
// existantes (sans regenerer l'API key — le caller doit garder la
// premiere). Si le workspace existe mais pas le plan, on cree le plan
// uniquement (cas de migration manuelle).
func (s *veridianService) Provision(ctx context.Context, input domain.ProvisionInput) (*domain.ProvisionResponse, error) {
	if input.TenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	if input.OwnerEmail == "" {
		return nil, errors.New("owner_email required")
	}

	// Provision enchaine plusieurs operations idempotentes individuellement,
	// mais le workflow complet est un check-then-create. Sans verrou partage,
	// deux allocations peuvent toutes deux observer l'absence du tenant puis
	// se heurter sur l'user, la base workspace ou l'API key. Le verrou est pris avant le
	// premier lookup et toute erreur d'acquisition est retournee au caller.
	releaseProvisionLock, err := s.acquireProvisionLock(ctx, input.TenantID)
	if err != nil {
		return nil, err
	}
	defer releaseProvisionLock()

	plan := strings.TrimSpace(input.Plan)
	if plan == "" {
		plan = s.defaultPlan
	}

	// === Veridian patch === Refus delete → re-provision tant que pas purge.
	// Si veridian_plan.deleted_at != NULL, on rejette avec ErrTenantSoftDeleted
	// (mappe en 409 Conflict cote handler). Decision produit : eviter qu'un
	// re-signup accidentel n'herite des donnees du precedent owner.
	existingPlan, planErr := s.planRepo.Get(ctx, input.TenantID)
	if planErr == nil && existingPlan != nil && existingPlan.DeletedAt != nil {
		purgeAt := existingPlan.DeletedAt.Add(veridianPurgeDelay)
		return nil, fmt.Errorf("%w (deleted_at=%s, purge_at=%s)",
			ErrTenantSoftDeleted,
			existingPlan.DeletedAt.Format(time.RFC3339),
			purgeAt.Format(time.RFC3339))
	}

	// Idempotence : si workspace + plan existent deja, on retourne les
	// valeurs existantes sans re-provisionner. L'API key et le magic link
	// ne sont PAS regeneres ici (le Hub doit avoir conserve la premiere).
	// === Veridian patch === GetWorkspace upstream check les permissions du
	// caller — il faut donc utiliser un ctx root pour le lookup d'idempotence,
	// sinon on retourne nil et on retombe sur create workspace -> already exists.
	idempCtx, idempSessionID, _, idempErr := s.ctxAsRoot(ctx)
	var existingWorkspace *domain.Workspace
	if idempErr == nil {
		existingWorkspace, _ = s.workspaceService.GetWorkspace(idempCtx, input.TenantID)
		s.cleanupSession(ctx, idempSessionID)
	}
	if existingWorkspace != nil && planErr == nil && existingPlan != nil {
		// === Veridian patch === Cas idempotent (contrat §5.1) :
		//   - owner reel != input.OwnerEmail → ErrOwnerMismatch (mappe 409)
		//     pour eviter qu'un appel re-provision genere un magic_link valide
		//     vers un workspace que le caller ne controle pas.
		//   - owner reel == input.OwnerEmail → response idempotente avec
		//     magic_link + auto_login_url FRAIS (TTL 15 min). APIKey vide :
		//     le Hub a conserve la premiere lors de la creation.
		members, listErr := s.workspaceRepo.GetWorkspaceUsersWithEmail(ctx, input.TenantID)
		if listErr != nil {
			return nil, fmt.Errorf("idempotent: list workspace members: %w", listErr)
		}
		// === Veridian patch 2026-10-30 === Un espace peut avoir PLUSIEURS owners
		// humains (co-owner par defaut, cf. veridian_co_owner.go). Le controle
		// accepte input.OwnerEmail s'il correspond a N'IMPORTE QUEL owner humain ;
		// ownerUserID est alors celui de l'owner qui correspond. Sans
		// correspondance mais avec au moins un owner humain → ErrOwnerMismatch.
		var ownerEmailReal, ownerUserID string
		ownerMatched := false
		for _, m := range members {
			if m == nil || m.Role != "owner" {
				continue
			}
			// Filtrer api_key (Type via lookupUserType : api_key user a aussi
			// role=owner sur certains workspaces pre-feature owner-natif).
			ownerUser, _ := s.userRepo.GetUserByID(ctx, m.UserID)
			if ownerUser == nil || ownerUser.Type != domain.UserTypeUser {
				continue
			}
			if ownerEmailReal == "" {
				// Premier owner humain : sert a savoir qu'il y en a un.
				ownerEmailReal = m.Email
				ownerUserID = m.UserID
			}
			if hubOwnerMatches(&domain.User{Email: m.Email, HubUserID: ownerUser.HubUserID}, hubUserIDFromProvision(input), input.OwnerEmail) {
				ownerEmailReal = m.Email
				ownerUserID = m.UserID
				ownerMatched = true
				break
			}
		}
		// Si aucun owner humain identifie (cas legacy : 9 tenants prod repares
		// via attach-owner ou workspaces pre-Provision), on ne peut pas
		// trancher → on tombe sur le chemin "creation complete" qui
		// reattachera proprement le user input via Add+Transfer.
		if ownerEmailReal != "" {
			if !ownerMatched {
				return nil, ErrOwnerMismatch
			}
			s.bindProvisionOwner(ctx, ownerUserID, false, input, "provision_idempotent")
			s.noterAdresse(ctx, ownerUserID, input.OwnerEmail, input.EmailProven)
			input.OwnerEmail = ownerEmailReal // son adresse d'ici : celle du Hub a pu changer
			// Owner match : regenerer magic_link + auto_login_url frais.
			magicLink, _, mlErr := s.buildMagicLink(ctx, input.TenantID, input.OwnerEmail)
			if mlErr != nil && s.logger != nil {
				s.logger.WithFields(map[string]interface{}{
					"tenant_id": input.TenantID,
					"email":     input.OwnerEmail,
					"error":     mlErr.Error(),
				}).Warn("veridian: failed to build magic link in idempotent return")
			}
			autoLoginURL, _, autoErr := domain.BuildAutoLoginURL(s.apiEndpoint, s.hubSecret, input.TenantID, input.OwnerEmail)
			if autoErr != nil && s.logger != nil {
				s.logger.WithFields(map[string]interface{}{
					"tenant_id": input.TenantID,
					"email":     input.OwnerEmail,
					"error":     autoErr.Error(),
				}).Warn("veridian: failed to build auto-login url in idempotent return")
			}
			return &domain.ProvisionResponse{
				WorkspaceID:  input.TenantID,
				OwnerUserID:  ownerUserID,
				APIKey:       "",
				APIKeyEmail:  "",
				MagicLink:    magicLink,
				AutoLoginURL: autoLoginURL,
				Plan:         existingPlan.Plan,
				Created:      false,
			}, nil
		}
		// Fallthrough : pas d'owner humain identifie → on continue sur le
		// chemin nominal (create workspace est skip si existant, et le user
		// input sera attache via AddUserToWorkspace + TransferOwnership).
	}

	// 1. S'assurer que l'owner user existe.
	presentee := input.OwnerEmail // celle que le Hub atteste ; notre fiche peut en porter une autre
	if err := s.freeDeletedAddress(ctx, hubUserIDFromProvision(input), input.OwnerEmail, input.EmailProven); err != nil {
		return nil, err
	}
	owner, err := s.hubOwner(ctx, hubUserIDFromProvision(input), input.OwnerEmail)
	if err != nil {
		return nil, err
	}
	if owner != nil {
		input.OwnerEmail = owner.Email
	}
	ownerCreated := false
	if owner == nil {
		ownerCreated = true
		owner = veridianNewPerson(input.OwnerEmail, nil)
		if err := s.userRepo.CreateUser(ctx, owner); err != nil {
			return nil, fmt.Errorf("create owner user: %w", err)
		}
	}

	// 2. Bypass d'auth : injection ctx root.
	rootCtx, rootSessionID, rootUserID, err := s.ctxAsRoot(ctx)
	if err != nil {
		return nil, err
	}
	defer s.cleanupSession(ctx, rootSessionID)

	// 3. Creer le workspace si absent.
	workspaceName := input.WorkspaceName
	if workspaceName == "" {
		workspaceName = input.TenantID
	}
	if existingWorkspace == nil {
		// Une base qui existait deja (orpheline, donnees possibles) n'est jamais nettoyee par erreur.
		dbExistedBefore := s.workspaceDBStillExists(ctx, input.TenantID)
		_, err := s.workspaceService.CreateWorkspace(
			rootCtx,
			input.TenantID,
			workspaceName,
			"",
			"",
			"",
			"UTC",
			domain.FileManagerSettings{},
			"en",
			[]string{"en"},
		)
		if err != nil {
			s.cleanupFailedProvisionDB(ctx, input.TenantID, dbExistedBefore)
			return nil, fmt.Errorf("create workspace: %w", err)
		}
		s.applyBirthDefaults(ctx, input.TenantID)
	}

	// === Veridian patch ===
	// 4. Ajouter le tenant user comme member du workspace. C'est une etape
	// intermediaire pour TransferOwnership (step 6), qui exige que newOwner
	// soit deja membre. role=owner direct etait l'ancien comportement, mais
	// laissait root co-owner en parallele.
	addErr := s.workspaceService.AddUserToWorkspace(
		rootCtx,
		input.TenantID,
		owner.ID,
		"member",
		domain.FullPermissions,
	)
	if addErr != nil && !strings.Contains(addErr.Error(), "already") {
		return nil, fmt.Errorf("add tenant user as member: %w", addErr)
	}

	// 5. Creer une API key tenant AVANT de retirer root (step 6). CreateAPIKey
	// upstream exige que le caller soit member/owner du workspace — root l'est
	// encore a ce stade. Prefix unique par tenant pour eviter les collisions
	// "user already exists" (Notifuse derive un email du prefix).
	apiKeyPrefix := s.freeProvisionAPIKeyPrefix(ctx, input.TenantID, "veridian-api-"+input.TenantID)
	apiKeyToken, apiKeyEmail, err := s.workspaceService.CreateAPIKey(rootCtx, input.TenantID, apiKeyPrefix)
	if err != nil {
		return nil, fmt.Errorf("create api key: %w", err)
	}

	// 5b. === Veridian patch === Verrouiller le user api_key fraichement cree
	// contre la suppression UI (Team Settings). Sans ce flag, le client peut
	// supprimer ce user via Team -> Remove member -> magic-link Hub casse
	// silencieux. Idempotent (re-provision OK). Non-fatal : si l'UPDATE foire
	// (race, DB momentanement KO), on log mais on continue le provisioning —
	// la detection cote Hub via /health api_key_valid prendra le relais.
	if markErr := s.userRepo.MarkVeridianManaged(ctx, apiKeyEmail); markErr != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"tenant_id": input.TenantID,
			"api_email": apiKeyEmail,
			"error":     markErr.Error(),
		}).Warn("veridian: failed to mark api_key user as veridian_managed (non-fatal)")
	}

	// 6. Owner natif : transferer l'ownership a `owner.ID` puis retirer root
	// du workspace, pour que le tenant user soit owner unique. Voir
	// transferOwnershipToTenant pour les details. Best-effort : si la
	// sequence echoue (re-provision idempotent, etc.), on log mais on ne
	// bloque pas le provisioning car l'API key est deja cree.
	s.transferOwnershipToTenant(ctx, rootCtx, input.TenantID, owner.ID, rootUserID)

	// 6b. === Veridian patch 2026-10-30 === Co-owner par defaut (Robert) :
	// rattache en role=owner apres le transfert (sinon TransferOwnership ou la
	// suppression de root pourraient le gener). Best-effort, jamais bloquant.
	// No-op si VERIDIAN_DEFAULT_CO_OWNER_EMAIL est vide.
	s.ensureDefaultCoOwner(ctx, input.TenantID)

	// 7. Inserer / mettre a jour la ligne veridian_plan.
	// Quota : si input.Quotas.MonthlyEmails est fourni par le Hub, c'est la
	// source de verite (CONTRAT-HUB sec. 5.17). Sinon fallback hardcoded
	// domain.QuotaForPlan(plan) pour back-compat des appels Hub legacy.
	monthlyEmailQuota := domain.QuotaForPlan(plan)
	if input.Quotas != nil && input.Quotas.MonthlyEmails != nil {
		monthlyEmailQuota = *input.Quotas.MonthlyEmails
	}
	now := time.Now().UTC()
	planRow := &domain.VeridianPlan{
		WorkspaceID:         input.TenantID,
		Plan:                plan,
		PlanSource:          input.PlanSource, // peut etre "" — repo COALESCE default 'stripe'
		Status:              domain.PlanStatusActive,
		MonthlyEmailQuota:   monthlyEmailQuota,
		EmailsSentThisMonth: 0,
		LastResetAt:         now,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := s.planRepo.Upsert(ctx, planRow); err != nil {
		return nil, fmt.Errorf("upsert veridian_plan: %w", err)
	}

	s.bindProvisionOwner(ctx, owner.ID, ownerCreated, input, "provision")
	s.noterAdresse(ctx, owner.ID, presentee, input.EmailProven)

	// 8. Generer un magic link signin (fallback : saisie code) + auto-login
	// URL self-contained (preferred : bouton "Open Notifuse" Hub sans saisie).
	magicLink, _, err := s.buildMagicLink(ctx, input.TenantID, input.OwnerEmail)
	if err != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"tenant_id": input.TenantID,
			"email":     input.OwnerEmail,
			"error":     err.Error(),
		}).Warn("veridian: failed to build magic link during provision")
	}

	autoLoginURL, _, autoErr := domain.BuildAutoLoginURL(s.apiEndpoint, s.hubSecret, input.TenantID, input.OwnerEmail)
	if autoErr != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"tenant_id": input.TenantID,
			"email":     input.OwnerEmail,
			"error":     autoErr.Error(),
		}).Warn("veridian: failed to build auto-login url (HUB_API_SECRET missing?)")
	}

	// 9. Notifier le Hub via webhook (best-effort).
	if s.emitter != nil {
		s.emitter.Emit(ctx, domain.EventTenantProvisioned, input.TenantID, map[string]interface{}{
			"plan":          plan,
			"owner_user_id": owner.ID,
			"owner_email":   input.OwnerEmail,
		})
	}

	// 10. Marquer le sync Hub réussi (best-effort, ne bloque pas le provisioning).
	s.touchHubSync(ctx, input.TenantID)

	// 11. === Veridian patch 2026-05-23 === Seed du template transactionnel
	// invitation-prospection (cf. veridian_seed_templates.go). Best-effort,
	// idempotent, jamais bloquant. Skip silencieux si services non câblés.
	//
	// Passe owner.ID (et non root) car post-étape 6 (transferOwnershipToTenant)
	// root N'EST PLUS membre du workspace : ctxAsRoot ferait planter
	// AuthenticateUserForWorkspace côté TemplateService / TransactionalNotificationService.
	// L'owner du tenant est l'unique membre du workspace à ce stade.
	// Bug runtime découvert 2026-05-23 (tests/e2e-veridian/specs/seed-templates.spec.ts).
	s.seedInvitationProspectionTemplate(ctx, input.TenantID, owner.ID)

	return &domain.ProvisionResponse{
		WorkspaceID:  input.TenantID,
		OwnerUserID:  owner.ID,
		APIKey:       apiKeyToken,
		APIKeyEmail:  apiKeyEmail,
		MagicLink:    magicLink,
		AutoLoginURL: autoLoginURL,
		Plan:         plan,
		Created:      true,
	}, nil
}

// transferOwnershipToTenant rend le tenant user owner unique du workspace
// en composant 2 fonctions natives upstream :
//
//	a) TransferOwnership(workspaceID, tenantUserID, rootUserID) — promote le
//	   tenant user en owner et demote root en member, atomiquement.
//	b) RemoveUserFromWorkspace(rootUserID) depuis ctx tenant user, qui est
//	   maintenant owner et donc autorise a retirer root.
//
// Resultat final dans user_workspaces : 1 seul row pour ce workspace
// (tenant user, role=owner). Root n'est plus co-owner — referme le trou
// de securite documente dans todo/apps/notifuse/TODO.md.
//
// Best-effort : si TransferOwnership echoue (re-provision idempotent ou le
// tenant user est deja owner), on log mais on ne propage pas l'erreur, car
// le provisioning est deja state-changing (workspace cree, API key emise).
// Si Remove echoue, idem : root reste member non-owner, c'est l'etat
// upstream classique sans la garantie owner-natif renforcee.
//
// Pre-conditions : le tenant user (owner.ID) doit etre member du workspace
// (cf. step 4 de Provision : AddUserToWorkspace role=member).
func (s *veridianService) transferOwnershipToTenant(ctx, rootCtx context.Context, workspaceID, tenantUserID, rootUserID string) {
	if tenantUserID == rootUserID {
		// Cas degenere : provisionner Notifuse pour le user root lui-meme.
		// Pas de transfer a faire.
		return
	}

	if err := s.workspaceService.TransferOwnership(rootCtx, workspaceID, tenantUserID, rootUserID); err != nil {
		// Tolerant : si tenant user est deja owner (re-provision idempotent),
		// TransferOwnership echoue car newOwner doit etre member. C'est OK.
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"workspace_id": workspaceID,
				"new_owner":    tenantUserID,
				"error":        err.Error(),
			}).Warn("veridian: TransferOwnership skipped (likely re-provision idempotent)")
		}
		return
	}

	// Transfer reussi : tenant user est owner, root est member.
	// On retire root via un ctx tenant user authentifie (root n'est plus
	// owner et ne peut plus appeler RemoveUserFromWorkspace).
	tenantCtx, tenantSessionID, sessErr := s.ctxAsUser(ctx, tenantUserID)
	if sessErr != nil {
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"workspace_id": workspaceID,
				"error":        sessErr.Error(),
			}).Warn("veridian: failed to create tenant session for root removal")
		}
		return
	}
	defer s.cleanupSession(ctx, tenantSessionID)

	if err := s.workspaceService.RemoveUserFromWorkspace(tenantCtx, workspaceID, rootUserID); err != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": workspaceID,
			"root_id":      rootUserID,
			"error":        err.Error(),
		}).Warn("veridian: failed to remove root from workspace (non-fatal)")
	}
}

// UpdatePlan change le plan d'un tenant existant. Recalcule le quota
// mensuel a partir du PlanQuotas. Renvoie un UpdatePlanResponse avec audit
// trail previous_plan (CONTRAT-HUB sec. 5.2).
//
// Immunite plan offert (CONTRAT-HUB sec. 3.3) : si le plan_source existant
// est immune (lifetime_*, internal, manual) et que l'appelant essaie de le
// passer en plan_source=stripe (downgrade Stripe webhook), on refuse avec
// ErrPlanImmune. Le handler mappe vers 409 plan_locked.
//
// PlanSource vide dans input = "garder l'existant" (cf. repo COALESCE) — ce
// n'est PAS interprete comme une demande stripe.
func (s *veridianService) UpdatePlan(ctx context.Context, input domain.UpdatePlanInput) (*domain.UpdatePlanResponse, error) {
	if input.TenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	if input.Plan == "" {
		return nil, errors.New("plan required")
	}
	// === CONTRAT-BILLING v2 §3.3 — enum plan_source (v2 + legacy v1) ===
	// IsValidPlanSourceV2 accepte les 4 valeurs v2 + les valeurs legacy.
	// Le handler valide aussi en amont — ce check est une défense en
	// profondeur pour les callers qui invoqueraient le service directement.
	if !domain.IsValidPlanSourceV2(input.PlanSource) {
		return nil, fmt.Errorf("invalid plan_source %q", input.PlanSource)
	}

	// Read current state for previous_plan + immunity check.
	existing, err := s.planRepo.Get(ctx, input.TenantID)
	if err != nil {
		return nil, err // sql.ErrNoRows propage tel quel (handler mappe → 404)
	}

	// === CONTRAT-BILLING v2 §3 — statut d'essai du Hub (08/11/2026) ===
	// STOCKE tel quel et rendu dans la decouverte ; aucune lecture seule n'est appliquee. Ecrit AVANT la garde
	// d'immunite : un plan offert reste protege (409), mais le statut d'essai, une information, est enregistre.
	if input.TrialStatus != "" {
		if !domain.IsValidTrialStatus(input.TrialStatus) {
			return nil, fmt.Errorf("invalid trial_status %q", input.TrialStatus)
		}
		endsAt, perr := domain.ParseTrialEndsAt(input.TrialEndsAt)
		if perr != nil {
			return nil, fmt.Errorf("invalid trial_ends_at: %w", perr)
		}
		if s.trialStore != nil {
			if err := s.trialStore.SetTrial(ctx, input.TenantID, input.TrialStatus, endsAt); err != nil {
				return nil, fmt.Errorf("store trial status: %w", err)
			}
		} else if s.logger != nil {
			s.logger.WithField("tenant_id", input.TenantID).Warn("veridian: trial_status recu mais le stockage d'essai n'est pas cable")
		}
	}

	// hub_tenant_id (V73) : une information, ecrite comme le statut d'essai, avant la garde d'immunite.
	// Un lien qui contredit celui en place n'est pas ecrit, mais ne bloque pas le plan : il est rendu dans la reponse.
	var linkConflict *domain.HubTenantConflict
	if input.HubTenantID != "" {
		if !domain.IsValidHubTenantID(input.HubTenantID) {
			return nil, fmt.Errorf("invalid hub_tenant_id")
		}
		if s.hubTenantStore != nil {
			if err := s.hubTenantStore.SetHubTenant(ctx, input.TenantID, input.HubTenantID); errors.As(err, &linkConflict) {
				if s.logger != nil {
					s.logger.WithField("tenant_id", input.TenantID).WithField("hub_tenant_id", input.HubTenantID).
						WithField("linked_hub_tenant_id", linkConflict.LinkedTenant).WithField("linked_tenant_id", linkConflict.LinkedWorkspace).
						Error("veridian: update-plan, hub_tenant_id refuse (conflit de lien), plan applique quand meme")
				}
			} else if err != nil {
				return nil, fmt.Errorf("store hub tenant id: %w", err)
			}
		}
	}

	// === CONTRAT-BILLING v2 §3.4.4 — immunité plan offert ===
	// Garde-fou : un plan_source immune (grant_manual + valeurs legacy
	// équivalentes : manual, lifetime_*, internal) ne peut PAS être écrasé
	// par une source auto :
	//   - stripe          (subscription Stripe payante)
	//   - stripe_trial    (activation trial state machine)
	//   - downgrade_auto  (sub Stripe expirée / trial expiré)
	//
	// Seul un `update-plan` plan_source=grant_manual (ou valeur legacy
	// équivalente) peut écraser un plan offert — un admin Hub a toujours
	// le dernier mot.
	if domain.IsImmuneV2(existing.PlanSource) && domain.IsAutoDowngradeSource(input.PlanSource) {
		return nil, ErrPlanImmune
	}

	// Quota override §5.17 : si le Hub envoie input.Quotas.MonthlyEmails,
	// utiliser cette valeur. Sinon fallback hardcoded QuotaForPlan(plan).
	quota := domain.QuotaForPlan(input.Plan)
	if input.Quotas != nil && input.Quotas.MonthlyEmails != nil {
		quota = *input.Quotas.MonthlyEmails
	}
	if err := s.planRepo.UpdatePlan(ctx, input.TenantID, input.Plan, quota, input.PlanSource); err != nil {
		return nil, err
	}

	// Compute effective plan_source apres ecriture : si input vide, on a
	// preserve l'existant (cf. repo COALESCE), sinon c'est input.PlanSource.
	effectiveSource := existing.PlanSource
	if input.PlanSource != "" {
		effectiveSource = input.PlanSource
	}

	if s.emitter != nil {
		s.emitter.Emit(ctx, domain.EventTenantPlanChanged, input.TenantID, map[string]interface{}{
			"plan":          input.Plan,
			"previous_plan": existing.Plan,
			"plan_source":   string(effectiveSource),
			"quota":         quota,
		})
	}

	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, input.TenantID)

	return &domain.UpdatePlanResponse{
		TenantID:          input.TenantID,
		Plan:              input.Plan,
		PreviousPlan:      existing.Plan,
		PlanSource:        effectiveSource,
		AppliedAt:         time.Now().UTC(),
		HubTenantConflict: linkConflict,
	}, nil
}

// Suspend bloque les envois pour un tenant (paywall middleware retourne 402).
func (s *veridianService) Suspend(ctx context.Context, input domain.SuspendInput) error {
	if input.TenantID == "" {
		return errors.New("tenant_id required")
	}
	if err := s.planRepo.Suspend(ctx, input.TenantID, input.Reason); err != nil {
		return err
	}
	if s.emitter != nil {
		s.emitter.Emit(ctx, domain.EventTenantSuspended, input.TenantID, map[string]interface{}{
			"reason": input.Reason,
		})
	}
	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, input.TenantID)
	return nil
}

// Resume reactive un tenant suspended.
func (s *veridianService) Resume(ctx context.Context, input domain.ResumeInput) error {
	if input.TenantID == "" {
		return errors.New("tenant_id required")
	}
	if err := s.planRepo.Resume(ctx, input.TenantID); err != nil {
		return err
	}
	if s.emitter != nil {
		s.emitter.Emit(ctx, domain.EventTenantResumed, input.TenantID, nil)
	}
	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, input.TenantID)
	return nil
}

// SoftDelete marque le tenant deleted (CONTRAT-HUB sec. 5.7-5.8). Set
// deleted_at + purge_eligible_at = NOW + 30j + lifecycle_reason. La purge
// effective est faite par un trigger cote Hub apres ce delai.
//
// Emet 2 webhooks pour back-compat : tenant.soft_deleted (nouveau, contractuel)
// ET tenant.deleted (legacy, conserve tant que d'autres consommateurs Hub
// n'ont pas migre).
//
// reason "" toleree pour back-compat handler DELETE legacy qui n'envoie pas
// de body. Pour le nouvel endpoint POST /soft-delete, reason est typiquement
// rempli (audit GDPR).
func (s *veridianService) SoftDelete(ctx context.Context, input domain.SoftDeleteInput) (*domain.SoftDeleteResponse, error) {
	if input.TenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	if err := s.planRepo.SoftDelete(ctx, input.TenantID, input.Reason); err != nil {
		return nil, err
	}
	s.deleteIAFilsOfWorkspace(ctx, input.TenantID)
	now := time.Now().UTC()
	purgeEligibleAt := now.Add(veridianPurgeDelay)

	if s.emitter != nil {
		// === Lot I (V40) === Payloads en RFC3339 strings pour conformité
		// contrat Hub v1.4 (cf. veridian-hub/lib/notifuse/types.ts —
		// TenantDeletedEventData.deleted_at: string). Go sérialise time.Time
		// en JSON RFC3339 par défaut mais on explicite ici pour stabilité du
		// contrat indépendamment du marshaller (tests Hub assert sur string).
		payload := map[string]interface{}{
			"deleted_at":        now.Format(time.RFC3339),
			"purge_eligible_at": purgeEligibleAt.Format(time.RFC3339),
		}
		if input.Reason != "" {
			payload["reason"] = input.Reason
		}
		if input.Origin != "" {
			payload["origin"] = input.Origin
			payload["hub_user_id"] = input.HubUserID
		}
		s.emitter.Emit(ctx, domain.EventTenantSoftDeleted, input.TenantID, payload)
		// back-compat : continuer a emettre tenant.deleted pour les consommateurs
		// Hub legacy qui ne connaissent pas encore tenant.soft_deleted. Payload
		// minimal (deleted_at uniquement) pour parité avec TenantDeletedEventData.
		s.emitter.Emit(ctx, domain.EventTenantDeleted, input.TenantID, map[string]interface{}{
			"deleted_at": now.Format(time.RFC3339),
		})
	}

	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, input.TenantID)

	return &domain.SoftDeleteResponse{
		TenantID:        input.TenantID,
		Status:          string(domain.PlanStatusDeleted),
		DeletedAt:       now,
		PurgeEligibleAt: purgeEligibleAt,
	}, nil
}

// === Veridian patch ===
// ErrTenantNotSoftDeleted est retourne par Restore quand le tenant n'est pas
// dans l'etat soft_deleted (rien a restaurer). Le handler mappe → 409.
var ErrTenantNotSoftDeleted = errors.New("tenant is not soft-deleted, nothing to restore")

// === Veridian patch — attach-member (2026-05-21) ===
// ErrTenantSuspended est retourne par AttachMember quand le tenant est suspendu.
// Le handler mappe vers 423 Locked : pas d'ajout de membre sur un compte bloque.
var ErrTenantSuspended = errors.New("tenant is suspended — member attachment refused")

// ErrUserRoleConflict est retourne par AttachMember en cas de race condition
// (deux appels concurrents tentent d'assigner des roles incompatibles apres
// le lookup idempotence). Race tres rare en pratique — le cas normal (role
// different detecte proprement) provoque un UPDATE, pas un 409. Le handler
// mappe → 409.
var ErrUserRoleConflict = errors.New("user role conflict (race condition during attach)")

// Restore annule un soft-delete (CONTRAT-HUB sec. 5.7-5.8). Le tenant repasse
// en active. Refuse si le tenant n'est pas soft-deleted (ErrTenantNotSoftDeleted).
//
// Emet tenant.restored.
func (s *veridianService) Restore(ctx context.Context, input domain.RestoreInput) (*domain.RestoreResponse, error) {
	if input.TenantID == "" {
		return nil, errors.New("tenant_id required")
	}

	// Garde : refuser si pas soft-deleted (sinon on ecraserait restored_at
	// d'une restoration precedente sur un tenant actif — inattendu cote Hub).
	existing, err := s.planRepo.Get(ctx, input.TenantID)
	if err != nil {
		return nil, err
	}
	if existing.DeletedAt == nil {
		return nil, ErrTenantNotSoftDeleted
	}

	if err := s.planRepo.Restore(ctx, input.TenantID, input.Reason); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if s.emitter != nil {
		// === Lot I (V40) === Payload RFC3339 string (cf. SoftDelete).
		payload := map[string]interface{}{"restored_at": now.Format(time.RFC3339)}
		if input.Reason != "" {
			payload["reason"] = input.Reason
		}
		s.emitter.Emit(ctx, domain.EventTenantRestored, input.TenantID, payload)
	}

	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, input.TenantID)

	statut := domain.PlanStatusActive
	if existing.SuspendedAt != nil { // rendu dans l'état d'avant : suspendu, il le reste (contrat §5.8.7)
		statut = domain.PlanStatusSuspended
	}
	return &domain.RestoreResponse{
		TenantID:   input.TenantID,
		Status:     string(statut),
		RestoredAt: now,
	}, nil
}

// Purge supprime DEFINITIVEMENT un tenant (hard delete). Refuse si
// purge_eligible_at > NOW (ErrPurgeNotEligible). Exige confirm == "PURGE"
// pour proteger contre les appels accidentels (safeguard contrat sec. 5.8).
//
// Sequence : (1) hard delete workspace (DB postgres dediee + user owner via
// WipeTestTenants helper), (2) hard delete veridian_plan row, (3) emit
// tenant.purged.
//
// reason est obligatoire (audit GDPR : on doit savoir pourquoi un tenant a
// ete supprime definitivement).
func (s *veridianService) Purge(ctx context.Context, input domain.PurgeInput) (*domain.PurgeResponse, error) {
	if input.TenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	if input.Reason == "" {
		return nil, errors.New("reason required for purge (GDPR audit)")
	}
	if input.Confirm != "PURGE" {
		return nil, errors.New("confirm must equal \"PURGE\" to proceed (safeguard)")
	}

	// Garde : refuser si purge_eligible_at > NOW.
	existing, err := s.planRepo.Get(ctx, input.TenantID)
	if err != nil {
		return nil, err
	}
	if existing.PurgeEligibleAt == nil {
		// Tenant pas en soft-delete → pas eligible. Distinct du sentinel
		// ErrPurgeNotEligible "pas encore eligible" : ici on a un "pas du
		// tout en process de purge". On reuse le meme sentinel + un
		// message clair, le handler mappe vers 409 dans les deux cas.
		return nil, fmt.Errorf("%w: tenant must be soft-deleted first", ErrPurgeNotEligible)
	}
	if time.Now().UTC().Before(*existing.PurgeEligibleAt) {
		return nil, fmt.Errorf("%w: not before %s", ErrPurgeNotEligible, existing.PurgeEligibleAt.Format(time.RFC3339))
	}

	// Hard delete via le helper WipeTestTenants existant qui sait deja faire
	// (1) DROP DB workspace, (2) DELETE veridian_plan row, (3) DELETE user
	// owner si veridian-managed. C'est exactement la sequence Purge contrat.
	wiped, err := s.WipeTestTenants(ctx, domain.WipeTestTenantsInput{
		TenantIDs: []string{input.TenantID},
	})
	if err != nil {
		return nil, fmt.Errorf("hard delete tenant: %w", err)
	}
	// 02/01/2027 : l'échec d'un espace est rendu dans la réponse, pas en erreur. Non lu, il passait pour une purge faite.
	if len(wiped.Wiped) != 1 {
		return nil, fmt.Errorf("hard delete tenant: %s not wiped (errors: %v, skipped: %v)", input.TenantID, wiped.Errors, wiped.Skipped)
	}

	now := time.Now().UTC()
	if s.emitter != nil {
		// === Lot I (V40) === Payload RFC3339 string (cf. SoftDelete).
		s.emitter.Emit(ctx, domain.EventTenantPurged, input.TenantID, map[string]interface{}{
			"purged_at": now.Format(time.RFC3339),
			"reason":    input.Reason,
		})
	}

	return &domain.PurgeResponse{
		TenantID: input.TenantID,
		Status:   "purged",
		PurgedAt: now,
	}, nil
}

// veridianTouchDebounce : duree minimale entre 2 Touch effectifs pour eviter
// d'ecraser inutilement last_touched_at et generer du trafic webhook.
const veridianTouchDebounce = 24 * time.Hour

// Touch met a jour le heartbeat anti-soft-delete (last_touched_at). Debounce
// 24h : si le tenant a deja ete touche dans les dernieres 24h, no-op
// silencieux (Debounced=true dans la response). CONTRAT-HUB sec. 5.7-5.8.
//
// Emet tenant.touched UNIQUEMENT si pas debounced.
func (s *veridianService) Touch(ctx context.Context, tenantID string) (*domain.TouchResponse, error) {
	if tenantID == "" {
		return nil, errors.New("tenant_id required")
	}

	existing, err := s.planRepo.Get(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	if existing.LastTouchedAt != nil && now.Sub(*existing.LastTouchedAt) < veridianTouchDebounce {
		return &domain.TouchResponse{
			TenantID:  tenantID,
			TouchedAt: *existing.LastTouchedAt,
			Debounced: true,
		}, nil
	}

	if err := s.planRepo.Touch(ctx, tenantID); err != nil {
		return nil, err
	}

	if s.emitter != nil {
		// === Lot I (V40) === Payload RFC3339 string (cf. SoftDelete).
		// soft_delete_eligible_at = last_touched_at + heartbeat threshold côté Hub
		// (le Hub a sa propre constante GraceDeleteEligibleAfter). On envoie juste
		// touched_at, le Hub déduit ; pas de duplication d'info contractuelle.
		s.emitter.Emit(ctx, domain.EventTenantTouched, tenantID, map[string]interface{}{
			"touched_at": now.Format(time.RFC3339),
		})
	}

	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, tenantID)

	return &domain.TouchResponse{
		TenantID:  tenantID,
		TouchedAt: now,
		Debounced: false,
	}, nil
}

// UsageSummary agrege l'utilisation effective d'un tenant (CONTRAT-HUB
// sec. 5.8). MVP : retourne les compteurs du plan (messages_sent_this_month
// utilise comme proxy de messages_sent_30d tant que IncrementEmailsSent
// n'est pas wired — cf. todo/2026-05-19-webhooks-manquants.md).
//
// contacts_count = 0 pour l'instant (necessiterait un appel cross-DB sur
// la base workspace dediee — pas en MVP).
func (s *veridianService) UsageSummary(ctx context.Context, tenantID string) (*domain.UsageSummaryResponse, error) {
	if tenantID == "" {
		return nil, errors.New("tenant_id required")
	}

	plan, err := s.planRepo.Get(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	resp := &domain.UsageSummaryResponse{
		TenantID:        tenantID,
		MessagesSent30d: plan.EmailsSentThisMonth, // proxy MVP, voir doc fonction
		Plan:            plan.Plan,
		Status:          plan.Status,
		ContactsCount:   0, // MVP : non implementé (cross-DB query couteux)
		GeneratedAt:     time.Now().UTC(),
	}
	if plan.LastTouchedAt != nil {
		resp.LastActivityAt = plan.LastTouchedAt
	}
	return resp, nil
}

// === Veridian patch ===
// defaultSafetyClientPrefixes : prefixes de tenants qui ne sont JAMAIS effaces
// par WipeTestTenants, meme avec un wildcard. Defense en profondeur si le
// HUB_API_SECRET fuit ou si un test a un prefix trop large.
// Ces prefixes sont ceux de nos tenants internes ; ceux des clients reels suivent, en empreintes.
// Cf. todo/2026-05-20-e2e-cleanup-discipline-canary-safety.md
var defaultSafetyClientPrefixes = []string{
	// === Veridian patch 2026-05-20 === Canary witness tenants (long-lived)
	// canaryfree, canarypro, canaryenterprise — baseline tenants utilisés
	// avant chaque promote prod pour détecter régressions schéma/migration.
	"canary",
	// Workspaces personnels Robert (immune accidental wipe)
	"robertbrunon",
	"robertstagingtest",
	"brunon5robert",
	"rbrunon",
}

// prefixesClientsProteges : les débuts d'identifiant des espaces clients, en SHA-256 (ce code est publié, les noms de nos clients ne le sont pas).
var prefixesClientsProteges = map[string]bool{
	"307a5f213476eaf003a78fea1e8700c48a2982df6452870ed58376cf1a637c45": true,
	"f19be46e4a6c47d9a41966746348fc063407a76af993f232fe788f299040144d": true,
	"f56206ec0f42e0474400bc38e96d4d0afb5a41fd462de98ef4ba4475445b02c8": true,
	"82617f0bed3972c49eae80e0c3288f58f47ece7c84a1b09fd778555df03fccb7": true,
	"ad94d5968bd5212369ddad2a991da2b70a13298a13fba526d331fffc411c964c": true,
	"de9f259e84fefbfbcf8e38da0862e1c5b4c52d8c3108aad6e4a2edee34d875ac": true,
	"c6facde187765aa05fc06c331cf446a82137b949e2e8b2409fdff8b8f96f79ff": true,
	"87d67fdbbfcf5f0af3732fe4e586fc15f805ee436c9888895b98cd111d6727ab": true,
	"694072ffe8efa3383b783634252b6b013739bcb678d945c26baae431eb49ea80": true,
	"a8c2ace8c85f5396baf1caa50666d121364ea8246d080f10d2fef30a38147713": true,
}

// clientProtege : l'identifiant commence-t-il par un de ces débuts ?
func clientProtege(id string) bool {
	for i := 1; i <= len(id); i++ {
		if prefixesClientsProteges[fmt.Sprintf("%x", sha256.Sum256([]byte(id[:i])))] {
			return true
		}
	}
	return false
}

// WipeTestTenants supprime DEFINITIVEMENT (hard delete) les tenants matchant
// un prefix ou une liste explicite. Utilise par la CI / admin platform pour
// nettoyer les tenants e2e accumules entre les runs.
//
// Pour chaque tenant a supprimer (cf wipeOneTenant) :
//  1. Resoudre l'owner du workspace via workspaceRepo direct (post-feature
//     owner-natif, root n'est plus member et ne peut pas appeler
//     DeleteWorkspace).
//  2. WorkspaceService.DeleteWorkspace depuis ctx owner → DROP DATABASE.
//  3. PlanRepo.HardDelete → DELETE row veridian_plan.
//  4. Emit event tenant.deleted (best-effort).
//
// Les tenants matchant un safety prefix sont SKIP (jamais effaces).
// ListTenants projette les tenants en 2 buckets (managed/orphans) pour
// inspection admin avant action. Read-only. Si IncludeOrphans=true, scanne
// aussi workspaceRepo.List (source de verite globale).
//
// Pas de safety prefix ici (read-only, le caller decide quoi en faire). Le
// caller doit appeler WipeTestTenants ensuite s'il veut supprimer.
//
// Limit=0 => pas de cap (mais workspaces is bounded en pratique <500).
func (s *veridianService) ListTenants(ctx context.Context, input domain.ListTenantsInput) (*domain.ListTenantsResponse, error) {
	if input.Prefix != "" {
		if strings.ContainsAny(input.Prefix, "%_") {
			return nil, fmt.Errorf("prefix cannot contain SQL wildcards (%% or _)")
		}
		if len(input.Prefix) < 3 {
			return nil, fmt.Errorf("prefix must be at least 3 chars (got %q)", input.Prefix)
		}
	}

	resp := &domain.ListTenantsResponse{
		Managed: []domain.TenantSummary{},
	}

	// 1. Managed : tenants avec veridian_plan (et prefix matching si fourni).
	planIDs, err := s.collectPlanIDs(ctx, input.Prefix)
	if err != nil {
		return nil, fmt.Errorf("list plan ids: %w", err)
	}
	managedSet := make(map[string]bool, len(planIDs))
	for _, tid := range planIDs {
		if input.Limit > 0 && len(resp.Managed) >= input.Limit {
			break
		}
		summary := domain.TenantSummary{TenantID: tid, HasPlan: true}
		if plan, planErr := s.planRepo.Get(ctx, tid); planErr == nil && plan != nil {
			summary.Plan = plan.Plan
			summary.Status = string(plan.Status)
			if plan.DeletedAt != nil && !plan.DeletedAt.IsZero() {
				summary.DeletedAt = plan.DeletedAt.UTC().Format(time.RFC3339)
			}
		}
		summary.HubTenantID = s.hubTenantOf(ctx, tid)
		resp.Managed = append(resp.Managed, summary)
		managedSet[tid] = true
	}

	// 2. Orphans : workspaces sans veridian_plan (uniquement si IncludeOrphans).
	if input.IncludeOrphans && s.workspaceRepo != nil {
		workspaces, listErr := s.workspaceRepo.List(ctx)
		if listErr != nil {
			return nil, fmt.Errorf("list workspaces: %w", listErr)
		}
		resp.Orphans = []domain.TenantSummary{}
		for _, w := range workspaces {
			if w == nil || managedSet[w.ID] {
				continue
			}
			if input.Prefix != "" && !strings.HasPrefix(w.ID, input.Prefix) {
				continue
			}
			if input.Limit > 0 && len(resp.Orphans) >= input.Limit {
				break
			}
			resp.Orphans = append(resp.Orphans, domain.TenantSummary{
				TenantID: w.ID,
				HasPlan:  false,
			})
		}
	}

	resp.Total = len(resp.Managed) + len(resp.Orphans)
	return resp, nil
}

// veridianListAllPlansCap : plafond memoire pour le scan complet de
// veridian_plan effectue par collectPlanIDs quand AUCUN prefix n'est fourni.
// Distinct de input.Limit (qui borne le nb d'entrees renvoyees a l'appelant) :
// ce cap borne ce qu'on charge en memoire depuis la DB. Cap genereux (1000)
// car le bucket "managed" reste petit en pratique (tenants Veridian-managed).
const veridianListAllPlansCap = 1000

// collectPlanIDs retourne les workspace_id de veridian_plan, filtres par
// prefix si non-vide. Si prefix vide, retourne TOUS les workspace_id de
// veridian_plan (plafonnes a veridianListAllPlansCap pour borner la memoire).
//
// Invariant : un tenant qui a un plan (ligne dans veridian_plan) doit
// TOUJOURS apparaitre dans le bucket "managed" de ListTenants, que l'appelant
// fournisse un prefix ou non. Avant le fix, sans prefix on retournait nil → le
// bucket "managed" etait vide alors que des tenants manages existaient
// (incoherence prod 2026-06-15).
func (s *veridianService) collectPlanIDs(ctx context.Context, prefix string) ([]string, error) {
	if prefix != "" {
		return s.planRepo.ListByPrefix(ctx, prefix)
	}
	// Pas de prefix : scan complet plafonne de veridian_plan.
	return s.planRepo.ListAllIDs(ctx, veridianListAllPlansCap)
}

func (s *veridianService) WipeTestTenants(ctx context.Context, input domain.WipeTestTenantsInput) (*domain.WipeTestTenantsResponse, error) {
	if input.Prefix == "" && len(input.TenantIDs) == 0 {
		return nil, errors.New("prefix or tenant_ids required")
	}

	// Resoudre la liste de candidats. named : nommes explicitement (tenant_ids), les seuls qui partent meme relies au Hub.
	candidates := append([]string(nil), input.TenantIDs...)
	named := make(map[string]bool, len(input.TenantIDs))
	for _, id := range input.TenantIDs {
		named[id] = true
	}
	if input.Prefix != "" {
		// Bloquer prefix '%' ou '_' raw qui matcherait tout
		if strings.ContainsAny(input.Prefix, "%_") {
			return nil, fmt.Errorf("prefix cannot contain SQL wildcards (%% or _)")
		}
		// Bloquer prefix vide ou < 3 chars (defense en profondeur)
		if len(input.Prefix) < 3 {
			return nil, fmt.Errorf("prefix must be at least 3 chars (got %q)", input.Prefix)
		}
		ids, err := s.planRepo.ListByPrefix(ctx, input.Prefix)
		if err != nil {
			return nil, fmt.Errorf("list by prefix: %w", err)
		}
		candidates = append(candidates, ids...)

		// === Veridian patch === Inclure les workspaces orphelins (presents
		// dans workspaces mais absents de veridian_plan). Indispensable pour
		// nettoyer les tenants crees par des tests qui n'ont pas passe par
		// /api/tenants/provision (donc invisibles a planRepo.ListByPrefix).
		// Source de verite : workspaceRepo.List (table workspaces upstream).
		if input.IncludeOrphans && s.workspaceRepo != nil {
			workspaces, listErr := s.workspaceRepo.List(ctx)
			if listErr != nil {
				return nil, fmt.Errorf("list workspaces: %w", listErr)
			}
			seen := make(map[string]bool, len(candidates))
			for _, c := range candidates {
				seen[c] = true
			}
			for _, w := range workspaces {
				if w == nil {
					continue
				}
				if strings.HasPrefix(w.ID, input.Prefix) && !seen[w.ID] {
					candidates = append(candidates, w.ID)
					seen[w.ID] = true
				}
			}
		}
	}

	// Determine safety prefixes
	safetyPrefixes, parDefaut := input.SafetyClientPrefixes, len(input.SafetyClientPrefixes) == 0
	if parDefaut {
		safetyPrefixes = defaultSafetyClientPrefixes
	}

	// Open ctx root pour appeler WorkspaceService.DeleteWorkspace
	rootCtx, sessionID, _, err := s.ctxAsRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("ctxAsRoot: %w", err)
	}
	defer s.cleanupSession(ctx, sessionID)

	resp := &domain.WipeTestTenantsResponse{
		Wiped:   []string{},
		Skipped: []string{},
		Errors:  map[string]string{},
	}

	for _, tid := range candidates {
		// Safety check
		isSafe := parDefaut && clientProtege(tid)
		for _, sp := range safetyPrefixes {
			if strings.HasPrefix(tid, sp) {
				isSafe = true
				break
			}
		}
		if isSafe {
			resp.Skipped = append(resp.Skipped, tid)
			continue
		}
		// Un espace relié à un tenant du Hub appartient à un parcours du Hub : un préfixe d'essai ne l'emporte pas, il faut le nommer.
		if !named[tid] && s.hubTenantStore != nil {
			linked, linkErr := s.hubTenantStore.HubTenantOf(ctx, tid)
			if linkErr != nil {
				resp.Errors[tid] = "lecture du lien Hub : " + linkErr.Error()
				continue
			}
			if linked != "" {
				resp.Skipped = append(resp.Skipped, tid)
				resp.HubLinked = append(resp.HubLinked, tid)
				continue
			}
		}

		if err := s.wipeOneTenant(ctx, rootCtx, tid); err != nil {
			resp.Errors[tid] = err.Error()
			continue
		}
		resp.Wiped = append(resp.Wiped, tid)
	}

	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"wiped":      len(resp.Wiped),
			"skipped":    len(resp.Skipped),
			"errors":     len(resp.Errors),
			"hub_linked": resp.HubLinked,
			"wiped_ids":  resp.Wiped,
			"prefix":     input.Prefix,
		}).Info("veridian: WipeTestTenants completed")
	}
	return resp, nil
}

// wipeOneTenant supprime definitivement un tenant : DROP database workspace
// + DELETE row veridian_plan + emit event tenant.deleted. Rendu helper pour
// eviter le defer-in-loop (la session tenant ouverte pour DeleteWorkspace
// est nettoyee a la fin de cette fonction, pas a la fin de WipeTestTenants).
//
// rootCtx est le ctx avec session root active, utilise comme fallback si on
// n'arrive pas a creer une session tenant (pre-feature owner-natif, ou
// erreur transitoire).
func (s *veridianService) wipeOneTenant(ctx, rootCtx context.Context, tid string) error {
	// 0. Veridian fork — durcissement 2026-10-04 (audit securite, race
	// wipe/recreation). Verrou nomme sur tid, PARTAGE avec
	// EnsureWorkspaceDatabaseExists cote creation (meme cle, meme base
	// systeme) : tant qu'il est tenu, aucun CreateWorkspace pour ce MEME id
	// ne peut avancer, et inversement un wipe ne peut pas demarrer pendant
	// qu'une creation est en cours. Liberer en TOUT DERNIER (apres le
	// force-drop et le HardDelete du plan) : c'est tout l'intervalle
	// destructeur qu'il faut couvrir.
	releaseLock, lockErr := s.acquireWorkspaceWipeLock(ctx, tid)
	if lockErr != nil {
		return fmt.Errorf("wipe one tenant: %w", lockErr)
	}
	defer releaseLock()

	// 1. Resoudre l'owner du workspace via repo direct (pas de check auth).
	// Le workspace a maintenant le tenant user comme seul owner (root a ete
	// retire par Provision via TransferOwnership). DeleteWorkspace exige que
	// le caller soit owner — on doit donc utiliser un ctx du tenant user.
	deleteCtx := rootCtx
	var wipedMembers []*domain.UserWorkspaceWithEmail
	if s.workspaceRepo != nil {
		members, _ := s.workspaceRepo.GetWorkspaceUsersWithEmail(ctx, tid)
		wipedMembers = members
		var ownerUserID string
		for _, m := range members {
			if m != nil && m.Role == "owner" {
				ownerUserID = m.UserID
				break
			}
		}
		if ownerUserID != "" {
			ownerCtx, ownerSessionID, sessErr := s.ctxAsUser(ctx, ownerUserID)
			if sessErr == nil {
				deleteCtx = ownerCtx
				defer s.cleanupSession(ctx, ownerSessionID)
			} else if s.logger != nil {
				s.logger.WithFields(map[string]interface{}{
					"tenant_id": tid,
					"owner_id":  ownerUserID,
					"error":     sessErr.Error(),
				}).Warn("veridian: failed to create owner session for delete, falling back to root ctx")
			}
		}
	}

	// 2. === Veridian patch — 2026-06-19 — WIPE RECORD-FIRST ===
	// On supprime le RECORD SYSTÈME du workspace (workspaces + user_workspaces +
	// workspace_invitations) AVANT tout DROP de base. C'est la correction de la
	// cause racine du bug « la base est dropée puis RECRÉÉE dans la seconde » :
	// le worker round-robin élit les workspaces via `List()` = SELECT FROM
	// workspaces ; tant que ce record vit, le worker continue d'élire le ws mort
	// et une de ses tasks segment-queue en vol RECRÉE la base (init.go). En
	// supprimant le record D'ABORD (opération sur la base SYSTÈME, indépendante de
	// la base workspace → jamais bloquée par la race « being accessed »), on coupe
	// la ré-élection : plus rien ne peut recréer la base, et le force-drop ci-dessous
	// devient la DERNIÈRE opération sur elle. Best-effort (capacité absente ou
	// erreur → on continue : DeleteWorkspace upstream nettoiera le record, ou le
	// prochain wipe/GC le rattrapera).
	recordCut := s.deleteWorkspaceSystemRecordBestEffort(ctx, tid)

	// 3. DeleteWorkspace upstream → DROP DATABASE workspace dedie (+ nettoyage des
	// records, désormais déjà supprimés par le record-first ci-dessus → ses DELETE
	// sont des no-op et son DELETE FROM workspaces remonte ErrWorkspaceNotFound,
	// traité comme bénin plus bas). Workspace deja absent = OK.
	deleteWorkspaceErr := s.workspaceService.DeleteWorkspace(deleteCtx, tid)

	// 3bis. === Veridian patch — 2026-06-18 — DROP FORCE de rattrapage (DERNIÈRE op) ===
	// Le DROP upstream (DeleteDatabase) n'utilise PAS WITH (FORCE) → sur staging
	// le worker round-robin rouvre une connexion entre le terminate et le drop →
	// "database is being accessed by other users" → DROP raté → base orpheline.
	// Et si DeleteWorkspace a retourné "not found" (record absent), le DROP n'a
	// même pas été tenté alors que la base physique peut subsister.
	//
	// ON RATTRAPE INCONDITIONNELLEMENT, AVANT d'évaluer l'erreur de DeleteWorkspace.
	// Grâce au record-first ci-dessus, le worker n'élit plus le ws → AUCUNE task ne
	// peut recréer la base après ce DROP : il est bien la DERNIÈRE opération sur elle.
	// Le DROP FORCE idempotent termine les backends atomiquement et droppe la base.
	// Best-effort (no-op si dbPrefix non configuré ; un échec est loggué sans bloquer).
	s.forceDropWorkspaceDBBestEffort(ctx, tid)

	// 3ter. Évaluation de l'erreur DeleteWorkspace APRÈS le rattrapage :
	//   - "not found" → OK (record absent : soit déjà absent, soit supprimé par le
	//     record-first ci-dessus → DeleteWorkspace remonte ErrWorkspaceNotFound).
	//   - "being accessed by other users" → le DROP upstream a raté MAIS notre
	//     rattrapage FORCE vient de dropper la base : on vérifie si elle a vraiment
	//     disparu ; si oui, on NE fait PAS échouer le wipe (le but est atteint).
	//   - autre erreur → on remonte (échec réel non lié à la race de connexions),
	//     SAUF si le record-first a réussi (recordCut) : la suppression du record
	//     est l'objectif premier (couper la ré-élection) ; une erreur résiduelle de
	//     DeleteWorkspace (ex. auth échouée car owner introuvable) ne doit pas faire
	//     échouer un wipe dont le record est déjà coupé et la base déjà force-dropée.
	if deleteWorkspaceErr != nil {
		msg := deleteWorkspaceErr.Error()
		switch {
		case strings.Contains(msg, "not found"):
			// OK, record absent (record-first ou déjà parti).
		case strings.Contains(msg, "being accessed by other users"):
			// Le DROP nu upstream a raté sur la race. Notre DROP FORCE l'a rattrapé.
			// Si la base a réellement disparu, le wipe est réussi malgré l'erreur
			// upstream. Sinon, on remonte (le rattrapage a aussi échoué).
			if s.workspaceDBStillExists(ctx, tid) {
				return fmt.Errorf("delete workspace (force-drop fallback also failed): %w", deleteWorkspaceErr)
			}
			if s.logger != nil {
				s.logger.WithField("tenant_id", tid).
					Info("veridian: upstream DROP raced (being accessed), force-drop fallback succeeded")
			}
		case recordCut:
			// Le record system a déjà été supprimé (record-first) et la base
			// force-dropée : l'objectif est atteint. Une erreur résiduelle de
			// DeleteWorkspace (auth/owner) est bénigne → on log sans échouer.
			if s.logger != nil {
				s.logger.WithFields(map[string]interface{}{
					"tenant_id": tid,
					"error":     msg,
				}).Info("veridian: DeleteWorkspace errored but record-first already cut re-election + force-drop done")
			}
		default:
			return fmt.Errorf("delete workspace: %w", deleteWorkspaceErr)
		}
	}

	if err := s.dropLeftBases(ctx, tid); err != nil {
		return err
	}

	// Ce que la base système garde de l'espace part avant la ligne de plan, et la base de l'espace doit avoir disparu : sinon la ligne de plan reste,
	// et l'effacement se rejoue (fiche 139).
	if s.effacement != nil {
		if err := s.baseEffacee(ctx, tid); err != nil {
			return err
		}
		if err := s.effacement.Traces(ctx, tid); err != nil {
			return fmt.Errorf("traces : %w", err)
		}
	}

	// 3. HardDelete → DELETE veridian_plan row.
	if err := s.planRepo.HardDelete(ctx, tid); err != nil {
		return fmt.Errorf("hard delete plan: %w", err)
	}

	// 3bis. Les proprietaires humains sans autre workspace partent avec lui (fiche 81).
	s.pruneOrphanedOwners(ctx, tid, wipedMembers)

	// 4. Notifier le Hub (best effort).
	if s.emitter != nil {
		s.emitter.Emit(ctx, domain.EventTenantDeleted, tid, map[string]interface{}{
			"hard_wipe": true,
		})
	}
	return nil
}

// GetStatus retourne le snapshot complet du tenant (plan + quota + status).
func (s *veridianService) GetStatus(ctx context.Context, tenantID string) (*domain.StatusResponse, error) {
	if tenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	p, err := s.planRepo.Get(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	// 25/12/2026 (Hub, recalage de la préprod) : une ligne de plan peut survivre à son espace (espace perdu, base
	// recréée). Le statut répondait alors 200 et le Hub ne pouvait pas savoir qu'il fallait le recréer. Sans ligne
	// workspaces, le statut est un 404 tenant_not_found ; le Hub rejoue la provision, qui reconstruit l'espace sur
	// sa ligne de plan. Un espace en suppression douce garde sa réponse (deleted_at, CONTRAT-HUB §5.8).
	if p.DeletedAt == nil && s.workspaceRepo != nil {
		if _, wErr := s.workspaceRepo.GetByID(ctx, tenantID); wErr != nil {
			var notFound *domain.ErrWorkspaceNotFound
			if errors.As(wErr, &notFound) {
				return nil, fmt.Errorf("veridian_plan: workspace %s not found (ligne de plan sans espace): %w", tenantID, sql.ErrNoRows)
			}
			return nil, fmt.Errorf("status: lecture de l'espace: %w", wErr)
		}
	}
	return &domain.StatusResponse{
		TenantID:            p.WorkspaceID,
		Status:              p.Status,
		Plan:                p.Plan,
		MonthlyEmailQuota:   p.MonthlyEmailQuota,
		EmailsSentThisMonth: p.EmailsSentThisMonth,
		QuotaRemaining:      p.QuotaRemaining(),
		SuspendedAt:         p.SuspendedAt,
		SuspendedReason:     p.SuspendedReason,
		DeletedAt:           p.DeletedAt,
	}, nil
}

// freeProvisionAPIKeyPrefix rend un préfixe de clé d'API libre pour la provision (25/12/2026, Hub, recalage de la
// préprod). L'utilisateur technique « <préfixe>@<hôte> » d'un espace perdu survit à l'espace, et CreateAPIKey refusait
// de le recréer (« this user already exists ») : la provision n'était pas rejouable, le Hub recevait un 500.
//   - aucun utilisateur à cette adresse : le préfixe tel quel ;
//   - un utilisateur d'API sans AUCUNE appartenance (clé d'un espace disparu, qui n'ouvre plus rien) : il est retiré,
//     puis le préfixe sert de nouveau ;
//   - sinon (appartenance vivante, clé peut-être encore utilisée, ou compte humain) : rien n'est touché, et le préfixe
//     reçoit un suffixe unique, comme la rotation de clé.
//
// Une lecture en échec rend aussi le préfixe suffixé : jamais de suppression à l'aveugle.
func (s *veridianService) freeProvisionAPIKeyPrefix(ctx context.Context, tenantID, prefix string) string {
	host := s.apiEndpoint
	host = strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
	if i := strings.Index(host, "/"); i != -1 {
		host = host[:i]
	}
	unique := fmt.Sprintf("%s-r%d", prefix, time.Now().UnixMilli()%1_000_000_000)
	if host == "" || s.userRepo == nil {
		return prefix
	}
	u, err := s.userRepo.GetUserByEmail(ctx, prefix+"@"+host)
	if err != nil || u == nil {
		return prefix // personne à cette adresse (ErrUserNotFound) : la voie habituelle
	}
	log := func(msg string, extra map[string]interface{}) {
		if s.logger == nil {
			return
		}
		f := map[string]interface{}{"tenant_id": tenantID, "api_email": u.Email, "user_id": u.ID}
		for k, v := range extra {
			f[k] = v
		}
		s.logger.WithFields(f).Warn(msg)
	}
	if u.Type != domain.UserTypeAPIKey || s.workspaceRepo == nil {
		log("veridian: provision, adresse de clé déjà prise par un compte non technique, préfixe unique", nil)
		return unique
	}
	memberships, mErr := s.workspaceRepo.GetUserWorkspaces(ctx, u.ID)
	if mErr != nil || len(memberships) > 0 {
		extra := map[string]interface{}{"memberships": len(memberships)}
		if mErr != nil {
			extra["error"] = mErr.Error()
		}
		log("veridian: provision, clé d'API existante encore rattachée, laissée en place, préfixe unique", extra)
		return unique
	}
	if dErr := s.userRepo.Delete(ctx, u.ID); dErr != nil {
		log("veridian: provision, clé orpheline non retirée, préfixe unique", map[string]interface{}{"error": dErr.Error()})
		return unique
	}
	log("veridian: provision, clé d'API orpheline d'un espace disparu retirée avant recréation", nil)
	return prefix
}

// GenerateMagicLink construit une URL signin signed-in pour un user d'un
// workspace. Pre-condition : le user doit deja exister et etre membre du
// workspace, sinon ErrUserNotFound. Le code est valide 15 min.
func (s *veridianService) GenerateMagicLink(ctx context.Context, workspaceID, hubUserID, userEmail string) (*domain.MagicLinkResponse, error) {
	if workspaceID == "" {
		return nil, errors.New("workspace_id required")
	}
	if hubUserID == "" && userEmail == "" {
		return nil, errors.New("hub_user_id required")
	}

	// La personne par son hub_user_id ; le lien ouvre son adresse d'ici, et seulement pour un membre de cet espace (fiche 89).
	user, err := s.magicLinkMember(ctx, workspaceID, hubUserID, userEmail)
	if err != nil {
		return nil, err
	}
	userEmail = user.Email

	link, expiresAt, err := s.buildMagicLink(ctx, workspaceID, userEmail)
	if err != nil {
		return nil, err
	}

	// === Veridian patch === auto-login URL en plus du magic link.
	autoLoginURL, _, autoErr := domain.BuildAutoLoginURL(s.apiEndpoint, s.hubSecret, workspaceID, userEmail)
	if autoErr != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": workspaceID,
			"email":        userEmail,
			"error":        autoErr.Error(),
		}).Warn("veridian: failed to build auto-login url")
	}

	return &domain.MagicLinkResponse{
		MagicLink:    link,
		AutoLoginURL: autoLoginURL,
		ExpiresAt:    expiresAt,
	}, nil
}

// buildMagicLink appelle GenerateMagicCodeForVeridian (privileged) et
// construit l'URL `<API_ENDPOINT>/console/signin?email=X&code=Y`.
//
// === Veridian patch ===
// Contrairement a UserService.SignIn upstream qui n'expose le code en clair
// qu'en mode dev/test (et envoie un email en prod), GenerateMagicCodeForVeridian
// retourne TOUJOURS le code en clair. Le caller est cense avoir prouve son
// authority en amont (HMAC Hub pour Provision, API key tenant pour
// GenerateMagicLink). Permet au Hub de livrer un magic link self-contained
// au user, sans dependre du SMTP Notifuse.
func (s *veridianService) buildMagicLink(ctx context.Context, workspaceID, email string) (string, time.Time, error) {
	code, expiresAt, err := s.userService.GenerateMagicCodeForVeridian(ctx, email, workspaceID)
	if err != nil {
		return "", time.Time{}, err
	}

	endpoint := strings.TrimRight(s.apiEndpoint, "/")
	q := url.Values{}
	q.Set("email", email)
	q.Set("code", code)
	return fmt.Sprintf("%s/console/signin?%s", endpoint, q.Encode()), expiresAt.UTC(), nil
}

// === Veridian patch ===
// AttachOwner répare un workspace existant en y attachant un user humain
// comme owner. Idempotent : safe à appeler plusieurs fois.
//
// Pourquoi ce endpoint existe :
//
//	Les workspaces créés avant la feature Hub-Veridian (avril 2026 et
//	antérieurs) n'ont jamais eu d'appel à Provision. Leur owner enregistré
//	dans user_workspaces est le user "natif Notifuse" qui les a créés via
//	l'UI (typiquement le premier user de l'instance, root ou équivalent).
//
//	Quand le Hub appelle ensuite /api/workspaces.generateMagicLink avec
//	user_email = "vrai owner humain", la console Notifuse retourne un JWT
//	valide pour cet email — mais GetUserWorkspaces(user_id) renvoie [] car
//	il n'est pas dans user_workspaces. Résultat : la console redirige sur
//	/console/workspace/create au lieu d'ouvrir le workspace.
//
// Algorithme :
//
//  1. Trouver/créer le user humain owner_email (type=user).
//  2. Lire l'état actuel : déjà attaché ? déjà owner ?
//  3. Si pas attaché → AddUserToWorkspace(role=member, FullPermissions).
//  4. Si pas owner → TransferOwnership(workspaceID, newOwner=humain, currentOwner=existingOwner).
//     On résout currentOwnerID en regardant la row user_workspaces.role=owner.
//  5. Optionnel : si l'ancien owner est "root" (≠ owner_email) et qu'on l'a
//     demoté à member par TransferOwnership, on le retire pour finir l'owner-
//     natif comme dans Provision. Best-effort.
func (s *veridianService) AttachOwner(ctx context.Context, input domain.AttachOwnerInput) (*domain.AttachOwnerResponse, error) {
	if input.TenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	if input.OwnerEmail == "" {
		return nil, errors.New("owner_email required")
	}

	// Step 0 : vérifier que le workspace existe AVANT toute autre op.
	// Sans ce check, un tenant_id inexistant remontait HTTP 500 ("user is
	// not a member of the workspace") au lieu de 404 — l'agent Hub a flag
	// ce comportement le 2026-05-18 (ticket from-notifuse). Le check
	// explicite garantit la sémantique 404 du contrat README.
	if _, wsErr := s.workspaceRepo.GetByID(ctx, input.TenantID); wsErr != nil {
		if errors.Is(wsErr, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		// Pas not-found mais erreur DB → propage.
		msg := strings.ToLower(wsErr.Error())
		if strings.Contains(msg, "not found") || strings.Contains(msg, "no rows") {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("lookup workspace: %w", wsErr)
	}

	// Step 1 : trouver/créer le user humain.
	owner, err := s.hubOwner(ctx, input.HubUserID, input.OwnerEmail)
	if err != nil {
		return nil, err
	}
	// Avant toute création : un refus ne laisse rien derrière lui.
	if err := s.refuseSilentTransfer(ctx, input, owner); err != nil {
		return nil, err
	}
	if owner != nil {
		input.OwnerEmail = owner.Email
	} else {
		owner = veridianNewPerson(input.OwnerEmail, nil)
		if input.HubUserID != "" {
			owner.HubUserID = &input.HubUserID
		}
		if err := s.userRepo.CreateUser(ctx, owner); err != nil {
			return nil, fmt.Errorf("create owner user: %w", err)
		}
	}

	// Step 2 : lire l'état actuel pour décider idempotence.
	// workspaceRepo.GetUserWorkspace renvoie sql.ErrNoRows si pas attaché.
	alreadyAttached := false
	alreadyOwner := false
	existing, lookupErr := s.workspaceRepo.GetUserWorkspace(ctx, owner.ID, input.TenantID)
	if lookupErr == nil && existing != nil {
		alreadyAttached = true
		if existing.Role == "owner" {
			alreadyOwner = true
		}
	} else if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		// Toute autre erreur (DB down, etc.) → fail. ErrNoRows = pas attaché.
		// Notifuse upstream wrap "not found" dans plusieurs formats selon la
		// version : "not found", "is not a member" (validation côté repo).
		// On accepte ces patterns comme équivalents à "pas attaché" — c'est
		// exactement ce que AttachOwner doit gérer (user existe mais pas
		// encore dans user_workspaces). Vérifié en staging 2026-05-18.
		msg := strings.ToLower(lookupErr.Error())
		notAttached := strings.Contains(msg, "not found") ||
			strings.Contains(msg, "is not a member") ||
			strings.Contains(msg, "no rows")
		if !notAttached {
			return nil, fmt.Errorf("lookup current attachment: %w", lookupErr)
		}
	}

	// Si déjà owner, rien à faire (idempotence).
	if alreadyOwner {
		return &domain.AttachOwnerResponse{
			TenantID:         input.TenantID,
			OwnerEmail:       input.OwnerEmail,
			UserID:           owner.ID,
			Attached:         true,
			AlreadyAttached:  true,
			OwnerTransferred: false,
		}, nil
	}

	// Step 3 : résoudre l'owner actuel AVANT toute autre op.
	// Depuis la feature owner-natif (commit f43ce239), root n'est plus
	// dans les workspaces Veridian-managed. Donc on ne peut PAS utiliser
	// ctxAsRoot pour AddUserToWorkspace — le caller doit être l'owner
	// actuel du workspace (qui est lui dans user_workspaces).
	// Bug détecté en staging 2026-05-18 : "failed to authenticate user:
	// user is not a member of the workspace" sur attach d'un nouvel owner
	// alors que root a déjà été virer par Provision.
	members, listErr := s.workspaceRepo.GetWorkspaceUsersWithEmail(ctx, input.TenantID)
	if listErr != nil {
		return nil, fmt.Errorf("list workspace members: %w", listErr)
	}
	var currentOwnerID, currentOwnerEmail string
	// === Veridian patch 2026-10-30 === Co-owner par defaut : on note s'il etait
	// owner (pour le rester apres le transfert) et on prefere demoter un autre
	// owner que lui (TransferOwnership demote le currentOwner choisi).
	coOwnerWasOwner := false
	for _, m := range members {
		if m != nil && m.Role == "owner" && m.Type == domain.UserTypeUser && s.isDefaultCoOwner(m.Email) {
			coOwnerWasOwner = true
		}
	}
	for _, m := range members {
		if m.Role == "owner" && m.UserID != owner.ID && !s.isDefaultCoOwner(m.Email) {
			currentOwnerID = m.UserID
			currentOwnerEmail = m.Email
			break
		}
	}
	if currentOwnerID == "" {
		for _, m := range members {
			if m.Role == "owner" && m.UserID != owner.ID {
				currentOwnerID = m.UserID
				currentOwnerEmail = m.Email
				break
			}
		}
	}
	if currentOwnerID == "" {
		// Pas d'owner identifié (workspace orphelin) — on tombe sur root
		// comme caller fallback. Si root n'est pas membre non plus,
		// AddUserToWorkspace va fail et on remontera l'erreur.
		rootUser, rootErr := s.userRepo.GetUserByEmail(ctx, s.rootEmail)
		if rootErr != nil {
			return nil, fmt.Errorf("resolve fallback caller (root): %w", rootErr)
		}
		currentOwnerID = rootUser.ID
	}

	// Step 4 : créer la session en tant que l'owner actuel (qui est dans
	// le workspace). C'est lui qui sera le "caller" pour les ops upstream.
	callerCtx, callerSessionID, err := s.ctxAsUser(ctx, currentOwnerID)
	if err != nil {
		return nil, fmt.Errorf("ctxAsUser current owner %s: %w", currentOwnerID, err)
	}
	defer s.cleanupSession(ctx, callerSessionID)

	// Step 5 : si pas attaché, AddUserToWorkspace(role=member, FullPermissions).
	if !alreadyAttached {
		if addErr := s.workspaceService.AddUserToWorkspace(
			callerCtx,
			input.TenantID,
			owner.ID,
			"member",
			domain.FullPermissions,
		); addErr != nil && !strings.Contains(addErr.Error(), "already") {
			return nil, fmt.Errorf("add user to workspace: %w", addErr)
		}
	}

	// Step 6 : TransferOwnership(workspaceID, newOwner=humain, currentOwner=existingOwner).
	// callerCtx = ctx authentifié en tant que currentOwner qui peut donc
	// initier le transfer vers lui-même (no-op) ou vers le new owner.
	transferred := false
	if transferErr := s.workspaceService.TransferOwnership(
		callerCtx,
		input.TenantID,
		owner.ID,
		currentOwnerID,
	); transferErr != nil {
		// Si l'erreur est "déjà owner" (race condition idempotence) on continue,
		// sinon on fail.
		if !strings.Contains(strings.ToLower(transferErr.Error()), "already") {
			return nil, fmt.Errorf("transfer ownership to %s: %w", input.OwnerEmail, transferErr)
		}
	} else {
		transferred = true
	}

	// Step 6b : === Veridian patch 2026-10-30 === le co-owner par defaut qui etait
	// owner avant le transfert le reste (jamais demote en silence). Best-effort.
	if transferred && coOwnerWasOwner {
		s.ensureDefaultCoOwner(ctx, input.TenantID)
	}

	// Step 7 : si l'ancien owner était le user root, on le retire pour finir
	// owner-natif (parité avec Provision). Best-effort, non bloquant.
	if transferred && s.rootEmail != "" {
		rootUser, rootErr := s.userRepo.GetUserByEmail(ctx, s.rootEmail)
		if rootErr == nil && rootUser != nil && rootUser.ID == currentOwnerID {
			tenantCtx, tenantSessionID, sessErr := s.ctxAsUser(ctx, owner.ID)
			if sessErr == nil {
				if rmErr := s.workspaceService.RemoveUserFromWorkspace(tenantCtx, input.TenantID, currentOwnerID); rmErr != nil && s.logger != nil {
					s.logger.WithFields(map[string]interface{}{
						"workspace_id": input.TenantID,
						"root_id":      currentOwnerID,
						"error":        rmErr.Error(),
					}).Warn("veridian AttachOwner: failed to remove root after transfer (non-fatal)")
				}
				s.cleanupSession(ctx, tenantSessionID)
			}
		}
	}

	// Step 8 : émettre tenant.owner_changed si un transfer a effectivement eu lieu.
	// Best-effort (best-effort par design dans webhookEmitter — pas bloquant).
	if transferred && s.emitter != nil {
		s.emitter.Emit(ctx, domain.EventTenantOwnerChanged, input.TenantID, map[string]interface{}{
			"new_owner_email":   input.OwnerEmail,
			"new_owner_user_id": owner.ID,
			"old_owner_email":   currentOwnerEmail,
			"old_owner_user_id": currentOwnerID,
		})
	}

	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, input.TenantID)

	return &domain.AttachOwnerResponse{
		TenantID:         input.TenantID,
		OwnerEmail:       input.OwnerEmail,
		UserID:           owner.ID,
		Attached:         true,
		AlreadyAttached:  alreadyAttached,
		OwnerTransferred: transferred,
	}, nil
}

// === Veridian patch ===
// Health renvoie l'état réel observable du tenant (livrable 3 contrat
// intégrations Hub). Composition d'une lecture veridian_plan + workspace +
// membres. Critère métier `magic_link_capable` :
//
//	false si :
//	  - workspace absent (404)
//	  - tenant soft-deleted (DeletedAt != nil)
//	  - status = suspended
//	  - aucun owner humain (type=user, role=owner) attaché
//	  - aucune API key valide attachée (type=api_key, role=member)
//
//	true sinon.
//
// Le Hub appelle ce endpoint en cron 1×/h via HMAC. Si magic_link_capable
// passe à false sur un tenant prod actif → alerte → repair via AttachOwner.
func (s *veridianService) Health(ctx context.Context, tenantID string) (*domain.TenantHealthResponse, error) {
	if tenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	resp := &domain.TenantHealthResponse{
		TenantID:    tenantID,
		WorkspaceID: tenantID,
		CheckedAt:   time.Now().UTC(),
	}

	// 1. Workspace doit exister — c'est la source de vérité du 404.
	// Avant 2026-05-18, on déduisait l'existence du tenant via planRepo.Get.
	// Bug : les 9 workspaces prod créés avant la table `veridian_plan` n'ont
	// pas de row plan → 404 fantôme alors que le workspace existe et marche.
	// Désormais : 404 réservé au cas "workspace absent". Plan absent = legacy.
	if _, wsErr := s.workspaceRepo.GetByID(ctx, tenantID); wsErr != nil {
		if errors.Is(wsErr, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get workspace: %w", wsErr)
	}

	// 2. Lire veridian_plan pour status + plan + deleted_at. Absent OK
	// (legacy workspace) → resp.Plan + resp.Status restent vides ; le Hub
	// interprète `plan=""` comme "tenant pre-Hub, à enroller dans un plan".
	plan, err := s.planRepo.Get(ctx, tenantID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("get plan: %w", err)
	}
	if plan != nil {
		resp.Plan = plan.Plan
		resp.Status = plan.Status
		if plan.DeletedAt != nil {
			resp.Status = domain.PlanStatusDeleted
		}
	}

	// 3. Lire les membres du workspace pour identifier owner humain + api_key.
	// On utilise GetWorkspaceUsersWithEmail (déjà utilisé par AttachOwner).
	members, listErr := s.workspaceRepo.GetWorkspaceUsersWithEmail(ctx, tenantID)
	if listErr != nil {
		return nil, fmt.Errorf("list workspace members: %w", listErr)
	}
	resp.MembersCount = len(members)

	// 4. Chercher l'owner humain et au moins une api_key.
	for _, m := range members {
		userType, _ := s.lookupUserType(ctx, m.UserID)
		if m.Role == "owner" && userType == domain.UserTypeUser {
			resp.OwnerAttached = true
			// === Veridian patch 2026-10-30 === avec un co-owner par defaut,
			// l'owner rapporte est le proprietaire client : le co-owner n'est
			// retenu que s'il est le seul owner humain.
			if s.isDefaultCoOwner(m.Email) && resp.OwnerEmail != "" {
				continue
			}
			if resp.OwnerEmail == "" || !s.isDefaultCoOwner(m.Email) {
				resp.OwnerEmail = m.Email
				resp.OwnerUserID = m.UserID
			}
		}
		if userType == domain.UserTypeAPIKey {
			resp.APIKeyValid = true
		}
	}

	// 5. magic_link_capable = owner humain attaché + api key valide +
	//    pas suspended ni deleted.
	resp.MagicLinkCapable = resp.OwnerAttached && resp.APIKeyValid &&
		resp.Status != domain.PlanStatusSuspended &&
		resp.Status != domain.PlanStatusDeleted

	return resp, nil
}

// lookupUserType renvoie le type du user (user, api_key). Wrapper sur
// userRepo.GetUserByID — best-effort, retourne "" sur erreur (interprété
// comme "type inconnu" donc ni owner humain ni api_key).
func (s *veridianService) lookupUserType(ctx context.Context, userID string) (domain.UserType, error) {
	u, err := s.userRepo.GetUserByID(ctx, userID)
	if err != nil || u == nil {
		return "", err
	}
	return u.Type, nil
}

// GetLimits retourne les limites + dimensions feature pour un tenant
// (V37 pricing dimensions). Source de verite pour le paywall middleware
// (lot 4) et l'endpoint /api/veridian/limits (lot 7).
//
// Strategie :
//   - On lit le row complet (Get inclut deja les 9 colonnes V37 depuis le lot 2)
//   - On expose les valeurs DB telles quelles dans la reponse
//   - Si toutes les dimensions V37 sont a zero ET les booleens features
//     a false (= row antedeluvien jamais re-upsert apres la migration V37
//     dont le backfill aurait merdu sur ce tenant en particulier), on
//     retombe sur domain.LimitsForPlan(p.Plan) pour ne pas casser le caller
//     avec un Plan = "free" mais MaxContacts = 0
//
// sql.ErrNoRows propage tel quel (handler mappe → 404).
func (s *veridianService) GetLimits(ctx context.Context, tenantID string) (*domain.LimitsResponse, error) {
	if tenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	p, err := s.planRepo.Get(ctx, tenantID)
	if err != nil {
		return nil, err
	}

	limits := domain.PlanLimits{
		MonthlyEmailQuota:      p.MonthlyEmailQuota,
		MaxContacts:            p.MaxContacts,
		MaxSeats:               p.MaxSeats,
		MaxOAuthAccounts:       p.MaxOAuthAccounts,
		MaxCustomDomains:       p.MaxCustomDomains,
		MaxActiveSequences:     p.MaxActiveSequences,
		FeatureABTesting:       p.FeatureABTesting,
		FeatureBrandingRemoved: p.FeatureBrandingRemoved,
		FeatureWhiteLabel:      p.FeatureWhiteLabel,
		HistoryRetentionDays:   p.HistoryRetentionDays,
	}

	// Fallback safe : row antedeluvien dont les dimensions V37 sont toutes
	// a zero/false (cas tenant créé pre-V37 jamais re-upsert). On retombe
	// sur LimitsForPlan(p.Plan) pour ne pas exposer un "free avec 0
	// contacts max" qui bloquerait toute action. Note : pour Free, le
	// fallback retourne aussi MaxCustomDomains=0 et FeatureWhiteLabel=false
	// — donc le check pessimiste reste toujours strict.
	if isEmptyLimits(limits) {
		limits = domain.LimitsForPlan(p.Plan)
	}

	return &domain.LimitsResponse{
		TenantID:    p.WorkspaceID,
		Plan:        p.Plan,
		PlanSource:  p.PlanSource,
		Status:      p.Status,
		Limits:      limits,
		GeneratedAt: time.Now().UTC(),
	}, nil
}

// isEmptyLimits retourne true si toutes les dimensions V37 d'une struct
// PlanLimits sont a zero + booleens false. Sert au fallback GetLimits.
// Note : duplique repo.isZeroPricingDimensions mais en operant sur
// PlanLimits (vs VeridianPlan). Constitution §1 : duplication tolerable
// pour 9 lignes evidentes (vs creer un sous-package juste pour ca).
func isEmptyLimits(l domain.PlanLimits) bool {
	return l.MaxContacts == 0 &&
		l.MaxSeats == 0 &&
		l.MaxOAuthAccounts == 0 &&
		l.MaxCustomDomains == 0 &&
		l.MaxActiveSequences == 0 &&
		!l.FeatureABTesting &&
		!l.FeatureBrandingRemoved &&
		!l.FeatureWhiteLabel &&
		l.HistoryRetentionDays == 0
}

// === Veridian patch — hub-attach-member (2026-05-21, refactor v1.5 §5.22.4 2026-05-23) ===
// AttachMember attache un user Hub invite au workspace Notifuse d'un tenant.
//
// Algorithme :
//  1. Vérifier que le workspace existe (404 safe).
//  2. Vérifier que le tenant n'est pas suspendu (ErrTenantSuspended → 423).
//     Le check plan peut echouer (tenant pre-Hub sans plan row) — OK on continue.
//  3. Lookup user Notifuse par EMAIL (source de verite §3.7). Si absent →
//     creer user avec uuid.New() Notifuse natif (PAS HubUserID qui n'est pas
//     forcement UUID strict). Le binding hub_user_id est stocke en colonne
//     dediee via BackfillHubUserID (best-effort §3.7).
//  4. Lookup user_workspaces (user_id, workspace_id).
//     - Si present meme role → 200 already_member=true (idempotent).
//     - Si present role DIFFERENT → 200 already_member=true avec role LOCAL
//     INCHANGE (§5.22.4 : le Hub n'est PAS autoritatif sur les roles
//     internes, JAMAIS de UPDATE remove+re-add — downgrade silencieux
//     interdit). Log info "role conflict ignored, local role kept".
//     - Si absent → INSERT via AddUserToWorkspace (role mappe vers 'member').
//  5. Générer login_url auto-login (pattern BuildAutoLoginURL).
//  6. Retourner {attached, already_member, workspace_id, role, login_url}.
//
// Idempotence stricte : 2e call avec memes params = 200 already_member=true.
// Sécurité : le check tenant_not_found est APRES HMAC (handler) pour éviter
// l'énumération de tenantId. Pas de log du body complet (contient hub_user_email).
func (s *veridianService) AttachMember(ctx context.Context, input domain.AttachMemberInput) (*domain.AttachMemberResponse, error) {
	if input.TenantID == "" {
		return nil, errors.New("tenant_id required")
	}
	if input.HubUserID == "" {
		return nil, errors.New("hub_user_id required")
	}
	if input.HubUserEmail == "" {
		return nil, errors.New("hub_user_email required")
	}
	if !input.Role.IsValid() {
		return nil, fmt.Errorf("invalid role %q: must be owner|admin|member", input.Role)
	}

	// Step 1 : vérifier que le workspace existe (source de vérité pour 404).
	if _, wsErr := s.workspaceRepo.GetByID(ctx, input.TenantID); wsErr != nil {
		if errors.Is(wsErr, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		msg := strings.ToLower(wsErr.Error())
		if strings.Contains(msg, "not found") || strings.Contains(msg, "no rows") {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("lookup workspace: %w", wsErr)
	}

	// Step 2 : vérifier que le tenant n'est pas suspendu.
	// Le plan peut etre absent (tenant pre-Hub) → on continue sans bloquer.
	plan, planErr := s.planRepo.Get(ctx, input.TenantID)
	if planErr == nil && plan != nil {
		if blocked, reason := plan.IsBlocked(); blocked {
			if plan.Status == domain.PlanStatusSuspended {
				return nil, fmt.Errorf("%w: %s", ErrTenantSuspended, reason)
			}
			// Soft-deleted : on refuse aussi (le tenant est en cours de purge).
			return nil, fmt.Errorf("%w: tenant deleted", ErrTenantSuspended)
		}
	}

	// Step 3 : la personne par son hub_user_id, creee si absente (fiche 89). users.id Notifuse reste un UUID natif.
	member, err := s.hubMemberOrCreate(ctx, input.HubUserID, input.HubUserEmail, input.EmailProven, "attach_member")
	if err != nil {
		return nil, err
	}
	input.HubUserEmail = member.Email // son adresse d'ici : c'est elle que le lien de connexion ouvre

	// Mapper le role Hub → role interne workspace Notifuse.
	// Notifuse upstream n'a QUE 2 roles workspace : 'owner' et 'member'
	// (workspace_service.AddUserToWorkspace refuse tout autre). Le Hub
	// envoie owner|admin|member — 'admin' n'existe pas côté Notifuse.
	// Conformément au CONTRAT-HUB §3.5 ("le Hub n'est PAS autoritatif sur
	// les rôles internes app"), on mappe : owner→member, admin→member.
	// Le endpoint attach-member ne crée jamais un owner (un workspace a déjà
	// son owner via provision/attach-owner). Tous les invités = 'member'.
	targetRole := "member"

	// Step 4 : lookup user_workspaces pour décider idempotence / no-downgrade.
	// CONTRAT-HUB §5.22.4 : le Hub n'est PAS autoritatif sur les roles
	// internes Notifuse. Si le user est deja membre (quel que soit son role
	// local) → on retourne 200 already_member=true en conservant le role
	// local intact. JAMAIS de UPDATE remove+re-add (downgrade silencieux
	// d'un admin local interdit). Donc PAS besoin de tracer `oldRole` pour
	// emettre tenant.member_role_changed depuis ici — on ne change jamais
	// le role via AttachMember. Le webhook role_changed reste reserve aux
	// flows UI Team Settings (futur lot).
	existing, lookupErr := s.workspaceRepo.GetUserWorkspace(ctx, member.ID, input.TenantID)
	if lookupErr == nil && existing != nil {
		if s.logger != nil && existing.Role != targetRole {
			s.logger.WithFields(map[string]interface{}{
				"tenant_id":     input.TenantID,
				"hub_user_id":   input.HubUserID,
				"local_role":    existing.Role,
				"requested":     targetRole,
				"invitation_id": input.InvitationID,
			}).Info("veridian AttachMember: role conflict ignored, local role kept (§5.22.4)")
		}
		loginURL, _, _ := domain.BuildAutoLoginURL(s.apiEndpoint, s.hubSecret, input.TenantID, input.HubUserEmail)
		if s.logger != nil {
			s.logger.WithFields(map[string]interface{}{
				"tenant_id":     input.TenantID,
				"hub_user_id":   input.HubUserID,
				"role":          existing.Role,
				"invitation_id": input.InvitationID,
			}).Info("veridian AttachMember: already_member idempotent return")
		}
		return &domain.AttachMemberResponse{
			Attached:      true,
			AlreadyMember: true,
			WorkspaceID:   input.TenantID,
			Role:          existing.Role, // role LOCAL souverain, jamais ecrase
			LoginURL:      loginURL,
		}, nil
	} else if lookupErr != nil {
		msg := strings.ToLower(lookupErr.Error())
		notAttached := strings.Contains(msg, "not found") ||
			strings.Contains(msg, "is not a member") ||
			strings.Contains(msg, "no rows") ||
			errors.Is(lookupErr, sql.ErrNoRows)
		if !notAttached {
			return nil, fmt.Errorf("lookup user workspace: %w", lookupErr)
		}
	}

	// Retiré alors qu'il était admin : seule une invitation acceptée (geste de l'espace) le ramène, comme membre (fiche 95).
	if input.InvitationID == "" {
		if err := s.refuseWithdrawnAdmin(ctx, input.TenantID, member.ID); err != nil {
			return nil, err
		}
	}

	// Résoudre l'owner actuel du workspace pour construire un ctx caller valide.
	// Depuis owner-natif, root n'est plus dans les workspaces managed. On doit
	// appeler AddUserToWorkspace depuis le ctx d'un owner existant du workspace.
	members, listErr := s.workspaceRepo.GetWorkspaceUsersWithEmail(ctx, input.TenantID)
	if listErr != nil {
		return nil, fmt.Errorf("list workspace members: %w", listErr)
	}
	var callerOwnerID string
	for _, m := range members {
		if m != nil && m.Role == "owner" {
			callerOwnerID = m.UserID
			break
		}
	}
	if callerOwnerID == "" {
		// Fallback root si pas d'owner trouvé (workspace orphelin).
		rootUser, rootErr := s.userRepo.GetUserByEmail(ctx, s.rootEmail)
		if rootErr != nil {
			return nil, fmt.Errorf("resolve fallback caller (root): %w", rootErr)
		}
		callerOwnerID = rootUser.ID
	}

	callerCtx, callerSessionID, err := s.ctxAsUser(ctx, callerOwnerID)
	if err != nil {
		return nil, fmt.Errorf("ctxAsUser workspace owner: %w", err)
	}
	defer s.cleanupSession(ctx, callerSessionID)

	// INSERT pur via AddUserToWorkspace. Pas de remove+re-add §5.22.4 :
	// si on arrive ici, c'est que le user N'EST PAS deja membre (sinon on
	// serait sorti plus haut avec already_member=true). Le bloc RemoveUser
	// historique a ete supprime au profit du no-downgrade strict §5.22.4.
	if addErr := s.workspaceService.AddUserToWorkspace(
		callerCtx,
		input.TenantID,
		member.ID,
		targetRole,
		domain.FullPermissions,
	); addErr != nil {
		// "already" indique une race condition idempotente → on continue.
		if !strings.Contains(strings.ToLower(addErr.Error()), "already") {
			return nil, fmt.Errorf("add user to workspace: %w", addErr)
		}
	}

	// Step 5 : générer login_url auto-login (pattern provision). Best-effort.
	loginURL, _, autoErr := domain.BuildAutoLoginURL(s.apiEndpoint, s.hubSecret, input.TenantID, input.HubUserEmail)
	if autoErr != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"tenant_id":   input.TenantID,
			"hub_user_id": input.HubUserID,
			"error":       autoErr.Error(),
		}).Warn("veridian AttachMember: failed to build auto-login url (HUB_API_SECRET missing?)")
	}

	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"tenant_id":     input.TenantID,
			"hub_user_id":   input.HubUserID,
			"role":          targetRole,
			"invitation_id": input.InvitationID,
		}).Info("veridian AttachMember: member attached")
	}

	// Webhook app → Hub (CONTRAT-HUB §5.18.4 + §7.1) : member_added pur.
	// Avec le refactor §5.22.4, si on arrive ici c'est que le user n'etait
	// PAS deja membre (sinon short-circuit already_member plus haut sans
	// emission webhook). Donc emit unique tenant.member_added, JAMAIS
	// role_changed depuis AttachMember (le role local est souverain et ne
	// peut etre mute que via l'UI Team Settings, futur lot dedie).
	if s.emitter != nil {
		s.emitter.Emit(ctx, domain.EventTenantMemberAdded, input.TenantID, map[string]interface{}{
			"user_email":    input.HubUserEmail,
			"role":          targetRole,
			"hub_user_id":   input.HubUserID,
			"app_user_id":   member.ID,
			"actor":         "hub",
			"invitation_id": input.InvitationID, // audit cross-app (§5.22.5)
		})
	}

	// Marquer le sync Hub réussi (best-effort).
	s.touchHubSync(ctx, input.TenantID)

	return &domain.AttachMemberResponse{
		Attached:      true,
		AlreadyMember: false,
		WorkspaceID:   input.TenantID,
		Role:          targetRole,
		LoginURL:      loginURL,
	}, nil
}

// touchHubSync marque last_hub_sync_at = NOW pour le tenant (best-effort,
// non bloquant). Appelé en queue de chaque mutation Hub→Notifuse pour mesurer
// la fraîcheur du lien Hub→Notifuse (résilience billing V39).
//
// Si l'appel échoue, on log warn et on retourne silencieusement : la mutation
// principale a déjà réussi et on ne veut pas la rendre échouée à cause d'un
// bookkeeping secondaire.
func (s *veridianService) touchHubSync(ctx context.Context, workspaceID string) {
	if err := s.planRepo.TouchHubSync(ctx, workspaceID); err != nil && s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": workspaceID,
			"error":        err.Error(),
		}).Warn("veridian: touch hub sync failed (non-fatal, last_hub_sync_at not updated)")
	}
}

// Compile-time check.
var _ domain.VeridianService = (*veridianService)(nil)

// errPlanNotFound est exporte pour permettre au handler de renvoyer un 404.
var errPlanNotFound = sql.ErrNoRows

// === Veridian patch — Hub discovery cross-app (2026-05-20) ===
// LookupByEmail retourne les workspaces Notifuse associes a un email Hub.
// Appele par POST /api/users/by-email (HMAC Hub).
//
// Semantique non-error : retourne always DiscoveryResponse. Si l'email est
// inconnu : found=false + workspaces=[]. Vraies erreurs DB propagees normalement.
func (s *veridianService) LookupByEmail(ctx context.Context, email string) (*domain.DiscoveryResponse, error) {
	resp := &domain.DiscoveryResponse{
		UserEmail:  email,
		Workspaces: []domain.DiscoveryWorkspace{},
	}

	// 1. Lookup user par email.
	user, err := s.userRepo.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			resp.Found = false
			return resp, nil
		}
		errMsg := err.Error()
		if errMsg != "" && (strings.Contains(errMsg, "not found") || strings.Contains(errMsg, "no rows")) {
			resp.Found = false
			return resp, nil
		}
		return nil, fmt.Errorf("lookup user by email: %w", err)
	}

	// Exclure les users de type api_key (non-humains, internes Veridian).
	if user.Type != domain.UserTypeUser {
		resp.Found = false
		return resp, nil
	}

	resp.Found = true

	// 2. Lire les workspaces du user.
	userWorkspaces, err := s.workspaceRepo.GetUserWorkspaces(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("get user workspaces: %w", err)
	}

	for _, uw := range userWorkspaces {
		// Lire plan (tolerant : absent = legacy tenant sans plan row).
		plan := ""
		planRow, planErr := s.planRepo.Get(ctx, uw.WorkspaceID)
		if planErr == nil && planRow != nil {
			// Un espace en suppression douce n'est plus rendu (fiche 114) : le Hub le retirait déjà, son relevé le
			// voyait encore (tenant_extra_app, 22/12/2026), comme la console.
			if planRow.DeletedAt != nil {
				continue
			}
			plan = planRow.Plan
		}

		// Lire workspace name (tolerant : si absent, fallback workspace_id).
		wsName := uw.WorkspaceID
		ws, wsErr := s.workspaceRepo.GetByID(ctx, uw.WorkspaceID)
		if wsErr == nil && ws != nil {
			wsName = ws.Name
		}

		fallbackURL := s.apiEndpoint + "/console/signin"
		if s.apiEndpoint == "" {
			fallbackURL = "https://notifuse.app.veridian.site/console/signin"
		}

		resp.Workspaces = append(resp.Workspaces, domain.DiscoveryWorkspace{
			WorkspaceID:      uw.WorkspaceID,
			WorkspaceName:    wsName,
			Role:             uw.Role,
			Plan:             plan,
			MagicLinkCapable: true,
			FallbackURL:      fallbackURL,
		})
	}

	// Statut d'essai du Hub (V72) : rendu tel que stocke, null si jamais recu. La cle est toujours presente.
	if s.trialStore != nil && len(resp.Workspaces) > 0 {
		ids := make([]string, 0, len(resp.Workspaces))
		for _, w := range resp.Workspaces {
			ids = append(ids, w.WorkspaceID)
		}
		if trials, terr := s.trialStore.GetTrials(ctx, ids); terr != nil {
			if s.logger != nil {
				s.logger.WithField("error", terr.Error()).Warn("veridian: lecture du statut d'essai impossible, rendu null")
			}
		} else {
			for i := range resp.Workspaces {
				if t, ok := trials[resp.Workspaces[i].WorkspaceID]; ok {
					status := t.Status
					resp.Workspaces[i].TrialStatus = &status
					if t.EndsAt != nil {
						e := t.EndsAt.UTC().Format(time.RFC3339)
						resp.Workspaces[i].TrialEndsAt = &e
					}
				}
			}
		}
	}
	for i := range resp.Workspaces {
		resp.Workspaces[i].HubTenantID = s.hubTenantOf(ctx, resp.Workspaces[i].WorkspaceID)
	}

	return resp, nil
}

// hubTenantOf : le lien au Hub d'un espace pour les lectures (by-email, admin/tenants), nil sans lien ou store non câblé.
func (s *veridianService) hubTenantOf(ctx context.Context, workspaceID string) *string {
	if s.hubTenantStore == nil {
		return nil
	}
	t, err := s.hubTenantStore.HubTenantOf(ctx, workspaceID)
	if err != nil {
		if s.logger != nil {
			s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("veridian: lecture du lien Hub impossible, rendu null")
		}
		return nil
	}
	if t == "" {
		return nil
	}
	return &t
}

// hubUserIDFromProvision lit metadata.hub_user_id (CONTRAT-HUB §5.1).
func hubUserIDFromProvision(input domain.ProvisionInput) string {
	if id := strings.TrimSpace(input.OwnerHubUserID); id != "" || input.Metadata == nil {
		return id
	}
	return strings.TrimSpace(input.Metadata.HubUserID)
}

// ConfigureHubTenantStore branche le stockage de l'id de tenant du Hub (V73, MCP). Cablage : veridian_wiring.go.
func (s *veridianService) ConfigureHubTenantStore(store domain.HubTenantStore) {
	s.hubTenantStore = store
}

// ConfigureTrialStore branche le stockage du statut d'essai envoye par le Hub (fiche 82). Cablage : veridian_wiring.go.
func (s *veridianService) ConfigureTrialStore(store domain.TrialStore) {
	s.trialStore = store
}

// ConfigureMailAccess branche la coupure des acces de boite au retrait d'un membre (fiche 91). Cablage : veridian_wiring.go.
func (s *veridianService) ConfigureMailAccess(m MailAccessCutter) {
	s.mailAccess = m
}

// ConfigureAccountGate branche la garde "compte supprime cote Hub" (CONTRAT-HUB 3.8). Cablage : veridian_wiring.go.
func (s *veridianService) ConfigureAccountGate(gate func(ctx context.Context, userID string) (bool, error)) {
	s.accountGate = gate
}

// bindProvisionOwner lie l'owner de provision a son hub_user_id. Un owner cree par cet appel
// est lie d'office (personne a detourner) ; un compte existant trouve par email n'est lie
// que si le Hub atteste l'adresse. Sans attestation l'appel reussit, sans lien.
func (s *veridianService) bindProvisionOwner(ctx context.Context, ownerID string, ownerCreated bool, input domain.ProvisionInput, source string) {
	if !ownerCreated && !input.EmailProven {
		return
	}
	s.bindHubUserID(ctx, ownerID, hubUserIDFromProvision(input), source)
}

// noterAdresse garde l'attestation du Hub (fiche 139). Best-effort : sans elle, l'adresse ne vaut que pour elle-même, et la suivante la repose.
func (s *veridianService) noterAdresse(ctx context.Context, userID, presentee string, attestee bool) (gardee bool) {
	if !attestee || s.effacement == nil {
		return false
	}
	err := adresseprouvee.Noter(ctx, s.effacement.DB, userID, presentee)
	if err != nil && s.logger != nil {
		s.logger.WithField("event", "adresse_prouvee").WithField("user_id", userID).WithField("error", err.Error()).Warn("Attestation du Hub non gardée")
	}
	return err == nil
}

// bindHubUserID pose le lien Hub d'un user au premier contact (§3.7). Best-effort :
// un conflit se journalise et ne bloque jamais la connexion, l'email reste la cle
// canonique. Le champ source permet de dire quel chemin a vu le conflit.
func (s *veridianService) bindHubUserID(ctx context.Context, userID, hubUserID, source string) error {
	if userID == "" || hubUserID == "" {
		return nil
	}
	err := s.userRepo.BackfillHubUserID(ctx, userID, hubUserID)
	if err == nil {
		return nil
	}
	if s.logger != nil {
		s.logger.WithFields(map[string]interface{}{
			"user_id":     userID,
			"hub_user_id": hubUserID,
			"source":      source,
			"mismatch":    errors.Is(err, domain.ErrHubUserIDMismatch),
			"error":       err.Error(),
		}).Warn("veridian: backfill hub_user_id failed (non-blocking §3.7)")
	}
	return err
}

// === Veridian patch — Couche 4 Bounce OAuth Hub (CONTRAT-HUB §6bis.8.3) ===
//
// IssueMagicLinkForHub genere une URL self-contained auto-login pour un user
// authentifie cote Hub (post-OAuth Google/Microsoft). Appele par le Hub en
// HMAC apres bounce OAuth reussi.
//
// Algorithme :
//  1. Lookup user par email (source de verite identite cross-app, cf §3.7).
//     User inconnu (sql.ErrNoRows / ErrUserNotFound) ou type != user
//     → ErrUserNotInApp (handler => 400 user_not_in_app).
//  2. Lister les workspaces du user. Aucun workspace → ErrUserNotInApp.
//  3. Picker le dernier actif (MAX(UpdatedAt) sur user_workspaces). Convention
//     Notifuse : pas de last_seen_at dedie, UpdatedAt sert de proxy "derniere
//     activite sur cette adhesion" (re-add, role change, etc.).
//  4. BuildAutoLoginURL avec hubSecret → token HMAC self-contained TTL 60s.
//
// Pas d'auto-creation de workspace (anti-pattern §6bis.2). Le Hub gere la
// redirection signup-app cote Hub via /dashboard?app=...&hint=signup.
//
// Resolution §3.7 : hub_user_id lie d'abord (l'humain a pu changer d'email cote
// Hub), email ensuite, avec backfill du lien au passage.
func (s *veridianService) IssueMagicLinkForHub(ctx context.Context, input domain.IssueMagicLinkInput) (*domain.IssueMagicLinkResponse, error) {
	if input.Email == "" {
		return nil, errors.New("email required")
	}
	if input.HubUserID == "" {
		return nil, errors.New("hub_user_id required")
	}

	// Step 1 : hub_user_id lie, sinon email (regle de jointure 1, §3.7).
	user, err := s.userRepo.GetUserByHubUserID(ctx, input.HubUserID)
	if err != nil {
		var notFound *domain.ErrUserNotFound
		if !errors.As(err, &notFound) {
			return nil, fmt.Errorf("lookup user by hub_user_id: %w", err)
		}
		user = nil
	}
	if user == nil {
		user, err = s.userRepo.GetUserByEmail(ctx, input.Email)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrUserNotInApp
			}
			errMsg := err.Error()
			if errMsg != "" && (strings.Contains(errMsg, "not found") || strings.Contains(errMsg, "no rows")) {
				return nil, ErrUserNotInApp
			}
			return nil, fmt.Errorf("lookup user by email: %w", err)
		}
		if user == nil {
			return nil, ErrUserNotInApp
		}
	}
	// Exclure les users non-humains (type=api_key) — coherent avec LookupByEmail.
	if user.Type != domain.UserTypeUser {
		return nil, ErrUserNotInApp
	}

	// Compte supprime cote Hub : aucun lien, comme un compte absent.
	if s.accountGate != nil {
		deleted, gerr := s.accountGate(ctx, user.ID)
		if gerr != nil {
			return nil, fmt.Errorf("account gate: %w", gerr)
		}
		if deleted {
			return nil, ErrUserNotInApp
		}
	}
	// Compte lie a un autre humain Hub : refus, aucun lien emis (3.7).
	if user.HubUserID != nil && *user.HubUserID != "" && *user.HubUserID != input.HubUserID {
		return nil, ErrHubUserIDConflict
	}
	// Le lien ne s'ecrit que si le Hub atteste l'adresse prouvee ; sinon le repli
	// par email connecte sans rien lier.
	if input.EmailProven && (user.HubUserID == nil || *user.HubUserID == "") {
		if err := s.bindHubUserID(ctx, user.ID, input.HubUserID, "issue_magic_link"); err != nil {
			if errors.Is(err, domain.ErrHubUserIDMismatch) {
				return nil, ErrHubUserIDConflict
			}
			// Autre erreur d'ecriture : la connexion continue, le lien sera repose.
		}
	}

	// Step 2 : lister workspaces.
	userWorkspaces, err := s.workspaceRepo.GetUserWorkspaces(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("get user workspaces: %w", err)
	}
	if len(userWorkspaces) == 0 {
		return nil, ErrUserNotInApp
	}

	// Step 3 : pick le dernier actif (MAX UpdatedAt). Si tie / vide, prend
	// le premier — deterministe pour les tests.
	latest := userWorkspaces[0]
	for _, uw := range userWorkspaces[1:] {
		if uw.UpdatedAt.After(latest.UpdatedAt) {
			latest = uw
		}
	}

	// Step 4 : BuildAutoLoginURL (token HMAC self-contained, TTL 60s).
	// Le Hub valide host *.veridian.site + https (cf. bounce-apps.ts).
	// Email LOCAL : la session se retrouve par users.email, qui peut differer de
	// input.Email quand le user a ete resolu par hub_user_id.
	autoLoginURL, _, err := domain.BuildAutoLoginURLEmprunt(s.apiEndpoint, s.hubSecret, latest.WorkspaceID, user.Email, input.Emprunt)
	if err != nil {
		// HUB_API_SECRET non configure → 500 cote handler.
		return nil, fmt.Errorf("build auto-login url: %w", err)
	}
	// Page demandee avant le rebond : suivie seulement si elle est sur l'origine de l'app. Sans elle, une personne de
	// plusieurs espaces n'est envoyee dans aucun : la console rouvre le dernier qu'elle a choisi ou le demande. `latest`
	// suit le dernier changement de ROLE, pas le dernier espace ouvert : une personne ajoutee chez un client y
	// atterrissait au rebond suivant (25/11/2026).
	nextPath := domain.ConsoleNextPath(s.apiEndpoint, input.Next)
	if nextPath == "" && len(userWorkspaces) > 1 {
		nextPath = domain.ConsoleChooseSpacePath
	}
	if nextPath != "" {
		autoLoginURL += "&next=" + url.QueryEscape(nextPath)
	}

	return &domain.IssueMagicLinkResponse{
		MagicLinkURL: autoLoginURL,
	}, nil
}
