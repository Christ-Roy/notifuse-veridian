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
	// Owners rend chaque adresse d'envoi (minuscules) et l'identifiant de l'espace qui la possède.
	Owners(ctx context.Context) (map[string][]string, error)
}

// IdentityOwnersOf rend, pour chaque adresse d'envoi des intégrations e-mail COMMERCIALES de ces espaces (minuscules),
// l'espace qui la possède (le premier qui la déclare). Fonction pure : aucun espace en dur ; une nouvelle identité est reconnue dès qu'un espace la déclare.
func IdentityOwnersOf(spaces []*domain.Workspace) map[string][]string {
	out := map[string][]string{}
	for _, w := range spaces {
		if w == nil {
			continue
		}
		for _, in := range w.Integrations {
			// Registre commercial seulement (fiche 105, 02/12) : une adresse de profil transactionnel ou logistique n'est
			// jamais une identité de campagne, même si elle a envoyé quelque chose.
			if in.Type != domain.IntegrationTypeEmail || w.VeridianProfileUsageOf(in.ID) != domain.VeridianProfileUsageCommercial {
				continue
			}
			for _, s := range in.EmailProvider.Senders {
				a := strings.ToLower(strings.TrimSpace(s.Email))
				if a == "" {
					continue
				}
				if !identContainsStr(out[a], w.ID) {
					out[a] = append(out[a], w.ID)
				}
			}
		}
	}
	return out
}

// IdentitiesOf rend les adresses d'envoi de ces espaces, en minuscules, triées.
func IdentitiesOf(spaces []*domain.Workspace) []string {
	return sortedKeys(IdentityOwnersOf(spaces))
}

func identContainsStr(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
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
	addrs  map[string][]string
}

// NewIdentityRegistry : list rend tous les espaces (dépôt des espaces).
func NewIdentityRegistry(list func(ctx context.Context) ([]*domain.Workspace, error), ttl time.Duration) *IdentityRegistry {
	return &IdentityRegistry{list: list, ttl: ttl}
}

// Owners rend les identités connues et leur espace propriétaire. En cas d'échec de lecture, la dernière liste bonne
// reste en service : une panne de la liste des espaces ne fait pas tomber la reconnaissance des réponses.
func (r *IdentityRegistry) Owners(ctx context.Context) (map[string][]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.loaded.IsZero() && time.Since(r.loaded) < r.ttl {
		return r.addrs, nil
	}
	spaces, err := r.list(ctx)
	if err != nil {
		return r.addrs, err
	}
	r.addrs = IdentityOwnersOf(spaces)
	r.loaded = time.Now()
	return r.addrs, nil
}

// Identities rend les adresses connues, triées.
func (r *IdentityRegistry) Identities(ctx context.Context) ([]string, error) {
	m, err := r.Owners(ctx)
	return sortedKeys(m), err
}

// Invalidate force la relecture au prochain appel (profil d'envoi modifié).
func (r *IdentityRegistry) Invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loaded = time.Time{}
}

// SetIdentities branche la source des identités d'envoi (nil : aucune identité reconnue).
func (s *Store) SetIdentities(p IdentityProvider) { s.identities = p }

// identityOwners rend les identités d'envoi connues et leur espace, vide sans source ou en cas d'erreur (le reste de la règle tient).
func (s *Store) identityOwners(ctx context.Context) map[string][]string {
	if s.identities == nil {
		return nil
	}
	m, _ := s.identities.Owners(ctx)
	return m
}

// identityAddrs rend les identités d'envoi connues, triées.
func (s *Store) identityAddrs(ctx context.Context) []string {
	return sortedKeys(s.identityOwners(ctx))
}
