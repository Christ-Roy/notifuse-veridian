package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/pkg/logger"
)

type countingExecutor struct{ calls atomic.Int32 }

func (c *countingExecutor) ExecutePendingTasks(context.Context, int) error {
	c.calls.Add(1)
	return nil
}

// Deux copies, une élue : seule l'élue lance les tâches ; après la relève, l'autre reprend au tour suivant.
func TestTaskScheduler_DeuxCopiesSeulLeChefLanceLesTaches(t *testing.T) {
	var chefEstA atomic.Bool
	chefEstA.Store(true)
	log := logger.NewLoggerWithLevel("disabled")
	execA, execB := &countingExecutor{}, &countingExecutor{}
	a, b := NewTaskScheduler(execA, log, time.Minute, 10), NewTaskScheduler(execB, log, time.Minute, 10)
	a.VeridianFollowLeader(func() bool { return chefEstA.Load() })
	b.VeridianFollowLeader(func() bool { return !chefEstA.Load() })

	ctx := context.Background()
	for i := 0; i < 3; i++ {
		a.executeTasks(ctx)
		b.executeTasks(ctx)
	}
	assert.Equal(t, int32(3), execA.calls.Load(), "le chef lance à chaque tour")
	assert.Equal(t, int32(0), execB.calls.Load(), "l'autre copie ne lance rien")

	chefEstA.Store(false)
	a.executeTasks(ctx)
	b.executeTasks(ctx)
	assert.Equal(t, int32(3), execA.calls.Load())
	assert.Equal(t, int32(1), execB.calls.Load(), "la nouvelle élue reprend au tour suivant")
}

// Sans élection branchée (une copie, essais), le planificateur tourne comme avant.
func TestTaskScheduler_SansElectionLanceLesTaches(t *testing.T) {
	exec := &countingExecutor{}
	s := NewTaskScheduler(exec, logger.NewLoggerWithLevel("disabled"), time.Minute, 10)
	s.VeridianFollowLeader(nil)
	assert.False(t, s.VeridianFollowsLeader())
	s.executeTasks(context.Background())
	assert.Equal(t, int32(1), exec.calls.Load())
}

type failingExecutor struct{ lot int }

func (f *failingExecutor) ExecutePendingTasks(_ context.Context, maxTasks int) error {
	f.lot = maxTasks
	return errors.New("base injoignable")
}

// La garde ne masque rien : sur le chef, la taille du lot et l'erreur passent telles quelles ; ailleurs, aucun appel ni erreur.
func TestLeaderTaskExecutor_ExecutePendingTasks_TransmetLotEtErreur(t *testing.T) {
	mene := true
	exec := &failingExecutor{}
	g := leaderTaskExecutor{TaskExecutor: exec, leads: func() bool { return mene }}
	assert.EqualError(t, g.ExecutePendingTasks(context.Background(), 42), "base injoignable")
	assert.Equal(t, 42, exec.lot)

	mene, exec.lot = false, 0
	assert.NoError(t, g.ExecutePendingTasks(context.Background(), 42))
	assert.Equal(t, 0, exec.lot)
}
