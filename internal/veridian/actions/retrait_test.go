package actions

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/veridian/mcp"
)

const detachBody = `{"list_id":"l1","sirens":["123456789"]}`

func detachScope(c *mcp.Claims) { c.Scope = "notifuse:listes.retirer" }

func TestListesRetirer_PorteeEtAppASeules(t *testing.T) {
	e := newEnv(t)
	st, _ := e.post("listes.retirer", e.hub.token(t, nil), "cle-retrait-1", detachBody)
	assert.Equal(t, 403, st, "la portée d'import ne suffit pas")
	st, _ = e.post("listes.retirer", e.hub.token(t, func(c *mcp.Claims) { detachScope(c); c.Act = &mcp.Actor{Subject: "app:crm"} }), "cle-retrait-2", detachBody)
	assert.Equal(t, 403, st, "le CRM ne retire pas")
	st, _ = e.post(imp, e.hub.token(t, detachScope), "cle-retrait-3", body)
	assert.Equal(t, 403, st, "la portée de retrait n'importe pas")
	assert.Empty(t, e.d.paths)
}

func TestListesRetirer_LAppVientDuJeton(t *testing.T) {
	e := newEnv(t)
	e.d.status, e.d.out = 200, `{"dry_run":false,"received":1,"removed":["123456789"],"kept":{},"details":[]}`
	st, _ := e.post("listes.retirer", e.hub.token(t, detachScope), "cle-retrait-4", detachBody)
	assert.Equal(t, 200, st)
	assert.JSONEq(t, `{"workspace_id":"ws1","list_id":"l1","app":"prospection","references":["123456789"],"allow_empty":false,"dry_run":false}`, e.d.bodies[0])
}

func TestListesRetirer_DemandeInvalide(t *testing.T) {
	e := newEnv(t)
	for _, b := range []string{`{}`, `{"list_id":"l1","sirens":[]}`, `{"list_id":"","sirens":["123456789"]}`, `{"list_id":"l1","sirens":["12"]}`,
		`{"list_id":"l1","sirens":["123456789"],"app":"crm"}`, `{"list_id":"l1","sirens":["123456789"],"workspace_id":"autre"}`} {
		st, _ := e.post("listes.retirer", e.hub.token(t, detachScope), "cle-retrait-5", b)
		assert.Equal(t, 400, st, b)
	}
	assert.Empty(t, e.d.paths)
}

func TestListesRetirer_ReponseIllisible_JamaisUnSucces(t *testing.T) {
	e := newEnv(t)
	for _, out := range []string{`{}`, `{"dry_run":true,"removed":[]}`} {
		e.d.status, e.d.out = 200, out
		st, _ := e.post("listes.retirer", e.hub.token(t, detachScope), "cle-retrait-6", detachBody)
		assert.Equal(t, 503, st, out)
	}
}
