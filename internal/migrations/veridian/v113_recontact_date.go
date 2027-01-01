package veridian

// V113 (01/01/2027, fiche 132) : date « Recontacter à partir du… » posée sur un contact qui a répondu (une ligne par
// contact, posée et retirée par un droit d'écriture : personne, IA ou clé). Index : la dernière réponse de confiance par
// personne (recherche par lower(contact_email), tri par date), utilisé par Bloque, la liste et le comptage. Expand seulement.
func init() {
	Register(Spec{Number: 113, Lot: "Recontac", Name: "recontact_date", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_contact_recontact (
			contact_email  TEXT NOT NULL,
			recontact_a    DATE NOT NULL,
			pose_par       TEXT NOT NULL,
			pose_par_genre TEXT NOT NULL DEFAULT 'personne',
			pose_le        TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT veridian_contact_recontact_pk PRIMARY KEY (contact_email),
			CONSTRAINT veridian_contact_recontact_par_ck CHECK (pose_par <> ''),
			CONSTRAINT veridian_contact_recontact_genre_ck CHECK (pose_par_genre IN ('personne', 'cle'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_vmm_reponse_humaine_email ON veridian_mail_message (lower(contact_email), COALESCE(received_at, occurred_at) DESC)
			WHERE direction = 'in' AND kind = 'reply_human'`,
	}})
}
