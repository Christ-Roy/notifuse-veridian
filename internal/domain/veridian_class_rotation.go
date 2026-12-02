package domain

// Veridian — TOURNIQUET DE CLASSE (02/12/2026). Un lot déjà trié par VeridianSelectFairBatch (priorité, relances,
// tourniquet entre sources) peut faire partir plusieurs envois de suite vers la même clé destinataire : une classe,
// ou un éditeur de passerelle (security_gateway/mailinblack…). VeridianRotateByKey réordonne le lot pour qu'un envoi
// ne reparte pas de la clé du précédent, SANS sortir de son palier (priorité, relance ou J0).
//
// Équité : on ne regarde que les `window` premières entrées restantes du palier. La tête n'est dépassée qu'une fois
// de suite au plus (au tour suivant, sa clé diffère du dernier envoi et elle part) : pas de famine. L'ordre entre
// entrées d'une même source peut varier dans la fenêtre ; elles restent dans leur palier.

// VeridianRotateByKey : lot réordonné. last = clé du dernier envoi précédent (vide = aucun). keyOf doit être pur
// pendant l'appel. window <= 1 : aucun réordonnancement (sortie identique à l'entrée).
func VeridianRotateByKey(entries []*EmailQueueEntry, last string, keyOf func(*EmailQueueEntry) string, window int) []*EmailQueueEntry {
	out := make([]*EmailQueueEntry, 0, len(entries))
	if window <= 1 || keyOf == nil {
		return append(out, entries...)
	}
	lastKey := last
	for start := 0; start < len(entries); {
		// palier contigu : même priorité et même statut de relance
		end := start + 1
		for end < len(entries) && entries[end].Priority == entries[start].Priority &&
			entries[end].VeridianFollowup == entries[start].VeridianFollowup {
			end++
		}
		remaining := append([]*EmailQueueEntry(nil), entries[start:end]...)
		for len(remaining) > 0 {
			pick := 0
			found := false
			limit := window
			if limit > len(remaining) {
				limit = len(remaining)
			}
			for j := 0; j < limit; j++ {
				if keyOf(remaining[j]) != lastKey {
					pick, found = j, true
					break
				}
			}
			if !found {
				pick = 0
			}
			chosen := remaining[pick]
			remaining = append(remaining[:pick], remaining[pick+1:]...)
			out = append(out, chosen)
			lastKey = keyOf(chosen)
		}
		start = end
	}
	return out
}
