package classifieur

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Le client parle au service réel par HTTP (httptest) : statut, jeton, ordre des résultats.

func TestClient_LotEtJetonEtOrdre(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/classify" || r.Header.Get("Authorization") != "Bearer tok-test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Items []Item `json:"items"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if len(body.Items) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Réponse dans l'ordre inverse : le client doit rendre l'ordre de la requête.
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "m-test", "items": []map[string]any{
			{"id": "b", "label": "rdv", "score": 95.0, "auto": false, "probs": map[string]float64{"rdv": 1}},
			{"id": "a", "label": "auto_reponse", "score": nil, "auto": true, "probs": map[string]float64{"auto_reponse": 1}},
		}})
	}))
	defer srv.Close()
	c, ok := NewClient(srv.URL, "tok-test")
	if !ok {
		t.Fatal("client non créé")
	}
	res, err := c.Classify(context.Background(), []Item{{ID: "a", Text: "absent"}, {ID: "b", Text: "rdv"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].ID != "a" || res[1].ID != "b" {
		t.Fatalf("ordre de la requête non rendu : %+v", res)
	}
	if res[0].Score != nil || !res[0].Auto || res[1].Score == nil || *res[1].Score != 95 || res[1].Model != "m-test" {
		t.Fatalf("champs mal lus : %+v", res)
	}
}

func TestClient_StatutsSansMelange(t *testing.T) {
	cases := []struct {
		status  int
		want    error
		notWant error
		code    int
	}{
		{http.StatusServiceUnavailable, ErrMuet, ErrConfig, 0},
		{http.StatusInternalServerError, ErrMuet, ErrRefus, 0},
		{http.StatusTooManyRequests, ErrMuet, ErrRefus, 0},
		{http.StatusUnauthorized, ErrConfig, ErrRefus, 401},
		{http.StatusForbidden, ErrConfig, ErrRefus, 403},
		{http.StatusNotFound, ErrConfig, ErrRefus, 404},
		{http.StatusBadRequest, ErrRefus, ErrConfig, 400},
		{http.StatusRequestEntityTooLarge, ErrRefus, ErrMuet, 413},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) }))
		c, _ := NewClient(srv.URL, "t")
		_, err := c.Classify(context.Background(), []Item{{ID: "x", Text: "y"}})
		srv.Close()
		if !errors.Is(err, tc.want) {
			t.Errorf("HTTP %d : attendu %v, reçu %v", tc.status, tc.want, err)
		}
		if tc.notWant != nil && errors.Is(err, tc.notWant) {
			t.Errorf("HTTP %d : ne doit pas être %v", tc.status, tc.notWant)
		}
		if StatusOf(err) != tc.code {
			t.Errorf("HTTP %d : code %d attendu, reçu %d", tc.status, tc.code, StatusOf(err))
		}
	}
}

func TestClient_ItemAbsentEstUnePanne(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "m", "items": []any{}})
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "t")
	if _, err := c.Classify(context.Background(), []Item{{ID: "x", Text: "y"}}); !errors.Is(err, ErrMuet) {
		t.Fatalf("item absent de la réponse : attendu ErrMuet, reçu %v", err)
	}
}

func TestClient_LotTropGrandRefuse(t *testing.T) {
	c, _ := NewClient("http://127.0.0.1:1", "t")
	items := make([]Item, MaxBatch+1)
	if _, err := c.Classify(context.Background(), items); !errors.Is(err, ErrRefus) || StatusOf(err) != 413 {
		t.Fatalf("lot de %d : attendu refus 413, reçu %v", len(items), err)
	}
}

func TestClient_VideEteint(t *testing.T) {
	if _, ok := NewClient("  ", "t"); ok {
		t.Fatal("URL vide : le service doit être éteint")
	}
}

func TestBreaker_BackoffEtReprise(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	b := &Breaker{Seuil: 3, Base: 30 * time.Second, Max: 4 * time.Minute, Now: func() time.Time { return now }}
	if d := b.Echec(); d != 0 {
		t.Fatalf("échec 1 : fermé attendu, pause %v", d)
	}
	if d := b.Echec(); d != 0 {
		t.Fatalf("échec 2 : fermé attendu, pause %v", d)
	}
	if d := b.Echec(); d != 30*time.Second {
		t.Fatalf("échec 3 : pause de base attendue, reçu %v", d)
	}
	if open, _ := b.Ouvert(); !open {
		t.Fatal("disjoncteur ouvert attendu")
	}
	if d := b.Echec(); d != time.Minute {
		t.Fatalf("échec 4 : pause doublée attendue, reçu %v", d)
	}
	for i := 0; i < 5; i++ {
		b.Echec()
	}
	if d := b.Echec(); d != 4*time.Minute {
		t.Fatalf("pause plafonnée à Max attendue, reçu %v", d)
	}
	now = now.Add(5 * time.Minute)
	if open, _ := b.Ouvert(); open {
		t.Fatal("après la pause, le disjoncteur doit laisser passer")
	}
	b.Succes()
	if d := b.Echec(); d != 0 {
		t.Fatalf("après succès, le compteur repart de zéro : pause %v", d)
	}
}
