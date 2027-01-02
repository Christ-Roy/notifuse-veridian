package mailbox

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// espace : un espace dont l'intégration e-mail « int-<id> » est un profil COMMERCIAL (usage commercial) et porte ces adresses.
func espace(id string, adresses ...string) *domain.Workspace {
	var senders []domain.EmailSender
	for _, a := range adresses {
		senders = append(senders, domain.EmailSender{Email: a})
	}
	return &domain.Workspace{ID: id,
		Settings: domain.WorkspaceSettings{VeridianMarketingEmailProviderIDs: []string{"int-" + id}},
		Integrations: domain.Integrations{{
			ID: "int-" + id, Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Senders: senders},
		}}}
}

// Seuls les profils COMMERCIAUX forment le registre : un profil logistique ou transactionnel n'est jamais une identité de
// campagne (fiche 105, 02/12 : « Logistique ASD » classait les commandes fournisseurs en « réponse à une campagne »).
func TestIdentityOwnersOf_ProfilCommercialSeulement(t *testing.T) {
	w := &domain.Workspace{ID: "animalsd",
		Settings: domain.WorkspaceSettings{VeridianMarketingEmailProviderIDs: []string{"int-commercial"}},
		Integrations: domain.Integrations{
			{ID: "int-commercial", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Senders: []domain.EmailSender{{Email: "commerciale@boutique-essai.example"}}}},
			{ID: "int-logistique", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Senders: []domain.EmailSender{{Email: "logistique@boutique-essai.example"}}}},
		}}
	got := IdentityOwnersOf([]*domain.Workspace{w})
	if _, ok := got["commerciale@boutique-essai.example"]; !ok {
		t.Errorf("l'adresse du profil commercial doit être une identité : %v", got)
	}
	if _, ok := got["logistique@boutique-essai.example"]; ok {
		t.Errorf("l'adresse d'un profil non commercial ne doit pas être une identité : %v", got)
	}
}

// Les identités viennent de tous les espaces, dédupliquées, en minuscules ; une intégration non e-mail est ignorée.
func TestIdentitiesOf_TousLesEspaces(t *testing.T) {
	got := IdentitiesOf([]*domain.Workspace{
		espace("a", "Jean-Claude.Benard@messagerie-nord-776.fr"),
		espace("b", "relance@autre-espace.fr", "jean-claude.benard@messagerie-nord-776.fr"),
		nil,
		{ID: "c", Integrations: domain.Integrations{{Type: domain.IntegrationTypeSupabase}}},
	})
	want := []string{"jean-claude.benard@messagerie-nord-776.fr", "relance@autre-espace.fr"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("identités %v, attendu %v", got, want)
	}
}

// Le cache relit la liste à expiration et après Invalidate ; une panne de lecture garde la dernière liste bonne.
func TestIdentityRegistry_CacheEtPanne(t *testing.T) {
	calls := 0
	espaces := []*domain.Workspace{espace("a", "un@x.fr")}
	var err error
	r := NewIdentityRegistry(func(context.Context) ([]*domain.Workspace, error) { calls++; return espaces, err }, time.Hour)
	ctx := context.Background()
	if got, _ := r.Identities(ctx); !reflect.DeepEqual(got, []string{"un@x.fr"}) || calls != 1 {
		t.Fatalf("premier appel : %v (lectures %d)", got, calls)
	}
	espaces = append(espaces, espace("b", "deux@y.fr"))
	if got, _ := r.Identities(ctx); len(got) != 1 || calls != 1 {
		t.Fatalf("dans le TTL, pas de relecture : %v (lectures %d)", got, calls)
	}
	r.Invalidate()
	if got, _ := r.Identities(ctx); len(got) != 2 || calls != 2 {
		t.Fatalf("après Invalidate, relecture : %v (lectures %d)", got, calls)
	}
	err = errors.New("panne")
	r.Invalidate()
	if got, gerr := r.Identities(ctx); gerr == nil || len(got) != 2 {
		t.Fatalf("panne : garder la dernière liste bonne, obtenu %v %v", got, gerr)
	}
}
