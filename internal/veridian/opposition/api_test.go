package opposition

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Les refus qui ne demandent aucune base ni session passent avant l'authentification : ils se testent seuls.
func TestAPI_annulerExigeLaConfirmation(t *testing.T) {
	a := &api{}
	req := httptest.NewRequest(http.MethodPost, "/api/veridian/contacts.annulerOpposition",
		strings.NewReader(`{"workspace_id":"ws","email":"a@x.test","confirme":false}`))
	rec := httptest.NewRecorder()
	a.annuler(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "confirmation") {
		t.Fatalf("sans confirmation : code %d corps %s", rec.Code, rec.Body.String())
	}
}

func TestAPI_annulerExigeLeContact(t *testing.T) {
	a := &api{}
	req := httptest.NewRequest(http.MethodPost, "/api/veridian/contacts.annulerOpposition",
		strings.NewReader(`{"workspace_id":"ws","email":" ","confirme":true}`))
	rec := httptest.NewRecorder()
	a.annuler(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("sans email : code %d", rec.Code)
	}
}

func TestAPI_lireExigeLEspaceEtLeContact(t *testing.T) {
	a := &api{}
	rec := httptest.NewRecorder()
	a.lire(rec, httptest.NewRequest(http.MethodGet, "/api/veridian/contacts.opposition?email=a@x.test", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("sans espace : code %d", rec.Code)
	}
}

// Visibilité de la phrase : sans droit de lecture du message source (ou pour une clé d'API), seuls le statut, la date et
// le motif sortent. Si la projection laissait fuiter la phrase, ce test rougit.
func TestProjeter_phraseSeulementPourQuiLitLeMessage(t *testing.T) {
	r := &Row{Email: "a@x.test", SourceMessageID: "msg-7", Motif: MotifNePlusEcrire, PhraseChiffree: "chiffre"}
	sans := projeter(r, "Ne me contactez plus", false)
	if sans.Phrase != "" || sans.MessageID != "" {
		t.Fatalf("sans droit de lecture : phrase ou message fuient : %+v", sans)
	}
	if !sans.Active || sans.Motif != MotifNePlusEcrire {
		t.Fatalf("statut et motif doivent rester visibles : %+v", sans)
	}
	avec := projeter(r, "Ne me contactez plus", true)
	if avec.Phrase != "Ne me contactez plus" || avec.MessageID != "msg-7" {
		t.Fatalf("avec droit de lecture : %+v", avec)
	}
}
