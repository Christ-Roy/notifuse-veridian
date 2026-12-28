package veridian

// V104 (28/12/2026, fiche 124) : liste commune des adresses mortes, dans la base système. L'adresse elle-même n'y est jamais écrite,
// seulement son empreinte SHA-256 : la liste sert à tous les espaces, elle ne doit rien dire des contacts de l'un à l'autre.
func init() {
	Register(Spec{Number: 104, Lot: "Mortes", Name: "adresses_mortes", System: []string{
		`CREATE TABLE IF NOT EXISTS veridian_adresse_morte (
			empreinte CHAR(64) PRIMARY KEY CHECK (empreinte ~ '^[0-9a-f]{64}$'),
			motif TEXT NOT NULL CHECK (motif IN ('boite_inexistante', 'domaine_sans_boite', 'piege')),
			constate_le TIMESTAMPTZ NOT NULL,
			maj_le TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
			retiree BOOLEAN NOT NULL DEFAULT FALSE,
			par TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_vam_maj ON veridian_adresse_morte (maj_le, empreinte)`,
		// Pièges par domaine, déposés par ODH : le domaine y est en clair, il ne désigne personne.
		`CREATE TABLE IF NOT EXISTS veridian_domaine_piege (
			domaine TEXT PRIMARY KEY CHECK (domaine = lower(domaine) AND domaine LIKE '%.%'),
			constate_le TIMESTAMPTZ NOT NULL,
			maj_le TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
			retiree BOOLEAN NOT NULL DEFAULT FALSE
		)`,
	}})
}
