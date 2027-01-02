package service

import "context"

// ConfigureBirthDefaults branche les réglages d'un espace neuf (internal/veridian/birth). Câblage : veridian_wiring. Nil = réglages de l'upstream.
func (s *veridianService) ConfigureBirthDefaults(defaults func(ctx context.Context, workspaceID string) error) {
	s.birthDefaults = defaults
}

// applyBirthDefaults : un échec ne défait pas l'espace, il se journalise.
func (s *veridianService) applyBirthDefaults(ctx context.Context, workspaceID string) {
	if s.birthDefaults == nil {
		return
	}
	if err := s.birthDefaults(ctx, workspaceID); err != nil && s.logger != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error("veridian: réglages de naissance non posés")
	}
}
