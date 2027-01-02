package queue

import (
	"context"
	"errors"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
)

type fakeMXPause struct {
	suffix, mx string
	err        error
	asked      []string
}

func (f *fakeMXPause) PausedMX(_ context.Context, _, d string) (string, string, error) {
	f.asked = append(f.asked, d)
	return f.suffix, f.mx, f.err
}

// Hébergeur en pause : l'envoi commercial ATTEND une heure (jamais supprimé), avec la raison et le MX.
// Lecture en échec : il attend aussi (5 min). Rien en pause, ou rien de branché : la porte se tait.
func TestSetVeridianMXPauseChecker_VerdictDefersNeverDeletes(t *testing.T) {
	w := &EmailQueueWorker{ctx: context.Background()}
	ws := &domain.Workspace{ID: "ilumphotos"}
	entry := &domain.EmailQueueEntry{ID: "e1", SourceType: domain.EmailQueueSourceAutomation, ContactEmail: " info@fleuriste-essai.example "}

	if _, paused := w.veridianMXPauseVerdict(ws, entry); paused {
		t.Fatal("sans vérificateur branché, rien n'est en pause")
	}

	f := &fakeMXPause{suffix: "serviciodecorreo.es", mx: "mx.serviciodecorreo.es"}
	SetVeridianMXPauseChecker(f)
	t.Cleanup(func() { SetVeridianMXPauseChecker(nil) })
	v, paused := w.veridianMXPauseVerdict(ws, entry)
	if !paused || !v.Blocked() || v.Reason != domain.VeridianReasonMXPaused || v.Delay != veridianMXPauseRetry || v.Value != "mx.serviciodecorreo.es" {
		t.Fatalf("pause attendue (report d'une heure, raison mx_paused) : %+v", v)
	}
	if len(f.asked) != 1 || f.asked[0] != "fleuriste-essai.example" {
		t.Fatalf("le domaine du destinataire, normalisé, est interrogé : %v", f.asked)
	}

	f.suffix, f.mx = "", ""
	if _, paused := w.veridianMXPauseVerdict(ws, entry); paused {
		t.Fatal("hébergeur hors pause : la porte se tait")
	}

	f.err = errors.New("base indisponible")
	v, paused = w.veridianMXPauseVerdict(ws, entry)
	if !paused || v.Delay != veridianMXPauseErrorRetry {
		t.Fatalf("lecture en échec : rien ne part, nouvel essai à court terme : %+v", v)
	}
}
