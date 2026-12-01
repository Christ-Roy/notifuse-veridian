// Package classifsql porte le SQL de la colonne d'intérêt (fiche 104, contrat veridian-classifieur v1). Paquet feuille, comme archivesql.
//
// Expand seulement : cinq colonnes nullables sur veridian_mail_message et deux index partiels. Une réponse non classée n'a pas
// de interest_at ; un auto-répondeur classé porte interest_label = 'auto_reponse' et interest_score NULL.
package classifsql

// Statements : une migration par espace, additive et idempotente.
var Statements = []string{
	`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS interest_label TEXT`,
	`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS interest_score REAL`,
	`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS interest_probs JSONB`,
	`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS interest_model TEXT`,
	`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS interest_at TIMESTAMPTZ`,
	// File du worker : les reçus non classés, du plus récent au plus ancien.
	`CREATE INDEX IF NOT EXISTS idx_vmm_interest_pending ON veridian_mail_message (occurred_at DESC, seq DESC)
		WHERE direction = 'in' AND interest_at IS NULL AND duplicate_of IS NULL AND kind IN ('reply_human', 'reply_auto', 'other')`,
	// Réponses non traitées triées par intérêt (mail.priorities, mail.list sort=interest).
	`CREATE INDEX IF NOT EXISTS idx_vmm_interest_open ON veridian_mail_message (COALESCE(interest_score, -1) DESC, occurred_at DESC, seq DESC)
		WHERE direction = 'in' AND handled_at IS NULL`,
}
