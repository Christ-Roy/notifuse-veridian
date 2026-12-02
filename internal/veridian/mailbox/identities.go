package mailbox

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// IdentityProvider rend les adresses d'envoi de tous les espaces (fiche 105, lot a). Une adresse d'envoi est une adresse
// « Senders » d'une intégration e-mail : chaque profil d'envoi en a une. Un mail adressé à l'une d'elles répond à un
// de nos envois, même quand l'envoi a été fait depuis un autre espace.
type IdentityProvider interface {
	Identities(ctx context.Context) ([]string, error)
}

// IdentitiesOf rend les adresses d'envoi des intégrations e-mail de ces espaces, en minuscules, sans doublon, triées.
// Fonction pure : aucun espace en dur, une nouvelle identité est reconnue dès qu'un espace la déclare.
func IdentitiesOf(spaces []*domain.Workspace) []string {
	seen := map[string]bool{}
	var out []string
	for _, w := range spaces {
		if w == nil {
			continue
		}
		for _, in := range w.Integrations {
			if in.Type != domain.IntegrationTypeEmail {
				continue
			}
			for _, s := range in.EmailProvider.Senders {
				a := strings.ToLower(strings.TrimSpace(s.Email))
				if a == "" || seen[a] {
					continue
				}
				seen[a] = true
				out = append(out, a)
			}
		}
	}
	sort.Strings(out)
	return out
}

// IdentityRegistry : cache des identités, construit depuis la liste de tous les espaces et rafraîchi à expiration
// (ttl), ou tout de suite après Invalidate (modification d'un profil d'envoi).
type IdentityRegistry struct {
	list   func(ctx context.Context) ([]*domain.Workspace, error)
	ttl    time.Duration
	mu     sync.Mutex
	loaded time.Time
	addrs  []string
}

// NewIdentityRegistry : list rend tous les espaces (dépôt des espaces).
func NewIdentityRegistry(list func(ctx context.Context) ([]*domain.Workspace, error), ttl time.Duration) *IdentityRegistry {
	return &IdentityRegistry{list: list, ttl: ttl}
}

// Identities rend les adresses connues. En cas d'échec de lecture, la dernière liste bonne reste en service : une panne
// de la liste des espaces ne fait pas tomber la reconnaissance des réponses.
func (r *IdentityRegistry) Identities(ctx context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.loaded.IsZero() && time.Since(r.loaded) < r.ttl {
		return r.addrs, nil
	}
	spaces, err := r.list(ctx)
	if err != nil {
		return r.addrs, err
	}
	r.addrs = IdentitiesOf(spaces)
	r.loaded = time.Now()
	return r.addrs, nil
}

// Invalidate force la relecture au prochain appel (profil d'envoi modifié).
func (r *IdentityRegistry) Invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loaded = time.Time{}
}

// SetIdentities branche la source des identités d'envoi (nil : aucune identité reconnue).
func (s *Store) SetIdentities(p IdentityProvider) { s.identities = p }

// identityAddrs rend les identités d'envoi connues, vide sans source ou en cas d'erreur (le reste de la règle tient).
func (s *Store) identityAddrs(ctx context.Context) []string {
	if s.identities == nil {
		return nil
	}
	addrs, err := s.identities.Identities(ctx)
	if err != nil {
		return addrs
	}
	return addrs
}
