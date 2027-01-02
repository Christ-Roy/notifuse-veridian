package veridian

// V119 (02/01/2027, fiche 139) : les refus des prospects d'un compte effacé, rattachés à la société par empreinte. Ni adresse, ni nom, ni espace :
// une empreinte de la société, une empreinte du prospect, un motif, une date. Expand seulement : deux tables système.
func init() {
	Register(Spec{Number: 119, Lot: "RefSoc", Name: "refus_societe", System: []string{
		`CREATE TABLE IF NOT EXISTS veridian_refus_societe (
			cle         TEXT NOT NULL,
			empreinte   TEXT NOT NULL,
			motif       TEXT NOT NULL,
			constate_le TIMESTAMPTZ NOT NULL,
			garde_le    TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT veridian_refus_societe_pk PRIMARY KEY (cle, empreinte, motif),
			CONSTRAINT veridian_refus_societe_motif_ck CHECK (motif IN ('plainte', 'opposition'))
		)`,
		`CREATE TABLE IF NOT EXISTS veridian_refus_rendu (
			workspace_id TEXT NOT NULL,
			cle          TEXT NOT NULL,
			rendu_le     TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT veridian_refus_rendu_pk PRIMARY KEY (workspace_id, cle)
		)`,
	}})
}
