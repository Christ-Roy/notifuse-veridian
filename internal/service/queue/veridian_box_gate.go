package queue

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Relève d'une boîte dont le serveur refuse le mot de passe (29/12/2026, fiche 123).
//
// Du 14/11 au 28/12, le mot de passe refusé d'une boîte a été présenté deux fois toutes les deux minutes (rebonds et réponses, puis boîte de
// réception). Désormais : une fois par passage, et des passages espacés. La boucle et la relève d'avant relance (PollWorkspaceNow) passent
// toutes deux par pollGated : aucune ne contourne l'espacement.

// VeridianBoxGate retient le rythme d'une boîte refusée, dans la base de l'espace.
type VeridianBoxGate interface {
	Due(ctx context.Context, workspaceID string, box *domain.Integration) (due, refused bool)
	Refused(ctx context.Context, workspaceID string, box *domain.Integration)
	Accepted(ctx context.Context, workspaceID string, box *domain.Integration)
}

// errBoxNotTried : aucun mot de passe n'a été présenté, on ne sait rien de plus sur la boîte.
var errBoxNotTried = errors.New("box not tried")

// RegisterBoxGate branche (ou retire, avec nil) l'espacement des relèves refusées.
func (s *VeridianIMAPPollerService) RegisterBoxGate(g VeridianBoxGate) {
	s.mu.Lock()
	s.boxGate = g
	s.mu.Unlock()
}

// pollGated relève une boîte si son tour est venu. Rend false quand la suite (boîte de réception) ne doit pas présenter le mot de passe à son
// tour : passage repoussé, ou mot de passe refusé à l'instant. L'appelant tient le verrou de la boîte.
func (s *VeridianIMAPPollerService) pollGated(ctx context.Context, ws *domain.Workspace, box *domain.Integration) bool {
	s.mu.RLock()
	gate := s.boxGate
	s.mu.RUnlock()
	wasRefused := false
	if gate != nil {
		due, refused := gate.Due(ctx, ws.ID, box)
		if refused {
			s.setCatchUpPending(ws.ID, box.ID) // fiche 134 : une relance attend le rattrapage de cette boîte
		}
		if !due {
			return false
		}
		wasRefused = refused
	}
	err := s.pollBox(ctx, ws.ID, box.ID, box.IMAPSettings)
	if err != nil && domain.VeridianIMAPAuthRefused(err.Error()) {
		s.setCatchUpPending(ws.ID, box.ID)
		if gate != nil {
			gate.Refused(ctx, ws.ID, box)
		}
		if syncer := s.currentMailSyncer(); syncer != nil {
			syncer.BoxRefused(ctx, ws, box, veridianServerAnswer(err))
		}
		return false
	}
	if err == nil && wasRefused {
		gate.Accepted(ctx, ws.ID, box)
	}
	return true
}

// veridianServerAnswer : la réponse du serveur, sans l'identifiant que porte l'erreur de connexion.
func veridianServerAnswer(err error) string {
	msg := err.Error()
	if i := strings.Index(strings.ToLower(msg), "imap: no"); i >= 0 {
		msg = msg[i:]
	}
	return "authentification IMAP: " + msg
}

// boxCredential résume ce que la boîte présente au serveur. En mémoire seulement.
func boxCredential(box *domain.Integration) [sha256.Size]byte {
	c := box.IMAPSettings
	return sha256.Sum256([]byte(strings.Join([]string{c.Address(), c.Username, c.Password, box.UpdatedAt.UTC().Format(time.RFC3339Nano)}, "\x00")))
}

// credentialChanged : le réglage a changé depuis le dernier passage, quel que soit le chemin. La boîte est relevée au tour de boucle suivant
// (30 s), sans attendre son intervalle.
func (s *VeridianIMAPPollerService) credentialChanged(workspaceID string, box *domain.Integration) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	last, ok := s.lastCredential[boxKey(workspaceID, box.ID)]
	return ok && last != boxCredential(box)
}

func (s *VeridianIMAPPollerService) markPolled(workspaceID string, box *domain.Integration, now time.Time) {
	s.setLastPolled(workspaceID, box.ID, now)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastCredential == nil {
		s.lastCredential = map[string][sha256.Size]byte{}
	}
	s.lastCredential[boxKey(workspaceID, box.ID)] = boxCredential(box)
}
