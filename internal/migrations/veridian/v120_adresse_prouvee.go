package veridian

// V120 (02/01/2027, fiche 139) : l'adresse de chaque personne que le Hub a attestée, en empreinte. Elle part avec la personne. Expand seulement.
func init() {
	Register(Spec{Number: 120, Lot: "Adresse", Name: "adresse_prouvee", System: []string{
		`CREATE TABLE IF NOT EXISTS veridian_adresse_prouvee (
			user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			empreinte  TEXT NOT NULL,
			prouvee_le TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT veridian_adresse_prouvee_pk PRIMARY KEY (user_id)
		)`,
	}})
}
