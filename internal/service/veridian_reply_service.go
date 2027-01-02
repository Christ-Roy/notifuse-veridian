package service

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mxauth"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/veridian_ndr"
)

// Veridian fork — Service stop-on-reply (Lot 3 sprint cold outbound, 2026-06-15).
//
// Cœur métier du "stop-on-reply" : à partir d'un message entrant capté par le poller
// IMAP (Lot 1), décider si c'est une réponse d'un prospect à un de nos envois, et si
// oui :
//   1. poser le signal durable 'replied' (table veridian_contact_reply, V51) — source
//      de vérité consommée par le gate d'exit de séquence du Lot 9 ;
//   2. créer un événement timeline (audit + visibilité console) ;
//   3. EXIT ACTIF : sortir immédiatement le contact de toutes ses automations actives
//      avec exit_reason='replied' (sans attendre le prochain tick du gate Lot 9).
//
// Ce service expose AUSSI HasReplied → il EST le ColdReplyChecker que le Lot 9 branche
// via AutomationExecutor.SetColdReplyChecker. Les deux mécanismes sont complémentaires :
//   - HasReplied (pull, Lot 9) : filet de sécurité vérifié à CHAQUE tick — sort un
//     contact même si l'exit actif a échoué (best-effort) ou s'il entre dans une
//     nouvelle séquence après avoir répondu.
//   - exit actif (push, ici) : réactivité immédiate à la détection de la réponse.
//
// Tout est IDEMPOTENT : le poller rejoue un UID tant qu'un consumer obligatoire
// échoue ou que MarkSeen échoue. Une erreur ne fait jamais paniquer le poller.
// Re-traiter la même réponse 2× → 1 seul
// signal (ON CONFLICT DO NOTHING) et au plus 1 exit par automation (un contact déjà
// 'exited' n'est pas ré-exité).

// VeridianReplyService détecte les réponses prospect et exécute le stop-on-reply.
type VeridianReplyService struct {
	replyRepo      domain.VeridianContactReplyRepository
	messageRepo    domain.MessageHistoryRepository
	contactRepo    domain.ContactRepository
	automationRepo domain.AutomationRepository
	timelineRepo   domain.ContactTimelineRepository
	logger         logger.Logger

	// Veridian: emitter Hub pour pousser email.replied (scoring prospect +20).
	// DI optionnelle (SetVeridianWebhookEmitter, app.go), nil = no-op strict.
	veridianWebhookEmitter domain.WebhookEmitter

	// Veridian (fiche 78) : redirection des reponses humaines vers les adresses du profil.
	// DI optionnelle (SetReplyForwarder), nil = aucun changement de comportement.
	replyForwarder veridianReplyForwardDispatcher
}

// veridianReplyForwardDispatcher : Dispatch ne bloque pas et ne remonte aucune erreur.
type veridianReplyForwardDispatcher interface {
	Dispatch(workspaceID string, msg *domain.VeridianIMAPMessage, det domain.VeridianReplyDetection)
}

// SetReplyForwarder injecte (post-construction) le forwarder de copies de reponses.
func (s *VeridianReplyService) SetReplyForwarder(f veridianReplyForwardDispatcher) {
	s.replyForwarder = f
}

// dispatchReplyForward confie la reponse HUMAINE au forwarder, hors chemin critique.
func (s *VeridianReplyService) dispatchReplyForward(msg *domain.VeridianIMAPMessage, det domain.VeridianReplyDetection) {
	if s.replyForwarder == nil {
		return
	}
	if det.ReplyType != "" && det.ReplyType != domain.VeridianReplyTypeHuman {
		return
	}
	s.replyForwarder.Dispatch(msg.WorkspaceID, msg, det)
}

// SetVeridianWebhookEmitter injecte (post-construction) l'emitter Hub pour pousser
// l'event email.replied vers le réconciliateur de scoring. Optionnel et nil-safe.
func (s *VeridianReplyService) SetVeridianWebhookEmitter(emitter domain.WebhookEmitter) {
	s.veridianWebhookEmitter = emitter
}

// NewVeridianReplyService construit le service stop-on-reply.
func NewVeridianReplyService(
	replyRepo domain.VeridianContactReplyRepository,
	messageRepo domain.MessageHistoryRepository,
	contactRepo domain.ContactRepository,
	automationRepo domain.AutomationRepository,
	timelineRepo domain.ContactTimelineRepository,
	log logger.Logger,
) *VeridianReplyService {
	return &VeridianReplyService{
		replyRepo:      replyRepo,
		messageRepo:    messageRepo,
		contactRepo:    contactRepo,
		automationRepo: automationRepo,
		timelineRepo:   timelineRepo,
		logger:         log,
	}
}

// Bloque implémente service.ColdReplyChecker (fiche 132) : le prédicat d'arrêt, celui que lit l'exécuteur et la sortie de séquence.
func (s *VeridianReplyService) Bloque(ctx context.Context, workspaceID, email string) (bool, error) {
	return s.replyRepo.Bloque(ctx, workspaceID, domain.VeridianNormalizeEmail(email))
}

// HasReplied implémente service.ColdReplyChecker (contrat du Lot 9) : true si le
// contact a déjà été marqué 'replied'. Lecture pure sur la table de signal.
func (s *VeridianReplyService) HasReplied(ctx context.Context, workspaceID, email string) (bool, error) {
	return s.replyRepo.HasReplied(ctx, workspaceID, domain.VeridianNormalizeEmail(email))
}

// DetectReply applique la LOGIQUE de détection (pure I/O de lecture, pas d'effet de
// bord) sur un message entrant : retourne le verdict (réponse ou non, par quel signal,
// pour quel contact). Séparé de l'action pour être testable et réutilisable.
//
// Priorité au MATCH FORT (Message-ID) : on cherche d'abord si un In-Reply-To/References
// cité correspond à un de NOS envois. Si oui, on confirme que c'est bien le contact
// expéditeur (le contact_email de l'envoi == From de la réponse, après normalisation) —
// défense contre un thread où plusieurs adresses se répondent.
//
// FALLBACK FAIBLE (expéditeur) seulement si aucun match fort ET le message n'est pas un
// NDR ET le From est un contact connu du workspace.
func (s *VeridianReplyService) DetectReply(ctx context.Context, msg *domain.VeridianIMAPMessage) (domain.VeridianReplyDetection, error) {
	none := domain.VeridianReplyDetection{IsReply: false, MatchType: domain.VeridianReplyMatchNone}
	if msg == nil {
		return none, nil
	}

	fromEmail := domain.VeridianNormalizeEmail(msg.From)

	// Garde-fou EXPÉDITEUR daemon (avant tout) : un MAILER-DAEMON/postmaster n'est
	// jamais une réponse humaine. Bloqué ici même si le RawBody est absent (fetch
	// tronqué) — cas où le parseur NDR ci-dessous retournerait IsNDR=false et où un
	// match fort par Message-ID classerait à tort le NDR comme réponse.
	if domain.VeridianFromLooksLikeDaemon(msg.From) {
		return none, nil
	}

	// Un NDR n'est JAMAIS une réponse (il est traité par le bounce-loop, Lot 2).
	// On réutilise le MÊME parseur canonique que le Lot 2 (pkg/veridian_ndr) pour
	// qu'un message classé NDR côté bounce-loop le soit identiquement ici — pas de
	// divergence d'heuristique entre les deux consumers du même poller. Le parseur
	// inspecte From + Subject + le corps DSN (Final-Recipient, Diagnostic-Code),
	// donc plus fiable qu'un simple test sur From.
	if veridian_ndr.Parse(msg.RawBody, msg.From, msg.Subject).IsNDR {
		return none, nil
	}

	// --- 0. JETON DE RÉPONSE (VER-297) : l'adresse de réponse porte l'envoi lui-même. Prime sur le Message-ID, que
	// Gmail réécrit (profils « Gmail (Hub) ») ; le Message-ID cité reste le secours ci-dessous.
	{
		for _, token := range domain.VeridianReplyTokensIn(msg.To) {
			contactEmail, found, err := s.messageRepo.FindContactEmailByMessageID(ctx, msg.WorkspaceID, token)
			if err != nil || !found {
				continue
			}
			return domain.VeridianReplyDetection{
				IsReply:          true,
				MatchType:        domain.VeridianReplyMatchMessageID,
				ContactEmail:     domain.VeridianNormalizeEmail(contactEmail),
				MatchedMessageID: token,
				ReplyType:        domain.VeridianClassifyReply(msg, true),
			}, nil
		}
	}

	// --- 1. MATCH FORT : Message-ID cité → notre envoi ---
	localParts := domain.VeridianExtractMessageIDLocalParts(msg.InReplyTo, msg.References)
	for _, id := range localParts {
		contactEmail, found, err := s.messageRepo.FindContactEmailByMessageID(ctx, msg.WorkspaceID, id)
		if err != nil {
			// Best-effort : on log et on tente le candidat suivant / le fallback.
			s.logger.WithFields(map[string]interface{}{
				"workspace_id": msg.WorkspaceID,
				"message_id":   id,
				"error":        err.Error(),
			}).Warn("VeridianReply: lookup message_id failed, continuing")
			continue
		}
		if !found {
			continue
		}
		// L'envoi cité existe. On exige que le From de la réponse corresponde au
		// destinataire de cet envoi : c'est bien CE prospect qui répond à CE mail.
		// Si From est absent/illisible, on fait confiance au Message-ID (signal le
		// plus fort) et on retient le contact de l'envoi.
		//
		// Correctif 2026-10-06 : un Message-ID cite qui correspond a NOTRE envoi vaut
		// reponse du contact de cet envoi, meme si le From differe (collegue qui
		// repond depuis une autre adresse, alias, secretariat). L'ancien `continue`
		// ratait de vraies reponses (une autre adresse de la même société, ou une
		// adresse personnelle) et laissait la cadence relancer le prospect.
		matchedContact := domain.VeridianNormalizeEmail(contactEmail)
		return domain.VeridianReplyDetection{
			IsReply:          true,
			MatchType:        domain.VeridianReplyMatchMessageID,
			ContactEmail:     matchedContact,
			MatchedMessageID: id,
			ReplyType:        domain.VeridianClassifyReply(msg, true),
		}, nil
	}

	// --- 2. FALLBACK FAIBLE : From = contact connu du workspace ---
	if fromEmail == "" {
		return none, nil
	}
	// Un mail reçu sur le port 25 public peut porter n'importe quel From : le repli n'est retenu que si le verdict posé par le
	// récepteur (SPF, DKIM, DMARC, mxauth) le permet. Le match par Message-ID cité (ci-dessus) reste valable sans condition.
	if mxauth.IsReceived(msg.IntegrationID) && !mxauth.FallbackAllowed(msg.RawBody) {
		return none, nil
	}
	contact, err := s.contactRepo.GetContactByEmail(ctx, msg.WorkspaceID, fromEmail)
	if err != nil {
		// Erreur de lookup (DB) ou contact inexistant : pas de fallback exploitable.
		// On ne propage pas l'erreur (best-effort) — un échec ne doit pas crasher le
		// consumer ; on log et on considère "pas une réponse".
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": msg.WorkspaceID,
			"from":         fromEmail,
			"error":        err.Error(),
		}).Debug("VeridianReply: fallback contact lookup miss")
		return none, nil
	}
	if contact == nil {
		return none, nil
	}
	return domain.VeridianReplyDetection{
		IsReply:      true,
		MatchType:    domain.VeridianReplyMatchSenderFallback,
		ContactEmail: fromEmail,
		ReplyType:    domain.VeridianClassifyReply(msg, false),
	}, nil
}

// ProcessInboundMessage est le point d'entrée appelé par le reply-consumer pour chaque
// message neuf. Best-effort : retourne une erreur (loggée par le consumer) mais le
// message restera non acquitté et sera rejoué. Idempotent de bout en bout.
func (s *VeridianReplyService) ProcessInboundMessage(ctx context.Context, msg *domain.VeridianIMAPMessage) error {
	detection, err := s.DetectReply(ctx, msg)
	if err != nil {
		return err
	}
	if !detection.IsReply {
		return nil
	}

	// Fast-path idempotent : déjà marqué replied → rien à refaire (évite un exit
	// actif redondant sur un re-dispatch).
	already, err := s.replyRepo.HasReplied(ctx, msg.WorkspaceID, detection.ContactEmail)
	if err != nil {
		// On log mais on continue : MarkReplied est lui-même idempotent (ON CONFLICT),
		// l'exit actif l'est aussi. Mieux vaut re-tenter que rater un stop-on-reply.
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": msg.WorkspaceID,
			"contact":      detection.ContactEmail,
			"error":        err.Error(),
		}).Warn("VeridianReply: HasReplied pre-check failed, proceeding")
	}
	if already {
		// Deja sorti de sequence, mais CETTE reponse-ci peut etre nouvelle : la copie est
		// dedoublonnee par message (cle du journal), pas par contact.
		s.dispatchReplyForward(msg, detection)
		return nil
	}

	repliedAt := s.resolveRepliedAt(msg.Date)

	// 1. Signal durable (source de vérité).
	if err := s.replyRepo.MarkReplied(ctx, msg.WorkspaceID, &domain.VeridianContactReply{
		ContactEmail:     detection.ContactEmail,
		RepliedAt:        repliedAt,
		MatchType:        detection.MatchType,
		MatchedMessageID: detection.MatchedMessageID,
		ReplyType:        detection.ReplyType,
	}); err != nil {
		// Échec du signal : on log et on s'arrête là (sans signal, le gate Lot 9 ne
		// verra rien ; l'exit actif sans signal serait incohérent). Le message sera
		// re-dispatché puisque l'erreur remonte au poller et bloque MarkSeen.
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": msg.WorkspaceID,
			"contact":      detection.ContactEmail,
			"error":        err.Error(),
		}).Warn("VeridianReply: MarkReplied failed")
		return err
	}

	// Veridian fork (2026-10-06) : seul un humain sort de sequence. Un auto-repondeur
	// ou un defi/filtre anti-spam est enregistre (type dans veridian_contact_reply)
	// mais ne declenche ni exit, ni timeline, ni score email.replied.
	if detection.ReplyType != "" && detection.ReplyType != domain.VeridianReplyTypeHuman {
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": msg.WorkspaceID,
			"contact":      detection.ContactEmail,
			"reply_type":   string(detection.ReplyType),
		}).Info("VeridianReply: automatic reply recorded, cadence NOT stopped")
		return nil
	}

	s.logger.WithFields(map[string]interface{}{
		"workspace_id": msg.WorkspaceID,
		"contact":      detection.ContactEmail,
		"match_type":   string(detection.MatchType),
	}).Info("VeridianReply: prospect replied, stopping cadence")

	// 2. Timeline event (best-effort, ne bloque pas l'exit).
	s.createReplyTimelineEvent(ctx, msg.WorkspaceID, detection, repliedAt)

	// 3. Veridian: pousser email.replied vers le Hub (scoring prospect +20).
	//    Best-effort (Emit est async), no-op si emitter non configuré. Émis APRÈS le
	//    fast-path idempotent HasReplied → un re-dispatch IMAP du même message ne
	//    ré-émet pas (et de toute façon le Hub dédup sur event_id/idempotency_key).
	s.veridianEmitReplied(ctx, msg.WorkspaceID, detection, repliedAt)

	// 4. Exit actif des automations en cours.
	s.exitActiveAutomations(ctx, msg.WorkspaceID, detection.ContactEmail)

	// 5. Copie vers les adresses configurees sur le profil (fiche 78). Apres tout le reste,
	//    asynchrone et sans effet sur le resultat : un echec ne bloque rien.
	s.dispatchReplyForward(msg, detection)

	return nil
}

// veridianEmitReplied pousse l'event email.replied vers le Hub. contact_email = clé
// de jointure V1 du scoring. No-op si l'emitter n'est pas configuré.
func (s *VeridianReplyService) veridianEmitReplied(ctx context.Context, workspaceID string, detection domain.VeridianReplyDetection, repliedAt time.Time) {
	if s.veridianWebhookEmitter == nil {
		return
	}
	data := map[string]interface{}{
		"contact_email": detection.ContactEmail, // déjà normalisé par DetectReply
		"occurred_at":   repliedAt.UTC().Format(time.RFC3339),
		"match_type":    string(detection.MatchType),
	}
	if detection.MatchedMessageID != "" {
		data["message_id"] = detection.MatchedMessageID
	}
	s.veridianWebhookEmitter.Emit(ctx, domain.EventEmailReplied, workspaceID, data)
}

// resolveRepliedAt retient la Date du mail si elle est plausible, sinon now(). Un
// client mail peut envoyer une Date absente ou aberrante (loin dans le futur, ou avant
// l'epoch) — on borne pour ne pas polluer la timeline.
func (s *VeridianReplyService) resolveRepliedAt(date time.Time) time.Time {
	now := time.Now().UTC()
	if date.IsZero() || date.After(now.Add(24*time.Hour)) || date.Year() < 2000 {
		return now
	}
	return date.UTC()
}

// exitActiveAutomations sort le contact de toutes ses automations actives avec
// exit_reason='replied'. Idempotent : on ne touche que les ContactAutomation en cours
// ('active', ou 'sending' quand le mail suivant attend déjà en file) ; un re-passage ne trouve
// plus rien à exiter. Best-effort sur chaque erreur.
//
// 29/12/2026 : 'sending' était oublié (12 répondants mesurés en prod dans 5 espaces). La garde
// finale empêchait bien l'envoi, mais elle ne passe qu'au tour de l'entrée : la personne restait
// affichée en séquence des heures. L'entrée en file est toujours écartée par cette garde.
func (s *VeridianReplyService) exitActiveAutomations(ctx context.Context, workspaceID, contactEmail string) {
	cas, _, err := s.automationRepo.ListContactAutomations(ctx, workspaceID, domain.ContactAutomationFilter{
		ContactEmail: contactEmail,
		Status:       []domain.ContactAutomationStatus{domain.ContactAutomationStatusActive, domain.ContactAutomationStatusSending},
		Limit:        1000,
	})
	if err != nil {
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": workspaceID,
			"contact":      contactEmail,
			"error":        err.Error(),
		}).Warn("VeridianReply: list active automations failed, gate Lot 9 will catch up")
		return
	}

	reason := domain.ExitReasonReplied
	for _, ca := range cas {
		if ca.Status != domain.ContactAutomationStatusActive && ca.Status != domain.ContactAutomationStatusSending {
			continue
		}
		ca.Status = domain.ContactAutomationStatusExited
		ca.ExitReason = &reason
		ca.CurrentNodeID = nil
		ca.ScheduledAt = nil

		if err := s.automationRepo.UpdateContactAutomation(ctx, workspaceID, ca); err != nil {
			s.logger.WithFields(map[string]interface{}{
				"workspace_id":  workspaceID,
				"contact":       contactEmail,
				"automation_id": ca.AutomationID,
				"error":         err.Error(),
			}).Warn("VeridianReply: exit automation failed, gate Lot 9 will catch up")
			continue
		}
		if statErr := s.automationRepo.IncrementAutomationStat(ctx, workspaceID, ca.AutomationID, "exited"); statErr != nil {
			s.logger.WithField("error", statErr.Error()).Warn("Failed to increment automation stat \"exited\"")
		}
		s.createAutomationEndEvent(ctx, workspaceID, ca, reason)
	}
}

// createReplyTimelineEvent pose un événement timeline 'email.replied' (cohérent avec le
// style des autres events contact). Best-effort.
func (s *VeridianReplyService) createReplyTimelineEvent(ctx context.Context, workspaceID string, detection domain.VeridianReplyDetection, repliedAt time.Time) {
	changes := map[string]interface{}{
		"match_type": map[string]interface{}{"new": string(detection.MatchType)},
	}
	if detection.MatchedMessageID != "" {
		changes["matched_message_id"] = map[string]interface{}{"new": detection.MatchedMessageID}
	}
	entry := &domain.ContactTimelineEntry{
		Email:      detection.ContactEmail,
		Operation:  "insert",
		EntityType: "contact",
		Kind:       "email.replied",
		Changes:    changes,
		CreatedAt:  repliedAt,
	}
	if err := s.timelineRepo.Create(ctx, workspaceID, entry); err != nil {
		s.logger.WithFields(map[string]interface{}{
			"workspace_id": workspaceID,
			"contact":      detection.ContactEmail,
			"error":        err.Error(),
		}).Warn("VeridianReply: create email.replied timeline event failed")
	}
}

// createAutomationEndEvent pose l'événement 'automation.end' (même Kind que l'executor
// upstream pour cohérence console) lors de l'exit actif. Best-effort.
func (s *VeridianReplyService) createAutomationEndEvent(ctx context.Context, workspaceID string, ca *domain.ContactAutomation, exitReason string) {
	entry := &domain.ContactTimelineEntry{
		Email:      ca.ContactEmail,
		Operation:  "update",
		EntityType: "automation",
		Kind:       "automation.end",
		EntityID:   &ca.AutomationID,
		Changes: map[string]interface{}{
			"automation_id": map[string]interface{}{"new": ca.AutomationID},
			"exit_reason":   map[string]interface{}{"new": exitReason},
			"status":        map[string]interface{}{"new": string(ca.Status)},
		},
		CreatedAt: time.Now().UTC(),
	}
	if err := s.timelineRepo.Create(ctx, workspaceID, entry); err != nil {
		s.logger.WithFields(map[string]interface{}{
			"workspace_id":  workspaceID,
			"contact":       ca.ContactEmail,
			"automation_id": ca.AutomationID,
			"error":         err.Error(),
		}).Warn("VeridianReply: create automation.end timeline event failed")
	}
}
