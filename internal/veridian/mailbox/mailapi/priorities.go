package mailapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
)

// Intérêt des réponses (fiche 104) : filtres de mail.messages.list (sort=interest, interest_min, label) et la route
// mail.priorities, réponse stable pour le CRM. Lecture seule : rien ici n'écrit d'intérêt (c'est le worker).

// parseInterest lit sort, interest_min et label de la requête. Une valeur invalide = 400.
func parseInterest(p params, lp *ListParams) error {
	lp.Sort = p.str("sort")
	if lp.Sort != "" && lp.Sort != "interest" {
		return invalid("tri inconnu %q (interest)", lp.Sort)
	}
	if v := strings.TrimSpace(p.str("interest_min")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 || f > 100 {
			return invalid("interest_min doit être un nombre entre 0 et 100")
		}
		lp.InterestMin = &f
	}
	for _, l := range p.list("label") {
		if !ValidInterestLabel(l) {
			return invalid("label inconnu %q (achat, rdv, devis, info, redirection, plus_tard, neutre, pas_interesse, auto_reponse)", l)
		}
		lp.Labels = append(lp.Labels, l)
	}
	for _, l := range p.list("exclude_label") {
		if !ValidInterestLabel(l) {
			return invalid("exclude_label inconnu %q", l)
		}
		lp.ExcludeLabels = append(lp.ExcludeLabels, l)
	}
	return nil
}

// ValidInterestLabel dit si l est une classe de la taxonomie v3 (contrat CONTRAT-SERVICE.md).
func ValidInterestLabel(l string) bool {
	switch l {
	case "achat", "rdv", "devis", "info", "redirection", "plus_tard", "neutre", "pas_interesse", "auto_reponse":
		return true
	}
	return false
}

// PriorityView : une ligne de mail.priorities. label absent = pas encore classée ; score null pour une auto-réponse.
type PriorityView struct {
	ID           string   `json:"id"`
	ThreadID     string   `json:"thread_id"`
	ProfileID    string   `json:"profile_id,omitempty"`
	ContactEmail string   `json:"contact_email"`
	From         string   `json:"from"`
	Subject      string   `json:"subject"`
	Extrait      string   `json:"extrait"`
	OccurredAt   string   `json:"occurred_at"`
	Label        string   `json:"label,omitempty"`
	Score        *float64 `json:"score"`
	Auto         bool     `json:"auto"`
	Model        string   `json:"model,omitempty"`
	Lien         string   `json:"lien"`

	// Origine : notre message d'origine (fiche 105).
	Origine *mailbox.Origine `json:"origine,omitempty"`
}

// Priorities : mail.priorities. Lecture seule, droit de lecture de la messagerie.
func (s *Service) Priorities(ctx context.Context, ws string, p mailbox.PriorityFilter) ([]mailbox.Priority, string, error) {
	ctx, _, err := s.read(ctx, ws)
	if err != nil {
		return nil, "", err
	}
	if p.Limit < 0 || p.Limit > 200 {
		return nil, "", invalid("limit entre 1 et 200")
	}
	return s.Store.Priorities(ctx, ws, p)
}

func (h *Handler) priorities(w http.ResponseWriter, r *http.Request) {
	p, err := readParams(r, maxBody)
	if err != nil {
		h.fail(w, err)
		return
	}
	ws := p.str("workspace_id")
	pf := mailbox.PriorityFilter{MailboxID: p.str("mailbox"), Cursor: p.str("cursor")}
	if pf.Since, err = p.timePtr("since"); err != nil {
		h.fail(w, err)
		return
	}
	if pf.Until, err = p.timePtr("until"); err != nil {
		h.fail(w, err)
		return
	}
	if pf.Limit, err = p.intVal("limit"); err != nil {
		h.fail(w, err)
		return
	}
	items, next, err := h.Svc.Priorities(r.Context(), ws, pf)
	if err != nil {
		h.fail(w, err)
		return
	}
	out := make([]PriorityView, 0, len(items))
	for _, it := range items {
		out = append(out, PriorityView{
			ID: it.ID, ThreadID: it.ThreadID, ProfileID: it.ProfileID, ContactEmail: it.ContactEmail, From: it.From,
			Subject: it.Subject, Extrait: it.Preview, OccurredAt: it.OccurredAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
			Label: it.Label, Score: it.Score, Auto: false, Model: it.Model,
			Lien: fmt.Sprintf("/inbox?message=%s&onglet=conversation", it.ID), Origine: it.Origine,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"priorities": out, "next_cursor": next})
}
