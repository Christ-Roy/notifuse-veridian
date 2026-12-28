package service

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestVeridianContactAutomationAbsent(t *testing.T) {
	var absent *domain.ErrNotFound
	assert.True(t, errors.As(veridianContactAutomationAbsent(errors.New("contact automation not found: ca-1"), "ca-1"), &absent))
	assert.Equal(t, "ca-1", absent.ID)

	panne := errors.New("failed to get contact automation by email: connection refused")
	assert.Same(t, panne, veridianContactAutomationAbsent(panne, "x"))
	assert.NoError(t, veridianContactAutomationAbsent(nil, "x"))
}
