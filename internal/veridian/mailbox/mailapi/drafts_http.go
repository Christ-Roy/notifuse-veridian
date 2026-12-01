package mailapi

import (
	"net/http"
	"strings"
)

// Routes HTTP des brouillons (fiche 84) : /api/veridian/mail.drafts.*. La logique vit dans drafts.go et draftsettings.go.

func (h *Handler) draftsList(w http.ResponseWriter, r *http.Request) {
	p, err := readParams(r, maxBody)
	if err != nil {
		h.fail(w, err)
		return
	}
	out, err := h.Svc.DraftList(r.Context(), p.str("workspace_id"), p.str("profile_id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"drafts": out, "count": len(out)})
}

func (h *Handler) draftCreate(w http.ResponseWriter, r *http.Request) {
	p, err := readParams(r, maxSendBody)
	if err != nil {
		h.fail(w, err)
		return
	}
	req := DraftRequest{Workspace: p.str("workspace_id"), InReplyTo: p.str("in_reply_to_message"), ProfileID: p.str("profile_id"),
		Subject: p.str("subject"), Origin: p.str("origin")}
	if v, ok := p["text"].(string); ok {
		req.Text = v
	}
	if v, ok := p["html"].(string); ok {
		req.HTML = v
	}
	d, err := h.Svc.DraftCreate(r.Context(), req)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"draft": d})
}

func (h *Handler) draftDelete(w http.ResponseWriter, r *http.Request) {
	p, err := readParams(r, maxBody)
	if err != nil {
		h.fail(w, err)
		return
	}
	if err := h.Svc.DraftDelete(r.Context(), p.str("workspace_id"), p.str("id")); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": p.str("id")})
}

func (h *Handler) draftCandidates(w http.ResponseWriter, r *http.Request) {
	p, err := readParams(r, maxBody)
	if err != nil {
		h.fail(w, err)
		return
	}
	limit, err := p.intVal("limit")
	if err != nil {
		h.fail(w, err)
		return
	}
	out, err := h.Svc.DraftCandidates(r.Context(), p.str("workspace_id"), p.str("profile_id"), limit)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) draftSettingsGet(w http.ResponseWriter, r *http.Request) {
	p, err := readParams(r, maxBody)
	if err != nil {
		h.fail(w, err)
		return
	}
	out, err := h.Svc.SettingsGet(r.Context(), p.str("workspace_id"), p.str("profile_id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) draftSettingsSet(w http.ResponseWriter, r *http.Request) {
	p, err := readParams(r, maxBody)
	if err != nil {
		h.fail(w, err)
		return
	}
	reset, _ := p["reset"].(bool)
	var in DraftSettings
	if !reset {
		sm, ok := p["settings"].(map[string]any)
		if !ok {
			h.fail(w, invalid("settings : un objet attendu (ou reset: true pour reprendre celles de l'espace)"))
			return
		}
		in = settingsFromMap(sm)
	}
	out, err := h.Svc.SettingsSet(r.Context(), p.str("workspace_id"), p.str("profile_id"), in, reset)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// settingsFromMap lit les consignes d'un objet JSON. Un champ absent garde sa valeur par défaut ; un champ présent est validé.
func settingsFromMap(m map[string]any) DraftSettings {
	out := DefaultDraftSettings()
	str := func(k string) string { s, _ := m[k].(string); return s }
	if _, ok := m["ton"]; ok {
		out.Ton = str("ton")
	}
	if _, ok := m["longueur"]; ok {
		out.Longueur = str("longueur")
	}
	out.Offre = str("offre")
	out.Signature = str("signature")
	out.Consignes = str("consignes")
	if v, ok := m["tiret_cadratin_interdit"].(bool); ok {
		out.TiretCadratinInterdit = v
	}
	out.PhrasesInterdites = strList(m["phrases_interdites"])
	if _, ok := m["cas"]; ok {
		out.Cas = strList(m["cas"])
	}
	return out
}

func strList(v any) []string {
	out := []string{}
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
	case string:
		for _, s := range strings.Split(x, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}
