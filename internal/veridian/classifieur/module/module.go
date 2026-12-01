// Package module branche l'intérêt des réponses sur l'application (capacité « classifieur », fiche 104) : le worker de
// l'exemplaire leader et les métriques. Importé à blanc par internal/app/veridian_mod_classifieur.go.
//
// Réglages (job Notifuse, fournis par la session du service) : CLASSIFIEUR_URL (vide = éteint, aucune erreur),
// CLASSIFIEUR_TOKEN (jeton du service), VERIDIAN_CLASSIFIEUR_METRICS_PORT (écouteur des métriques, tailnet seul ; 0 = aucun).
package module

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/classifieur"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	mailboxmodule "github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
)

func init() {
	platform.Register(platform.Capability{Name: "classifieur", Wire: wire, Start: start, Stop: stop})
}

// store adapte la boîte unifiée (et la liste des espaces) au worker.
type store struct {
	repo domain.WorkspaceRepository
	m    *mailbox.Store
}

func (s store) Workspaces(ctx context.Context) ([]string, error) {
	l, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(l))
	for _, w := range l {
		if w != nil && w.ID != "" {
			out = append(out, w.ID)
		}
	}
	return out, nil
}

func (s store) PendingInterest(ctx context.Context, ws string, n int) ([]mailbox.InterestItem, error) {
	return s.m.PendingInterest(ctx, ws, n)
}

func (s store) SaveInterest(ctx context.Context, ws string, res []mailbox.InterestResult) (int64, error) {
	return s.m.SaveInterest(ctx, ws, res)
}

func (s store) MarkRefused(ctx context.Context, ws, id string, code int) error {
	return s.m.MarkRefused(ctx, ws, id, code)
}

func (s store) OldestPendingInterest(ctx context.Context, ws string) (*time.Time, error) {
	return s.m.OldestPendingInterest(ctx, ws)
}

var (
	worker      *classifieur.Worker
	metrics     *http.Server
	metricsPort int
)

func wire(h platform.Host) error {
	repo := h.WorkspaceRepository()
	if repo == nil || h.Logger() == nil {
		return nil // assemblage de test
	}
	log := h.Logger()
	client, ok := classifieur.NewClient(os.Getenv("CLASSIFIEUR_URL"), os.Getenv("CLASSIFIEUR_TOKEN"))
	if !ok {
		log.Info("Intérêt des réponses : service classifieur non configuré (CLASSIFIEUR_URL vide), éteint")
		return nil
	}
	if strings.TrimSpace(os.Getenv("CLASSIFIEUR_TOKEN")) == "" {
		log.Warn("Intérêt des réponses : CLASSIFIEUR_TOKEN absent, le service refusera les lots")
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("VERIDIAN_CLASSIFIEUR_METRICS_PORT"))); err == nil && n > 0 && n < 65536 {
		metricsPort = n
	}
	worker = &classifieur.Worker{
		Client:  client,
		Store:   store{repo: repo, m: mailboxmodule.NewStore(repo)},
		Breaker: &classifieur.Breaker{},
		Metrics: classifieur.NewMetrics(),
		Log:     log,
	}
	log.WithFields(map[string]interface{}{"url": client.URL, "metrics_port": metricsPort}).Info("Intérêt des réponses : worker câblé (leader seulement)")
	return nil
}

func start(ctx context.Context, h platform.Host) error {
	if worker == nil {
		return nil
	}
	worker.Leads = h.IsLeader
	if metricsPort > 0 {
		mux := http.NewServeMux()
		mux.Handle("/metrics", worker.Metrics.Handler())
		metrics = &http.Server{Addr: ":" + strconv.Itoa(metricsPort), Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
		if ln, err := net.Listen("tcp", metrics.Addr); err != nil {
			h.Logger().WithField("error", err.Error()).Error("Intérêt des réponses : écouteur des métriques non ouvert")
		} else {
			go func() {
				if err := metrics.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					h.Logger().WithField("error", err.Error()).Error("Intérêt des réponses : écouteur des métriques arrêté")
				}
			}()
		}
	}
	worker.Run(ctx)
	return nil
}

func stop(ctx context.Context) error {
	if metrics != nil {
		return metrics.Shutdown(ctx)
	}
	return nil
}
