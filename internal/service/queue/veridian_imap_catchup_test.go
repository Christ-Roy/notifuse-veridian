package queue

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// uidVus : dépôt en mémoire, avec la date de chaque passage, comme la table veridian_imap_uid_seen.
type uidVus struct {
	domain.VeridianIMAPUIDSeenRepository
	vus map[uint32]time.Time
	err error
}

func (r *uidVus) FilterUnseen(_ context.Context, _, _, _ string, _ uint32, uids []uint32) ([]uint32, error) {
	var out []uint32
	for _, u := range uids {
		if _, ok := r.vus[u]; !ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func (r *uidVus) MarkSeen(_ context.Context, _, _, _ string, _ uint32, uids []uint32) error {
	for _, u := range uids {
		r.vus[u] = time.Now()
	}
	return nil
}

func (r *uidVus) LastSeenBefore(_ context.Context, _, _ string, before time.Time) (time.Time, error) {
	var last time.Time
	for _, at := range r.vus {
		if at.Before(before) && at.After(last) {
			last = at
		}
	}
	return last, r.err
}

func TestVeridianSearchSince(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	log := newTestLogger(ctrl)
	now := time.Now().UTC()
	fixe := now.Add(-defaultIMAPLookbackWindow)
	depuis := func(repo domain.VeridianIMAPUIDSeenRepository) time.Time {
		return NewVeridianIMAPPollerService(mocks.NewMockWorkspaceRepository(ctrl), repo, log, 0, 0).veridianSearchSince(context.Background(), "ws1", "int1", now, log)
	}
	assert.Equal(t, fixe, depuis(mocks.NewMockVeridianIMAPUIDSeenRepository(ctrl)), "dépôt sans la capacité")
	assert.Equal(t, fixe, depuis(&uidVus{}), "boîte neuve : jamais des années d'historique")
	assert.Equal(t, fixe, depuis(&uidVus{vus: map[uint32]time.Time{1: now.Add(-time.Hour)}}), "vue cette semaine seulement")
	assert.Equal(t, fixe, depuis(&uidVus{err: errors.New("base muette"), vus: map[uint32]time.Time{1: now.Add(-900 * time.Hour)}}))
	vieux := now.Add(-44 * 24 * time.Hour)
	assert.Equal(t, vieux.Add(-imapCatchUpMargin), depuis(&uidVus{vus: map[uint32]time.Time{1: vieux, 2: now}}), "un lot traité aujourd'hui ne referme pas la fenêtre")
	assert.Equal(t, now.Add(-imapCatchUpMax), depuis(&uidVus{vus: map[uint32]time.Time{1: now.Add(-400 * 24 * time.Hour)}}), "borné")
}
