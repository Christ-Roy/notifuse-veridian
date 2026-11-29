package hubusers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

type fakeLocal struct {
	acct              *LocalAccount
	closed, reopened  int
	lastClosedAccount string
}

func (f *fakeLocal) FindByEmail(_ context.Context, email string) (*LocalAccount, error) {
	if f.acct == nil || f.acct.Email != email {
		return nil, ErrNotFound
	}
	return f.acct, nil
}

func (f *fakeLocal) CloseLocal(_ context.Context, id string) (int64, error) {
	f.closed++
	f.lastClosedAccount = id
	f.acct.Closed = true
	return 2, nil
}

func (f *fakeLocal) ReopenLocal(_ context.Context, _ string) error {
	f.reopened++
	f.acct.Closed = false
	return nil
}

type auditLine struct {
	email           string
	enabled, change bool
	reason          string
}

func localCall(t *testing.T, f *fakeLocal, audits *[]auditLine, body string) (int, map[string]any) {
	t.Helper()
	h := &Handler{Local: f, Audit: func(e string, en, ch bool, r string) { *audits = append(*audits, auditLine{e, en, ch, r}) }}
	rec := httptest.NewRecorder()
	h.LocalAccess(rec, httptest.NewRequest(http.MethodPost, "/api/hub/users/local-access", bytes.NewBufferString(body)))
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestLocalAccess_FermeUnCompteNonRelie_PuisLeRouvre(t *testing.T) {
	f := &fakeLocal{acct: &LocalAccount{ID: "u1", Email: "robert@veridian.site"}}
	var audits []auditLine
	code, out := localCall(t, f, &audits, `{"email":"Robert@veridian.site","enabled":false,"reason":"VER-270"}`)
	require.Equal(t, 200, code, out)
	require.Equal(t, true, out["changed"])
	require.Equal(t, 1, f.closed)
	require.Equal(t, "u1", f.lastClosedAccount)

	// Idempotent : une seconde fermeture ne touche à rien, mais reste auditée.
	code, out = localCall(t, f, &audits, `{"email":"robert@veridian.site","enabled":false,"reason":"VER-270"}`)
	require.Equal(t, 200, code)
	require.Equal(t, false, out["changed"])
	require.Equal(t, 1, f.closed)

	code, out = localCall(t, f, &audits, `{"email":"robert@veridian.site","enabled":true,"reason":"retour arrière"}`)
	require.Equal(t, 200, code)
	require.Equal(t, true, out["changed"])
	require.Equal(t, 1, f.reopened)
	require.Len(t, audits, 3)
	require.Equal(t, auditLine{"robert@veridian.site", false, true, "VER-270"}, audits[0])
}

func TestLocalAccess_CompteRelie_409SansRienToucher(t *testing.T) {
	f := &fakeLocal{acct: &LocalAccount{ID: "u2", Email: "relie@client.fr", Linked: true}}
	var audits []auditLine
	code, out := localCall(t, f, &audits, `{"email":"relie@client.fr","enabled":false,"reason":"x"}`)
	require.Equal(t, http.StatusConflict, code)
	require.Equal(t, "compte_relie", out["error"])
	require.Zero(t, f.closed)
	require.Empty(t, audits)
}

func TestLocalAccess_EntreesInvalides(t *testing.T) {
	f := &fakeLocal{acct: &LocalAccount{ID: "u3", Email: "a@b.fr"}}
	var audits []auditLine
	for _, body := range []string{
		`{"email":"a@b.fr","enabled":false}`, // motif manquant
		`{"email":"a@b.fr","reason":"x"}`,    // état manquant
		`{"email":"pas-une-adresse","enabled":false,"reason":"x"}`,
		`pas du json`,
	} {
		code, _ := localCall(t, f, &audits, body)
		require.Equal(t, http.StatusBadRequest, code, body)
	}
	code, out := localCall(t, f, &audits, `{"email":"inconnu@b.fr","enabled":false,"reason":"x"}`)
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "user_not_in_app", out["error"])
	require.Zero(t, f.closed)
}

// Base réelle : la fermeture coupe les sessions et pose hub_deleted_at ; un compte relié n'est jamais touché par ces requêtes.
func TestSQLStore_AccesLocal_VraieBase(t *testing.T) {
	db := systemDB(t)
	exec := func(q string, args ...interface{}) {
		_, err := db.Exec(q, args...)
		require.NoError(t, err, q)
	}
	id := func(n int) string { return fmt.Sprintf("00000000-0000-0000-0000-%012d", n) }
	exec(`INSERT INTO users (id,type,email,name,hub_user_id,created_at,updated_at) VALUES ($1,'user','Local@x.test','L',NULL,NOW(),NOW())`, id(1))
	exec(`INSERT INTO users (id,type,email,name,hub_user_id,created_at,updated_at) VALUES ($1,'user','relie@x.test','R',$2,NOW(),NOW())`, id(2), hubID)
	exec(`INSERT INTO user_sessions (id,user_id,expires_at,created_at) VALUES ($1,$2,NOW()+interval '1 day',NOW())`, id(11), id(1))

	s := &SQLStore{DB: db}
	ctx := context.Background()
	a, err := s.FindByEmail(ctx, "local@x.test")
	require.NoError(t, err)
	require.False(t, a.Linked)
	require.False(t, a.Closed)

	n, err := s.CloseLocal(ctx, a.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	a, err = s.FindByEmail(ctx, "local@x.test")
	require.NoError(t, err)
	require.True(t, a.Closed)

	require.NoError(t, s.ReopenLocal(ctx, a.ID))
	a, _ = s.FindByEmail(ctx, "local@x.test")
	require.False(t, a.Closed)

	// Relié : les deux requêtes refusent (ErrNotFound), le compte reste ouvert.
	_, err = s.CloseLocal(ctx, id(2))
	require.ErrorIs(t, err, ErrNotFound)
	r, _ := s.FindByEmail(ctx, "relie@x.test")
	require.True(t, r.Linked)
	require.False(t, r.Closed)
}
