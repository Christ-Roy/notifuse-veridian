package veridian

// V107 (01/01/2027, fiche 126) : quelle app a mis ce contact dans cette liste. `listes.retirer` ne retire que ce que la même app y avait mis,
// et la ligne garde la trace du retrait. `reference` : l'identifiant donné par l'app (le SIREN pour Prospection). Ce qui était dans une liste
// avant cette table n'a pas d'origine connue : il ne se retire pas par cette voie.
func init() {
	Register(Spec{Number: 107, Lot: "Actions", Name: "liste_origine", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_liste_origine (
			email      VARCHAR(255) NOT NULL,
			list_id    VARCHAR(32) NOT NULL,
			app        VARCHAR(64) NOT NULL,
			reference  VARCHAR(64) NOT NULL,
			ajoute_le  TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
			retire_le  TIMESTAMPTZ,
			retire_par VARCHAR(36),
			CONSTRAINT veridian_liste_origine_pkey PRIMARY KEY (email, list_id, app)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_veridian_liste_origine_reference ON veridian_liste_origine (list_id, app, reference)`,
	}})
}
