package opposition

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	mailboxmodule "github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/standing"
)

// Capacité opposition (fiche 131) : routes de lecture et d'annulation (toujours branchées, sans effet tant qu'aucune
// opposition n'existe) et worker de détection (éteint sans VERIDIAN_OPPOSITION=on).

func init() {
	platform.Register(platform.Capability{Name: "opposition", Wire: wire, Start: start})
}

type boxReader struct {
	m *mailbox.Store
}

func (r boxReader) Pending(ctx context.Context, ws string, since time.Time, limit int) ([]Pending, error) {
	items, err := r.m.PendingOpposition(ctx, ws, since, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Pending, 0, len(items))
	for _, it := range items {
		out = append(out, Pending{ID: it.ID, ContactEmail: it.ContactEmail, Body: it.Body, At: it.At})
	}
	return out, nil
}

func (r boxReader) MarkChecked(ctx context.Context, ws string, ids []string, at time.Time) error {
	return r.m.MarkOppositionChecked(ctx, ws, ids, at)
}

func (r boxReader) Seal(ws, plain string) (string, error) { return r.m.SealText(ws, plain) }

var worker *Worker

func wire(h platform.Host) error {
	repo := h.WorkspaceRepository()
	if repo == nil || h.Logger() == nil || h.Mux() == nil {
		return nil // assemblage de test
	}
	box := mailboxmodule.NewStore(repo)
	api := &api{repo: repo, box: box, auth: h.AuthService(), logger: h.Logger(),
		authz: mailapi.DomainAuthorizer{Auth: h.AuthService(), Standing: &standing.Store{DB: h.DB()}}}
	requireAuth := h.RequireAuth()
	h.Mux().Handle("GET /api/veridian/contacts.opposition", requireAuth(http.HandlerFunc(api.lire)))
	h.Mux().Handle("POST /api/veridian/contacts.annulerOpposition", requireAuth(http.HandlerFunc(api.annuler)))

	// Le worker tourne toujours : il efface les phrases des contacts disparus (Pass), même détection éteinte.
	// La détection elle-même ne touche que le périmètre allumé (Config.Covers).
	cfg, err := ConfigFromEnv(os.Getenv)
	if err != nil {
		h.Logger().WithField("error", err.Error()).Warn("Opposition : détection éteinte")
	}
	worker = &Worker{WS: repo, List: repo.List, Reader: boxReader{m: box}, Config: cfg, Log: h.Logger()}
	if cfg.Enabled {
		h.Logger().WithField("since", cfg.Since.Format(time.RFC3339)).Info("Opposition : détection câblée (leader seulement)")
	}
	return nil
}

func start(ctx context.Context, h platform.Host) error {
	if worker == nil {
		return nil
	}
	worker.Leads = h.IsLeader
	worker.Run(ctx)
	return nil
}

// decodeJSON lit un corps JSON borné (1 Mio), comme les autres handlers Veridian.
func decodeJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}
