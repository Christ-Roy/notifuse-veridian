package veridian

// V112 (01/01/2027, fiche 132) : levée « Recontacter » d'une personne qui a répondu. Une ligne par contact (la dernière
// levée). Elle ne vaut que pour la réponse qu'elle a vue (reponse_vue_le) : une réponse plus récente bloque de nouveau.
// Expand seulement : une table neuve, clés nommées pour la base partagée, pas de clé étrangère, aucun verrou de table.
func init() {
	Register(Spec{Number: 112, Lot: "Recontac", Name: "levee_recontact", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_contact_levee (
			contact_email  TEXT NOT NULL,
			levee_le       TIMESTAMPTZ NOT NULL DEFAULT now(),
			levee_par      TEXT NOT NULL,
			par_genre      TEXT NOT NULL DEFAULT 'personne',
			reponse_vue_le TIMESTAMPTZ NOT NULL,
			CONSTRAINT veridian_contact_levee_pk PRIMARY KEY (contact_email),
			CONSTRAINT veridian_contact_levee_par_ck CHECK (levee_par <> ''),
			CONSTRAINT veridian_contact_levee_genre_ck CHECK (par_genre IN ('personne', 'cle'))
		)`,
	}})
}
