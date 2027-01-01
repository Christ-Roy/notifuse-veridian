package reservoir

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// verser : Prospection met n sociétés (SIREN 100000000 et suivants) dans une liste.
func (b *bench) verser(list, app string, n int) {
	b.t.Helper()
	require.Equal(b.t, 200, b.call("POST", "/api/veridian/contacts.intake", map[string]any{"workspace_id": "ws", "list_ids": []string{list}, "origin_app": app,
		"contacts": contacts(n, func(i int) string {
			return fmt.Sprintf(`{"email":"contact@societe%d.fr","siren":"%09d"}`, i, 100000000+i)
		})}, nil))
}

func (b *bench) retirer(body map[string]any) (int, DetachResult) {
	b.t.Helper()
	m := map[string]any{"workspace_id": "ws", "list_id": "reserve", "app": "prospection"}
	for k, v := range body {
		m[k] = v
	}
	var r DetachResult
	return b.call("POST", "/api/veridian/reservoir.detach", m, &r), r
}

const inListe = `SELECT count(*) FROM contact_lists WHERE list_id = $1 AND deleted_at IS NULL`

func TestDetach_RetireDUneListe_FicheEtAutresListesIntactes_Reversible(t *testing.T) {
	b := newBench(t)
	b.verser("reserve", "prospection", 5)
	b.verser("autre", "prospection", 5)
	st, r := b.retirer(map[string]any{"references": []string{"100000001", "100000002"}, "dry_run": true})
	require.Equal(t, 200, st)
	assert.Len(t, r.Removed, 2)
	assert.Equal(t, 5, b.count(inListe, "reserve"), "une simulation n'écrit rien")

	st, r = b.retirer(map[string]any{"references": []string{"100000001", "100000002"}})
	require.Equal(t, 200, st)
	assert.Equal(t, []string{"100000001", "100000002"}, r.Removed)
	assert.Equal(t, 3, b.count(inListe, "reserve"))
	assert.Equal(t, 5, b.count(inListe, "autre"))
	assert.Equal(t, 5, b.count(`SELECT count(*) FROM contacts`))
	assert.Equal(t, 2, b.count(`SELECT count(*) FROM veridian_liste_origine WHERE list_id = 'reserve' AND retire_le IS NOT NULL`), "la trace reste")

	st, r = b.retirer(map[string]any{"references": []string{"100000001"}})
	require.Equal(t, 200, st)
	assert.Equal(t, map[string]int{KeptAbsent: 1}, r.Kept, "rejoué : rien de plus")

	b.verser("reserve", "prospection", 5) // le segment s'élargit de nouveau
	assert.Equal(t, 5, b.count(inListe, "reserve"))
	assert.Equal(t, 0, b.count(`SELECT count(*) FROM veridian_liste_origine WHERE retire_le IS NOT NULL`))
}

func TestDetach_NeTouchePasCeQueLAppNaPasMis(t *testing.T) {
	b := newBench(t)
	// Société 0 : mise à la main (ou avant la table d'origine). Prospection la verse ensuite : elle n'en devient pas l'auteur.
	require.Equal(t, 200, b.call("POST", "/api/veridian/contacts.intake", map[string]any{"workspace_id": "ws", "list_ids": []string{"reserve"},
		"contacts": contacts(1, func(int) string { return `{"email":"contact@societe0.fr","siren":"100000000"}` })}, nil))
	b.verser("reserve", "prospection", 3)
	b.verser("autre", "crm", 3)
	st, r := b.retirer(map[string]any{"references": []string{"100000000", "999999999"}})
	require.Equal(t, 200, st)
	assert.Empty(t, r.Removed)
	assert.Equal(t, map[string]int{KeptUnknown: 2}, r.Kept)
	_, r = b.retirer(map[string]any{"list_id": "autre", "references": []string{"100000001"}})
	assert.Equal(t, map[string]int{KeptUnknown: 1}, r.Kept, "mise par le CRM")
	assert.Equal(t, 3, b.count(inListe, "reserve"))
	assert.Equal(t, 3, b.count(inListe, "autre"))
}

// Un humain reprend la main : sorti de la liste dans Mail puis remis par lui, le contact n'est plus à l'app.
func TestDetach_RemisALaMain_Reste(t *testing.T) {
	b := newBench(t)
	b.verser("reserve", "prospection", 3)
	b.exec(`UPDATE contact_lists SET deleted_at = NOW() WHERE email = 'contact@societe1.fr' AND list_id = 'reserve'`)
	assert.Equal(t, 1, b.count(`SELECT count(*) FROM veridian_liste_origine WHERE retire_le IS NOT NULL AND retire_par IS NULL`))
	b.exec(`UPDATE contact_lists SET deleted_at = NULL WHERE email = 'contact@societe1.fr' AND list_id = 'reserve'`)
	st, r := b.retirer(map[string]any{"references": []string{"100000001", "100000002"}})
	require.Equal(t, 200, st)
	assert.Equal(t, []string{"100000002"}, r.Removed)
	assert.Equal(t, map[string]int{KeptReadded: 1}, r.Kept)
	assert.Equal(t, 2, b.count(inListe, "reserve"))
}

// Une adresse dont on a demandé l'effacement ne reste pas dans la table d'origine, même sortie de la liste avant.
func TestDetach_ContactSupprime_AucuneOrigineNeReste(t *testing.T) {
	b := newBench(t)
	b.verser("reserve", "prospection", 3)
	b.verser("autre", "prospection", 3)
	_, r := b.retirer(map[string]any{"references": []string{"100000001"}})
	require.Len(t, r.Removed, 1)
	b.exec(`DELETE FROM contact_lists WHERE email = 'contact@societe1.fr'`)
	assert.Equal(t, 0, b.count(`SELECT count(*) FROM veridian_liste_origine WHERE email = 'contact@societe1.fr'`))
	assert.Equal(t, 4, b.count(`SELECT count(*) FROM veridian_liste_origine`), "les autres restent")
}

func TestDetach_GardeSequenceFileEtOppositions(t *testing.T) {
	b := newBench(t)
	b.verser("reserve", "prospection", 9)
	b.automation("s1", "sequence", onList("sequence"))
	b.exec(`INSERT INTO contact_automations (id, automation_id, contact_email, status) VALUES ('ca1', 's1', 'contact@societe1.fr', 'active'), ('ca8', 's1', 'contact@societe8.fr', 'completed')`)
	b.exec(`INSERT INTO email_queue (id, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload)
		VALUES ('q1', 'broadcast', 'b1', 'i1', 'smtp', 'contact@societe2.fr', 'm1', 't1', '{}')`)
	b.exec(`UPDATE contact_lists SET status = 'unsubscribed' WHERE email = 'contact@societe3.fr'`)
	b.exec(`UPDATE contact_lists SET status = 'bounced' WHERE email = 'contact@societe4.fr'`)
	b.exec(`UPDATE contact_lists SET status = 'complained' WHERE email = 'contact@societe5.fr'`)
	b.exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ('contact@societe6.fr', 'autre', 'unsubscribed')`)
	st, r := b.retirer(map[string]any{"references": []string{"100000001", "100000002", "100000003", "100000004", "100000005", "100000006", "100000007", "100000008"}})
	require.Equal(t, 200, st)
	assert.Equal(t, []string{"100000007", "100000008"}, r.Removed, "séquence terminée : elle sort")
	assert.Equal(t, map[string]int{KeptSequence: 1, KeptQueued: 1, "desinscrit": 2, "rebond": 1, "plainte": 1}, r.Kept)
	assert.Equal(t, 7, b.count(inListe, "reserve"))
	for _, d := range r.Details {
		assert.NotContains(t, d.Reference, "@")
	}
}

func TestDetach_ViderLaListeSeConfirme(t *testing.T) {
	b := newBench(t)
	b.verser("reserve", "prospection", 2)
	all := []string{"100000000", "100000001"}
	var e map[string]any
	require.Equal(t, 409, b.call("POST", "/api/veridian/reservoir.detach", map[string]any{"workspace_id": "ws", "list_id": "reserve", "app": "prospection", "references": all}, &e))
	assert.Equal(t, "viderait_la_liste", e["code"])
	assert.Equal(t, 2, b.count(inListe, "reserve"))
	st, r := b.retirer(map[string]any{"references": all, "allow_empty": true})
	require.Equal(t, 200, st)
	assert.Len(t, r.Removed, 2)
}

func TestDetach_DemandeInvalide(t *testing.T) {
	b := newBench(t)
	trop := make([]string, MaxDetach+1)
	for i := range trop {
		trop[i] = fmt.Sprintf("%09d", i)
	}
	for _, m := range []map[string]any{{"references": []string{}}, {"references": trop}, {"references": []string{"a b"}}, {"references": []string{"1"}, "app": ""},
		{"references": []string{"1"}, "list_id": ""}, {"references": []string{"1"}, "list_id": "inconnue"}} {
		st, _ := b.retirer(m)
		assert.Equal(t, 400, st)
	}
}
