package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func rotEntry(id, source, key string, prio int, followup bool) *EmailQueueEntry {
	return &EmailQueueEntry{ID: id, SourceID: source, Priority: prio, VeridianFollowup: followup}
}

func rotKeys(out []*EmailQueueEntry, keyOf map[string]string) []string {
	ks := make([]string, 0, len(out))
	for _, e := range out {
		ks = append(ks, keyOf[e.ID])
	}
	return ks
}

// Un lot de 18 passerelles dont 4 MailInBlack, 3 Vade… : aucun envoi ne repart de l'éditeur précédent tant qu'un autre existe.
func TestVeridianRotateByKey_AlternatesKeys(t *testing.T) {
	keys := map[string]string{}
	var lot []*EmailQueueEntry
	editors := []string{"mailinblack", "mailinblack", "mailinblack", "mailinblack", "vade", "vade", "vade", "pphosted", "xefi"}
	for i, ed := range editors {
		id := string(rune('a' + i))
		keys[id] = "security_gateway/" + ed
		lot = append(lot, rotEntry(id, "auto-1", keys[id], 5, false))
	}
	out := VeridianRotateByKey(lot, "", func(e *EmailQueueEntry) string { return keys[e.ID] }, 8)
	assert.Len(t, out, len(lot), "chaque entrée une seule fois")
	seen := map[string]bool{}
	for _, e := range out {
		assert.False(t, seen[e.ID], "doublon")
		seen[e.ID] = true
	}
	got := rotKeys(out, keys)
	for i := 1; i < len(got); i++ {
		if got[i-1] == "security_gateway/mailinblack" && got[i] == "security_gateway/mailinblack" {
			t.Fatalf("deux MailInBlack de suite à la position %d : %v", i, got)
		}
	}
}

// Mutant : fenêtre 1 (tourniquet coupé) : la série d'origine reste.
func TestVeridianRotateByKey_MutantNoRotationKeepsSeries(t *testing.T) {
	keys := map[string]string{"a": "k1", "b": "k1", "c": "k2"}
	lot := []*EmailQueueEntry{rotEntry("a", "s", "k1", 5, false), rotEntry("b", "s", "k1", 5, false), rotEntry("c", "s", "k2", 5, false)}
	out := VeridianRotateByKey(lot, "", func(e *EmailQueueEntry) string { return keys[e.ID] }, 1)
	assert.Equal(t, []string{"k1", "k1", "k2"}, rotKeys(out, keys))
}

// Les paliers ne se mélangent pas : une relance reste devant le J0, même si cela casse l'alternance.
func TestVeridianRotateByKey_KeepsTiers(t *testing.T) {
	keys := map[string]string{"r1": "k1", "r2": "k2", "j1": "k2", "j2": "k1"}
	lot := []*EmailQueueEntry{
		rotEntry("r1", "auto", "k1", 5, true),
		rotEntry("r2", "auto", "k2", 5, true),
		rotEntry("j1", "auto", "k2", 5, false),
		rotEntry("j2", "auto", "k1", 5, false),
	}
	out := VeridianRotateByKey(lot, "", func(e *EmailQueueEntry) string { return keys[e.ID] }, 8)
	ids := []string{}
	for _, e := range out {
		ids = append(ids, e.ID)
	}
	assert.Equal(t, []string{"r1", "r2"}, ids[:2], "les relances passent avant les J0")
	assert.ElementsMatch(t, []string{"j1", "j2"}, ids[2:], "les J0 restent dans leur palier")
}

// Pas de famine : la tête part au plus tard après une autre sortie.
func TestVeridianRotateByKey_HeadNeverStarved(t *testing.T) {
	keys := map[string]string{"h": "k1", "x1": "k2", "x2": "k2", "x3": "k2"}
	lot := []*EmailQueueEntry{
		rotEntry("h", "A", "k1", 5, false),
		rotEntry("x1", "B", "k2", 5, false),
		rotEntry("x2", "C", "k2", 5, false),
		rotEntry("x3", "D", "k2", 5, false),
	}
	out := VeridianRotateByKey(lot, "k1", func(e *EmailQueueEntry) string { return keys[e.ID] }, 8)
	assert.Equal(t, "x1", out[0].ID, "le dernier envoi est k1 : on prend la première autre clé")
	pos := -1
	for i, e := range out {
		if e.ID == "h" {
			pos = i
		}
	}
	assert.LessOrEqual(t, pos, 1, "la tête part au plus tard au deuxième rang")
}
