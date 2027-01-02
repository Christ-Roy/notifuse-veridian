// Package activerboite sert « Lancer » du parcours gratuit du Hub (fiche 122) :
//
//	POST /api/hub/emailProfiles.activer  {hub_tenant_id, hub_user_id, integration_id}   signature du Hub
//
// La boîte que la personne a vue à l'écran, et elle seule, devient commerciale. Rien ne devient commercial tout seul (21/12/2026 : un Gmail de
// travail, ajouté d'office, avait écrit à cinq prospects). Aucun mail ne part d'ici. Rejouée : même réponse, `deja_active: true`.
package activerboite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/veridian/hubapi"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/pkg/logger"
)

func init() {
	platform.Register(platform.Capability{Name: "activerboite", Wire: func(h platform.Host) error {
		if h.DB() == nil || h.WorkspaceRepository() == nil {
			h.Logger().Warn("activerboite: capacité inactive, application assemblée sans base")
			return nil
		}
		if h.Mux() == nil {
			return errors.New("activerboite: mux absent")
		}
		Mount(h.Mux(), &Handler{DB: h.DB(), Repo: h.WorkspaceRepository(), Releves: repository.NewVeridianInboxSyncRepository(h.WorkspaceRepository()), Log: h.Logger()}, h.Config().HubAPISecret)
		return nil
	}})
}

// Mount pose la route sous signature du Hub. Sans secret configuré, le middleware répond 503.
func Mount(mux *http.ServeMux, h *Handler, hubSecret string) {
	mux.Handle("POST /api/hub/emailProfiles.activer", hubapi.NewGate(nil, nil, middleware.VeridianHMACMiddleware(hubSecret)).AdminOrHMAC()(h))
}

// Espaces : ce que la route lit et écrit d'un espace.
type Espaces interface {
	GetByID(ctx context.Context, id string) (*domain.Workspace, error)
	Update(ctx context.Context, workspace *domain.Workspace) error
}

type Handler struct {
	DB   *sql.DB // base système
	Repo Espaces
	// Releves : la dernière relève de chaque boîte de l'espace. Sans lecture des réponses, pas de lancement (parente, 01/01/2027).
	Releves domain.VeridianInboxSyncReader
	Log     logger.Logger
	Horloge func() time.Time // nil : l'heure du système
}

func (h *Handler) maintenant() time.Time {
	if h.Horloge != nil {
		return h.Horloge()
	}
	return time.Now()
}

type demande struct {
	HubTenantID   string `json:"hub_tenant_id"`
	HubUserID     string `json:"hub_user_id"`
	IntegrationID string `json:"integration_id"`
}

// Fenetre : les heures d'envoi telles que le Hub les affiche. Jours : 0 = dimanche ; vide = tous.
type Fenetre struct {
	Debut  string `json:"debut"`
	Fin    string `json:"fin"`
	Jours  []int  `json:"jours"`
	Fuseau string `json:"fuseau"`
}

// Reponse du contrat.
type Reponse struct {
	IntegrationID string  `json:"integration_id"`
	Adresse       string  `json:"adresse"`
	Usage         string  `json:"usage"`
	Fenetre       Fenetre `json:"fenetre"`
	LimiteJour    *int    `json:"limite_jour"` // null : aucune limite du jour sur cette boîte
	DejaActive    bool    `json:"deja_active"`
	// Ouverte : les heures d'envoi sont ouvertes à cet instant. PremierEnvoi : l'instant à partir duquel un mail peut partir, maintenant si c'est
	// ouvert, sinon la prochaine ouverture, celle que le moteur d'envoi calcule. Après une ouverture, les départs s'étalent.
	Ouverte      bool      `json:"ouverte"`
	PremierEnvoi time.Time `json:"premier_envoi_a_partir_de"`
}

type refus struct {
	code   string
	statut int
	detail string // l'état de lecture des réponses, pour reponses_non_lues
}

func (e *refus) Error() string { return e.code }

var (
	errTenant        = &refus{code: "tenant_not_found", statut: http.StatusNotFound}
	errProfil        = &refus{code: "profil_inconnu", statut: http.StatusNotFound}
	errAdmin         = &refus{code: "not_an_admin", statut: http.StatusForbidden}
	errNonVerifie    = &refus{code: "profil_non_verifie", statut: http.StatusConflict}
	errPause         = &refus{code: "profil_en_pause", statut: http.StatusConflict}
	errTransactionel = &refus{code: "profil_transactionnel", statut: http.StatusConflict}
	errSuspendu      = &refus{code: "workspace_suspended", statut: http.StatusLocked}
)

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ecrire := func(statut int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(statut)
		_ = json.NewEncoder(w).Encode(v)
	}
	var d demande
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&d); err != nil || strings.TrimSpace(d.HubTenantID) == "" ||
		strings.TrimSpace(d.HubUserID) == "" || strings.TrimSpace(d.IntegrationID) == "" {
		ecrire(http.StatusBadRequest, map[string]string{"error": "hub_tenant_id, hub_user_id et integration_id requis"})
		return
	}
	rep, ws, err := h.Activer(r.Context(), d.HubTenantID, d.HubUserID, strings.TrimSpace(d.IntegrationID))
	journal := h.Log.WithField("event", "boite_activee").WithField("workspace_id", ws).WithField("integration_id", d.IntegrationID).WithField("hub_user_id", d.HubUserID)
	var non *refus
	switch {
	case errors.As(err, &non):
		journal.WithField("refus", non.code).WithField("detail", non.detail).Info("Boîte non activée à la demande du Hub")
		corps := map[string]string{"error": non.code}
		if non.detail != "" {
			corps["replies"] = non.detail
		}
		ecrire(non.statut, corps)
	case err != nil:
		journal.WithField("error", err.Error()).Error("Activation d'une boîte en échec")
		ecrire(http.StatusInternalServerError, map[string]string{"error": "internal"})
	default:
		journal.WithField("deja_active", rep.DejaActive).Info("Boîte commerciale à la demande du Hub")
		ecrire(http.StatusOK, rep)
	}
}

// Activer rend la boîte commerciale et pose des heures d'envoi si ni elle ni l'espace n'en ont. Rend aussi l'espace, pour le journal.
func (h *Handler) Activer(ctx context.Context, tenant, personne, boite string) (*Reponse, string, error) {
	var ws, statut string
	err := h.DB.QueryRowContext(ctx, `SELECT p.workspace_id, p.status FROM veridian_plan p JOIN workspaces w ON w.id = p.workspace_id
		WHERE p.hub_tenant_id::text = $1 AND p.deleted_at IS NULL`, tenant).Scan(&ws, &statut)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", errTenant
	}
	if err != nil {
		return nil, "", err
	}
	if statut == "suspended" {
		return nil, ws, errSuspendu
	}
	var droit bool
	if err := h.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_workspaces uw JOIN users u ON u.id = uw.user_id
		WHERE uw.workspace_id = $1 AND u.hub_user_id::text = $2 AND u.type = 'user' AND u.hub_deleted_at IS NULL AND uw.role IN ('owner', 'admin'))`,
		ws, personne).Scan(&droit); err != nil {
		return nil, ws, err
	}
	if !droit {
		return nil, ws, errAdmin
	}
	// Un seul lancement à la fois par espace : deux clics simultanés ne s'écrasent pas, le second lit « déjà active ».
	verrou, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, ws, err
	}
	defer func() { _ = verrou.Rollback() }()
	if _, err := verrou.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('veridian_activer_boite:' || $1))`, ws); err != nil {
		return nil, ws, err
	}
	espace, err := h.Repo.GetByID(ctx, ws)
	if err != nil {
		return nil, ws, err
	}
	integ := espace.GetIntegrationByID(boite)
	if integ == nil || integ.Type != domain.IntegrationTypeEmail || integ.EmailProvider.Kind == "" {
		return nil, ws, errProfil
	}
	usage := espace.VeridianProfileUsageOf(boite)
	switch {
	case usage == domain.VeridianProfileUsageTransactional || espace.Settings.TransactionalEmailProviderID == boite:
		return nil, ws, errTransactionel // elle porte les mails de service de l'espace : jamais déplacée en silence
	case integ.EmailProvider.VeridianPaused:
		return nil, ws, errPause
	case integ.EmailProvider.VeridianTransportVerifiedAt == nil:
		return nil, ws, errNonVerifie
	}
	releves, err := h.Releves.InboxSyncs(ctx, ws)
	if err != nil {
		return nil, ws, err
	}
	if lues := espace.VeridianRepliesOf(boite, releves, time.Now()); lues != domain.VeridianRepliesRead {
		return nil, ws, &refus{code: "reponses_non_lues", statut: http.StatusConflict, detail: lues}
	}
	deja := usage == domain.VeridianProfileUsageCommercial
	if !deja {
		if _, err := espace.VeridianApplyUsage(boite, domain.VeridianUsageRequestCommercial); err != nil {
			return nil, ws, fmt.Errorf("usage : %w", err)
		}
	}
	fenetre, posee := heures(espace, boite)
	if !deja || posee {
		espace.UpdatedAt = time.Now().UTC()
		if err := h.Repo.Update(ctx, espace); err != nil {
			return nil, ws, fmt.Errorf("enregistrement : %w", err)
		}
	}
	rep := &Reponse{IntegrationID: boite, Usage: domain.VeridianProfileUsageCommercial, Fenetre: fenetre, DejaActive: deja}
	p := espace.GetIntegrationByID(boite).EmailProvider
	rep.Ouverte, rep.PremierEnvoi = ouverture(espace, &p, h.maintenant())
	for i, s := range p.Senders {
		if i == 0 || s.IsDefault {
			rep.Adresse = s.Email
		}
	}
	if n := p.VeridianProfileDailyCap; n > 0 {
		rep.LimiteJour = &n
	}
	return rep, ws, nil
}

// ouverture dit si les heures d'envoi sont ouvertes, et l'instant du premier envoi possible dans le fuseau de la fenêtre. Même calcul que le moteur
// (NextOpening) : deux calculs finiraient par promettre à la personne un autre jour que celui où ses mails partent.
func ouverture(espace *domain.Workspace, p *domain.EmailProvider, t time.Time) (bool, time.Time) {
	w := p.VeridianSendingWindow
	if !w.IsValid() {
		w = espace.Settings.VeridianSendingWindow
	}
	if w == nil {
		w = &domain.VeridianSendingWindow{} // aucune heure : toujours ouvert
	}
	tz := espace.Settings.Timezone
	return w.IsWithinWindow(t, tz), w.NextOpening(t, tz).In(w.Location(tz)).Truncate(time.Second)
}

// heures rend la fenêtre d'envoi de la boîte, celle de l'espace à défaut. Aucune des deux : du lundi au vendredi, de 9 h à 18 h, posées sur la
// boîte seulement (posee = true).
func heures(espace *domain.Workspace, boite string) (f Fenetre, posee bool) {
	var w *domain.VeridianSendingWindow
	for i := range espace.Integrations {
		if espace.Integrations[i].ID != boite {
			continue
		}
		p := &espace.Integrations[i].EmailProvider
		switch {
		case p.VeridianSendingWindow.IsValid():
		case espace.Settings.VeridianSendingWindow.IsValid():
			w = espace.Settings.VeridianSendingWindow
		default:
			p.VeridianSendingWindow = &domain.VeridianSendingWindow{Days: []int{1, 2, 3, 4, 5}, StartHour: 9, EndHour: 18}
			posee = true
		}
		if w == nil {
			w = p.VeridianSendingWindow
		}
	}
	f = Fenetre{Debut: fmt.Sprintf("%02d:%02d", w.StartHour, w.StartMinute), Fin: fmt.Sprintf("%02d:%02d", w.EndHour, w.EndMinute), Jours: w.Days, Fuseau: w.Timezone}
	if f.Jours == nil {
		f.Jours = []int{}
	}
	if f.Fuseau == "" {
		f.Fuseau = espace.Settings.Timezone
	}
	if f.Fuseau == "" {
		f.Fuseau = "UTC"
	}
	return f, posee
}
