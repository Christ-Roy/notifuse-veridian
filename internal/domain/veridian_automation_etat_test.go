package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVeridianErrPasActive(t *testing.T) {
	require.ErrorIs(t, VeridianErrPasActive(AutomationStatusPaused), ErrVeridianAutomationDejaEnPause)
	require.ErrorIs(t, VeridianErrPasActive(AutomationStatusDraft), ErrVeridianAutomationPasActive)
	require.NotErrorIs(t, VeridianErrPasActive(AutomationStatusDraft), ErrVeridianAutomationDejaEnPause)
}
