package huboidc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// journal : un logger qui garde ses lignes.
type journal struct {
	logger.Logger
	champs map[string]interface{}
	lignes *[]map[string]interface{}
}

func (j journal) WithField(k string, v interface{}) logger.Logger {
	c := map[string]interface{}{k: v}
	for a, b := range j.champs {
		c[a] = b
	}
	return journal{champs: c, lignes: j.lignes}
}
func (j journal) Info(string) {}
func (j journal) Warn(msg string) {
	l := map[string]interface{}{"message": msg}
	for a, b := range j.champs {
		l[a] = b
	}
	*j.lignes = append(*j.lignes, l)
}

type comptesEnPanne struct {
	*fakeAccounts
	panne, ambigu bool
}

func (c comptesEnPanne) ByEmail(ctx context.Context, email string) (Account, error) {
	if c.panne {
		return Account{}, errors.New("pq: invalid input syntax for type uuid")
	}
	if c.ambigu {
		return Account{}, &Refusal{Reason: ReasonAmbiguous, UserIDs: []string{"u-1", "u-2"}}
	}
	return c.fakeAccounts.ByEmail(ctx, email)
}

// Chaque échec se dit à la personne, n'écrit rien, n'ouvre aucune session, et laisse UNE ligne lisible par la tâche d'alerte, sans adresse.
func TestEchecDeConnexion_DitEtTrace(t *testing.T) {
	for _, c := range []struct {
		nom, raison, espaces, page string
		statut                     int
		monter                     func(e *env)
		nonProuvee                 bool
	}{
		{"personne sans compte", ReasonNoAccount, "", "Aucun compte Mail", 403, func(*env) {}, false},
		{"adresse non prouvée", ReasonUnproven, "", "pas encore confirmée", 403, func(e *env) { e.acc.byEmail["alice@example.org"] = Account{UserID: "u-1"} }, true},
		{"compte supprimé", ReasonDeleted, "espace-de-u-1", "a été supprimé", 403, func(e *env) { e.acc.byEmail["alice@example.org"] = Account{UserID: "u-1", Closed: true} }, false},
		{"relié à une autre personne", ReasonOtherPerson, "espace-de-u-1", "un autre compte Veridian", 403, func(e *env) { e.acc.byEmail["alice@example.org"] = Account{UserID: "u-1", HubUserID: "autre"} }, false},
		{"deux comptes", ReasonAmbiguous, "espace-de-u-1+u-2", "Plusieurs comptes", 403, func(e *env) { e.hd.Accounts = comptesEnPanne{fakeAccounts: e.acc, ambigu: true} }, false},
		{"base en panne", ReasonTechnicalErr, "", "Réessayez", 500, func(e *env) { e.hd.Accounts = comptesEnPanne{fakeAccounts: e.acc, panne: true} }, false},
	} {
		t.Run(c.nom, func(t *testing.T) {
			e := newEnv(t)
			e.acc.byHub = map[string]Account{}
			var lignes []map[string]interface{}
			e.hd.Log = journal{lignes: &lignes}
			c.monter(e)
			loc, cookie := e.depart(t, "")
			claims := e.hub.idClaims(loc.Query().Get("nonce"))
			if c.nonProuvee {
				claims = withClaim(claims, "email_verified", false)
			}
			e.hub.idToken = e.hub.sign(claims)
			rec := e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}})
			require.Equal(t, c.statut, rec.Code)
			require.Contains(t, strings.ReplaceAll(rec.Body.String(), "&#39;", "'"), c.page)
			require.Equal(t, c.nonProuvee, strings.Contains(rec.Body.String(), "/dashboard\""), "le lien vers le Hub, seulement quand la personne a quelque chose à y faire")
			require.Empty(t, e.mints)
			require.Empty(t, e.acc.linked)
			require.Len(t, lignes, 1)
			require.Equal(t, EventFailed, lignes[0]["event"])
			require.Equal(t, c.raison, lignes[0]["raison"])
			require.Equal(t, c.espaces, lignes[0]["espaces"])
			require.Equal(t, testSub, lignes[0]["hub_user_id"])
			b, _ := json.Marshal(lignes)
			require.NotContains(t, string(b), "@", "jamais une adresse")
		})
	}
}

func TestConnexionReussie_NeLaisseAucuneLigneDEchec(t *testing.T) {
	e := newEnv(t)
	var lignes []map[string]interface{}
	e.hd.Log = journal{lignes: &lignes}
	loc, cookie := e.depart(t, "")
	e.hub.idToken = e.hub.sign(e.hub.idClaims(loc.Query().Get("nonce")))
	require.Equal(t, http.StatusOK, e.retour(cookie, url.Values{"code": {"bon-code"}, "state": {loc.Query().Get("state")}}).Code)
	require.Empty(t, lignes)
}

// courseAuLien : entre la recherche et l'écriture, une autre connexion a posé le lien. Provoqué à chaque fois, pas laissé au hasard.
type courseAuLien struct {
	*fakeAccounts
	gagnant string
	err     error
}

func (c courseAuLien) Link(_ context.Context, userID, _ string) error {
	c.byHub[c.gagnant] = Account{UserID: userID, Email: "alice@example.org", HubUserID: c.gagnant}
	return c.err
}

func TestResolve_UnAutreOngletAPoseLeLien(t *testing.T) {
	moi := &IDClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: testSub}, Email: "alice@example.org", EmailVerified: true}
	comptes := func(gagnant string, err error) *Handlers {
		return &Handlers{Accounts: courseAuLien{gagnant: gagnant, err: err, fakeAccounts: &fakeAccounts{byHub: map[string]Account{},
			byEmail: map[string]Account{"alice@example.org": {UserID: "u-alice", Email: "alice@example.org"}}}}}
	}
	for _, err := range []error{ErrNoAccount, errors.New("duplicate key")} {
		acc, e := comptes(testSub, err).resolve(context.Background(), moi)
		require.NoError(t, e, "la même personne, dans deux onglets : elle entre")
		require.Equal(t, "u-alice", acc.UserID)
	}
	_, e := comptes("une-autre-personne", ErrNoAccount).resolve(context.Background(), moi)
	var refus *Refusal
	require.ErrorAs(t, e, &refus)
	require.Equal(t, ReasonOtherPerson, refus.Reason)
}
