package apercu

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailboxtest"
	"github.com/Notifuse/notifuse/pkg/logger"
)

type auth struct {
	perms domain.UserPermissions
	err   error
}

func (a auth) AuthenticateUserForWorkspace(ctx context.Context, ws string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	return ctx, &domain.User{}, &domain.UserWorkspace{WorkspaceID: ws, Role: "member", Permissions: a.perms}, a.err
}

var (
	lecteur  = domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}}
	regleur  = domain.UserPermissions{domain.PermissionResourceMessageHistory: {Read: true}, domain.PermissionResourceWorkspace: {Read: true, Write: true}}
	sansMail = domain.UserPermissions{domain.PermissionResourceContacts: {Read: true}}
)

// mail : rend n selon le filtre ; panne = ce qui échoue.
type mail struct {
	attente, recues, envoyes int
	panne                    string
	filtres                  []mailbox.Filter
}

func (m *mail) Count(_ context.Context, _ string, f mailbox.Filter) (int, error) {
	m.filtres = append(m.filtres, f)
	quoi, n := "recues", m.recues
	if f.Handled != nil {
		quoi, n = "attente", m.attente
	} else if f.Direction == mailbox.DirectionOut {
		quoi, n = "envoyes", m.envoyes
	}
	if strings.Contains(m.panne, quoi) {
		return 0, errors.New("base muette")
	}
	return n, nil
}

func (m *mail) List(_ context.Context, _ string, f mailbox.Filter) ([]mailbox.Summary, string, error) {
	return []mailbox.Summary{{ContactEmail: "a@x.test", Subject: "Votre offre"}, {From: `"Marie Dupont" <m@x.test>`, ContactEmail: "m@x.test", Subject: "Re"}}, "", nil
}

type refus struct {
	n   int
	err error
}

func (r refus) Refused(context.Context, string) (int, error) { return r.n, r.err }

func jouer(t *testing.T, a auth, m *mail, b Boxes) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	(&Handler{Auth: a, Mail: m, Boxes: b, Log: logger.NewLogger()}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/veridian/espace.apercu?workspace_id=ws1", nil))
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return rec.Code, out
}

func TestApercu_CeQuiAttendUnGeste(t *testing.T) {
	st, out := jouer(t, auth{perms: regleur}, &mail{attente: 3, recues: 9, envoyes: 120}, refus{n: 1})
	require.Equal(t, 200, st)
	assert.Equal(t, []any{
		map[string]any{"libelle": "Réponses de prospects à traiter", "nombre": 3.0, "chemin": "/workspace/ws1/inbox?nature=reponses&etat=a_traiter", "genre": "reponses"},
		map[string]any{"libelle": "Boîtes mail à reconnecter", "nombre": 1.0, "chemin": "/workspace/ws1/sending-profiles"},
	}, out["a_faire"])
	assert.Len(t, out["indicateurs"], 3)
	assert.Equal(t, []any{map[string]any{"titre": "a@x.test", "detail": "Votre offre"}, map[string]any{"titre": "Marie Dupont", "detail": "Re"}}, out["elements"])
	assert.NotContains(t, out, "vide")
}

// « Rien à faire » et « je ne sais pas » ne se confondent jamais, et aucun calcul raté ne devient 0.
func TestApercu_RienAFaireNEstPasJeNeSaisPas(t *testing.T) {
	_, out := jouer(t, auth{perms: regleur}, &mail{}, refus{})
	assert.Equal(t, []any{map[string]any{"libelle": "Réponses de prospects à traiter", "nombre": 0.0, "chemin": "/workspace/ws1/inbox?nature=reponses&etat=a_traiter", "genre": "reponses"}},
		out["a_faire"], "calculé, rien en attente : la ligne reste, à 0, pour que le Hub écarte celle du CRM")
	assert.NotEmpty(t, out["vide"])

	for nom, c := range map[string]struct {
		m     *mail
		b     Boxes
		reste int
	}{
		"réponses":      {&mail{panne: "attente", recues: 2, envoyes: 4}, refus{n: 1}, 2},
		"boîtes":        {&mail{attente: 3, recues: 2, envoyes: 4}, refus{err: errors.New("muette")}, 3},
		"tout le mail":  {&mail{panne: "attente recues envoyes"}, refus{}, 0},
		"envois en 30j": {&mail{panne: "envoyes"}, refus{}, 2},
	} {
		_, out := jouer(t, auth{perms: regleur}, c.m, c.b)
		if nom != "envois en 30j" {
			assert.NotContains(t, out, "a_faire", nom)
		}
		assert.Len(t, out["indicateurs"], c.reste, nom+" : l'indicateur raté se retire")
		assert.NotContains(t, out, "vide", nom+" : on ne dit pas « rien » quand on ne sait pas")
	}
}

func TestApercu_DroitsDeLaPersonne(t *testing.T) {
	_, out := jouer(t, auth{perms: lecteur}, &mail{attente: 1}, refus{err: errors.New("ne doit pas être lu")})
	require.Len(t, out["a_faire"], 1, "qui ne règle pas les boîtes ne voit pas cette ligne, et son calcul n'est pas tenté")
	st, _ := jouer(t, auth{perms: sansMail}, &mail{attente: 1}, refus{})
	assert.Equal(t, 403, st)
	st, _ = jouer(t, auth{err: errors.New("pas membre")}, &mail{attente: 1}, refus{})
	assert.Equal(t, 403, st)
}

// Le nombre est celui de la liste ouverte par le lien : même filtre pour compter et pour lister, sur une vraie base.
func TestApercu_LeNombreEstCeluiDeLaListe(t *testing.T) {
	store, db := mailboxtest.NewStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	pose := func(id, set string) {
		_, err := store.InsertInbound(ctx, &mailbox.Message{ID: id, WorkspaceID: "ws1", Direction: mailbox.DirectionIn, Kind: mailbox.KindReplyHuman,
			MessageID: "<" + id + "@x.test>", ThreadID: id, ContactEmail: id + "@x.test", From: id + "@x.test", Subject: "Re", OccurredAt: now})
		require.NoError(t, err)
		if set != "" {
			_, err = db.Exec(`UPDATE veridian_mail_message SET `+set+` WHERE id = $1`, id)
			require.NoError(t, err)
		}
	}
	pose("attend", "")
	pose("chaud", "interest_label = 'rdv'")
	pose("traitee", "handled_at = now()")
	pose("refus", "interest_label = 'pas_interesse'")
	pose("absence", "interest_label = 'auto_reponse'")
	pose("copie", "duplicate_of = 'attend'")
	pose("fournisseur", "prospect = false")
	f := reponses()
	non := false
	f.Handled = &non
	n, err := store.Count(ctx, "ws1", f)
	require.NoError(t, err)
	l, _, err := store.List(ctx, "ws1", f)
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Len(t, l, n)
}

// Le filtre Go est celui de la console : si l'un change, le nombre du Hub ne serait plus celui de l'écran.
func TestApercu_MemeFiltreQueLaConsole(t *testing.T) {
	src, err := os.ReadFile("../../../console/src/components/mail/veridian_mail_rules.ts")
	require.NoError(t, err)
	for _, attendu := range []string{"reponses: ['reply_human', 'other']", "REFUS_LABEL = 'pas_interesse'", "AUTO_LABEL = 'auto_reponse'", "DEFAULT_VUE: VueFilter = 'reponses'",
		"if (vue === 'reponses' && !refus) excludeLabels.push(REFUS_LABEL)", "if (vue === 'reponses' && !auto) excludeLabels.push(AUTO_LABEL)"} {
		assert.Contains(t, string(src), attendu)
	}
}
