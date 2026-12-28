package boxpassword

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/crypto"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// memory : Trials en mémoire, avec les règles de Store (éprouvées sur PostgreSQL dans trials_pg_test.go).
type memory struct {
	rows map[string]string // boîte|empreinte -> issue
	prev map[string]string
	at   map[string]time.Time
	now  func() time.Time
	err  error
}

func (m *memory) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *memory) set(k, outcome string) {
	if m.rows == nil {
		m.rows, m.prev, m.at = map[string]string{}, map[string]string{}, map[string]time.Time{}
	}
	m.rows[k], m.at[k] = outcome, m.clock()
}

func (m *memory) Claim(_ context.Context, _, boxID, fp string) (bool, error) {
	if m.err != nil {
		return false, m.err
	}
	k := boxID + "|" + fp
	switch o := m.rows[k]; {
	case o == outcomeRefused, (o == outcomeUnclear || o == "trying") && m.clock().Sub(m.at[k]) < unclearRetry:
		return false, nil
	}
	m.set(k, "trying")
	return true, nil
}

func (m *memory) Record(ctx context.Context, _, boxID, fp, outcome, previous string) error {
	if m.err != nil {
		return m.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.set(boxID+"|"+fp, outcome)
	if previous != "" {
		m.prev[boxID+"|"+fp] = previous
	}
	return nil
}

func autoBench(d *server, change func(w *domain.Workspace)) (*Handler, *spaces, *time.Time) {
	at := time.Date(2026, 12, 28, 20, 0, 0, 0, time.UTC)
	s := &spaces{w: space()}
	s.w.Integrations[1].IMAPSettings.UseTLS = true
	if change != nil {
		change(s.w)
	}
	clock := func() time.Time { return at }
	return &Handler{Workspaces: s, Dialer: d, Log: logger.NewLogger(), Now: clock, Trials: &memory{now: clock}, Secret: "cle-de-test"}, s, &at
}

func box(s *spaces) *domain.IMAPSettings { return s.w.GetIntegrationByID("boite").IMAPSettings }

// Le cas du 14/11 : le client a changé le mot de passe d'envoi seul. La relève suivante répare, sans personne.
func TestOnRefused_RepareSeul(t *testing.T) {
	d := &server{accepts: "neuf"}
	h, s, at := autoBench(d, nil)
	h.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 1)
	require.Equal(t, "neuf", box(s).Password)
	require.Equal(t, at.UTC(), box(s).VeridianReadWithSendingSince.UTC(), "le client doit pouvoir le lire")
	require.Equal(t, *at, s.w.GetIntegrationByID("boite").UpdatedAt)
	require.Equal(t, "neuf", s.w.GetIntegrationByID("envoi").EmailProvider.SMTP.Password, "l'envoi ne change pas")

	h.OnRefused(context.Background(), "ws", "boite") // les deux mots de passe sont maintenant les mêmes
	require.Len(t, d.tried, 1)
	require.Equal(t, 1, s.saved)
}

// Une boîte refusée des deux côtés : la relève repasse toutes les deux minutes, l'app redémarre, les jours passent. Un seul essai.
func TestOnRefused_RefuseAussi_UnSeulEssaiParMotDePasse(t *testing.T) {
	d := &server{accepts: "autre"}
	h, s, at := autoBench(d, nil)
	for i := 0; i < 5; i++ {
		h.OnRefused(context.Background(), "ws", "boite")
		*at = at.Add(2 * time.Minute)
	}
	restarted := &Handler{Workspaces: s, Dialer: d, Log: h.Log, Now: h.Now, Trials: h.Trials, Secret: h.Secret}
	*at = at.Add(7 * 24 * time.Hour)
	restarted.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 1, "Google bloque un compte trop souvent refusé")
	require.Equal(t, "ancien", box(s).Password)
	require.Zero(t, s.saved)

	s.w.Integrations[0].EmailProvider.SMTP.Password = "autre" // le client en saisit un nouveau à l'envoi : pas d'attente
	restarted.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 2)
	require.Equal(t, "autre", box(s).Password)
}

// Accepté, puis le client saisit un mauvais mot de passe de lecture : le bon revient, un succès ne condamne pas la suite.
func TestOnRefused_RepareEncoreApresUnSucces(t *testing.T) {
	d := &server{accepts: "neuf"}
	h, s, _ := autoBench(d, nil)
	h.OnRefused(context.Background(), "ws", "boite")
	s.w.Integrations[1].IMAPSettings.Password = "faute de frappe"
	h.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 2)
	require.Equal(t, "neuf", box(s).Password)
}

// L'ancienne valeur est gardée, chiffrée, AVANT d'être remplacée ; si elle ne peut pas l'être, rien ne change.
func TestApply_GardeLAncienneValeur(t *testing.T) {
	h, s, _ := autoBench(&server{accepts: "neuf"}, nil)
	h.OnRefused(context.Background(), "ws", "boite")
	m := h.Trials.(*memory)
	require.Len(t, m.prev, 1)
	for k, kept := range m.prev {
		require.NotContains(t, k+kept, "ancien")
		require.NotContains(t, k, "neuf")
		clear, err := crypto.DecryptFromHexString(kept, h.Secret)
		require.NoError(t, err)
		require.Equal(t, "ancien", clear)
	}
	require.Equal(t, 1, s.saved)

	h, s, _ = autoBench(&server{accepts: "neuf"}, nil)
	h.Trials = &memory{err: errors.New("base injoignable")}
	require.Error(t, h.Repair(context.Background(), "ws", "boite"))
	h.OnRefused(context.Background(), "ws", "boite")
	require.Zero(t, s.saved)
	require.Equal(t, "ancien", box(s).Password)
}

// Refusé après un clic : la relève ne le rejoue pas seule.
func TestRepair_UnRefusAuClicVautPourLaSuite(t *testing.T) {
	d := &server{accepts: "autre"}
	h, _, _ := autoBench(d, nil)
	require.Error(t, h.Repair(context.Background(), "ws", "boite"))
	h.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 1)
}

func TestOnRefused_ServeurMuet_RessayeViteEtFinitParReparer(t *testing.T) {
	d := &server{accepts: "neuf", err: errors.New("connexion IMAP imap.gmail.com:993: i/o timeout")}
	h, s, at := autoBench(d, nil)
	h.OnRefused(context.Background(), "ws", "boite")
	*at = at.Add(9 * time.Minute)
	h.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 1)
	d.err = nil
	*at = at.Add(time.Minute)
	h.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 2)
	require.Equal(t, "neuf", box(s).Password)
}

// Un membre qui saisit l'hôte d'une boîte ne doit jamais recevoir le mot de passe d'envoi : rien ne part, pas même un essai.
func TestOnRefused_JamaisVersUnServeurNonSur(t *testing.T) {
	d := &server{accepts: "neuf"}
	h, s, _ := autoBench(d, func(w *domain.Workspace) {
		w.Integrations[0].EmailProvider.SMTP.Host = "smtp.mail.ovh.net"
		w.Integrations[1].IMAPSettings.Host = "vps-1234.ovh.net"
	})
	h.OnRefused(context.Background(), "ws", "boite")
	require.Empty(t, d.tried)
	require.Zero(t, s.saved)
}

func TestOnRefused_SansJumeauOuEspaceIllisible(t *testing.T) {
	d := &server{accepts: "neuf"}
	h, s, _ := autoBench(d, func(w *domain.Workspace) { w.Integrations[1].IMAPSettings.Username = "autre@gmail.com" })
	h.OnRefused(context.Background(), "ws", "boite")
	h.OnRefused(context.Background(), "ws", "inconnue")
	h.Workspaces = unreadable{}
	h.OnRefused(context.Background(), "ws", "boite")
	require.Empty(t, d.tried)
	require.Zero(t, s.saved)
}

type unreadable struct{ *spaces }

func (unreadable) GetByID(context.Context, string) (*domain.Workspace, error) {
	return nil, errors.New("base injoignable")
}

// Un clic n'est pas une réparation automatique : la page n'a rien à annoncer.
func TestRepair_LeClicNeSeDitPasAutomatique(t *testing.T) {
	h, s, _ := autoBench(&server{accepts: "neuf"}, nil)
	require.NoError(t, h.Repair(context.Background(), "ws", "boite"))
	require.Equal(t, "neuf", box(s).Password)
	require.Nil(t, box(s).VeridianReadWithSendingSince)
}

// Le serveur refuse alors que la relève n'a plus de temps : le refus est retenu quand même.
func TestOnRefused_RefusRetenuMemeHorsDelai(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	d := &server{accepts: "autre", onDial: cancel}
	h, _, at := autoBench(d, nil)
	h.OnRefused(ctx, "ws", "boite")
	*at = at.Add(time.Hour)
	h.OnRefused(context.Background(), "ws", "boite")
	require.Len(t, d.tried, 1)
}
