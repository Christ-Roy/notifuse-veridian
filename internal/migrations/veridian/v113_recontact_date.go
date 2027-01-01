package veridian

// V113 (01/01/2027, fiche 132) : date « Recontacter à partir du… » posée par une personne sur un contact qui a répondu.
// Une ligne par contact. Aucune date ne se pose toute seule : seule la personne l'écrit ou la retire. Expand seulement.
func init() {
	Register(Spec{Number: 113, Lot: "Recontac", Name: "recontact_date", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_contact_recontact (
			contact_email TEXT NOT NULL,
			recontact_a   DATE NOT NULL,
			pose_par      TEXT NOT NULL,
			pose_le       TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT veridian_contact_recontact_pk PRIMARY KEY (contact_email),
			CONSTRAINT veridian_contact_recontact_par_ck CHECK (pose_par <> '')
		)`,
	}})
}
