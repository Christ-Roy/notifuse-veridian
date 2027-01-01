package actions

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// maxDetach : SIREN par appel.
const maxDetach = 1000

var sirenRe = regexp.MustCompile(`^[0-9]{9}$`)

// buildDetach : « Mettre à jour la liste » (fiche 126). L'app est celle du jeton, jamais celle du corps : elle ne retire que ce qu'elle a mis.
func buildDetach(ws, app string, raw []byte) (*call, error) {
	var req struct {
		ListID string   `json:"list_id"`
		Sirens []string `json:"sirens"`
		// ViderAutorise : l'utilisateur a confirmé que la liste peut rester vide.
		ViderAutorise bool `json:"vider_autorise"`
		DryRun        bool `json:"dry_run"`
	}
	if err := strict(raw, &req); err != nil {
		return nil, err
	}
	if !listID.MatchString(req.ListID) {
		return nil, errors.New("list_id : 1 à 32 lettres ou chiffres")
	}
	if len(req.Sirens) == 0 || len(req.Sirens) > maxDetach {
		return nil, fmt.Errorf("1 à %d SIREN par appel", maxDetach)
	}
	for _, s := range req.Sirens {
		if !sirenRe.MatchString(s) {
			return nil, errors.New("sirens : 9 chiffres chacun")
		}
	}
	body, err := json.Marshal(map[string]any{"workspace_id": ws, "list_id": req.ListID, "app": strings.TrimPrefix(app, "app:"), "references": req.Sirens,
		"allow_empty": req.ViderAutorise, "dry_run": req.DryRun})
	if err != nil {
		return nil, err
	}
	return &call{readOnly: req.DryRun, run: func(do request, _ gesture) (int, []byte, error) {
		status, out, err := do(http.MethodPost, "/api/veridian/reservoir.detach", nil, body)
		if err != nil || status != http.StatusOK {
			return status, out, err
		}
		var r struct {
			DryRun  bool           `json:"dry_run"`
			Removed []string       `json:"removed"`
			Kept    map[string]int `json:"kept"`
			Details []struct {
				Reference string `json:"reference"`
				Motif     string `json:"motif"`
			} `json:"details"`
		}
		if json.Unmarshal(out, &r) != nil || r.Removed == nil || r.DryRun != req.DryRun {
			return 0, nil, errors.New("reservoir.detach : réponse illisible")
		}
		details := []map[string]string{}
		for _, d := range r.Details {
			details = append(details, map[string]string{"siren": d.Reference, "motif": d.Motif})
		}
		b, err := json.Marshal(map[string]any{"dry_run": r.DryRun, "recus": len(req.Sirens), "retires": r.Removed, "gardes": r.Kept, "details": details})
		return http.StatusOK, b, err
	}}, nil
}
