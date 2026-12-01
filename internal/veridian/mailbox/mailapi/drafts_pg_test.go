package mailapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Épreuves des brouillons de réponse sur PostgreSQL réel (fiche 84, Brique 1 et 2) : fil, origine, doublon, droits, suppression,
// candidats, consignes par boîte avec repli sur l'espace.

func draftsOf(t *testing.T, out map[string]any) []any {
	t.Helper()
	l, _ := out["drafts"].([]any)
	return l
}

func TestDraftCreate_ArrangeLeFilEtMarqueLIA(t *testing.T) {
	e, _ := newEnv(t)
	reply, _ := seed(t, e)
	code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", map[string]any{
		"workspace_id": ws, "in_reply_to_message": reply.ID, "origin": "ia", "text": "Bonjour,\n\nAvec plaisir, quand puis-je vous appeler ?",
	})
	if code != http.StatusCreated {
		t.Fatalf("%d %v", code, out)
	}
	d := out["draft"].(map[string]any)
	if d["to"].([]any)[0] != "marie.reply@exemple-animaux.fr" {
		t.Fatalf("le brouillon va au contact : %v", d["to"])
	}
	if !strings.Contains(d["from"].(string), "hugo.bourdat@animalservicedistribution.fr") {
		t.Fatalf("expéditeur = la boîte qui a reçu : %v", d["from"])
	}
	if d["subject"] != "Re: Présentation ASD" || d["in_reply_to"] != "<rep1@exemple-animaux.fr>" {
		t.Fatalf("objet ou fil : %v / %v", d["subject"], d["in_reply_to"])
	}
	if d["prepared_by_ai"] != true || d["origin"] != "ia" {
		t.Fatalf("origine ia non marquée : %v", d)
	}
	if !strings.Contains(d["body_text"].(string), "quand puis-je vous appeler") {
		t.Fatalf("corps relu : %v", d["body_text"])
	}
	// La liste relit le brouillon stocké : il est dans le dossier Drafts.
	code, out, _ = e.do(t, "GET", "/api/veridian/mail.drafts.list?workspace_id=ws1", nil)
	if code != 200 || len(draftsOf(t, out)) != 1 {
		t.Fatalf("liste: %d %v", code, out)
	}
}

func TestDraftCreate_HumainSansEnteteIA(t *testing.T) {
	e, _ := newEnv(t)
	reply, _ := seed(t, e)
	code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", map[string]any{
		"workspace_id": ws, "in_reply_to_message": reply.ID, "text": "Bonjour",
	})
	if code != http.StatusCreated {
		t.Fatalf("%d %v", code, out)
	}
	if out["draft"].(map[string]any)["prepared_by_ai"] != false {
		t.Fatal("sans origine ia, le brouillon est humain")
	}
	recs, err := e.store.DraftList(context.Background(), ws, "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("stockage: %v %d", err, len(recs))
	}
	if strings.Contains(string(recs[0].Raw), "X-Veridian-Draft-Origin") {
		t.Fatal("pas d'en-tête IA sur un brouillon humain")
	}
}

func TestDraftCreate_UnSeulBrouillonParMessage(t *testing.T) {
	e, _ := newEnv(t)
	reply, _ := seed(t, e)
	body := map[string]any{"workspace_id": ws, "in_reply_to_message": reply.ID, "origin": "ia", "text": "Un"}
	if code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", body); code != http.StatusCreated {
		t.Fatalf("%d %v", code, out)
	}
	code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", body)
	if code != http.StatusConflict || out["code"] != "draft_exists" || out["draft_id"] == nil {
		t.Fatalf("second brouillon refusé avec l'identifiant du premier : %d %v", code, out)
	}
}

func TestDraftCreate_RefusNets(t *testing.T) {
	e, _ := newEnv(t)
	reply, bounce := seed(t, e)
	cases := map[string]map[string]any{
		"origine inconnue": {"workspace_id": ws, "in_reply_to_message": reply.ID, "origin": "robot", "text": "x"},
		"sans message":     {"workspace_id": ws, "text": "x"},
		"message inconnu":  {"workspace_id": ws, "in_reply_to_message": "inconnu", "text": "x"},
		"rebond":           {"workspace_id": ws, "in_reply_to_message": bounce.ID, "text": "x"},
		"sans contenu":     {"workspace_id": ws, "in_reply_to_message": reply.ID},
		"trop de texte":    {"workspace_id": ws, "in_reply_to_message": reply.ID, "text": strings.Repeat("a", maxTextSize+1)},
		"autre boîte":      {"workspace_id": ws, "in_reply_to_message": reply.ID, "profile_id": "paused", "text": "x"},
	}
	for name, body := range cases {
		code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", body)
		if code < 400 || code >= 500 {
			t.Errorf("%s : %d %v (attendu un refus 4xx)", name, code, out)
		}
	}
	recs, _ := e.store.DraftList(context.Background(), ws, "")
	if len(recs) != 0 {
		t.Fatalf("un refus n'écrit rien : %d brouillon(s)", len(recs))
	}
}

func TestDraftCreate_DroitsDeRepondre(t *testing.T) {
	e, _ := newEnv(t)
	reply, _ := seed(t, e)
	e.auth.deny = map[grant]error{{string(domain.PermissionResourceTransactional), string(domain.PermissionTypeWrite)}: domain.NewPermissionError(domain.PermissionResourceTransactional, domain.PermissionTypeWrite, "refusé")}
	code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", map[string]any{
		"workspace_id": ws, "in_reply_to_message": reply.ID, "text": "x",
	})
	if code != http.StatusForbidden {
		t.Fatalf("sans le droit d'envoi transactionnel (comme répondre) : %d %v", code, out)
	}
}

func TestDraftDelete_LibereLeMessage(t *testing.T) {
	e, _ := newEnv(t)
	reply, _ := seed(t, e)
	body := map[string]any{"workspace_id": ws, "in_reply_to_message": reply.ID, "origin": "ia", "text": "Un"}
	_, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", body)
	id := out["draft"].(map[string]any)["id"].(string)
	code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.delete", map[string]any{"workspace_id": ws, "id": id})
	if code != 200 || out["deleted"] != true {
		t.Fatalf("suppression: %d %v", code, out)
	}
	if code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.create", body); code != http.StatusCreated {
		t.Fatalf("après suppression, un nouveau brouillon est permis : %d %v", code, out)
	}
	if code, _, _ := e.do(t, "POST", "/api/veridian/mail.drafts.delete", map[string]any{"workspace_id": ws, "id": "pas-un-id"}); code != 400 {
		t.Fatalf("identifiant invalide refusé : %d", code)
	}
}

func TestDraftCandidates_ReponsesSansBrouillon(t *testing.T) {
	e, _ := newEnv(t)
	reply, _ := seed(t, e)
	code, out, _ := e.do(t, "GET", "/api/veridian/mail.drafts.candidates?workspace_id=ws1", nil)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	c := out["candidates"].([]any)
	if len(c) != 1 || c[0].(map[string]any)["id"] != reply.ID {
		t.Fatalf("la réponse à traiter est proposée : %v", c)
	}
	if v, ok := c[0].(map[string]any)["interest"]; !ok || v != "" {
		t.Fatalf("champ interest présent et vide : %v", c[0])
	}
	if out["classement"] == nil || out["cases"] == nil {
		t.Fatalf("le classement est dit : %v", out)
	}
	_, _, _ = e.do(t, "POST", "/api/veridian/mail.drafts.create", map[string]any{"workspace_id": ws, "in_reply_to_message": reply.ID, "origin": "ia", "text": "Un"})
	_, out, _ = e.do(t, "GET", "/api/veridian/mail.drafts.candidates?workspace_id=ws1", nil)
	if n := len(out["candidates"].([]any)); n != 0 {
		t.Fatalf("une réponse qui a déjà un brouillon n'est plus proposée : %d", n)
	}
}

func TestDraftSettings_EspaceEtBoiteAvecRepli(t *testing.T) {
	e, _ := newEnv(t)
	code, out, _ := e.do(t, "GET", "/api/veridian/mail.drafts.settings.get?workspace_id=ws1", nil)
	if code != 200 || out["source"] != "defaut" || !strings.Contains(out["instructions"].(string), "Tu PRÉPARES") {
		t.Fatalf("défauts : %d %v", code, out)
	}
	code, out, _ = e.do(t, "POST", "/api/veridian/mail.drafts.settings.set", map[string]any{"workspace_id": ws, "settings": map[string]any{
		"ton": "tu", "longueur": "court", "offre": "Audit gratuit", "signature": "Hugo", "cas": []any{"devis", "rendez-vous"}, "consignes": "Pas de prix"}})
	if code != 200 || out["source"] != "espace" {
		t.Fatalf("espace : %d %v", code, out)
	}
	code, out, _ = e.do(t, "POST", "/api/veridian/mail.drafts.settings.set", map[string]any{"workspace_id": ws, "profile_id": "prof1", "settings": map[string]any{
		"ton": "vous", "longueur": "long", "cas": []any{"toutes"}}})
	if code != 200 || out["source"] != "boite" || out["settings"].(map[string]any)["ton"] != "vous" {
		t.Fatalf("boîte : %d %v", code, out)
	}
	if out["settings"].(map[string]any)["offre"] != "" {
		t.Fatalf("la boîte garde ses consignes en entier (pas de fusion) : %v", out["settings"])
	}
	code, out, _ = e.do(t, "POST", "/api/veridian/mail.drafts.settings.set", map[string]any{"workspace_id": ws, "profile_id": "prof1", "reset": true})
	if code != 200 || out["source"] != "espace" || out["settings"].(map[string]any)["ton"] != "tu" {
		t.Fatalf("reset : la boîte reprend l'espace : %d %v", code, out)
	}
	for name, s := range map[string]map[string]any{
		"ton inconnu":       {"ton": "vous-autres"},
		"cas inconnu":       {"cas": []any{"chaud"}},
		"cas vides":         {"cas": []any{}},
		"offre trop longue": {"offre": strings.Repeat("o", 501)},
	} {
		code, out, _ := e.do(t, "POST", "/api/veridian/mail.drafts.settings.set", map[string]any{"workspace_id": ws, "settings": s})
		if code != 400 {
			t.Errorf("%s : %d %v (attendu 400)", name, code, out)
		}
	}
}
