package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/leader"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Assemblage sans base réelle (tests, démo) : un seul exemplaire possible, il mène toujours ; aucun worker n'est exigé.
func TestVeridianFollowLeader_SansBaseMeneToujours(t *testing.T) {
	a := &App{veridianState: veridianState{veridianMockDB: true}, logger: logger.NewLoggerWithLevel("disabled")}
	g := a.veridianFollowLeader()
	_, always := g.(leader.Always)
	assert.True(t, always)
}

// 25/12/2026 : l'ordonnanceur des automatisations est branché sur l'élection, comme l'envoi (doublons à deux copies).
func TestVeridianFollowLeader_BrancheLOrdonnanceurDesAutomatisations(t *testing.T) {
	sched := service.NewAutomationScheduler(nil, logger.NewLoggerWithLevel("disabled"), time.Minute, 10)
	a := &App{veridianState: veridianState{veridianMockDB: true}, logger: logger.NewLoggerWithLevel("disabled"), automationScheduler: sched}
	a.veridianFollowLeader()
	t.Cleanup(func() { sched.VeridianFollowLeader(nil) })
	assert.True(t, sched.VeridianFollowsLeader())
}

// 27/12/2026 : la minuterie des tâches (campagnes) suit aussi l'élection.
func TestVeridianFollowLeader_BrancheLaMinuterieDesTaches(t *testing.T) {
	log := logger.NewLoggerWithLevel("disabled")
	sched := service.NewTaskScheduler(nil, log, time.Minute, 10)
	a := &App{veridianState: veridianState{veridianMockDB: true}, logger: log, taskScheduler: sched}
	a.veridianFollowLeader()
	assert.True(t, sched.VeridianFollowsLeader())
}
