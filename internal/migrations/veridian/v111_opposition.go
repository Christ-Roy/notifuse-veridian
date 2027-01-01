package veridian

// V111 (01/01/2027, fiche 131) : opposition « ne m'écrivez plus » posée par une réponse humaine, qui bloque tout l'espace.
// Expand seulement : une table neuve (une ligne par contact, clés nommées pour la base partagée), et une colonne de
// marquage sur veridian_mail_message pour ne relire chaque réponse qu'une fois. Pas de clé étrangère vers le mail : la
// rétention de la boîte ne doit ni bloquer ni effacer une opposition. Aucun rattrapage : le worker ne relit que les
// réponses reçues après VERIDIAN_OPPOSITION_DEPUIS.
func init() {
	Register(Spec{Number: 111, Lot: "Opposit", Name: "opposition", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_contact_opposition (
			contact_email     TEXT NOT NULL,
			opposed_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
			source_message_id TEXT NOT NULL,
			motif             TEXT NOT NULL,
			phrase_chiffree   TEXT NOT NULL,
			annulee_at        TIMESTAMPTZ,
			annulee_par       TEXT NOT NULL DEFAULT '',
			CONSTRAINT veridian_contact_opposition_pk PRIMARY KEY (contact_email),
			CONSTRAINT veridian_contact_opposition_annulation_ck CHECK (annulee_at IS NULL OR annulee_par <> '')
		)`,
		`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS opposition_verifiee_at TIMESTAMPTZ`,
		`CREATE INDEX IF NOT EXISTS idx_vmm_opposition_pending ON veridian_mail_message (COALESCE(received_at, occurred_at))
			WHERE direction = 'in' AND kind = 'reply_human' AND opposition_verifiee_at IS NULL`,
	}})
}
