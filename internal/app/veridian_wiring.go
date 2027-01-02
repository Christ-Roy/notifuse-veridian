package app

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	httpHandler "github.com/Notifuse/notifuse/internal/http"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/internal/veridian/accountgate"
	"github.com/Notifuse/notifuse/internal/veridian/activite"
	"github.com/Notifuse/notifuse/internal/veridian/birth"
	"github.com/Notifuse/notifuse/internal/veridian/boxaccess"
	boxaccessmod "github.com/Notifuse/notifuse/internal/veridian/boxaccess/module"
	"github.com/Notifuse/notifuse/internal/veridian/boxsend"
	"github.com/Notifuse/notifuse/internal/veridian/corbeille"
	"github.com/Notifuse/notifuse/internal/veridian/dbpool"
	"github.com/Notifuse/notifuse/internal/veridian/espacesuppr"
	"github.com/Notifuse/notifuse/internal/veridian/hubapi"
	"github.com/Notifuse/notifuse/internal/veridian/hubmail"
	"github.com/Notifuse/notifuse/internal/veridian/hubsignin"
	"github.com/Notifuse/notifuse/internal/veridian/hubusers"
	"github.com/Notifuse/notifuse/internal/veridian/iafils"
	"github.com/Notifuse/notifuse/internal/veridian/leader"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/refus"
	"github.com/Notifuse/notifuse/internal/veridian/relaycert"
	"github.com/Notifuse/notifuse/internal/veridian/relaysettings"
	"github.com/Notifuse/notifuse/internal/veridian/reveil"
	"github.com/Notifuse/notifuse/internal/veridian/sceaux"
	"github.com/Notifuse/notifuse/internal/veridian/smtprelay"
	"github.com/Notifuse/notifuse/internal/veridian/standing"
	"github.com/Notifuse/notifuse/internal/veridian/suppression"
	veridiantrial "github.com/Notifuse/notifuse/internal/veridian/trial"
	"github.com/Notifuse/notifuse/pkg/hub_discovery"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/ratelimiter"
	"github.com/Notifuse/notifuse/pkg/sceau"
	"github.com/Notifuse/notifuse/pkg/smtp_bridge"
)

// Point UNIQUE de câblage Veridian (lot L0, 29/10/2026). app.go l'appelle d'une seule ligne, en fin
// d'InitHandlers : tout le reste du code Veridian s'accroche ici, jamais dans app.go (fichier gelé,
// voir docs/veridian/MODULARITE.md).
//
// Ordre : (1) migrations Veridian manquantes (registre internal/migrations/veridian, suivi par
// numéro), (2) Wire de chaque capacité enregistrée (internal/veridian/<module>, par ordre de nom),
// (3) Start/Stop différés : Start une fois le serveur HTTP créé, Stop à l'annulation du contexte
// d'arrêt de l'application.

// WireVeridian câble toutes les capacités Veridian sur l'application initialisée.
func WireVeridian(a *App) error {
	// Clés des sceaux (liens de suivi, appels du planificateur), dérivées du secret de l'instance (fiche 113).
	sceau.Poser(a.config.Security.SecretKey)
	// Pool système à 10 au moins, pris dans DB_MAX_CONNECTIONS (internal/veridian/dbpool, 23/12).
	if n := dbpool.Appliquer(a.db, a.config.Database.MaxConnections); n > 0 && a.logger != nil {
		a.logger.WithField("system_pool", n).Info("Pool de la base système réglé")
	}
	if err := a.veridianInitHandlers(); err != nil {
		return err
	}
	a.veridianFollowLeader()
	if err := wireVeridian(a, veridianmig.Default, platform.Default); err != nil {
		return err
	}
	go func() {
		if waitServerCreated(a.GetShutdownContext(), a) {
			a.veridianStartBackground()
		}
	}()
	return nil
}

func wireVeridian(a *App, migs *veridianmig.Registry, caps *platform.Registry) error {
	if len(migs.List()) > 0 {
		if a.db == nil || a.veridianMockDB {
			// Assemblage de test (WithMockDB ou sans base) : pas de base réelle à migrer. En production
			// InitDB pose toujours a.db et veridianMockDB reste faux. Les migrations ont leurs propres tests.
			a.logger.Warn("veridian migrations: assemblage sans base réelle, migrations Veridian non jouées")
		} else {
			rep, err := migs.RunAll(context.Background(), a.db, workspaceSource{repo: a.workspaceRepo}, a.logger)
			if err != nil {
				return fmt.Errorf("veridian migrations: %w", err)
			}
			if len(rep.Failures) > 0 {
				// Journalisé en erreur par RunAll ; le démarrage continue (base orpheline ou injoignable).
				a.logger.WithField("failures", len(rep.Failures)).Error("veridian migrations: workspaces en échec, rejoués au prochain démarrage")
			}
			a.veridianPrepareShared(migs)
		}
	}

	host := &veridianHost{a: a}
	capabilities := caps.List()
	for _, c := range capabilities {
		if err := safeWire(c, host); err != nil {
			return fmt.Errorf("veridian capability %q: %w", c.Name, err)
		}
		a.logger.WithField("capability", c.Name).Info("Veridian capability wired")
	}
	if len(capabilities) > 0 {
		go runLifecycle(a, host, capabilities)
	}
	return nil
}

func safeWire(c platform.Capability, h platform.Host) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return c.Wire(h)
}

// runLifecycle démarre les capacités quand le serveur existe et les arrête à l'arrêt de l'application.
func runLifecycle(a *App, h platform.Host, caps []platform.Capability) {
	ctx := a.GetShutdownContext()
	if !waitServerCreated(ctx, a) {
		return
	}
	for _, c := range caps {
		if c.Start == nil {
			continue
		}
		go func(c platform.Capability) {
			defer func() {
				if r := recover(); r != nil {
					a.logger.WithField("capability", c.Name).WithField("panic", fmt.Sprint(r)).Error("Veridian capability Start panicked")
				}
			}()
			if err := c.Start(ctx, h); err != nil {
				a.logger.WithField("capability", c.Name).WithField("error", err).Error("Veridian capability Start failed")
			}
		}(c)
	}
	<-ctx.Done()
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, c := range caps {
		if c.Stop == nil {
			continue
		}
		if err := c.Stop(stopCtx); err != nil {
			a.logger.WithField("capability", c.Name).WithField("error", err).Warn("Veridian capability Stop failed")
		}
	}
}

// waitServerCreated attend que Start() ait créé le serveur HTTP (sondage : le canal serverStarted
// d'App est refermé puis recréé par Start(), il ne se prête pas à une attente avant Start).
func waitServerCreated(ctx context.Context, a *App) bool {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		if a.IsServerCreated() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
}

// veridianMigrateWorkspace joue sur la base d'un espace les migrations qu'il n'a pas reçues.
func (a *App) veridianMigrateWorkspace(migs *veridianmig.Registry) reveil.Migrate {
	return func(ctx context.Context, id string) error {
		if shared, err := veridianIsShared(ctx, a.workspaceRepo, id); shared || err != nil {
			return err // schéma commun, déjà à jour
		}
		conn, err := workspaceSource{repo: a.workspaceRepo}.Conn(ctx, id)
		if err != nil {
			return err
		}
		played, err := migs.ApplyWorkspace(ctx, conn, id)
		a.logger.WithFields(map[string]interface{}{"workspace_id": id, "played": fmt.Sprint(played)}).Info("veridian migrations: espace réveillé")
		return err
	}
}

// workspaceSource adapte le dépôt de workspaces au runner de migrations.
type workspaceSource struct{ repo domain.WorkspaceRepository }

func (s workspaceSource) IDs(ctx context.Context) ([]string, error) {
	if s.repo == nil {
		return nil, nil
	}
	list, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(list))
	for _, w := range list {
		shared, err := veridianIsShared(ctx, s.repo, w.ID)
		if err != nil {
			return nil, err
		}
		if !shared { // base partagée : son schéma est commun, migré une fois (veridian_shared.go, fiche 119)
			ids = append(ids, w.ID)
		}
	}
	return ids, nil
}

func (s workspaceSource) Conn(ctx context.Context, id string) (*sql.DB, error) {
	return s.repo.GetConnection(ctx, id)
}

// veridianHost : adaptateur App -> platform.Host.
type veridianHost struct{ a *App }

var _ platform.Host = (*veridianHost)(nil)

func (h *veridianHost) Config() *config.Config { return h.a.config }
func (h *veridianHost) Logger() logger.Logger  { return h.a.logger }
func (h *veridianHost) DB() *sql.DB            { return h.a.db }
func (h *veridianHost) Mux() *http.ServeMux    { return h.a.mux }

func (h *veridianHost) JWTSecret() func() ([]byte, error) {
	return func() ([]byte, error) {
		if len(h.a.config.Security.JWTSecret) == 0 {
			return nil, fmt.Errorf("JWT secret not configured")
		}
		return h.a.config.Security.JWTSecret, nil
	}
}

// RequireAuth : l'authentification de l'application, inchangée. Le jeton du Hub (ES256) est traduit en jeton natif au niveau
// du mux (veridianWrapHandler, fiche 110) : aucune route n'a besoin de le connaître.
func (h *veridianHost) RequireAuth() func(http.Handler) http.Handler {
	return middleware.NewAuthMiddleware(h.JWTSecret()).RequireAuth()
}

func (h *veridianHost) AuthService() *service.AuthService { return h.a.authService }

func (h *veridianHost) UserService() domain.UserServiceInterface {
	if h.a.userService == nil {
		return nil
	}
	return h.a.userService
}

func (h *veridianHost) WorkspaceRepository() domain.WorkspaceRepository { return h.a.workspaceRepo }
func (h *veridianHost) ContactRepository() domain.ContactRepository     { return h.a.contactRepo }
func (h *veridianHost) MessageHistoryRepository() domain.MessageHistoryRepository {
	return h.a.messageHistoryRepo
}
func (h *veridianHost) EmailQueueRepository() domain.EmailQueueRepository { return h.a.emailQueueRepo }
func (h *veridianHost) EmailService() *service.EmailService               { return h.a.emailService }
func (h *veridianHost) TemplateService() domain.TemplateService           { return h.a.templateService }
func (h *veridianHost) WebhookEmitter() domain.WebhookEmitter             { return h.a.veridianWebhookEmitter }
func (h *veridianHost) IMAPPoller() *queue.VeridianIMAPPollerService      { return h.a.veridianIMAPPoller }
func (h *veridianHost) EmailQueueWorker() *queue.EmailQueueWorker         { return h.a.emailQueueWorker }
func (h *veridianHost) ShutdownContext() context.Context                  { return h.a.GetShutdownContext() }

// IsLeader : vrai si cet exemplaire mène (posé par veridianFollowLeader). Sans porte posée : faux.
func (h *veridianHost) IsLeader() bool {
	return h.a.veridianLeaderGate != nil && h.a.veridianLeaderGate.Leads()
}

// InboundWebhookEventService et AutomationRepository : la chaîne des rebonds (internal/veridian/bounces).
func (h *veridianHost) InboundWebhookEventService() *service.InboundWebhookEventService {
	return h.a.inboundWebhookEventService
}
func (h *veridianHost) AutomationRepository() domain.AutomationRepository { return h.a.automationRepo }

// ReplyService : détection de réponse, aussi depuis les messages déjà rangés (internal/veridian/replystop).
func (h *veridianHost) ReplyService() *service.VeridianReplyService { return h.a.veridianReplyService }

// RateLimiter et RelayTLSConfig : le serveur IMAP des boîtes louées (fiche 84). Même certificat que le relais SMTP.
func (h *veridianHost) RateLimiter() *ratelimiter.RateLimiter { return h.a.rateLimiter }
func (h *veridianHost) BoxSender() *boxsend.Sender            { return h.a.veridianBoxSend }
func (h *veridianHost) RelayTLSConfig() (*tls.Config, error) {
	if !h.a.config.SMTPBridge.Enabled || h.a.config.SMTPBridge.TLSMode == smtp_bridge.ModeOff {
		return nil, fmt.Errorf("certificat du relais absent (bridge SMTP sans TLS)")
	}
	return smtp_bridge.SetupTLS(smtp_bridge.TLSConfig{
		CertBase64: h.a.config.SMTPBridge.TLSCertBase64,
		KeyBase64:  h.a.config.SMTPBridge.TLSKeyBase64,
		Logger:     h.a.logger,
		Source:     h.a.veridianRelayCertSource(),
	})
}

// ============================================================================================
// Câblage historique déplacé de app.go (lot L0 jalon 2, 29/10/2026). Contenu identique, aux
// mêmes étapes d'initialisation : veridianInitRepositories en fin d'InitRepositories,
// veridianInitServices en fin d'InitServices, veridianInitHandlers au début de WireVeridian
// (fin d'InitHandlers), veridianStartBackground quand le serveur est créé.
// ============================================================================================

// veridianState : l'état Veridian de l'App. Embarqué dans App : a.veridianXxx continue de
// fonctionner, aucun appelant à modifier.
type veridianState struct {
	veridianMockDB             bool        // posé par WithMockDB : assemblage de test, les migrations Veridian ne sont pas jouées
	veridianLeaderGate         leader.Gate // porte « cet exemplaire mène » (veridianFollowLeader), lue par les travaux de fond
	veridianPlanRepo           domain.VeridianPlanRepository
	veridianIdempotencyRepo    domain.VeridianIdempotencyRepository
	veridianAPIKeyGraceRepo    domain.VeridianAPIKeyGraceRepository  // Lot K — grace period rotate-api-key
	agentInstallTokenRepo      domain.AgentInstallTokenRepository    // mission "API & agents" (2026-10-03)
	veridianFrozenMemberRepo   domain.VeridianFrozenMemberRepository // §5.21 — freeze member per-user
	veridianIMAPUIDSeenRepo    domain.VeridianIMAPUIDSeenRepository  // Lot 1 cold — idempotence poller IMAP (V50)
	veridianContactReplyRepo   domain.VeridianContactReplyRepository // Lot 3 cold — signal durable stop-on-reply (V51)
	veridianService            domain.VeridianService
	veridianWebhookEmitter     domain.WebhookEmitter
	veridianPaywallCache       *middleware.PaywallCache                   // partage middleware paywall + handler invalidate
	veridianFrozenCache        *middleware.FrozenMemberCache              // partage middleware frozen + handler freeze/unfreeze invalidate
	veridianPricingSync        *service.VeridianPricingSyncService        // catalogue pricing Hub (lot O 2026-05-21)
	veridianTestTenantsCleanup *service.VeridianTestTenantsCleanupService // cron auto-cleanup orphans staging (2026-05-24)
	veridianIMAPPoller         *queue.VeridianIMAPPollerService           // Lot 1 cold — poller IMAP self-service (réception bounces/réponses)
	veridianReplyService       *service.VeridianReplyService              // Lot 3 cold — détection réponse + exit séquence (stop-on-reply)
	veridianBoxSend            *boxsend.Sender                            // SMTP des boîtes louées (fiche 84), nil = désactivé
	veridianRelay              *smtprelay.Relay                           // relais SMTP de soumission (fiche 71), nil = désactivé
	veridianRelayHolder        *relaycert.Holder                          // certificat du bridge géré par l'app (fiche 71), créé à la demande
	veridianRelayCertManager   *relaycert.Manager                         // renouvellement du certificat géré par l'app, nil = non géré
}

// veridianInitRepositories : dépôts Veridian et décorateur de quota (fin d'InitRepositories).
func (a *App) veridianInitRepositories() {
	// === Veridian patch === Wrap messageHistoryRepo with quota increment
	// decorator. Le decorator incrémente veridian_plan.emails_sent_this_month
	// apres chaque Create reussi → paywall middleware peut enforcer le quota
	// mensuel. Sans cette decoration, le compteur reste a 0 et le paywall ne
	// bloque jamais sur le quota (bug détecté 2026-05-20).
	// veridianPlanRepo est créé plus bas dans la fonction (ligne ~450) — on
	// le crée maintenant en avance pour pouvoir wrapper.
	a.veridianPlanRepo = repository.NewVeridianPlanRepository(a.db)
	a.messageHistoryRepo = repository.NewVeridianMessageHistoryDecorator(a.messageHistoryRepo, a.veridianPlanRepo, a.logger)

	// Compte supprimé côté Hub à partir d'une date : aucune session ne s'ouvre, aucune ne vaut (fiche 91). Une date absente en production ou
	// illisible empêche le démarrage (capacité « accountgate ») ; la garde n'est jamais éteinte.
	a.authRepo = &accountgate.Auth{AuthRepository: a.authRepo, DB: a.db}
	a.userRepo = &accountgate.Users{UserRepository: a.userRepo, DB: a.db}

	// VER-220 : aucune adresse de contact abîmée n'entre en base, quelle que soit la voie
	// (inscription publique, événements, préférences écrivent sans passer par Contact.Validate).
	a.contactRepo = repository.NewVeridianContactEmailGuard(a.contactRepo)

	// === Veridian patches ===
	// veridianPlanRepo est deja initialise plus haut (avant le decorator
	// messageHistoryRepo). On garde juste l'init du repo idempotency ici.
	a.veridianIdempotencyRepo = repository.NewVeridianIdempotencyRepository(a.db)

	// === Veridian patch — Lot K (2026-05-21) === Grace period repo pour
	// rotate-api-key (CONTRAT-HUB §5.15). Voir migration V41 + service
	// VeridianAPIKeyGraceCleanupService.
	a.veridianAPIKeyGraceRepo = repository.NewVeridianAPIKeyGraceRepository(a.db)

	// === Veridian patch — mission "API & agents" (2026-10-03) === Repo pour
	// la table agent_install_tokens (migration V59) : jetons d'installation
	// à usage unique du parcours "Brancher mon agent".
	a.agentInstallTokenRepo = repository.NewAgentInstallTokenRepository(a.db)

	// === Veridian patch — Freeze member per-user (CONTRAT-HUB §5.21, 2026-05-25) ===
	// Repo Postgres pour la table veridian_frozen_members (migration V47).
	// Utilise par : (a) service.FreezeMember/UnfreezeMember, (b) middleware
	// paywall per-user pour decider 402 user_frozen vs reads obfusques.
	a.veridianFrozenMemberRepo = repository.NewVeridianFrozenMemberRepository(a.db)

	// === Veridian patch — Lot 1 sprint cold (2026-06-15) === Repo Postgres pour
	// l'idempotence du poller IMAP self-service (table système
	// veridian_imap_uid_seen, migration V50). Consommé par le poller pour ne
	// jamais re-dispatcher un UID déjà traité aux lots downstream (bounce-loop,
	// stop-on-reply). Cf. internal/domain/veridian_imap_integration.go.
	a.veridianIMAPUIDSeenRepo = repository.NewVeridianIMAPUIDSeenRepository(a.db)

	// === Veridian patch — Lot 3 sprint cold (2026-06-15) === Repo Postgres pour
	// le signal durable stop-on-reply (table workspace veridian_contact_reply,
	// migration V51). Source de vérité "ce contact a répondu", consommée par le
	// gate d'exit de séquence (Lot 9) via ColdReplyChecker et par l'exit actif des
	// automations. Cf. internal/domain/veridian_contact_reply.go.
	a.veridianContactReplyRepo = repository.NewVeridianContactReplyRepository(a.workspaceRepo)
}

// veridianInitServices : services, collaborateurs de worker et d'exécuteur, émetteur webhook (fin d'InitServices).
func (a *App) veridianInitServices(automationExecutor *service.AutomationExecutor) {
	a.veridianInitSMTPRelay()
	a.veridianInitRelayCert()
	// === Veridian patch — mission "API & agents" (2026-10-03) ===
	a.workspaceService.SetAgentInstallTokenRepository(a.agentInstallTokenRepo)

	a.emailQueueWorker.SetAutomationSendGuard(
		a.automationRepo,
		a.contactListRepo,
		a.veridianContactReplyRepo,
	)

	// Veridian: rendu au depilage (le contenu des automations suit le modele courant).
	a.emailQueueWorker.SetQueuedEmailRenderer(service.NewVeridianQueueEmailRenderer(
		a.templateRepo,
		a.listRepo,
		a.contactRepo,
		a.automationRepo,
		a.config.APIEndpoint,
	))

	// Veridian (fiche 62, lot 1) : journal des decisions d'envoi (niveau par workspace,
	// "transitions" par defaut). Best-effort, retention opportuniste, aucune tache planifiee.
	a.emailQueueWorker.SetDecisionLog(repository.NewVeridianSendDecisionRepository(a.workspaceRepo))

	// === Veridian patch — Lot 3 sprint cold (2026-06-15) === Service stop-on-reply.
	// Détecte les réponses prospect (consommées via le poller IMAP, branché plus bas)
	// et pose le signal 'replied' + exit actif des automations. Il EST aussi le
	// ColdReplyChecker du Lot 9 : injecté dans l'executor via SetColdReplyChecker pour
	// que le gate d'exit de séquence sorte un contact dès qu'il a répondu, y compris
	// au milieu d'un délai de relance. Cf. internal/service/veridian_reply_service.go.
	a.veridianReplyService = service.NewVeridianReplyService(
		a.veridianContactReplyRepo,
		a.messageHistoryRepo,
		a.contactRepo,
		a.automationRepo,
		a.contactTimelineRepo,
		a.logger,
	)

	// Branche le checker stop-on-reply (Lot 3) sur le gate d'exit cold (Lot 9).
	automationExecutor.SetColdReplyChecker(a.veridianReplyService)
	// Veridian lot 0 : le nœud webhook déchiffre son secret avec la passphrase serveur.
	automationExecutor.SetWebhookSecretKey(a.config.Security.SecretKey)
	// Veridian fix 2026-09-29 (todo/done/2026-09-29-automation-advance-on-send-only.md) :
	// le noeud email ne fait plus avancer le contact a l'enqueue - il reste parque
	// (status=sending) jusqu'a ce que le worker de la file confirme l'issue reelle
	// de l'envoi. Ces callbacks ferment la boucle : avance seulement si le SMTP a
	// vraiment accepte, sortie avec raison sur rejet definitif / retries epuises,
	// aucun changement si le gate reporte (cap/warmup/fenetre) - le contact reste
	// parque, la file retente seule en arriere-plan.
	a.emailQueueWorker.SetCallbacks(automationExecutor.HandleEmailSent, automationExecutor.HandleEmailFailed)

	// === Veridian patches ===
	a.veridianWebhookEmitter = service.NewVeridianWebhookEmitter(
		a.config.HubWebhookURL,
		a.config.HubWebhookSecret,
		a.logger,
	)
	// === Veridian patch — events comportementaux cold↔web (2026-06-17) ===
	// Le Hub a livré un réconciliateur de scoring prospect (ingestProspectEvent) qui
	// attend email.opened/clicked/replied. On injecte l'emitter (créé ci-dessus) dans
	// les services qui détiennent la donnée d'engagement : EmailService (open/click via
	// les pixels /t/ et redirects /r/) et VeridianReplyService (reply via le poller IMAP).
	// DI optionnelle nil-safe : emitter noop si HUB_WEBHOOK_URL/SECRET absents.
	a.emailService.SetVeridianWebhookEmitter(a.veridianWebhookEmitter)
	if a.veridianReplyService != nil {
		a.veridianReplyService.SetVeridianWebhookEmitter(a.veridianWebhookEmitter)
	}
	// Veridian (fiche 78) : redirection des reponses humaines vers les adresses du profil.
	// Envoi par le transport du profil (EmailService), journal dans la base du workspace.
	if a.veridianReplyService != nil {
		replyForwarder := service.NewVeridianReplyForwarder(
			repository.NewVeridianReplyForwardRepository(a.workspaceRepo),
			a.workspaceRepo,
			a.emailService,
			a.logger,
		)
		// Transport de service (24/11/2026) : le SMTP systeme de Notifuse, celui des codes de connexion.
		replyForwarder.SetSystemTransport(func() *domain.EmailProvider { return veridianSystemTransport(a.config.SMTP) })
		// Rejeu natif (11/11/2026) : tache recurrente par workspace dans la file de taches du fork, creee a la
		// demande ; elle survit aux redemarrages (table tasks) et reprend les copies pending/retry/deferred.
		replyForwarder.SetTaskEnsurer(service.NewVeridianReplyForwardTaskEnsurer(a.taskRepo))
		a.taskService.RegisterProcessor(service.NewVeridianReplyForwardTaskProcessor(replyForwarder, a.logger))
		a.veridianReplyService.SetReplyForwarder(replyForwarder)
	}
	// V38 : injecter le webhook emitter dans le plan repo pour que
	// IncrementEmailsSent puisse émettre tenant.activity_threshold_reached
	// quand le seuil 5 mails est franchi. Le repo est créé en ligne 435
	// avant le service (besoin de décorateur messageHistoryRepo), mais
	// l'emitter est créé ici — on le patch via WithWebhookEmitter.
	a.veridianPlanRepo = repository.WithWebhookEmitter(a.veridianPlanRepo, a.veridianWebhookEmitter, a.logger)
	a.veridianPlanRepo = reveil.Wrap(a.veridianPlanRepo, a.veridianMigrateWorkspace(veridianmig.Default)) // un espace restauré : son schéma d'abord
	a.veridianService = service.NewVeridianService(
		a.workspaceService,
		a.workspaceRepo,
		a.userService,
		a.userRepo,
		a.veridianPlanRepo,
		a.veridianWebhookEmitter,
		a.config.VeridianDefaultPlan,
		a.config.RootEmail,
		a.config.APIEndpoint,
		a.config.HubAPISecret,
		a.logger,
	)

	// === Veridian patch — Lot K (2026-05-21) === Injecter le grace repo
	// post-construction (CONTRAT-HUB §5.15 rotate-api-key). Sans ça,
	// RotateAPIKey retournera ErrAPIKeyGraceRepoNotConfigured.
	if a.veridianAPIKeyGraceRepo != nil {
		if err := service.ConfigureAPIKeyGraceSupport(a.veridianService, a.veridianAPIKeyGraceRepo); err != nil {
			a.logger.WithField("error", err.Error()).Warn("ConfigureAPIKeyGraceSupport failed — rotate-api-key endpoint disabled")
		}
	}

	// === Veridian patch — Freeze member per-user (2026-05-25) === Injecter
	// le frozen_member repo post-construction (CONTRAT-HUB §5.21). Sans ça,
	// FreezeMember/UnfreezeMember retournent ErrFrozenMemberRepoNotConfigured.
	if a.veridianFrozenMemberRepo != nil {
		if err := service.ConfigureFrozenMemberSupport(a.veridianService, a.veridianFrozenMemberRepo); err != nil {
			a.logger.WithField("error", err.Error()).Warn("ConfigureFrozenMemberSupport failed — freeze/unfreeze-member endpoints disabled")
		}
	}

	// === Veridian patch — 2026-05-23 === Injecter templateService +
	// transactionalNotificationService pour le seed du template
	// invitation-prospection au Provision (cf. veridian_seed_templates.go).
	// Best-effort : si non câblé, le seed est skippé silencieusement.
	if a.templateService != nil && a.transactionalNotificationService != nil {
		if err := service.ConfigureSeedTemplatesSupport(a.veridianService, a.templateService, a.transactionalNotificationService); err != nil {
			a.logger.WithField("error", err.Error()).Warn("ConfigureSeedTemplatesSupport failed — invitation-prospection seed disabled")
		}
	}
}

// veridianInitHandlers : handlers et routes Veridian (fin d'InitHandlers).
// veridianWireHealth cable la sonde dediee de /healthz (pas en assemblage de test : pas de vraie base).
func (a *App) veridianWireHealth() {
	if a.db != nil && !a.veridianMockDB {
		httpHandler.SetHealthDSN(database.GetSystemDSN(&a.config.Database))
	}
}

func (a *App) veridianInitHandlers() error {
	// Sonde de sante sur une connexion dediee, hors du pool (fiche 81) : /healthz distingue « base injoignable »
	// de « pool coince » et ne fait plus redemarrer la tache apres une bascule de la grappe.
	a.veridianWireHealth()
	getJWTSecret := func() ([]byte, error) {
		if len(a.config.Security.JWTSecret) == 0 {
			return nil, fmt.Errorf("JWT secret not configured")
		}
		return a.config.Security.JWTSecret, nil
	}

	// === Veridian patch — mission "API & agents" (2026-10-03) === Routes
	// publiques /agent/* (install.sh, CLI, skill) + échange de jeton
	// d'installation. apiHost derive de APIEndpoint (jamais du Host client).
	agentAPIHost := strings.TrimPrefix(strings.TrimPrefix(a.config.APIEndpoint, "https://"), "http://")
	if idx := strings.Index(agentAPIHost, "/"); idx != -1 {
		agentAPIHost = agentAPIHost[:idx]
	}
	agentHandler := httpHandler.NewAgentHandler(
		a.workspaceService,
		a.logger,
		a.config.AgentCLIBinaryPath,
		agentAPIHost,
	)
	agentHandler.RegisterRoutes(a.mux)

	// === Veridian patch ===
	// On route les endpoints analytics via le wrapper veridian pour aligner le
	// error-shape sur le standard {"error": "<string>"} (l'upstream renvoyait
	// {"error": true, "message": ...}). Cf. veridian_analytics_handler.go +
	// ticket todo/2026-06-17-analytics-handler-error-shape-non-standard.md.
	// Le handler upstream NewAnalyticsHandler n'est PLUS enregistré dans le mux
	// (le wrapper prend les mêmes routes /api/analytics.query + .schemas — les
	// enregistrer tous les deux ferait paniquer le mux sur un pattern dupliqué).
	analyticsHandler := httpHandler.NewVeridianAnalyticsHandler(
		a.analyticsService,
		getJWTSecret,
		a.logger,
	)
	analyticsHandler.RegisterRoutes(a.mux)

	// === Veridian patches ===
	// 6 endpoints /api/tenants/* proteges par middleware HMAC Hub.
	// Si HUB_API_SECRET vide, RegisterRoutes attache quand meme les routes
	// mais le middleware renverra 503 (mode self-hosted, Hub absent).
	//
	// PaywallCache partage : injecte ici dans VeridianHandler ET passe au
	// middleware paywall en Start(). Permet a /api/veridian/admin/cache/invalidate
	// de purger une entree sans attendre le TTL (60s). Critique pour reduire
	// le wall-clock e2e CI paywall (gain ~5min/run).
	a.veridianPaywallCache = middleware.NewPaywallCache()
	// === Veridian patch — Freeze member per-user (2026-05-25) === Cache
	// partage middleware frozen + handler freeze/unfreeze. Permet
	// l'invalidation immediate post-mutation sans attendre le TTL 60s
	// (critique pour les E2E qui freeze puis ecrit immediatement).
	a.veridianFrozenCache = middleware.NewFrozenMemberCache()
	veridianHandler := httpHandler.NewVeridianHandler(a.veridianService, a.logger)
	veridianHandler.SetPaywallCache(a.veridianPaywallCache)
	veridianHandler.SetFrozenCache(a.veridianFrozenCache)
	veridianHandler.SetIdempotencyRepo(a.veridianIdempotencyRepo)

	// === Veridian patch — lot O (2026-05-21) ===
	// Cache pricing Hub : fetch + cron 1h, log warn divergence. Best-effort
	// (si Hub down, on garde le cache precedent et on continue avec les
	// valeurs hardcodees `domain.DefaultPlanLimits`). Le service est demarre
	// plus bas (cf. bloc "Start Veridian pricing sync"). Le handler debug
	// /api/veridian/admin/pricing-cache expose le snapshot du cache.
	//
	// L'URL est derivee de HUB_BASE_URL (host public Veridian = app.veridian.site
	// en prod, hub.staging.veridian.site en staging) pour rester alignee sur le
	// reste du cablage Hub (invitation client, webhooks). Avant le 2026-06-13 on
	// passait "" -> le service tombait sur un default `hub.veridian.site` qui
	// n'existe PAS en DNS public -> `VeridianPricingSync: fetch failed` en boucle,
	// cache jamais rafraichi (cf. todo/done pricing-sync-dns-hub-failed). Si
	// HUB_BASE_URL est vide (self-hosted sans Hub), pricingURL reste "" et le
	// service applique son default constant (corrige).
	pricingURL := ""
	if a.config.HubBaseURL != "" {
		pricingURL = strings.TrimRight(a.config.HubBaseURL, "/") + "/api/pricing/plans"
	}
	a.veridianPricingSync = service.NewVeridianPricingSyncService(pricingURL, nil, a.logger, 0)
	veridianHandler.SetPricingSync(a.veridianPricingSync)

	// === Veridian patch — 2026-05-24 — cron auto-cleanup orphans staging ===
	// Garde-fou strict : ne tourne QUE si cfg.Environment == "staging". Sur
	// prod / dev / demo / vide, NewVeridianTestTenantsCleanupService est
	// instancie quand meme (pour que le handler stats puisse retourner
	// enabled:false), mais Start() est un no-op silencieux. Cf.
	// todo/2026-05-24-staging-db-pool-orphan-cleanup-auto.md.
	a.veridianTestTenantsCleanup = service.NewVeridianTestTenantsCleanupService(
		a.veridianService,
		a.workspaceRepo,
		a.logger,
		a.config.Environment,
		0, // 0 = default 30 min
	)
	veridianHandler.SetTestTenantsCleanup(a.veridianTestTenantsCleanup)

	// === Veridian patch — 2026-06-15 === Endpoint de test cold lifecycle
	// (POST /api/veridian/admin/cold-simulate). STAGING-ONLY (l'env est passé
	// au handler qui refuse en 503 hors staging). Branche le VRAI service
	// stop-on-reply (a.veridianReplyService) + le repo message_history réel +
	// le workspace repo (secret key pour chiffrer message_data au seed). Les
	// E2E cold-lifecycle.spec.ts frappent cet endpoint pour valider stop-on-reply
	// et le cap destinataire sans envoi de mail ni IMAP réel.
	veridianHandler.SetColdSimulate(
		a.veridianReplyService,
		a.messageHistoryRepo,
		a.workspaceRepo,
		a.config.Environment,
	)

	// === Veridian patch — 2026-06-18 — DROP FORCE de rattrapage + GC orphelins ===
	// (todo/2026-06-17-orphan-workspaces-staging-db-starvation.md)
	// (1) Active le DROP DATABASE ... WITH (FORCE) de rattrapage dans wipeOneTenant
	//     (le DROP upstream sans FORCE échoue sur la race de connexions worker →
	//     689 bases orphelines staging). Préfixe = config.Database.Prefix. Actif
	//     PARTOUT (le rattrapage n'est jamais destructif sur une base à record).
	// (2) Endpoint GC STAGING-ONLY POST/GET /api/veridian/admin/gc-orphan-workspace-dbs
	//     qui DROP les bases physiques sans record (FORCE, séquentiel, exclut canary).
	//     Le handler gate sur a.config.Environment == "staging" (503 sinon).
	// Détection par type-assertion (le service concret *veridianService est
	// non-exporté ; ces capacités sont des méthodes veridian_*).
	if cleaner, ok := a.veridianService.(interface{ ConfigureWorkspaceDBCleanup(string) }); ok {
		cleaner.ConfigureWorkspaceDBCleanup(a.config.Database.Prefix)
	}
	// === Veridian patch 2026-10-30 === co-owner par defaut de chaque espace
	// (VERIDIAN_DEFAULT_CO_OWNER_EMAIL ; vide = desactive).
	if coOwner, ok := a.veridianService.(interface{ ConfigureDefaultCoOwner(string) }); ok {
		coOwner.ConfigureDefaultCoOwner(a.config.VeridianDefaultCoOwnerEmail)
	}
	// Effacement immédiat demandé par le Hub (fiche 139), après le co-propriétaire d'office : il n'est pas un « autre membre ».
	if e, ok := a.veridianService.(interface{ ConfigureEffacement(*sql.DB) }); ok && a.db != nil {
		e.ConfigureEffacement(a.db)
	}
	// Statut d'essai du Hub (CONTRAT-BILLING v2 §3, V72) : stocke et rendu dans la decouverte, jamais applique.
	if trialed, ok := a.veridianService.(interface{ ConfigureTrialStore(domain.TrialStore) }); ok && a.db != nil {
		trialed.ConfigureTrialStore(&veridiantrial.Store{DB: a.db})
	}
	// Id de tenant du Hub (V73) appris par update-plan : le MCP relie son claim tenant_id au workspace.
	if hubbed, ok := a.veridianService.(interface{ ConfigureHubTenantStore(domain.HubTenantStore) }); ok && a.db != nil {
		hubbed.ConfigureHubTenantStore(&veridiantrial.Store{DB: a.db})
	}
	// Compte supprime cote Hub (POST /api/hub/users/sync deleted:true) : plus de lien de connexion.
	if gated, ok := a.veridianService.(interface {
		ConfigureAccountGate(func(context.Context, string) (bool, error))
	}); ok && a.db != nil {
		gated.ConfigureAccountGate(func(ctx context.Context, userID string) (bool, error) {
			var deleted bool
			err := a.db.QueryRowContext(ctx, `SELECT hub_deleted_at IS NOT NULL FROM users WHERE id = $1`, userID).Scan(&deleted)
			if errors.Is(err, sql.ErrNoRows) {
				return false, nil
			}
			return deleted, err
		})
	}
	// Réinscription avec l'adresse d'un compte supprimé au Hub : l'ancienne fiche la rend, et rien d'autre (fiche 89).
	if again, ok := a.veridianService.(interface {
		ConfigureFreeAddress(func(ctx context.Context, hubUserID, email string) error)
	}); ok && a.db != nil {
		again.ConfigureFreeAddress(func(ctx context.Context, hubUserID, email string) error {
			old, err := (&hubusers.SQLStore{DB: a.db}).FreeDeletedAddress(ctx, hubUserID, email)
			if old != "" {
				a.logger.WithFields(map[string]interface{}{"audit": "adresse_rendue", "old_user_id": old, "hub_user_id": hubUserID}).Info("compte supprimé au Hub : adresse rendue à la nouvelle personne")
			}
			return err
		})
	}
	// Espace neuf : les relances partent dans le fil du premier mail (fiche 65).
	if born, ok := a.veridianService.(interface {
		ConfigureBirthDefaults(func(ctx context.Context, workspaceID string) error)
	}); ok && a.db != nil {
		born.ConfigureBirthDefaults(func(ctx context.Context, workspaceID string) error { return birth.Defaults(ctx, a.db, workspaceID) })
	}
	// Accès de boîte (IMAP, SMTP) d'un membre retiré ou gelé : fermés, connexions ouvertes comprises (fiche 91).
	if cut, ok := a.veridianService.(interface {
		ConfigureMailAccess(service.MailAccessCutter)
	}); ok && a.db != nil {
		cut.ConfigureMailAccess(&boxaccess.Guard{Store: boxaccess.NewStore(a.db), WS: a.workspaceRepo, Standing: &standing.Store{DB: a.db}})
	}
	// Fils de « Mon IA » : supprimes avec leur organisation ou leur membre (CONTRAT-HUB §5.24, fiche 99).
	if fils, ok := a.veridianService.(interface{ ConfigureIAFils(service.IAFilsCleaner) }); ok && a.db != nil {
		fils.ConfigureIAFils(&iafils.Store{DB: a.db})
	}
	if gcRunner, ok := a.veridianService.(httpHandler.VeridianOrphanDBGCRunner); ok {
		veridianHandler.SetOrphanDBGC(gcRunner, a.config.Environment)
	}
	// Route admin email-integration.verify (HMAC) : transport reel vers un 'to' libre.
	veridianHandler.SetEmailIntegrationVerifier(a.emailService)
	// Export opérateur SMTP/IMAP (HMAC seul, fiche docs/claude/52).
	veridianHandler.SetIntegrationExporter(a.emailService)

	// === Veridian patch — Lot 1 sprint cold (2026-06-15) — poller IMAP ===
	// BRIQUE FONDATRICE. Poll les boîtes IMAP configurées (Integration de type
	// "imap" par workspace) et dispatche les messages neufs aux consumers
	// enregistrés par les lots downstream (bounce-loop, stop-on-reply) via
	// RegisterConsumer. Best-effort, démarré dans Start().
	//
	// 🔌 LOTS 2/3 — POINT D'ENREGISTREMENT : ajouter ICI, juste après la
	// création, vos appels :
	//     a.veridianIMAPPoller.RegisterConsumer(<votreConsumer>)
	// Tant qu'AUCUN consumer n'est enregistré, Start() est un no-op volontaire
	// (poller une boîte pour dispatcher à personne = travail inutile). Le poller
	// s'active automatiquement dès qu'un consumer est branché ici.
	a.veridianIMAPPoller = queue.NewVeridianIMAPPollerService(
		a.workspaceRepo,
		a.veridianIMAPUIDSeenRepo,
		a.logger,
		0, // 0 = default tick 30s
		0, // 0 = default lookback 7j
	)

	// Lot 2 cold — bounce-loop : DÉBRANCHÉ le 22/11/2026 (VER-220). La chaîne des rebonds est
	// nourrie par la boîte unifiée (internal/veridian/bounces, branché par le module mailbox) :
	// ce second lecteur IMAP n'avait vu en 30 jours qu'un message de la boîte des rapports d'un
	// relais et aucun de l'autre (126 rebonds jamais appliqués en prod) ; le garder en plus
	// compterait deux fois chaque rebond temporaire. Le consommateur stop-on-reply ci-dessous
	// garde le poller actif (et avec lui la lecture de la boîte unifiée).

	// Lot 3 cold — stop-on-reply : détecte qu'un prospect a répondu (match fort par
	// Message-ID, fallback expéditeur, NDR exclus via pkg/veridian_ndr) et stoppe sa
	// cadence (signal durable + exit actif des automations + gate Lot 9). Best-effort,
	// idempotent. Son enregistrement (comme le bounce-loop) garde le poller actif.
	veridianReplyConsumer := service.NewVeridianReplyConsumer(a.veridianReplyService, a.logger)
	a.veridianIMAPPoller.RegisterConsumer(veridianReplyConsumer)
	// 23/12/2026 : le worker relève les boîtes juste avant une relance (réponse arrivée depuis la dernière relève).
	queue.SetVeridianReplyProbe(a.veridianIMAPPoller)
	// Fiche 134 (01/01/2027, éteint par défaut) : retenue des relances quand la boîte des réponses est illisible.
	catchUp := repository.NewVeridianBoxCatchUpRepository(a.workspaceRepo)
	a.veridianIMAPPoller.RegisterBoxCatchUp(catchUp)
	queue.SetVeridianRetenueIllisible(catchUp, repository.NewVeridianInboxSyncRepository(a.workspaceRepo))

	// === Veridian patch — Mail provider choice (V48) SUPPRIMÉ 2026-05-31 ===
	// Le pipeline "envoi via Hub Mail Gateway" (mail-provider-choice + proxy
	// mail-accounts) a été retiré : il créait une dépendance Hub sur l'envoi
	// (aberration vs règle d'or stand-alone) et n'était jamais câblé à l'envoi
	// réel (email_service.go ignore MailProviderChoice). L'envoi passe
	// uniquement par le provider configuré par workspace (Settings >
	// Integrations, natif upstream : SMTP/SES/...). Cf. memory
	// project_mail_sending_standalone_decision.

	veridianHandler.RegisterRoutes(a.mux, a.config.HubAPISecret)
	// Ce qui se supprime se restaure : contacts et campagnes (fiche 137), espace entier (fiche 135).
	(&corbeille.Handler{WS: a.workspaceRepo, Auth: a.authService, Log: a.logger}).Mount(a.mux, middleware.NewAuthMiddleware(getJWTSecret).RequireAuth())
	if svc, ok := a.veridianService.(espacesuppr.Suppression); ok {
		(&espacesuppr.Handler{Auth: a.authService, Svc: svc, Log: a.logger, Oublier: a.veridianPaywallCache.Invalidate}).Mount(a.mux, middleware.NewAuthMiddleware(getJWTSecret).RequireAuth())
	}
	// Rapports de violation CSP des navigateurs (VER-265), journal csp_violation. Cf. internal/http/veridian_csp_report.go.
	(&httpHandler.VeridianCSPReportHandler{Logger: a.logger}).RegisterRoutes(a.mux)

	// Endpoint generateMagicLink (auth API key tenant Notifuse).
	veridianMagicHandler := httpHandler.NewVeridianMagicHandler(
		a.veridianService,
		a.workspaceRepo,
		getJWTSecret,
		a.logger,
	)
	veridianMagicHandler.SetManagedKeyChecker(func(ctx context.Context, userID string) (bool, error) {
		u, err := a.userService.GetUserByID(ctx, userID)
		if err != nil || u == nil {
			return false, err
		}
		return u.VeridianManaged, nil
	})
	veridianMagicHandler.RegisterRoutes(a.mux)

	// === Veridian patch === Endpoint /veridian/auto-login (token HMAC dans URL).
	// Page HTML qui stocke le JWT dans localStorage et redirect /console.
	veridianAutoLoginHandler := httpHandler.NewVeridianAutoLoginHandler(
		a.userService,
		a.config.HubAPISecret,
		a.config.APIEndpoint,
		a.logger,
	)
	veridianAutoLoginHandler.SetTokenConsumer(func(ctx context.Context, key string, expiresAt time.Time) (bool, error) {
		return a.veridianIdempotencyRepo.ConsumeOnce(ctx, key, "/veridian/auto-login", expiresAt)
	})
	veridianAutoLoginHandler.RegisterRoutes(a.mux)

	// === Veridian patch lot 2026-05-23 — Hub Discovery client ===
	// Endpoint GET /api/veridian/hub-discovery/me : la console l'appelle
	// post-login (best-effort) pour decouvrir si l'email du user est
	// connu cote Hub et pre-charger les liens cross-app du dashboard.
	// Si HUB_API_SECRET vide -> client disabled, repond hub_available=false.
	// Le call Hub est non-bloquant (timeout 2s, fail-safe). Cf. ticket
	// todo/2026-05-23-call-hub-discovery-by-email.md + CONTRAT-HUB §6.5.
	hubDiscoveryClient := hub_discovery.NewClient(hub_discovery.Config{
		BaseURL: a.config.HubBaseURL, // vide -> DefaultHubBaseURL (app.veridian.site) ; surcharge staging via HUB_BASE_URL
		Secret:  a.config.HubAPISecret,
		Logger:  a.logger,
	})
	veridianHubDiscoveryHandler := httpHandler.NewVeridianHubDiscoveryHandler(
		hubDiscoveryClient,
		a.userService,
		getJWTSecret,
		a.logger,
	)
	veridianHubDiscoveryHandler.RegisterRoutes(a.mux)

	// === Veridian patch — R1 breakdown contacts par classe de provider (2026-06-14) ===
	// Endpoint POST+GET /api/veridian/contacts.providerBreakdown : compte les
	// contacts par classe de provider destinataire (google/microsoft/yahoo_aol/
	// freemail_fr/corporate) pour dimensionner le throttle cold outbound. Auth
	// JWT console + permission contacts:read (gardien dans le service). Cf.
	// todo/2026-06-14-tunnel-vente-ui-controle-et-roadmap.md (R1).
	veridianContactBreakdownRepo := repository.NewVeridianContactBreakdownRepository(a.workspaceRepo)
	veridianContactBreakdownService := service.NewVeridianContactBreakdownService(
		veridianContactBreakdownRepo,
		a.authService,
		a.logger,
	)
	veridianContactBreakdownHandler := httpHandler.NewVeridianContactBreakdownHandler(
		veridianContactBreakdownService,
		getJWTSecret,
		a.logger,
	)
	veridianContactBreakdownHandler.RegisterRoutes(a.mux)

	// === Veridian patch — KPI reply rate (taux de réponse cold, 2026-06-16) ===
	// Endpoint POST+GET /api/veridian/messages.replyStats : compte les contacts
	// ayant répondu (signal stop-on-reply Lot 3, table veridian_contact_reply) sur
	// la fenêtre [start, end] du dashboard. En cold outreach le reply rate est LE
	// KPI #1 (conversion réelle). Le ratio replied/sent est calculé côté front avec
	// le count_sent déjà chargé par EmailMetricsChart. Auth JWT console + permission
	// contacts:read (gardien dans le service, comme le breakdown R1 — le reply est
	// une donnée contact). PAS de greffe dans l'analytics : la donnée vit dans une
	// table séparée. Cf. todo/2026-06-16-kpi-reply-rate-dashboard.md.
	veridianReplyStatsService := service.NewVeridianReplyStatsService(
		a.veridianContactReplyRepo,
		a.authService,
		a.logger,
	)
	veridianReplyStatsHandler := httpHandler.NewVeridianReplyStatsHandler(
		veridianReplyStatsService,
		getJWTSecret,
		a.logger,
	)
	veridianReplyStatsHandler.RegisterRoutes(a.mux)

	// === Veridian patch, lot 5 (08/10/2026) : agrégats du tableau de bord de prospection ===
	// GET|POST /api/veridian/prospection.stats : réponses par séquence et par liste,
	// avancement des séquences, stock par liste. Lecture seule (contacts:read et
	// message_history:read vérifiés dans le service).
	veridianProspectionStatsService := service.NewVeridianProspectionStatsService(
		repository.NewVeridianProspectionStatsRepository(a.workspaceRepo),
		a.authService,
		a.logger,
	)
	httpHandler.NewVeridianProspectionStatsHandler(
		veridianProspectionStatsService,
		getJWTSecret,
		a.logger,
	).RegisterRoutes(a.mux)

	// === Veridian — lecture des inscriptions d'automation (27/10/2026) ===
	// GET /api/automations.enrollments : contacts inscrits, statut, noeud courant, prochaine date (curseur).
	httpHandler.NewVeridianAutomationEnrollmentsListHandler(
		service.NewVeridianAutomationEnrollmentService(
			repository.NewVeridianAutomationEnrollmentRepository(a.workspaceRepo),
			a.authService,
			a.logger,
		),
		getJWTSecret,
		a.logger,
	).RegisterRoutes(a.mux)

	// === Veridian — file d'envoi : lister et annuler (27/10/2026) ===
	// GET /api/veridian/queue.entries, POST /api/veridian/queue.cancel (journal decisions.list).
	httpHandler.NewVeridianQueueEntriesHandler(
		service.NewVeridianQueueEntriesService(
			repository.NewVeridianQueueEntriesRepository(a.workspaceRepo, nil),
			a.authService,
			a.logger,
		),
		getJWTSecret,
		a.logger,
	).RegisterRoutes(a.mux)

	// === Veridian patch, fiche 62 lot 1 (10/10/2026) : « pourquoi ca n'envoie pas » ===
	// GET|POST /api/veridian/queue.explain (entrees de file groupees par automation, noeud,
	// raison, profil ; --entry = detail gate par gate), GET|POST /api/veridian/decisions.list
	// (journal des decisions), POST /api/veridian/queue.recompute (remise a zero bornee).
	// Permissions automations:read / automations:write verifiees dans le service.
	httpHandler.NewVeridianQueueExplainHandler(
		service.NewVeridianQueueExplainService(
			repository.NewVeridianQueueExplainRepository(a.workspaceRepo),
			repository.NewVeridianSendDecisionRepository(a.workspaceRepo),
			a.workspaceRepo,
			a.authService,
			a.logger,
		),
		getJWTSecret,
		a.logger,
	).RegisterRoutes(a.mux)

	// === Veridian patch — fusible de réputation, API de lecture (2026-09-29) ===
	// Endpoint POST+GET /api/veridian/messages.reputationStatus : signal
	// "visible dans l'interface ou l'API" du fusible qui gèle automatiquement une
	// infra dont le taux de bounce dur dépasse 3%/7j ou qui reçoit une plainte
	// (cf. internal/service/queue/veridian_reputation_gate.go). Auth JWT console +
	// permission message_history:read (gardien dans le service, même posture que
	// le reply rate). Cf. internal/domain/veridian_reputation_status.go.
	veridianReputationStatusService := service.NewVeridianReputationStatusService(
		a.messageHistoryRepo,
		a.workspaceRepo,
		a.authService,
		a.logger,
	)
	veridianReputationStatusHandler := httpHandler.NewVeridianReputationStatusHandler(
		veridianReputationStatusService,
		getJWTSecret,
		a.logger,
	)
	veridianReputationStatusHandler.RegisterRoutes(a.mux)

	// === Veridian patch — KPI engagement par classe de provider (dashboard cold, 2026-06-16) ===
	// Endpoint POST+GET /api/veridian/messages.engagementByClass : agrège
	// sent/delivered/bounced/opened/clicked PAR CLASSE de provider destinataire
	// sur la fenêtre de dates, pour repérer une classe qui se dégrade (bounce
	// rate Microsoft qui monte = signal d'arrêt AVANT de griller le domaine). La
	// classe n'est PAS une dimension de message_history (Lot 4) → le repo agrège
	// par DOMAINE en SQL, le service mappe domaine → classe en Go (réutilise
	// veridian_provider_class.go, zéro CASE SQL). Auth JWT console + permission
	// contacts:read (gardien dans le service, comme breakdown R1 / reply stats).
	// Cf. todo/2026-06-16-kpi-engagement-par-classe-provider.md.
	veridianEngagementByClassRepo := repository.NewVeridianEngagementByClassRepository(a.workspaceRepo)
	veridianEngagementByClassService := service.NewVeridianEngagementByClassService(
		veridianEngagementByClassRepo,
		a.authService,
		a.logger,
	)
	veridianEngagementByClassHandler := httpHandler.NewVeridianEngagementByClassHandler(
		veridianEngagementByClassService,
		getJWTSecret,
		a.logger,
	)
	veridianEngagementByClassHandler.RegisterRoutes(a.mux)

	// Exact daily usage per sending integration/profile (V56). The console reads
	// this endpoint; it never estimates quota consumption client-side.
	veridianEmailProfileUsageRepo := repository.NewVeridianEmailProfileUsageRepository(a.workspaceRepo)
	veridianEmailProfileUsageService := service.NewVeridianEmailProfileUsageService(
		veridianEmailProfileUsageRepo, a.workspaceRepo, a.authService, a.logger,
	)
	veridianEmailProfileUsageHandler := httpHandler.NewVeridianEmailProfileUsageHandler(
		veridianEmailProfileUsageService, getJWTSecret, a.logger,
	)
	veridianEmailProfileUsageHandler.RegisterRoutes(a.mux)

	// Lot 2 « verite d'un profil » (08/10/2026) : GET|POST
	// /api/veridian/emailProfiles.overview. Tous les profils email (commerciaux et
	// transactionnels) avec EffectivePlan, la fonction partagee avec le worker.
	veridianEmailProfileOverviewRepo := repository.NewVeridianEmailProfileOverviewRepository(a.workspaceRepo)
	veridianEmailProfileOverviewService := service.WithVeridianReplyForwardStats(service.NewVeridianEmailProfileOverviewService(
		veridianEmailProfileOverviewRepo, a.messageHistoryRepo, a.workspaceRepo, a.authService, a.logger,
	), repository.NewVeridianReplyForwardRepository(a.workspaceRepo))
	service.WithVeridianInboxSync(veridianEmailProfileOverviewService, repository.NewVeridianInboxSyncRepository(a.workspaceRepo))
	httpHandler.NewVeridianEmailProfileOverviewHandler(
		veridianEmailProfileOverviewService, getJWTSecret, a.logger,
	).RegisterRoutes(a.mux)
	// 27/11/2026 : étalement des envois commerciaux d'un profil sur sa fenêtre (queue/veridian_pacing.go), lu sur
	// la même capacité que l'écran ci-dessus. Coupe-circuit : VERIDIAN_PACING=off.
	queue.SetVeridianPacingPlanner(service.NewVeridianPacingPlanner(veridianEmailProfileOverviewService))

	// Lot 3 « page Profils d envoi » (08/10/2026) : POST /api/veridian/emailProfiles.create,
	// profil SMTP (+ IMAP lie) cree en une seule ecriture, reserve au proprietaire.
	// 19/12/2026 (VER-289, fiche 112) : profil « Gmail (Hub) », le Gmail relié au Hub par « Connecter Gmail ».
	// Sans HUB_MAIL_CLIENT_ID/SECRET (compte de service mail:envoi), le type gmail_hub reste refusé.
	gardien := corbeille.Gardien{Gardien: refus.Gardien{WS: a.workspaceRepo}} // fiches 136 et 137 : un refus survit, une suppression se défait
	service.SetVeridianGardienRefus(gardien)
	service.SetVeridianCorbeilleCampagne(gardien.Campagne)
	service.SetVeridianReplyDomain(os.Getenv("VERIDIAN_REPLY_DOMAIN")) // VER-296 : réponses sur notre domaine, reçues par le MX
	var hubMail domain.VeridianHubMail
	if hm := hubmail.New(veridianHubBaseURL(a.config.HubBaseURL), os.Getenv("HUB_MAIL_CLIENT_ID"), os.Getenv("HUB_MAIL_CLIENT_SECRET")); hm != nil {
		hubMail = hm
		service.SetVeridianHubMail(hm)
	}
	profileCreate := service.NewVeridianEmailProfileCreateService(a.workspaceRepo, a.authService, a.config.Security.SecretKey, a.logger)
	if hubMail != nil {
		profileCreate = service.NewVeridianEmailProfileCreateService(a.workspaceRepo, a.authService, a.config.Security.SecretKey, a.logger, hubMail)
		if r, ok := profileCreate.(interface {
			SetHubUserResolver(func(context.Context, string) (string, error))
		}); ok && a.db != nil {
			r.SetHubUserResolver(httpHandler.NewSQLHubUserIDResolver(a.db).GetHubUserID) // la session ne porte pas toujours le hub_user_id
		}
	}
	httpHandler.NewVeridianEmailProfileCreateHandler(profileCreate, getJWTSecret, a.logger).RegisterRoutes(a.mux)

	// Fiche 79 (04/11/2026) : POST /api/veridian/emailProfiles.verify, la verification du transport d'un
	// profil par l'utilisateur du workspace (JWT, cle API en ecriture sur le workspace).
	httpHandler.NewVeridianEmailProfileVerifyHandler(
		service.NewVeridianEmailProfileVerifyService(a.authService, a.emailService),
		getJWTSecret, a.logger,
	).RegisterRoutes(a.mux)

	// Lot 4 « separation transactionnel / commercial » (08/10/2026) : POST
	// /api/veridian/emailProfiles.setUsage|pause|resume. L'usage d'un profil
	// (commercial en rotation, transactionnel, hors service) et sa pause, valides
	// cote serveur et ecrits en une fois. Droit : ecriture sur le workspace.
	veridianProfilePolicyRepo, _ := a.emailQueueRepo.(domain.EmailIntegrationPolicyQueueRepository)
	httpHandler.NewVeridianEmailProfileAdminHandler(
		service.NewVeridianEmailProfileAdminService(a.workspaceRepo, a.authService, veridianProfilePolicyRepo, a.logger),
		getJWTSecret, a.logger,
	).RegisterRoutes(a.mux)

	// === Veridian patch — linter de délivrabilité (spam score) cold (2026-06-15) ===
	// Endpoint POST+GET /api/veridian/templates.deliverabilityScore : score 0-10
	// (façon SpamAssassin) + règles déclenchées avec poids, sur un template cold
	// RENDU (Liquid+spintax résolus). Moteur = package pur pkg/veridian_deliverability
	// (zéro I/O, instantané). Modes strict (Google/MS) / lenient (petits providers)
	// déduits de la classe destinataire. Auth JWT console + permission templates:read
	// (gardien dans le service). Cf.
	// todo/2026-06-15-linter-deliverabilite-spam-score-templates.md.
	veridianDeliverabilityScoreService := service.NewVeridianDeliverabilityScoreService(
		a.authService,
		a.logger,
	)
	veridianDeliverabilityScoreHandler := httpHandler.NewVeridianDeliverabilityScoreHandler(
		veridianDeliverabilityScoreService,
		getJWTSecret,
		a.logger,
	)
	veridianDeliverabilityScoreHandler.RegisterRoutes(a.mux)

	// === Veridian patch — automations.enroll (sprint AI-first API, 2026-06-15) ===
	// Endpoint POST /api/automations.enroll : enrôle un/des contact(s) au node
	// d'entrée d'une automation LIVE par API (maillon manquant du pilotage
	// AI-first). Réutilise la fonction SQL automation_enroll_contact via
	// AutomationRepository.EnrollContact (même chemin que le trigger timeline) —
	// zéro réimplémentation de l'executor. Auth JWT console + permission
	// automations:write (gardien dans le service). Idempotent : contact déjà actif
	// = no-op "already_active".
	veridianAutomationEnrollService := service.NewVeridianAutomationEnrollService(
		a.automationRepo,
		a.authService,
		a.logger,
	)
	if a.veridianContactReplyRepo != nil { // nil : assemblage partiel (essais)
		veridianAutomationEnrollService.SetBlocage(veridianBlocageInscription(a.veridianContactReplyRepo.Bloque, suppression.Checker{WS: a.workspaceRepo}.Suppressed))
	}
	veridianAutomationEnrollHandler := httpHandler.NewVeridianAutomationEnrollHandler(
		veridianAutomationEnrollService,
		getJWTSecret,
		a.logger,
	)
	veridianAutomationEnrollHandler.RegisterRoutes(a.mux)

	// === Veridian patch — Mail accounts proxy SUPPRIMÉ 2026-05-31 ===
	// Retiré avec le pipeline mail-provider (cf. ci-dessus). La gestion des
	// comptes d'envoi se fait via Settings > Integrations (provider local par
	// workspace), pas via un proxy vers le Hub.

	// === Veridian patch — Hub invitation flow (2026-05-23) ===
	// Endpoint POST /api/veridian/workspaces.inviteMember : delegue
	// l'invitation cross-app au Hub. Quand owner Notifuse clique "Inviter
	// membre" en mode managed, le front appelle ce handler au lieu de
	// l'endpoint upstream /api/workspaces.inviteMember. Cf. todo/
	// 2026-05-20-hub-invitation-flow-multi-membre.md.
	//
	// managedMode := (HUB_API_SECRET != "" && HUB_INVITATION_SECRET_NOTIFUSE != "").
	// Si l'un manque, l'endpoint renvoie 503 avec un message explicite.
	hubInvitationManaged := a.config.HubAPISecret != "" && a.config.HubInvitationSecretNotifuse != ""
	hubInvitationClient := service.NewVeridianHubInvitationClient(
		a.config.HubBaseURL,
		a.config.HubInvitationSecretNotifuse,
		nil, // default timeout
		a.logger,
	)
	veridianInviteHandler := httpHandler.NewVeridianInviteMemberHandler(
		hubInvitationClient,
		a.authService,
		a.userService,
		httpHandler.NewSQLHubUserIDResolver(a.db),
		getJWTSecret,
		a.logger,
		hubInvitationManaged,
	)
	veridianInviteHandler.RegisterRoutes(a.mux)
	if !hubInvitationManaged {
		a.logger.WithFields(map[string]interface{}{
			"hub_api_secret_set":             a.config.HubAPISecret != "",
			"hub_invitation_secret_notifuse": a.config.HubInvitationSecretNotifuse != "",
		}).Warn("Veridian hub invitation endpoint disabled (self-hosted or secret missing)")
	}

	return nil
}

// veridianStartBackground : tâches de fond Veridian historiques (démarrées dans Start() avant le jalon 2).
func (a *App) veridianStartBackground() {
	// Sonde de sante de fond (fiche 81) : /healthz lit son verdict, tolere une bascule de 45 s sans ecarter l'instance.
	if a.db != nil && !a.veridianMockDB {
		httpHandler.StartDBHealth(a.shutdownCtx, a.logger)
	}
	// === Veridian patch 2026-05-20 — cron cleanup idempotency keys ===
	// Purge quotidienne des entrées expirées de veridian_idempotency_keys
	// (CONTRAT-HUB §5.11). DeleteExpired existait mais aucun cron upstream
	// ne l'appelait. Branché AVANT le rollout massif du header Idempotency-Key
	// côté Hub pour éviter dette qui devient urgente.
	// Cf. todo/2026-05-19-cron-cleanup-idempotency-keys.md
	if a.veridianIdempotencyRepo != nil {
		cleanup := service.NewVeridianIdempotencyCleanupService(
			a.veridianIdempotencyRepo,
			a.logger,
			24*time.Hour,
		)
		cleanup.Start(a.GetShutdownContext())
		a.logger.Info("Veridian idempotency cleanup scheduler started (24h interval)")
	}

	// === Veridian patch lot O — 2026-05-21 — pricing sync Hub ===
	// Fetch boot + cron 1h du catalogue pricing canonique expose par le Hub
	// (GET app.veridian.site/api/pricing/plans). Best-effort : si Hub down,
	// on garde le cache precedent et l'app continue de tourner avec ses
	// valeurs hardcodees `domain.DefaultPlanLimits`. Reconcile (log warn si
	// divergence) tourne a chaque fetch reussi.
	// Cf. todo/2026-05-21-consume-hub-pricing-api.md
	if a.veridianPricingSync != nil {
		a.veridianPricingSync.Start(a.GetShutdownContext())
		a.logger.Info("Veridian pricing sync scheduler started (1h interval)")
	}

	// === Veridian patch 2026-05-24 — cron auto-cleanup orphans staging ===
	// Start() est un no-op silencieux + log info "disabled" si Environment
	// != "staging". Le check garde-fou est dans le service, pas ici, pour
	// que le handler stats reste exploitable en prod (audit "enabled:false").
	// Cf. todo/2026-05-24-staging-db-pool-orphan-cleanup-auto.md
	if a.veridianTestTenantsCleanup != nil {
		a.veridianTestTenantsCleanup.Start(a.GetShutdownContext())
	}

	// === Veridian patch 2026-06-15 — poller IMAP self-service (Lot 1 cold) ===
	// Démarre le polling des boîtes IMAP configurées. Best-effort : Start() est
	// un no-op silencieux si les deps sont nil. Disabled en demo (pas de réseau
	// sortant vers des boîtes tierces). Cf.
	// internal/service/queue/veridian_imap_poller.go.
	if a.veridianIMAPPoller != nil && !a.config.IsDemo() {
		a.veridianIMAPPoller.Start(a.GetShutdownContext())
		a.logger.Info("Veridian IMAP poller scheduler started")
	}
}

// veridianWrapHandler : filtres Veridian de la chaîne HTTP (paywall, assets, soft-delete, gel de
// membre, autorisation workspace, journal d'accès), du plus interne au plus externe, posés avant le
// middleware d'arrêt gracieux. Le rate-limit global et les en-têtes de sécurité restent dans
// App.Start (garde-fou check-rate-limit-coverage.sh, ordre avec le traçage).
func (a *App) veridianWrapHandler(handler http.Handler) http.Handler {
	// === Veridian patch ===
	// Path-filtered paywall : intercepte les envois sur /api/transactional.send
	// et /api/broadcasts.{create,schedule,sendToIndividual}, laisse passer le
	// reste sans inspection. Place tot dans la chaine pour rejeter avant le
	// auth middleware si plan suspended ou quota depasse.
	handler = middleware.VeridianPaywallPathFilterWithCache(a.veridianPaywallCache, a.veridianPlanRepo, a.logger)(handler)

	// === Veridian patch — perf-ui-baseline (ticket 2026-05-22) ===
	// Optimise le serving des assets console (/console/assets/*) : gzip à
	// la volée + cache mémoire + Cache-Control immutable sur les assets
	// hashés. Sans ce filtre, le bundle Vite de ~6.3 MB est servi brut et
	// sans cache par le http.FileServer upstream. N'intercepte QUE
	// /console/assets/* — tout le reste passe direct. Voir
	// internal/http/veridian_static_handler.go.
	handler = httpHandler.VeridianStaticAssetsFilter(a.logger)(handler)

	// === Lot J 2026-05-21 — Mode dégradé soft-deleted (CONTRAT-HUB §5.9) ===
	// Wrappe le handler GLOBAL : si tenant soft-deleted (deleted_at != NULL),
	//   - GET/HEAD/OPTIONS : la response JSON est obfusquée (33% en clair)
	//   - POST/PUT/PATCH/DELETE : 402 + tenant_soft_deleted body
	// Exempts : /api/veridian/*, /api/tenants/*, /api/health, /api/version,
	// /api/auth/* — voir middleware.veridianSoftDeletedExemptPrefixes.
	//
	// Placé APRÈS le paywall path filter dans la chaîne d'application (donc
	// EXÉCUTÉ AVANT dans le flow request) pour que la réponse 402 standard
	// tenant_soft_deleted prime sur les autres décisions de gating (suspended,
	// HubSyncDead, feature gate). Cache partagé avec le paywall pour
	// économiser les round-trips DB sur les routes communes.
	handler = middleware.VeridianSpaceGateWithCache(a.veridianPaywallCache, a.veridianPlanRepo, a.config.HubAPISecret, a.logger)(handler)

	// Désinscription en un clic de l'en-tête List-Unsubscribe (RFC 8058) : le POST formulaire d'un client mail devient la
	// requête JSON du handler upstream (mesuré en prod le 26/11 : 400 sur chaque clic). Cf. veridian_oneclick_unsubscribe.go.
	handler = middleware.VeridianOneClickUnsubscribe(handler)

	// Activité Mail vers le Hub (§5.25, fiche 98) : l'HÔTE du lien d'un clic suivi (/r/, /visit), jamais l'URL, posé sur l'événement
	// message.clicked de la file après la redirection de l'upstream. Transparent tant que la capacité « activite » n'a rien câblé.
	handler = activite.WrapClicks(handler)

	// Sceaux (audit du 21/12/2026, fiche 113) : une redirection de suivi n'est servie que scellée par Mail (ou tolérée si le
	// message existe et que son modèle porte l'hôte) ; les routes du planificateur exigent sa signature serveur.
	handler = sceaux.Liens(handler, sceaux.AncienSQL(func(ctx context.Context, wid string) (*sql.DB, error) {
		if _, err := a.workspaceRepo.GetByID(ctx, wid); err != nil {
			return nil, err
		}
		return a.workspaceRepo.GetConnection(ctx, wid)
	}), func(ctx context.Context, wid string) []string {
		// Nos hôtes, pour cet espace seulement : l'API, le domaine de l'espace et le domaine de suivi de chaque infra
		// d'envoi. Espace illisible : l'API seule (un espace inconnu a déjà été refusé par la garde Espace).
		propres := []string{sceaux.HoteHTTP(a.config.APIEndpoint)}
		ws, err := a.workspaceRepo.GetByID(ctx, wid)
		if err != nil || ws == nil {
			return propres
		}
		if ws.Settings.CustomEndpointURL != nil {
			propres = append(propres, sceaux.HoteHTTP(*ws.Settings.CustomEndpointURL))
		}
		for i := range ws.Integrations {
			propres = append(propres, sceaux.HoteHTTP(domain.VeridianResolveTrackingEndpoint(&ws.Integrations[i].EmailProvider, "")))
		}
		return propres
	}, func(msg string, champs map[string]interface{}) { a.logger.WithFields(champs).Warn(msg) })
	// Espace : un lien de suivi vers un espace qui n'existe pas n'atteint jamais l'amont (aucune base ouverte à la volée).
	handler = sceaux.Espace(func(ctx context.Context, wid string) (bool, error) {
		ws, err := a.workspaceRepo.GetByID(ctx, wid)
		var absent *domain.ErrWorkspaceNotFound
		if errors.As(err, &absent) {
			return false, nil
		}
		return err == nil && ws != nil, err
	}, func(msg string, champs map[string]interface{}) { a.logger.WithFields(champs).Warn(msg) })(handler)
	handler = sceaux.Taches(handler)

	// === Freeze member per-user (CONTRAT-HUB §5.21, 2026-05-25) ===
	// Wrappe le handler GLOBAL : si user frozen sur le workspace courant,
	//   - GET/HEAD/OPTIONS : reads obfusques (header X-User-Frozen=true)
	//   - POST/PUT/PATCH/DELETE : 402 user_frozen body + unfreeze_url
	// Exempts : /api/tenants/*, /api/health, /api/version,
	// /api/auth/* (HMAC + systeme — pas concernes par freeze user-side).
	//
	// Place APRES soft-deleted dans la chaine d'application (donc EXECUTE
	// AVANT dans le flow request) : soft-deleted prime sur frozen (un
	// tenant deleted court-circuite le freeze user). Cache decouple
	// (FrozenMemberCache, cle (workspace, user)) pour eviter de polluer
	// le PaywallCache existant cle workspace seul.
	//
	// frozenRepo nil = passthrough (mode self-hosted ou freeze pas configure).
	if a.veridianFrozenMemberRepo != nil {
		getJWTSecret := func() ([]byte, error) {
			if len(a.config.Security.JWTSecret) == 0 {
				return nil, fmt.Errorf("JWT secret not configured")
			}
			return a.config.Security.JWTSecret, nil
		}
		handler = middleware.VeridianFrozenMemberFilterWithCache(
			a.veridianFrozenCache,
			a.veridianFrozenMemberRepo,
			getJWTSecret,
			a.logger,
		)(handler)
	}

	// === Veridian (fiche 67) : autorisation workspace des routes sans garde
	// (webhookSubscriptions.*, segments.*, timeline.list). Au plus pres du mux.
	authzJWTSecret := func() ([]byte, error) {
		if len(a.config.Security.JWTSecret) == 0 {
			return nil, fmt.Errorf("JWT secret not configured")
		}
		return a.config.Security.JWTSecret, nil
	}
	handler = httpHandler.VeridianWorkspaceAuthzMiddleware(a.authService, authzJWTSecret)(handler)
	// Connexion par le Hub seul (CONTRAT-HUB §6bis.8.0.1, 29/11/2026) : le code par mail est refusé (403 connexion_par_le_hub)
	// à un compte relié au Hub, avant le handler d'origine. Comptes non reliés : inchangés. Fiche 80.
	if a.db != nil && !strings.EqualFold(strings.TrimSpace(os.Getenv(hubsignin.OffVar)), "off") {
		handler = hubsignin.Middleware(hubsignin.SQLLookup{DB: a.db}, func(msg string, err error) {
			a.logger.WithField("error", err.Error()).Warn(msg)
		})(handler)
	}
	// Journal d'acces API (une ligne JSON par requete /api/*, stdout -> Loki).
	handler = httpHandler.VeridianAccessLogMiddleware(a.logger, func(ctx context.Context, userID string) ([]string, error) {
		uws, err := a.workspaceRepo.GetUserWorkspaces(ctx, userID)
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(uws))
		for _, uw := range uws {
			ids = append(ids, uw.WorkspaceID)
		}
		return ids, nil
	})(handler)
	// Garde du Hub (fiche 110), le plus externe : il traduit le JWT d'app ES256 en jeton natif AVANT que le journal d'accès
	// et toute route ne le lisent. Le rate-limit global reste câblé sur a.mux (règle 11), inchangé.
	handler = hubapi.NewGate(a.db, a.authService, nil).Mux(handler)
	return handler
}

// veridianSystemTransport rend le SMTP systeme sous la forme d'un profil (nil s'il n'est pas configure).
func veridianSystemTransport(c config.SMTPConfig) *domain.EmailProvider {
	if c.Host == "" || c.FromEmail == "" {
		return nil
	}
	return &domain.EmailProvider{
		Kind:    domain.EmailProviderKindSMTP,
		SMTP:    &domain.SMTPSettings{Host: c.Host, Port: c.Port, Username: c.Username, Password: c.Password, UseTLS: c.UseTLS, EHLOHostname: c.EHLOHostname},
		Senders: []domain.EmailSender{{ID: "system", Email: c.FromEmail, Name: c.FromName, IsDefault: true}},
	}
}

// veridianSMTPHandleMessage est le point d'entrée du bridge SMTP (app.go). Un message non
// JSON part au relais quand il est actif ; tout le reste suit le chemin legacy inchangé.
func (a *App) veridianSMTPHandleMessage(userID, from string, to []string, data []byte) error {
	if boxsend.IsBox(userID) {
		if a.veridianBoxSend == nil {
			return fmt.Errorf("SMTP de boîte désactivé")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return a.veridianBoxSend.Submit(ctx, userID, from, to, data)
	}
	if a.veridianRelay != nil && smtprelay.IsRelayBody(data) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		// Interrupteur lu à chaque message (réglage veridian_smtp_relay_enabled, surcharge env prioritaire).
		if relaysettings.ReadEnabled(ctx, a.settingRepo, os.LookupEnv) {
			return a.veridianRelay.Submit(ctx, userID, from, to, data)
		}
	}
	return a.smtpBridgeHandlerService.HandleMessage(userID, from, to, data)
}

// veridianSMTPAuthenticate : un accès de boîte (adresse + mot de passe de boîte) ou une clé d'API (jeton), jamais les deux.
func (a *App) veridianSMTPAuthenticate(username, password string) (string, error) {
	if a.veridianBoxSend == nil || boxsend.LooksLikeAPIKey(password) {
		return a.smtpBridgeHandlerService.Authenticate(username, password)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return a.veridianBoxSend.Login(ctx, username, password)
}

// veridianInitSMTPRelay prépare le relais dès que le bridge a du TLS. L'activation ne se décide plus au
// démarrage : elle se lit dans les réglages à chaque message (veridian_smtp_relay_enabled). Sans TLS,
// le relais n'est pas construit (fail closed : AUTH en clair refusé).
func (a *App) veridianInitSMTPRelay() {
	if !a.config.SMTPBridge.Enabled || a.smtpBridgeHandlerService == nil {
		return
	}
	if err := smtprelay.ValidateRelayConfig(true, a.config.SMTPBridge.TLSMode); err != nil {
		a.logger.WithField("error", err.Error()).Info("SMTP relay indisponible (fail closed)")
		return
	}
	srv, ok := a.smtpBridgeServer.(*smtp_bridge.Server)
	if !ok || srv == nil {
		a.logger.Error("SMTP relay indisponible : serveur bridge introuvable")
		return
	}
	a.veridianRelay = smtprelay.New(smtprelay.Deps{
		Directory:   veridianRelayDirectory{repo: a.workspaceRepo},
		Suppression: veridianRelaySuppression{repo: a.contactListRepo},
		Mailer:      a.emailService,
		History:     a.messageHistoryRepo,
		Limiter:     a.rateLimiter,
		Logger:      a.logger,
	})
	a.rateLimiter.SetPolicy(smtprelay.RateNamespace, smtprelay.RatePerMinute, time.Minute)
	a.rateLimiter.SetPolicy(boxsend.LimitLogin, boxsend.LimitLoginPerMinute, time.Minute)
	a.veridianBoxSend = boxsend.New(boxsend.Deps{
		Accesses:    &boxaccess.Guard{Store: boxaccess.NewStore(a.db), WS: a.workspaceRepo, Standing: &standing.Store{DB: a.db}},
		WS:          a.workspaceRepo,
		Suppression: veridianRelaySuppression{repo: a.contactListRepo},
		Mailer:      a.emailService,
		History:     a.messageHistoryRepo,
		Limiter:     a.rateLimiter,
		Logger:      a.logger,
	})
	relay := a.veridianRelay
	srv.Backend().SetRcptChecker(func(userID, to string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if boxsend.IsBox(userID) {
			return a.veridianBoxSend.CheckRecipient(ctx, userID, to)
		}
		if !relaysettings.ReadEnabled(ctx, a.settingRepo, os.LookupEnv) {
			return nil // relais coupé : le RCPT suit le chemin legacy inchangé
		}
		return relay.CheckRecipient(ctx, userID, to)
	})
	a.logger.Info("SMTP relay prêt (activé par le réglage veridian_smtp_relay_enabled)")
}

// veridianRelayDirectory adapte les dépôts workspace au port smtprelay.Directory.
type veridianRelayDirectory struct{ repo domain.WorkspaceRepository }

func (d veridianRelayDirectory) UserWorkspaceIDs(ctx context.Context, userID string) ([]string, error) {
	uws, err := d.repo.GetUserWorkspaces(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(uws))
	for _, uw := range uws {
		if uw != nil {
			ids = append(ids, uw.WorkspaceID)
		}
	}
	return ids, nil
}

func (d veridianRelayDirectory) Workspace(ctx context.Context, workspaceID string) (*domain.Workspace, error) {
	return d.repo.GetByID(ctx, workspaceID)
}

// veridianRelaySuppression adapte les listes de contact au port smtprelay.Suppression.
type veridianRelaySuppression struct{ repo domain.ContactListRepository }

func (s veridianRelaySuppression) ContactListStatuses(ctx context.Context, workspaceID, email string) ([]domain.ContactListStatus, error) {
	lists, err := s.repo.GetListsByEmail(ctx, workspaceID, email)
	if err != nil {
		return nil, err
	}
	statuses := make([]domain.ContactListStatus, 0, len(lists))
	for _, l := range lists {
		if l != nil {
			statuses = append(statuses, l.Status)
		}
	}
	return statuses, nil
}

// veridianRelayCertManaged : le certificat du bridge est géré par l'application (réglage, lu au démarrage
// pour la configuration TLS du bridge ; le renouvellement, lui, relit ses réglages à chaque décision).
func (a *App) veridianRelayCertManaged() bool {
	return a.config.SMTPBridge.RelayCertManaged
}

// veridianRelayCertSource rend la source de certificat à chaud du bridge, ou nil (certificat fixe ou bridge coupé).
// Le holder est créé à la demande : le bridge le lit à sa création, avant que le gestionnaire ne démarre.
func (a *App) veridianRelayCertSource() smtp_bridge.CertificateSource {
	if !a.veridianRelayCertManaged() || !a.config.SMTPBridge.Enabled {
		return nil
	}
	if a.veridianRelayHolder == nil {
		a.veridianRelayHolder = &relaycert.Holder{}
	}
	return a.veridianRelayHolder
}

// veridianInitRelayCert démarre le gestionnaire du certificat du relais avec la vie de l'application, quand le
// bridge est actif. Il lit ses réglages (contact ACME, annuaire, jeton chiffré, interrupteur) à chaque décision :
// tant que le certificat n'est pas géré, il ne fait rien. Stockage refusé (SECRET_KEY absent) : rien n'est émis.
func (a *App) veridianInitRelayCert() {
	if !a.config.SMTPBridge.Enabled {
		return
	}
	if a.veridianRelayHolder == nil {
		a.veridianRelayHolder = &relaycert.Holder{}
	}
	store, err := relaycert.NewSettingsStore(a.settingRepo, a.config.Security.SecretKey)
	if err != nil {
		a.logger.WithField("error", err.Error()).Error("relaycert : stockage indisponible")
		return
	}
	mgr, err := relaycert.NewManager(
		relaycert.Config{Domain: a.config.SMTPBridge.Domain, Names: boxaccessmod.CertNames(os.Getenv)}, // le 25 et la soumission 587 servent le même certificat
		store,
		relaycert.SettingsParams(a.settingRepo, a.config.Security.SecretKey, os.LookupEnv),
		relaycert.LegoIssuerFactory(func(cerr error) {
			a.logger.WithField("error", cerr.Error()).Warn("relaycert : nettoyage du TXT _acme-challenge incomplet")
		}),
		a.veridianRelayHolder,
		a.logger,
	)
	if err != nil {
		a.logger.WithField("error", err.Error()).Error("relaycert : configuration refusée")
		return
	}
	a.veridianRelayCertManager = mgr
	mgr.Start(a.GetShutdownContext())
	a.logger.WithField("domain", a.config.SMTPBridge.Domain).Info("relaycert : gestionnaire du certificat du relais démarré")
}

// veridianHubBaseURL : l'URL du Hub configurée (HUB_BASE_URL, staging), sinon celle de la prod.
func veridianHubBaseURL(configured string) string {
	if strings.TrimSpace(configured) != "" {
		return configured
	}
	return service.DefaultHubBaseURL
}
