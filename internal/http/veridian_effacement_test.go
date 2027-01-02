package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/effacement"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type effaceurFactice struct {
	domain.VeridianService
	err     error
	appels  []string
	signaux []effacement.Signal
}

func (f *effaceurFactice) EffacerEspace(_ context.Context, ws string, s effacement.Signal) error {
	f.appels, f.signaux = append(f.appels, "efface "+ws), append(f.signaux, s)
	return f.err
}
func (f *effaceurFactice) SupprimerDiffere(_ context.Context, ws string, s effacement.Signal) (*domain.SoftDeleteResponse, error) {
	f.appels, f.signaux = append(f.appels, "marque "+ws), append(f.signaux, s)
	return &domain.SoftDeleteResponse{TenantID: ws, DeletedAt: time.Unix(0, 0), PurgeEligibleAt: time.Unix(1, 0)}, f.err
}
func (f *effaceurFactice) SoftDelete(_ context.Context, in domain.SoftDeleteInput) (*domain.SoftDeleteResponse, error) {
	f.appels = append(f.appels, "avant "+in.TenantID)
	return &domain.SoftDeleteResponse{TenantID: in.TenantID}, nil
}

// Le contrat vu du Hub (§5.8.7) : `deleted: true` pour ce qui est fait, et seulement alors ; une date de garde pour le récupérable, jamais pour l'immédiat.
func TestSignalEffacement(t *testing.T) {
	const efface, differe = `{"cause":"compte_efface","effacement":"immediat","hub_user_id":"h"}`, `{"cause":"espace_supprime","effacement":"differe","hub_user_id":null}`
	for _, c := range []struct {
		nom, corps string
		err        error
		code       int
		appel      string
		erreur     string
		deleted    any
		garde      bool
	}{
		{"corps vide : comme avant", "", nil, 200, "avant ws", "", nil, true},
		{"immédiat fait", efface, nil, 200, "efface ws", "", true, false},
		{"récupérable", differe, nil, 200, "marque ws", "", true, true},
		{"couple inconnu", `{"cause":"espace_supprime","effacement":"immediat"}`, nil, 400, "", "cause_effacement_inconnu", nil, false},
		{"illisible", `{`, nil, 400, "", "cause_effacement_inconnu", nil, false},
		{"partagé", efface, effacement.ErrPartage, 409, "efface ws", "espace_partage", nil, false},
		{"compte réel", efface, effacement.ErrCompteReel, 409, "efface ws", "compte_reel", nil, false},
		{"protégé", efface, effacement.ErrProtege, 409, "efface ws", "espace_protege", nil, false},
		{"déjà absent", efface, effacement.ErrAbsent, 404, "efface ws", "tenant_not_found", nil, false},
		{"lignes partagées en route", efface, effacement.ErrEnCours, 202, "efface ws", "", false, false},
		{"inachevé", efface, errors.New("base encore là"), 500, "efface ws", "effacement_incomplet", nil, false},
	} {
		f := &effaceurFactice{err: c.err}
		h := &VeridianHandler{service: f, logger: logger.NewLoggerWithLevel("error")}
		r := httptest.NewRequest(http.MethodDelete, "/api/tenants/ws", strings.NewReader(c.corps))
		r.SetPathValue("id", "ws")
		w := httptest.NewRecorder()
		h.handleDelete(w, r)
		require.Equal(t, c.code, w.Code, c.nom)
		var d map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &d), c.nom)
		require.Equal(t, c.appel, strings.Join(f.appels, ","), c.nom)
		require.Equal(t, c.deleted, d["deleted"], c.nom)
		_, garde := d["purge_eligible_at"]
		require.Equal(t, c.garde, garde, c.nom)
		if c.erreur != "" {
			require.Equal(t, c.erreur, d["error"], c.nom)
		}
	}
}
