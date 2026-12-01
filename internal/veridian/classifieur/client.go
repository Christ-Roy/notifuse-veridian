// Package classifieur branche le service veridian-classifieur (contrat CONTRAT-SERVICE.md, v1) : client HTTP, disjoncteur,
// métriques et worker asynchrone de l'intérêt des réponses (fiche 104). Rien ici n'est sur le chemin de réception : un mail
// arrive sans attendre le service ; les réponses sont classées ensuite, par lots, par le worker de l'exemplaire leader.
package classifieur

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// MaxBatch : taille d'un lot (contrat : 1 à 64 items ; le worker envoie 32).
const MaxBatch = 32

// ErrMuet : le service ne répond pas, répond 5xx ou n'a pas son modèle (503). Le worker met en pause, rien n'est perdu.
var ErrMuet = errors.New("classifieur muet")

// ErrRefus : le service refuse le lot à cause de son contenu (400, 413). Toxique : le worker coupe le lot en deux jusqu'à
// l'élément seul, puis marque cet élément refusé pour que la file avance.
var ErrRefus = errors.New("classifieur refuse le contenu")

// ErrConfig : le service refuse pour une raison qui ne tient pas au message (401, 403, autre 4xx). Non toxique : on met
// l'espace en pause avec backoff, sans rien marquer.
var ErrConfig = errors.New("classifieur mal configuré")

// HTTPStatusError : code HTTP d'un refus, pour journal et marque (refus:<code>).
type HTTPStatusError struct {
	Status int
	Kind   error
}

func (e *HTTPStatusError) Error() string { return fmt.Sprintf("%v: HTTP %d", e.Kind, e.Status) }

// Unwrap rend la nature (ErrRefus, ErrConfig, ErrMuet).
func (e *HTTPStatusError) Unwrap() error { return e.Kind }

// StatusOf rend le code HTTP d'une erreur du service, 0 sinon.
func StatusOf(err error) int {
	var he *HTTPStatusError
	if errors.As(err, &he) {
		return he.Status
	}
	return 0
}

// Item : un message à classer. Le texte est le corps sans citations, tronqué par l'appelant.
type Item struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// Result : l'intérêt d'un message. Score nil pour une auto-réponse (contrat : score null).
type Result struct {
	ID    string             `json:"id"`
	Label string             `json:"label"`
	Score *float64           `json:"score"`
	Auto  bool               `json:"auto"`
	Probs map[string]float64 `json:"probs"`
	Model string             `json:"-"`
}

// Client parle à /v1/classify. Une instance par processus, sans état hormis le disjoncteur.
type Client struct {
	URL     string
	Token   string
	HTTP    *http.Client
	Timeout time.Duration // délai d'un lot (défaut 10 s)
}

// NewClient lit l'adresse et le jeton. URL vide = service éteint (ok=false).
func NewClient(url, token string) (*Client, bool) {
	url = strings.TrimRight(strings.TrimSpace(url), "/")
	if url == "" {
		return nil, false
	}
	return &Client{URL: url, Token: strings.TrimSpace(token), Timeout: 10 * time.Second}, true
}

type classifyResponse struct {
	Model string   `json:"model"`
	Items []Result `json:"items"`
}

// Classify envoie un lot (1 à MaxBatch items) et rend un résultat par item demandé, dans l'ordre de la requête.
// Un item absent de la réponse est une erreur : le worker le laisse non classé et le reprend.
func (c *Client) Classify(ctx context.Context, items []Item) ([]Result, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > MaxBatch {
		return nil, &HTTPStatusError{Status: http.StatusRequestEntityTooLarge, Kind: ErrRefus}
	}
	body, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRefus, err)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, c.URL+"/v1/classify", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRefus, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMuet, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return nil, fmt.Errorf("%w: HTTP %d", ErrMuet, resp.StatusCode)
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge:
		return nil, &HTTPStatusError{Status: resp.StatusCode, Kind: ErrRefus}
	default:
		return nil, &HTTPStatusError{Status: resp.StatusCode, Kind: ErrConfig}
	}
	var out classifyResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: réponse illisible", ErrMuet)
	}
	byID := make(map[string]Result, len(out.Items))
	for _, r := range out.Items {
		r.Model = out.Model
		byID[r.ID] = r
	}
	res := make([]Result, 0, len(items))
	for _, it := range items {
		r, ok := byID[it.ID]
		if !ok || r.Label == "" {
			return nil, fmt.Errorf("%w: item %s absent de la réponse", ErrMuet, it.ID)
		}
		res = append(res, r)
	}
	return res, nil
}

// Breaker : disjoncteur du worker. Après Seuil échecs d'affilée, il s'ouvre : rien n'est envoyé pendant une pause qui
// double à chaque échec (de Base à Max). Un succès le referme. Aucune erreur ne remonte à la réception.
type Breaker struct {
	Seuil int
	Base  time.Duration
	Max   time.Duration
	Now   func() time.Time

	mu        sync.Mutex
	fails     int
	openUntil time.Time
	pauses    int
}

func (b *Breaker) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Breaker) defaults() {
	if b.Seuil <= 0 {
		b.Seuil = 3
	}
	if b.Base <= 0 {
		b.Base = 30 * time.Second
	}
	if b.Max <= 0 {
		b.Max = 10 * time.Minute
	}
}

// Ouvert dit si le worker doit attendre ; pause renvoie la fin de la pause.
func (b *Breaker) Ouvert() (bool, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.defaults()
	if b.now().Before(b.openUntil) {
		return true, b.openUntil
	}
	return false, time.Time{}
}

// Echec compte un échec et ouvre le disjoncteur au seuil.
func (b *Breaker) Echec() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.defaults()
	b.fails++
	if b.fails < b.Seuil {
		return 0
	}
	d := b.Base
	for i := b.Seuil; i < b.fails && d < b.Max; i++ {
		d *= 2
	}
	if d > b.Max {
		d = b.Max
	}
	b.openUntil = b.now().Add(d)
	b.pauses++
	return d
}

// Succes referme le disjoncteur.
func (b *Breaker) Succes() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = 0
	b.openUntil = time.Time{}
}

// Ouvre force la pause tout de suite (garde contre une erreur de forme) et rend sa durée.
func (b *Breaker) Ouvre() time.Duration {
	for {
		if d := b.Echec(); d > 0 {
			return d
		}
	}
}

// Pauses : nombre de fois où le disjoncteur s'est ouvert (métrique).
func (b *Breaker) Pauses() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pauses
}
