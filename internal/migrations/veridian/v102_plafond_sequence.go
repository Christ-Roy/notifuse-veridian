package veridian

// V102 (28/12/2026, fiche 122) : plafond du jour d'une séquence, posé par le parcours gratuit du Hub. Une séquence sans ligne n'est
// jamais concernée. hub_compte = dernier total de personnes intéressées que le Hub a accepté (événement reponse.interessee).
// L'index sert ce total. Expand seulement.
func init() {
	Register(Spec{Number: 102, Lot: "PlafSeq", Name: "plafond_sequence", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_automation_daily_cap (
			automation_id VARCHAR(36) PRIMARY KEY,
			daily_cap INTEGER NOT NULL CHECK (daily_cap BETWEEN 1 AND 200),
			hub_compte INTEGER NOT NULL DEFAULT 0,
			par TEXT NOT NULL DEFAULT '',
			cree_le TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			maj_le TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_vmm_interesses_sequence ON veridian_mail_message ((link->>'automation_id'))
			WHERE direction = 'in' AND interest_label IN ('achat', 'rdv', 'devis')`,
	}})
}
