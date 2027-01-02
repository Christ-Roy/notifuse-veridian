package hubusers

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/Notifuse/notifuse/internal/veridian/accountgate"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/veridian/effacement"
)

const (
	testSecret = "hub-secret-test"
	hubID      = "11111111-2222-3333-4444-555555555555"
)

type fakeStore struct {
	humans      []Account
	found       *Account
	findCalls   []string
	updated     []string
	gotSetName  bool
	gotName     *string
	gotEmail    *string
	updateErr   error
	revoked     []string
	revokedErr  error
	sessionsCut []string
	sessionsN   int64
	members     []Member
	membersErr  error
	stillOpen   int
	countErr    error
	liveWS      map[string]bool
	membersFor  []string
}

func (f *fakeStore) ListMembers(_ context.Context, ws string) ([]Member, error) {
	f.membersFor = append(f.membersFor, ws)
	if f.members == nil {
		return []Member{}, f.membersErr
	}
	return f.members, f.membersErr
}
func (f *fakeStore) WorkspaceLive(_ context.Context, ws string) (bool, error) {
	return f.liveWS[ws], nil
}

func (f *fakeStore) CountDeletedStillOpen(context.Context) (int, error) {
	return f.stillOpen, f.countErr
}
func (f *fakeStore) ListHumans(context.Context) ([]Account, error) { return f.humans, nil }
func (f *fakeStore) FindByHubUserID(_ context.Context, id string) (*Account, error) {
	f.findCalls = append(f.findCalls, id)
	if f.found == nil || f.found.HubUserID != id {
		return nil, ErrNotFound
	}
	return f.found, nil
}
func (f *fakeStore) UpdateIdentity(_ context.Context, userID string, setName bool, name, email *string) error {
	f.updated = append(f.updated, userID)
	f.gotSetName, f.gotName, f.gotEmail = setName, name, email
	return f.updateErr
}
func (f *fakeStore) RevokeSessions(_ context.Context, userID string) (int64, error) {
	f.sessionsCut = append(f.sessionsCut, userID)
	return f.sessionsN, nil
}
func (f *fakeStore) Revoke(_ context.Context, userID string) error {
	f.revoked = append(f.revoked, userID)
	return f.revokedErr
}

func mux(f *fakeStore) *http.ServeMux {
	m := http.NewServeMux()
	Mount(m, &Handler{Store: f}, testSecret)
	return m
}

func signed(method, path, body string, signature string) *http.Request {
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	if signature == "" {
		mac := hmac.New(sha256.New, []byte(testSecret))
		mac.Write([]byte(ts + "." + body))
		signature = hex.EncodeToString(mac.Sum(nil))
	}
	r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	r.Header.Set("X-Veridian-Timestamp", ts)
	r.Header.Set("X-Veridian-Hub-Signature", signature)
	return r
}

func do(m *http.ServeMux, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, r)
	return rec
}

func TestRoutes_RefuseSansSignatureValide(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID}}
	m := mux(f)

	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/hub/users", ""},
		{"GET", "/api/veridian/membres", ""},
		{"POST", "/api/hub/users/sync", `{"hub_user_id":"` + hubID + `","deleted":true}`},
	} {
		// aucune signature
		rec := do(m, httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body)))
		assert.Equal(t, http.StatusUnauthorized, rec.Code, tc.path)
		assert.Contains(t, rec.Header().Get("Content-Type"), "application/json", "401 en JSON")
		// mauvaise signature
		rec = do(m, signed(tc.method, tc.path, tc.body, "deadbeef"))
		assert.Equal(t, http.StatusUnauthorized, rec.Code, tc.path)
	}
	assert.Empty(t, f.findCalls, "rien n'est lu sans signature")
	assert.Empty(t, f.membersFor, "aucune appartenance lue sans signature")
	assert.Empty(t, f.revoked, "aucune coupure sans signature")
}

func TestList_HumainsSeulement_SansIdLocal(t *testing.T) {
	f := &fakeStore{humans: []Account{
		{ID: "internal-1", HubUserID: hubID, Email: "a@x.test", Name: "Alice"},
		{ID: "internal-2", Email: "b@x.test"},
	}}
	rec := do(mux(f), signed("GET", "/api/hub/users", "", ""))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "internal-", "users.id n'est jamais exposé")

	var out struct {
		Users []struct {
			HubUserID *string `json:"hub_user_id"`
			Email     string  `json:"email"`
			Name      string  `json:"name"`
		} `json:"users"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Users, 2)
	require.NotNil(t, out.Users[0].HubUserID)
	assert.Equal(t, hubID, *out.Users[0].HubUserID)
	assert.Nil(t, out.Users[1].HubUserID, "un compte non relié sort avec hub_user_id null")
	assert.Contains(t, rec.Body.String(), `"name":null`, "un nom vide sort null")
}

func TestList_Vide_RendDuJSONPasUnCorpsVide(t *testing.T) {
	rec := do(mux(&fakeStore{}), signed("GET", "/api/hub/users", "", ""))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"users":[],"deleted_gate_since":"1970-01-01T00:00:00Z","deleted_still_open":0}`, rec.Body.String())
	assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")
}

func TestSync_CompteInconnu_404UserNotInApp(t *testing.T) {
	f := &fakeStore{}
	rec := do(mux(f), signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","name":"X"}`, ""))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.JSONEq(t, `{"error":"user_not_in_app"}`, rec.Body.String())
	assert.Empty(t, f.updated)
}

func TestSync_RetrouveParHubUserIDSeulement_JamaisParEmail(t *testing.T) {
	// Le compte local porte l'adresse du body mais un AUTRE hub_user_id : rien ne bouge.
	other := "99999999-2222-3333-4444-555555555555"
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: other, Email: "victime@x.test"}}
	rec := do(mux(f), signed("POST", "/api/hub/users/sync",
		`{"hub_user_id":"`+hubID+`","email":"victime@x.test","deleted":true}`, ""))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, []string{hubID}, f.findCalls)
	assert.Empty(t, f.updated)
	assert.Empty(t, f.revoked, "un email identique ne suffit pas à couper un compte")
}

func TestSync_NAppliqueQueLesChampsPresents(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID, Name: "Ancien", Email: "a@x.test"}}
	m := mux(f)

	rec := do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","name":"  Alice Martin "}`, ""))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"updated":true}`, rec.Body.String())
	assert.True(t, f.gotSetName)
	require.NotNil(t, f.gotName)
	assert.Equal(t, "Alice Martin", *f.gotName)
	assert.Nil(t, f.gotEmail, "email absent = email intact")

	rec = do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","email":" Nouveau@X.test "}`, ""))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, f.gotEmail)
	assert.Equal(t, "nouveau@x.test", *f.gotEmail)
	assert.False(t, f.gotSetName, "name absent = name intact")
	assert.Empty(t, f.revoked, "sans deleted, aucune coupure")
}

func TestSync_NameNull_EffaceLeNom(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID, Name: "Alice"}}
	rec := do(mux(f), signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","name":null}`, ""))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, f.gotSetName)
	assert.Nil(t, f.gotName)
}

func TestSync_Idempotent_UpdatedFalseSiRienNeChange(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID, Name: "Alice", Email: "a@x.test"}}
	rec := do(mux(f), signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","name":"Alice","email":"A@x.test"}`, ""))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"updated":false}`, rec.Body.String())
	assert.Empty(t, f.updated, "rien d'écrit quand rien ne change")

	f.found.Deleted = true
	rec = do(mux(f), signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","deleted":true}`, ""))
	assert.JSONEq(t, `{"updated":false}`, rec.Body.String())
	assert.Empty(t, f.revoked, "un compte déjà supprimé n'est pas recoupé")
}

func TestSync_EmailDejaPris_409_EtEmailInvalide_400(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID, Email: "a@x.test"}, updateErr: ErrEmailTaken}
	m := mux(f)
	rec := do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","email":"pris@x.test"}`, ""))
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.JSONEq(t, `{"error":"email_conflict"}`, rec.Body.String())

	f.updated = nil
	rec = do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","email":"pas-un-email"}`, ""))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, f.updated)
}

func TestSync_HubUserIDInvalide_400(t *testing.T) {
	f := &fakeStore{}
	rec := do(mux(f), signed("POST", "/api/hub/users/sync", `{"hub_user_id":"pas-un-uuid","deleted":true}`, ""))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, f.findCalls)
}

func TestSync_Deleted_CoupeLeCompteSansLeSupprimer(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID}}
	rec := do(mux(f), signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","deleted":true}`, ""))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"u1"}, f.revoked)
	assert.Empty(t, f.updated, "deleted seul ne touche ni nom ni email")
}

func TestSQLStore_ListHumans_FiltreLesHumains(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery(`FROM users WHERE type = 'user' AND hub_deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"hub_user_id", "email", "name"}).
			AddRow(hubID, "a@x.test", "A").AddRow(nil, "b@x.test", ""))
	got, err := (&SQLStore{DB: db}).ListHumans(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, hubID, got[0].HubUserID)
	assert.Equal(t, "", got[1].HubUserID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSQLStore_Revoke_SessionsPuisMarqueur_EnTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM user_sessions WHERE user_id = \$1`).WithArgs("u1").WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`UPDATE users SET hub_deleted_at = NOW\(\)`).WithArgs("u1").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, (&SQLStore{DB: db}).Revoke(context.Background(), "u1"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSQLStore_UpdateIdentity_EmailPrisDevientErrEmailTaken(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectExec(`UPDATE users SET`).WillReturnError(assert.AnError)
	err = (&SQLStore{DB: db}).UpdateIdentity(context.Background(), "u1", false, nil, nil)
	assert.ErrorIs(t, err, assert.AnError)

	mock.ExpectExec(`UPDATE users SET`).WillReturnError(errString(`pq: duplicate key value violates unique constraint "users_email_key"`))
	e := "a@x.test"
	err = (&SQLStore{DB: db}).UpdateIdentity(context.Background(), "u1", false, nil, &e)
	assert.ErrorIs(t, err, ErrEmailTaken)
}

type errString string

func (e errString) Error() string { return string(e) }

// Un compte supprimé ne reprend pas vie : un sync de nom ou d'email rend 404, rien n'est écrit.
func TestSync_CompteSupprime_NeReprendPasVie(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID, Name: "Alice", Email: "a@x.test", Deleted: true}}
	m := mux(f)
	for _, body := range []string{
		`{"hub_user_id":"` + hubID + `","name":"Autre"}`,
		`{"hub_user_id":"` + hubID + `","email":"autre@x.test"}`,
	} {
		rec := do(m, signed("POST", "/api/hub/users/sync", body, ""))
		assert.Equal(t, http.StatusNotFound, rec.Code, body)
		assert.JSONEq(t, `{"error":"user_not_in_app"}`, rec.Body.String())
	}
	assert.Empty(t, f.updated)
}

// Premier deleted:true => updated true ; rejeu => updated false ; le compte reste (soft delete).
func TestSync_Deleted_PremierAppelTruePuisRejeuFalse(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID}}
	m := mux(f)
	rec := do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","deleted":true}`, ""))
	assert.JSONEq(t, `{"updated":true}`, rec.Body.String())
	f.found.Deleted = true // l'état que le store relirait
	rec = do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","deleted":true}`, ""))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"updated":false}`, rec.Body.String())
	assert.Equal(t, []string{"u1"}, f.revoked, "une seule coupure")
}

// revoke_sessions coupe les sessions sans toucher au compte : ni nom, ni email, ni marqueur de suppression.
func TestSync_RevokeSessions_CoupeSansToucherAuCompte(t *testing.T) {
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID}, sessionsN: 3}
	m := mux(f)
	rec := do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","revoke_sessions":true}`, ""))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"updated":true}`, rec.Body.String())
	assert.Equal(t, []string{"u1"}, f.sessionsCut)
	assert.Empty(t, f.updated)
	assert.Empty(t, f.revoked, "le compte n'est pas marqué supprimé")

	f.sessionsN = 0
	rec = do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","revoke_sessions":true}`, ""))
	assert.JSONEq(t, `{"updated":false}`, rec.Body.String(), "aucune session à couper = rien de changé")

	// Absent ou false : jamais de coupure.
	f.sessionsCut = nil
	do(m, signed("POST", "/api/hub/users/sync", `{"hub_user_id":"`+hubID+`","revoke_sessions":false}`, ""))
	assert.Empty(t, f.sessionsCut)
}

func TestSQLStore_RevokeSessions_NeTouchePasLeCompte(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectExec(`DELETE FROM user_sessions WHERE user_id = \$1`).WithArgs("u1").WillReturnResult(sqlmock.NewResult(0, 2))
	n, err := (&SQLStore{DB: db}).RevokeSessions(context.Background(), "u1")
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Fiche 91 : les comptes supprimés avant la date de la garde sont comptés dans la réponse que le Hub lit, jamais tus ; une panne n'est pas un zéro.
func TestList_SaysDeletedAccountsStillOpen(t *testing.T) {
	accountgate.SetSince(time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC))
	t.Cleanup(func() { accountgate.SetSince(time.Time{}) })
	for name, c := range map[string]struct {
		f    *fakeStore
		want string
	}{
		"deux":  {&fakeStore{stillOpen: 2}, `"deleted_still_open":2`},
		"aucun": {&fakeStore{}, `"deleted_still_open":0`},
		"panne": {&fakeStore{countErr: errors.New("base")}, ""},
	} {
		body := do(mux(c.f), signed("GET", "/api/hub/users", "", "")).Body.String()
		assert.Contains(t, body, `"deleted_gate_since":"2026-11-25T00:00:00Z"`, name)
		if c.want == "" {
			assert.NotContains(t, body, "deleted_still_open", name)
		} else {
			assert.Contains(t, body, c.want, name)
		}
	}
}

func TestSQLStore_CountDeletedStillOpen(t *testing.T) {
	db := systemDB(t)
	_, err := db.Exec(`INSERT INTO users (id,type,email,hub_deleted_at,created_at,updated_at) VALUES ('0a000000-0000-4000-8000-000000000001','user','a@t.fr','2026-11-08',NOW(),NOW())`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO user_workspaces (user_id,workspace_id,role,created_at,updated_at) VALUES ('0a000000-0000-4000-8000-000000000001','ws','owner',NOW(),NOW())`)
	require.NoError(t, err)
	accountgate.SetSince(time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC))
	t.Cleanup(func() { accountgate.SetSince(time.Time{}) })
	n, err := (&SQLStore{DB: db}).CountDeletedStillOpen(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}

type effaceur struct {
	err error
	vus []string
}

func (e *effaceur) Personne(_ context.Context, id, hub string) error {
	e.vus = append(e.vus, id+" "+hub)
	return e.err
}

// La personne supprime son compte : fermée, puis effacée. `deleted: true` n'est dit que si c'est fait.
func TestSync_CompteEfface(t *testing.T) {
	corps := `{"hub_user_id":"` + hubID + `","deleted":true,"cause":"compte_efface"}`
	for _, c := range []struct {
		err  error
		code int
		dit  string
	}{{nil, 200, `"deleted":true`}, {effacement.ErrEncoreMembre, 409, "encore_membre"}, {errors.New("base"), 500, "effacement_incomplet"}} {
		f, e := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID}}, &effaceur{err: c.err}
		rec := httptest.NewRecorder()
		(&Handler{Store: f, Effaceur: e}).Sync(rec, httptest.NewRequest("POST", "/api/hub/users/sync", bytes.NewBufferString(corps)))
		assert.Equal(t, c.code, rec.Code, c.dit)
		assert.Contains(t, rec.Body.String(), c.dit)
		assert.Equal(t, []string{"u1"}, f.revoked, "fermée d'abord")
		assert.Equal(t, []string{"u1 " + hubID}, e.vus)
	}
	f := &fakeStore{found: &Account{ID: "u1", HubUserID: hubID}}
	rec := httptest.NewRecorder()
	(&Handler{Store: f}).Sync(rec, httptest.NewRequest("POST", "/api/hub/users/sync", bytes.NewBufferString(corps)))
	assert.Equal(t, 503, rec.Code, "sans effaceur, jamais un faux « effacé »")

	// Sans cette cause, rien ne change : fermée, pas effacée.
	e := &effaceur{}
	rec = httptest.NewRecorder()
	(&Handler{Store: f, Effaceur: e}).Sync(rec, httptest.NewRequest("POST", "/api/hub/users/sync", bytes.NewBufferString(`{"hub_user_id":"`+hubID+`","deleted":true}`)))
	assert.Equal(t, 200, rec.Code)
	assert.Empty(t, e.vus)
}
