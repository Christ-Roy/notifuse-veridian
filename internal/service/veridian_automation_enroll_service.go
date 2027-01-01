package service

// === Veridian patch — sprint AI-first API (2026-06-15) ===
// Service d'enrôlement programmatique de contacts dans une automation.
//
// Réutilise STRICTEMENT la mécanique d'enrôlement existante : la fonction SQL
// automation_enroll_contact (via AutomationRepository.EnrollContact), la même que
// le trigger AFTER INSERT sur contact_timeline appelle. Aucune duplication de
// l'executor ni du cycle de vie ContactAutomation.
//
// Garde-fous métier :
//   - auth : user membre du workspace + permission automations:write (même contrat
//     que AutomationService.Activate/Update — enrôler change l'état des contacts).
//   - l'automation doit être LIVE (un draft/paused n'a pas de trigger actif ; on
//     refuse l'enrôlement manuel dessus pour éviter des contacts orphelins qui ne
//     progresseront pas tant que l'automation n'est pas activée).
//   - idempotence : un contact déjà EN COURS dans l'automation (active, ou sending :
//     son mail attend dans la file) n'est pas ré-enrôlé (no-op explicite
//     "already_active"). Les contacts completed/exited/failed peuvent l'être.
//   - séquence « une seule fois » (frequency once) : la fonction SQL ne fait RIEN, sans
//     erreur, pour un contact déjà passé. On relit donc après coup : "already_done".
//     Pour le remettre au début : automations.resetContact.
//   - personne bloquée (a répondu, ou s'oppose) : "blocked" avec la raison. Avant le 01/01/2027 la réponse disait "enrolled",
//     puis l'exécuteur la sortait aussitôt : rien ne partait, mais l'appelant croyait le contraire. Une séquence avec une
//     étape « a répondu » accepte une personne qui a répondu, jamais une personne opposée.
//   - une lecture en panne n'est pas « jamais inscrit » : "error", jamais un second passage.

import (
	"context"
	"fmt"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// VeridianAutomationEnrollService enrolls contacts into an automation by API.
type VeridianAutomationEnrollService struct {
	repo        domain.AutomationRepository
	authService domain.AuthService
	logger      logger.Logger
	blocage     VeridianEnrollBlocage
}

// VeridianEnrollBlocage dit pourquoi cette personne ne reçoit plus d'envoi commercial dans l'espace : domain.VeridianEnrollReasonReplied,
// VeridianEnrollReasonOpposed, ou "" si rien ne la bloque.
type VeridianEnrollBlocage func(ctx context.Context, workspaceID, email string) (string, error)

// SetBlocage branche la lecture du blocage. Sans elle, l'inscription se fait comme avant et la garde finale de la file tient seule.
func (s *VeridianAutomationEnrollService) SetBlocage(b VeridianEnrollBlocage) { s.blocage = b }

// NewVeridianAutomationEnrollService builds the enrollment service.
func NewVeridianAutomationEnrollService(
	repo domain.AutomationRepository,
	authService domain.AuthService,
	log logger.Logger,
) *VeridianAutomationEnrollService {
	return &VeridianAutomationEnrollService{
		repo:        repo,
		authService: authService,
		logger:      log,
	}
}

// Enroll authenticates the caller, validates the automation is live, then enrolls
// each (already normalized) contact email, skipping contacts already active.
// It is best-effort per contact: one failing email does not abort the others —
// the per-contact outcome is reported in the response.
func (s *VeridianAutomationEnrollService) Enroll(
	ctx context.Context,
	workspaceID, automationID string,
	emails []string,
) (*domain.VeridianEnrollContactsResponse, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		// Préfixe aligné sur isAuthFailure (handler) → 401 plutôt que 500.
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeWrite) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to automations required",
		)
	}

	automation, err := s.repo.GetByID(ctx, workspaceID, automationID)
	if err != nil {
		return nil, fmt.Errorf("failed to get automation: %w", err)
	}

	if automation.Status != domain.AutomationStatusLive {
		return nil, fmt.Errorf("cannot enroll contacts: automation is not live (status: %s)", automation.Status)
	}
	if automation.RootNodeID == "" {
		return nil, fmt.Errorf("cannot enroll contacts: automation has no root node")
	}

	frequency := domain.TriggerFrequencyEveryTime
	if automation.Trigger != nil && automation.Trigger.Frequency.IsValid() {
		frequency = automation.Trigger.Frequency
	}

	resp := &domain.VeridianEnrollContactsResponse{
		Results: make([]domain.VeridianEnrollResult, 0, len(emails)),
	}

	for _, email := range emails {
		// Idempotence: skip contacts already in progress in this automation.
		before, err := s.lastPassage(ctx, workspaceID, automationID, email)
		if err == nil && before != nil &&
			(before.Status == domain.ContactAutomationStatusActive || before.Status == domain.ContactAutomationStatusSending) {
			resp.Skipped++
			resp.Results = append(resp.Results, domain.VeridianEnrollResult{
				Email:  email,
				Status: domain.VeridianEnrollAlreadyActive,
			})
			continue
		}

		if err == nil && s.blocage != nil {
			var raison string
			raison, err = s.blocage(ctx, workspaceID, email)
			if err == nil && (raison == domain.VeridianEnrollReasonOpposed || (raison != "" && !automation.HasReplyBranchNode())) {
				resp.Skipped++
				resp.Results = append(resp.Results, domain.VeridianEnrollResult{Email: email, Status: domain.VeridianEnrollBlocked, Reason: raison})
				continue
			}
		}

		created := true
		if err == nil {
			err = s.repo.EnrollContact(ctx, workspaceID, automationID, automation.RootNodeID, email, frequency)
		}
		if err == nil && frequency == domain.TriggerFrequencyOnce {
			var after *domain.ContactAutomation
			if after, err = s.lastPassage(ctx, workspaceID, automationID, email); err == nil {
				created = after != nil && (before == nil || after.ID != before.ID)
			}
		}
		if err != nil {
			s.logger.WithFields(map[string]interface{}{
				"workspace_id":  workspaceID,
				"automation_id": automationID,
				"contact_email": email,
				"error":         err.Error(),
			}).Error("failed to enroll contact into automation")
			resp.Failed++
			resp.Results = append(resp.Results, domain.VeridianEnrollResult{
				Email:  email,
				Status: domain.VeridianEnrollError,
				Error:  err.Error(),
			})
			continue
		}
		if !created {
			resp.Skipped++
			resp.Results = append(resp.Results, domain.VeridianEnrollResult{
				Email:  email,
				Status: domain.VeridianEnrollAlreadyDone,
			})
			continue
		}

		resp.Enrolled++
		resp.Results = append(resp.Results, domain.VeridianEnrollResult{
			Email:  email,
			Status: domain.VeridianEnrollEnrolled,
		})
	}

	return resp, nil
}

// lastPassage rend le dernier passage du contact dans l'automation, nil s'il n'y est jamais passé. Toute autre erreur de lecture remonte.
func (s *VeridianAutomationEnrollService) lastPassage(ctx context.Context, workspaceID, automationID, email string) (*domain.ContactAutomation, error) {
	ca, err := s.repo.GetContactAutomationByEmail(ctx, workspaceID, automationID, email)
	if err != nil && strings.Contains(err.Error(), "not found") {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read previous passage: %w", err)
	}
	return ca, nil
}
