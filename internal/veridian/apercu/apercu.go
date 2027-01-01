// Package apercu : ce que la carte de Mail montre sur le tableau de bord du Hub (fiche 130). Le Hub joue l'outil MCP `apercu_espace` au nom de
// la personne qui regarde. Contrat (Hub, lib/apps/apercu.ts) : indicateurs, elements, vide, a_faire. Une valeur qui n'a pas pu être calculée se
// RETIRE, elle ne devient jamais 0 ; `a_faire` absent = « je ne sais pas », liste vide = « rien à faire ».
package apercu

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/pkg/logger"
)

func init() {
	platform.Register(platform.Capability{Name: "apercu", Wire: func(h platform.Host) error {
		if h.DB() == nil {
			h.Logger().Warn("apercu: capacité inactive, application assemblée sans base")
			return nil
		}
		if h.Mux() == nil || h.AuthService() == nil || h.WorkspaceRepository() == nil {
			return fmt.Errorf("apercu: mux, authentification ou dépôt d'espaces absent")
		}
		repo := h.WorkspaceRepository()
		h.Mux().Handle("GET /api/veridian/espace.apercu", h.RequireAuth()(&Handler{Auth: h.AuthService(), Mail: module.NewStore(repo),
			Boxes: boxes{repo}, Log: h.Logger()}))
		return nil
	}})
}

type Auth interface {
	AuthenticateUserForWorkspace(ctx context.Context, workspaceID string) (context.Context, *domain.User, *domain.UserWorkspace, error)
}

type Mail interface {
	Count(ctx context.Context, ws string, f mailbox.Filter) (int, error)
	List(ctx context.Context, ws string, f mailbox.Filter) ([]mailbox.Summary, string, error)
}

// Boxes : combien de boîtes de l'espace ont un mot de passe refusé par leur fournisseur.
type Boxes interface {
	Refused(ctx context.Context, ws string) (int, error)
}

type Handler struct {
	Auth  Auth
	Mail  Mail
	Boxes Boxes
	Log   logger.Logger
}

type Indicateur struct {
	Libelle string `json:"libelle"`
	Valeur  int    `json:"valeur"`
	Detail  string `json:"detail,omitempty"`
}

type Element struct {
	Titre  string `json:"titre"`
	Detail string `json:"detail"`
}

type Ligne struct {
	Libelle string `json:"libelle"`
	Nombre  int    `json:"nombre"`
	Chemin  string `json:"chemin"`
	// Genre : « reponses » : le Hub écarte alors la ligne du CRM, qui compterait les mêmes réponses.
	Genre string `json:"genre,omitempty"`
}

type Apercu struct {
	Indicateurs []Indicateur `json:"indicateurs"`
	Elements    []Element    `json:"elements"`
	Vide        string       `json:"vide,omitempty"`
	AFaire      *[]Ligne     `json:"a_faire,omitempty"` // nil : pas calculé
}

const jours = 30

// reponses : ce que la boîte de réception montre par défaut sous « Réponses » (console, vueListParams) : réponses de prospects, sans les refus
// polis, les réponses automatiques ni les copies. Le nombre affiché au Hub est donc celui que la personne voit en suivant le lien.
func reponses() mailbox.Filter {
	return mailbox.Filter{Kinds: []mailbox.Kind{mailbox.KindReplyHuman, mailbox.KindOther}, ExcludeLabels: []string{"pas_interesse", mailbox.LabelAuto},
		Scope: mailbox.ScopeProspect}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws := r.URL.Query().Get("workspace_id")
	if ws == "" {
		write(w, http.StatusBadRequest, map[string]string{"code": "invalid_payload", "error": "workspace_id requis"})
		return
	}
	ctx, _, uw, err := h.Auth.AuthenticateUserForWorkspace(r.Context(), ws)
	if err != nil {
		write(w, http.StatusForbidden, map[string]string{"code": "forbidden", "error": "vous n'êtes pas membre de cet espace"})
		return
	}
	if !uw.HasPermission(domain.PermissionResourceMessageHistory, domain.PermissionTypeRead) {
		write(w, http.StatusForbidden, map[string]string{"code": "forbidden", "error": "lecture des messages non permise"})
		return
	}
	write(w, http.StatusOK, h.build(ctx, ws, uw.HasPermission(domain.PermissionResourceWorkspace, domain.PermissionTypeWrite)))
}

func (h *Handler) build(ctx context.Context, ws string, regleLesBoites bool) Apercu {
	out := Apercu{Indicateurs: []Indicateur{}, Elements: []Element{}}
	depuis := time.Now().AddDate(0, 0, -jours)
	rate := func(quoi string, err error) {
		h.Log.WithFields(map[string]interface{}{"workspace_id": ws, "error": err.Error()}).Error("apercu: " + quoi + " non calculé")
	}

	ouvertes := false
	attente := reponses()
	attente.Handled = &ouvertes
	nAttente, errAttente := h.Mail.Count(ctx, ws, attente)
	if errAttente != nil {
		rate("réponses à traiter", errAttente)
	} else {
		out.Indicateurs = append(out.Indicateurs, Indicateur{Libelle: "Réponses à traiter", Valeur: nAttente})
	}
	recues := reponses()
	recues.Since, recues.Direction = &depuis, mailbox.DirectionIn
	envoyes := mailbox.Filter{Kinds: []mailbox.Kind{mailbox.KindSent}, Direction: mailbox.DirectionOut, Since: &depuis}
	calme := errAttente == nil && nAttente == 0
	for _, x := range []struct {
		libelle, detail string
		f               mailbox.Filter
	}{
		{"Réponses reçues, 30 jours", fmt.Sprintf("Réponses de prospects des %d derniers jours, sans les refus polis ni les réponses automatiques.", jours), recues},
		{"Mails envoyés, 30 jours", fmt.Sprintf("Mails partis ces %d derniers jours.", jours), envoyes},
	} {
		n, err := h.Mail.Count(ctx, ws, x.f)
		if err != nil {
			rate(x.libelle, err)
			calme = false
			continue
		}
		calme = calme && n == 0
		out.Indicateurs = append(out.Indicateurs, Indicateur{Libelle: x.libelle, Valeur: n, Detail: x.detail})
	}
	if nAttente > 0 {
		attente.Limit = 5
		if l, _, err := h.Mail.List(ctx, ws, attente); err != nil {
			rate("dernières réponses", err)
		} else {
			for _, m := range l {
				out.Elements = append(out.Elements, Element{Titre: nom(m), Detail: m.Subject})
			}
		}
	}
	if calme {
		out.Vide = fmt.Sprintf("Aucun mail envoyé ni reçu ces %d derniers jours.", jours)
	}

	// Une seule ligne manquante ferait croire que tout est fait : a_faire est complet ou absent.
	nBoites, errBoites := 0, error(nil)
	if regleLesBoites {
		if nBoites, errBoites = h.Boxes.Refused(ctx, ws); errBoites != nil {
			rate("boîtes à reconnecter", errBoites)
		}
	}
	if errAttente == nil && errBoites == nil {
		// Rendue même à 0 (le Hub ne l'affiche pas) : sans elle, il montrerait la ligne du CRM alors que tout est traité.
		a := []Ligne{{"Réponses de prospects à traiter", nAttente, "/workspace/" + ws + "/inbox?nature=reponses&etat=a_traiter", "reponses"}}
		if nBoites > 0 {
			a = append(a, Ligne{"Boîtes mail à reconnecter", nBoites, "/workspace/" + ws + "/sending-profiles", ""})
		}
		out.AFaire = &a
	}
	return out
}

// nom : « Marie Dupont » d'un expéditeur « Marie Dupont <marie@x.fr> », sinon l'adresse du contact (le Hub retire tout chevron).
func nom(m mailbox.Summary) string {
	if i := strings.IndexByte(m.From, '<'); i > 0 {
		if n := strings.Trim(m.From[:i], ` "'`); n != "" {
			return n
		}
	}
	return m.ContactEmail
}

type boxes struct{ repo domain.WorkspaceRepository }

// Refused : la ligne de refus disparaît dès que la boîte est relue (V106), mais pas quand on supprime la boîte : seules celles de l'espace comptent.
func (b boxes) Refused(ctx context.Context, ws string) (int, error) {
	w, err := b.repo.GetByID(ctx, ws)
	if err != nil {
		return 0, err
	}
	ids := make([]string, 0, len(w.Integrations))
	for _, i := range w.Integrations {
		ids = append(ids, i.ID)
	}
	db, err := b.repo.GetConnection(ctx, ws)
	if err != nil {
		return 0, err
	}
	return refused(ctx, db, ids)
}

func refused(ctx context.Context, db *sql.DB, ids []string) (n int, err error) {
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_box_refusal WHERE integration_id = ANY($1)`, pq.Array(ids)).Scan(&n)
	return n, err
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
