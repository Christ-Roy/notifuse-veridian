package boot_test

// Fiche 132, couche HTTP : les VRAIS handlers (Enregistrer) sur la VRAIE base. Seule l'identité est fournie par un faux :
// membre, droit de lecture, droit d'écriture, clé d'API. Chaque code annoncé est joué ; aucun envoi de mail.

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
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/mailapi"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/module"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
	"github.com/Notifuse/notifuse/internal/veridian/recontact"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// faux : l'identité d'un appelant, selon son rôle. membre : humain sans droit d'écriture ; admin : humain administrateur ;
// cle : clé d'API (lecture seule) ; sans_droit : membre sans droit de lecture ; dehors : pas membre.
type faux struct{ role string }

func (f faux) AuthenticateUserForWorkspace(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
	switch f.role {
	case "dehors":
		return ctx, nil, nil, errors.New("pas membre")
	case "cle":
		return ctx, &domain.User{ID: "cle-1", Email: "cle@exemple.test", Type: domain.UserTypeAPIKey}, &domain.UserWorkspace{Role: domain.VeridianRoleMember}, nil
	case "admin":
		return ctx, &domain.User{ID: "adm-1", Email: "admin@exemple.test", Type: domain.UserTypeUser}, &domain.UserWorkspace{Role: domain.VeridianRoleOwner}, nil
	default: // membre, sans_droit
		return ctx, &domain.User{ID: "mem-1", Email: "membre@exemple.test", Type: domain.UserTypeUser}, &domain.UserWorkspace{Role: domain.VeridianRoleMember}, nil
	}
}

// Droits selon le rôle : lecture des messages (liste, comptage, texte : messages.get), écriture sur les messages (date),
// écriture sur les automations (levée). Une clé d'API a les mêmes droits qu'une personne.
func (f faux) Authorize(ctx context.Context, _ string, res domain.PermissionResource, perm domain.PermissionType) (context.Context, mailapi.Actor, error) {
	refus := errors.New("droit refusé")
	ok := func(kind string) (context.Context, mailapi.Actor, error) { return ctx, mailapi.Actor{Kind: kind}, nil }
	switch f.role {
	case "dehors":
		return ctx, mailapi.Actor{}, refus
	case "sans_droit":
		return ctx, mailapi.Actor{}, refus
	case "cle":
		return ok("agent")
	case "admin":
		return ok("humain")
	default: // membre : lecture des messages seulement
		if perm == domain.PermissionTypeRead && res == domain.PermissionResourceMessageHistory {
			return ok("humain")
		}
		return ctx, mailapi.Actor{}, refus
	}
}

var _ mailapi.Authorizer = faux{}

// serveur monte les routes « Recontacter » avec l'identité du rôle donné, sur l'espace donné.
func serveur(m *monde, role string, maintenant time.Time) http.Handler {
	mux := http.NewServeMux()
	recontact.Enregistrer(mux, recontact.Deps{
		Repo: m.espace, Membre: faux{role: role}, Authz: faux{role: role},
		Box: module.NewStore(m.espace), Log: logger.NewLogger(),
		Horloge: func() time.Time { return maintenant },
	})
	return mux
}

func appel(h http.Handler, method, chemin, corps string) (int, string) {
	req := httptest.NewRequest(method, chemin, strings.NewReader(corps))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// codeErreur lit le code stable d'un refus.
func codeErreur(t *testing.T, corps string) string {
	t.Helper()
	var m map[string]string
	require.NoError(t, json.Unmarshal([]byte(corps), &m), corps)
	return m["code"]
}

var maintenantTest = time.Date(2027, time.January, 1, 10, 0, 0, 0, time.UTC)

// Liste : codes, forme du 200, et absence de texte pour qui ne peut pas le lire.
func TestHTTP_Liste(t *testing.T) {
	m, _ := espaceAvecReponse(t, "http-liste")
	// Réponse « plus tard » sans date : elle figure dans « sans date », avec sa suggestion pour qui peut lire.
	reponseAvecTexte(t, m, "http-liste", "rep-texte", "Rappelez-moi en mars, merci.", "plus_tard", time.Now().UTC().Add(-time.Minute))
	chemin := "/api/veridian/contacts.aRecontacter?workspace_id=http-liste&jour=2027-01-01"

	code, _ := appel(serveur(m, "dehors", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusForbidden, code)
	code, corps := appel(serveur(m, "dehors", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, "acces", codeErreur(t, corps))

	code, corps = appel(serveur(m, "sans_droit", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusForbidden, code, corps)
	require.Equal(t, "droit", codeErreur(t, corps))

	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodGet, "/api/veridian/contacts.aRecontacter", "")
	require.Equal(t, http.StatusBadRequest, code, "workspace_id absent")
	require.Equal(t, "parametres", codeErreur(t, corps))

	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodGet, "/api/veridian/contacts.aRecontacter?workspace_id=http-liste&jour=2027-13-45", "")
	require.Equal(t, http.StatusBadRequest, code, corps)
	require.Equal(t, "parametres", codeErreur(t, corps))

	code, _ = appel(serveur(m, "membre", maintenantTest), http.MethodPost, chemin, "")
	require.Equal(t, http.StatusMethodNotAllowed, code, "méthode fausse refusée")

	// Un lecteur humain voit le texte et la suggestion.
	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusOK, code, corps)
	var forme map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(corps), &forme))
	require.ElementsMatch(t, []string{"jour", "dues", "sans_date", "compte"}, keysOf(forme), "forme du 200 de la liste")
	require.Contains(t, corps, `"reponse":`, "le lecteur voit le texte")
	require.Contains(t, corps, `"suggestion":`, "le lecteur voit la suggestion")

	// Une clé d'API a le droit de lecture des messages : elle lit le texte, comme messages.get.
	code, corps = appel(serveur(m, "cle", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusOK, code, corps)
	require.Contains(t, corps, `"reponse":`, "la clé lit le texte comme messages.get")

	// Sans droit de lecture : aucune personne, aucun texte dans le corps brut (refus seul).
	code, corps = appel(serveur(m, "sans_droit", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusForbidden, code, corps)
	for _, interdit := range []string{`"email":`, `"reponse":`, `"suggestion":`, `"reponse_message_id":`, communMail} {
		require.NotContains(t, corps, interdit, "pour qui ne peut pas lire : %s absent du corps brut", interdit)
	}

	// Le comptage ne donne aucun texte, à personne.
	code, corps = appel(serveur(m, "cle", maintenantTest), http.MethodGet, "/api/veridian/contacts.aRecontacter.compte?workspace_id=http-liste&jour=2027-01-01", "")
	require.Equal(t, http.StatusOK, code, corps)
	for _, interdit := range []string{`"reponse":`, `"suggestion":`, `"reponse_message_id":`, `"email":`} {
		require.NotContains(t, corps, interdit, "comptage : %s absent", interdit)
	}
}

// Une seule personne (?email=) : le fil d'un message montre une date posée pour plus tard, que la liste ne porte pas.
func TestHTTP_UnePersonne(t *testing.T) {
	m, db := espaceAvecReponse(t, "http-personne")
	reponseAvecTexte(t, m, "http-personne", "rep-personne", "Rappelez-moi en mars, merci.", "plus_tard", time.Now().UTC().Add(-time.Minute))
	require.NoError(t, recontact.PoseDate(context.Background(), db, communMail, jourDe(2027, time.June, 10), "admin@exemple.test", "personne", time.Now()))
	chemin := "/api/veridian/contacts.aRecontacter?workspace_id=http-personne&jour=2027-01-01"

	code, corps := appel(serveur(m, "membre", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusOK, code, corps)
	require.NotContains(t, corps, communMail, "témoin : une date future n'est pas dans la liste")

	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodGet, chemin+"&email="+strings.ToUpper(communMail), "")
	require.Equal(t, http.StatusOK, code, corps)
	var rep struct {
		Personne *recontact.Item `json:"personne"`
	}
	require.NoError(t, json.Unmarshal([]byte(corps), &rep))
	require.NotNil(t, rep.Personne)
	require.Equal(t, "2027-06-10", *rep.Personne.DatePosee)
	require.NotNil(t, rep.Personne.Suggestion, "la date suggérée par la réponse reste connue")
	require.Equal(t, "plus_tard", rep.Personne.Interet)

	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodGet, chemin+"&email=inconnue@exemple.test", "")
	require.Equal(t, http.StatusOK, code, corps)
	require.JSONEq(t, `{"jour":"2027-01-01","personne":null,"arret":null}`, corps)

	code, corps = appel(serveur(m, "sans_droit", maintenantTest), http.MethodGet, chemin+"&email="+communMail, "")
	require.Equal(t, http.StatusForbidden, code, corps)
	require.Equal(t, "droit", codeErreur(t, corps))
}

// Comptage : code, forme du 200, refus, méthode.
func TestHTTP_Compte(t *testing.T) {
	m, _ := espaceAvecReponse(t, "http-compte")
	chemin := "/api/veridian/contacts.aRecontacter.compte?workspace_id=http-compte&jour=2027-01-01"
	code, corps := appel(serveur(m, "sans_droit", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusForbidden, code, corps)
	require.Equal(t, "droit", codeErreur(t, corps))
	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodGet, chemin, "")
	require.Equal(t, http.StatusOK, code, corps)
	var forme map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(corps), &forme))
	require.ElementsMatch(t, []string{"jour", "dues", "sans_date"}, keysOf(forme), "forme du 200 du comptage")
	code, _ = appel(serveur(m, "membre", maintenantTest), http.MethodPost, chemin, "")
	require.Equal(t, http.StatusMethodNotAllowed, code, corps)
}

// Pose de date : chaque refus et le 200 exact.
func TestHTTP_PoseDeDate(t *testing.T) {
	route := "/api/veridian/contacts.recontacter"
	corpsDate := `{"workspace_id":"%s","email":"` + communMail + `","date":"2027-03-01"}`

	m, _ := espaceAvecReponse(t, "http-pose")
	code, corps := appel(serveur(m, "membre", maintenantTest), http.MethodPost, route, `{pas du json`)
	require.Equal(t, http.StatusBadRequest, code, corps)
	require.Equal(t, "corps_invalide", codeErreur(t, corps))
	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-pose","email":"","date":"2027-03-01"}`)
	require.Equal(t, "parametres", codeErreur(t, corps), "code %d", code)
	code, corps = appel(serveur(m, "dehors", maintenantTest), http.MethodPost, route, strings.Replace(corpsDate, "%s", "http-pose", 1))
	require.Equal(t, http.StatusForbidden, code, corps)
	require.Equal(t, "acces", codeErreur(t, corps))
	// Une clé d'API pose une date comme une personne : le droit seul compte, l'auteur garde son genre.
	code, corps = appel(serveur(m, "cle", maintenantTest), http.MethodPost, route, strings.Replace(corpsDate, "%s", "http-pose", 1))
	require.Equal(t, http.StatusOK, code, corps)
	require.JSONEq(t, `{"date_posee":"2027-03-01"}`, corps)
	var genre string
	dbPose, err := m.espace.GetConnection(context.Background(), "http-pose")
	require.NoError(t, err)
	require.NoError(t, dbPose.QueryRow(`SELECT pose_par_genre FROM veridian_contact_recontact WHERE contact_email = $1`, communMail).Scan(&genre))
	require.Equal(t, "cle", genre)
	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodPost, route, strings.Replace(corpsDate, "%s", "http-pose", 1))
	require.Equal(t, http.StatusForbidden, code, corps)
	require.Equal(t, "droit", codeErreur(t, corps), "un membre sans écriture ne pose pas de date")
	code, corps = appel(serveur(m, "admin", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-pose","email":"`+communMail+`","date":"2027-13-45"}`)
	require.Equal(t, http.StatusBadRequest, code, corps)
	require.Equal(t, "date", codeErreur(t, corps))

	// 200 exact : la date posée et rien d'autre.
	code, corps = appel(serveur(m, "admin", maintenantTest), http.MethodPost, route, strings.Replace(corpsDate, "%s", "http-pose", 1))
	require.Equal(t, http.StatusOK, code, corps)
	require.JSONEq(t, `{"date_posee":"2027-03-01"}`, corps)
	code, corps = appel(serveur(m, "admin", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-pose","email":"`+communMail+`","retirer":true}`)
	require.Equal(t, http.StatusOK, code, corps)
	require.JSONEq(t, `{"date_posee":null}`, corps)
	code, _ = appel(serveur(m, "admin", maintenantTest), http.MethodGet, route, "")
	require.Equal(t, http.StatusMethodNotAllowed, code, corps)

	// Opposée : 409 opposition_active.
	dbo := espaceDansMonde(t, m, "http-pose-opp", "UTC")
	mo := m
	_, err = opposition.Record(context.Background(), dbo, communMail, "recu", opposition.MotifNePlusEcrire, "phrase", time.Now())
	require.NoError(t, err)
	code, corps = appel(serveur(mo, "admin", maintenantTest), http.MethodPost, route, strings.Replace(corpsDate, "%s", "http-pose-opp", 1))
	require.Equal(t, http.StatusConflict, code, corps)
	require.Equal(t, "opposition_active", codeErreur(t, corps))

	// Sans réponse : 409 pas_de_reponse.
	dbr := espaceDansMonde(t, m, "http-pose-sans", "UTC")
	mr := m
	_, err = dbr.Exec(`DELETE FROM veridian_contact_reply WHERE contact_email = $1`, communMail)
	require.NoError(t, err)
	code, corps = appel(serveur(mr, "admin", maintenantTest), http.MethodPost, route, strings.Replace(corpsDate, "%s", "http-pose-sans", 1))
	require.Equal(t, http.StatusConflict, code, corps)
	require.Equal(t, "pas_de_reponse", codeErreur(t, corps))
}

// Levée : chaque refus et le 200 exact.
func TestHTTP_Levee(t *testing.T) {
	route := "/api/veridian/contacts.lever"

	m, _ := espaceAvecReponse(t, "http-levee")
	// confirme est facultatif et ignoré : sans lui, la levée a lieu.
	code, corps := appel(serveur(m, "admin", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-levee","email":"`+communMail+`","confirme":false}`)
	require.Equal(t, http.StatusOK, code, corps)
	require.JSONEq(t, `{"levee":true,"par":"admin@exemple.test","par_genre":"personne"}`, corps)
	code, corps = appel(serveur(m, "membre", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-levee","email":"`+communMail+`","confirme":true}`)
	require.Equal(t, http.StatusForbidden, code, corps)
	require.Equal(t, "droit", codeErreur(t, corps))
	// Une clé d'API lève : même droit qu'une personne (automations:write), auteur « cle ». Rien ici n'est refusé au genre.
	dbc := espaceDansMonde(t, m, "http-levee-cle", "UTC")
	mc := m
	code, corps = appel(serveur(mc, "cle", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-levee-cle","email":"`+communMail+`"}`)
	require.Equal(t, http.StatusOK, code, corps)
	require.JSONEq(t, `{"levee":true,"par":"cle@exemple.test","par_genre":"cle"}`, corps)
	var genreLev string
	require.NoError(t, dbc.QueryRow(`SELECT par_genre FROM veridian_contact_levee WHERE contact_email = $1`, communMail).Scan(&genreLev))
	require.Equal(t, "cle", genreLev)
	code, corps = appel(serveur(m, "dehors", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-levee","email":"`+communMail+`","confirme":true}`)
	require.Equal(t, http.StatusForbidden, code, corps)
	require.Equal(t, "acces", codeErreur(t, corps))
	code, corps = appel(serveur(m, "admin", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-levee","email":"`+communMail+`","confirme":true}`)
	require.Equal(t, http.StatusOK, code, corps)
	require.JSONEq(t, `{"levee":true,"par":"admin@exemple.test","par_genre":"personne"}`, corps)
	code, _ = appel(serveur(m, "admin", maintenantTest), http.MethodGet, route, "")
	require.Equal(t, http.StatusMethodNotAllowed, code, corps)

	dbo := espaceDansMonde(t, m, "http-levee-opp", "UTC")
	mo := m
	_, err := opposition.Record(context.Background(), dbo, communMail, "recu", opposition.MotifNePlusEcrire, "phrase", time.Now())
	require.NoError(t, err)
	code, corps = appel(serveur(mo, "admin", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-levee-opp","email":"`+communMail+`","confirme":true}`)
	require.Equal(t, http.StatusConflict, code, corps)
	require.Equal(t, "opposition_active", codeErreur(t, corps))

	dbr := espaceDansMonde(t, m, "http-levee-sans", "UTC")
	mr := m
	_, err = dbr.Exec(`DELETE FROM veridian_contact_reply WHERE contact_email = $1`, communMail)
	require.NoError(t, err)
	code, corps = appel(serveur(mr, "admin", maintenantTest), http.MethodPost, route, `{"workspace_id":"http-levee-sans","email":"`+communMail+`","confirme":true}`)
	require.Equal(t, http.StatusConflict, code, corps)
	require.Equal(t, "pas_de_reponse", codeErreur(t, corps))
}

// Le jour : le fuseau de l'espace, pas UTC. 23 h 30 UTC = 00 h 30 à Paris le jour suivant.
func TestHTTP_JourDansLeFuseauDeLEspace(t *testing.T) {
	soir := time.Date(2026, time.December, 31, 23, 30, 0, 0, time.UTC)
	chemin := func(ws string) string { return "/api/veridian/contacts.aRecontacter?workspace_id=" + ws }

	mParis, dbParis := espaceAvecReponseFuseau(t, "jour-paris", "Europe/Paris")
	require.NoError(t, recontact.PoseDate(context.Background(), dbParis, communMail, jourDe(2027, time.January, 1), "admin@exemple.test", "personne", time.Now()))
	code, corps := appel(serveur(mParis, "membre", soir), http.MethodGet, chemin("jour-paris"), "")
	require.Equal(t, http.StatusOK, code, corps)
	require.Contains(t, corps, `"jour":"2027-01-01"`, "Paris : c'est déjà le 1er janvier")
	require.Contains(t, corps, `"email":"`+communMail+`"`, "Paris : la date du 1er janvier est échue")

	dbUTC := espaceDansMonde(t, mParis, "jour-utc", "UTC")
	mUTC := mParis
	require.NoError(t, recontact.PoseDate(context.Background(), dbUTC, communMail, jourDe(2027, time.January, 1), "admin@exemple.test", "personne", time.Now()))
	code, corps = appel(serveur(mUTC, "membre", soir), http.MethodGet, chemin("jour-utc"), "")
	require.Equal(t, http.StatusOK, code, corps)
	require.Contains(t, corps, `"jour":"2026-12-31"`, "UTC : encore le 31 décembre")
	require.NotContains(t, corps, `"email":"`+communMail+`"`, "UTC : la date du 1er janvier n'est pas encore échue")
}

func keysOf(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
