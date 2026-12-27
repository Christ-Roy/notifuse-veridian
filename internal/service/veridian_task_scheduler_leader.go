package service

import "context"

// Veridian fork (27/12/2026, fiche 101) : le planificateur de tâches (campagnes, segments, imports) suit l'élection du chef.
// Le verrou de ligne de MarkAsRunningTx empêche déjà deux exécutions EN MÊME TEMPS, mais deux copies lisaient le même lot et
// relançaient chaque tâche chacune son tour : la seconde passait juste après la première, avant l'heure prévue par next_run_after.
// Seule la minuterie est concernée : une tâche demandée par l'API s'exécute sur la copie qui reçoit la requête.

// leaderTaskExecutor n'exécute que si cette copie mène. Lu à chaque tour : une relève reprend au tour suivant.
type leaderTaskExecutor struct {
	TaskExecutor
	leads func() bool
}

func (e leaderTaskExecutor) ExecutePendingTasks(ctx context.Context, maxTasks int) error {
	if !e.leads() {
		return nil
	}
	return e.TaskExecutor.ExecutePendingTasks(ctx, maxTasks)
}

// VeridianFollowLeader branche la minuterie sur l'élection (internal/app/veridian_leader.go), avant Start.
func (s *TaskScheduler) VeridianFollowLeader(leads func() bool) {
	if leads == nil {
		return
	}
	s.taskExecutor = leaderTaskExecutor{TaskExecutor: s.taskExecutor, leads: leads}
}

// VeridianFollowsLeader : vrai si une élection est branchée (lu par l'essai du câblage).
func (s *TaskScheduler) VeridianFollowsLeader() bool {
	_, ok := s.taskExecutor.(leaderTaskExecutor)
	return ok
}
