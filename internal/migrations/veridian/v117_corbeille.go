package veridian

// V117 (02/01/2027, fiche 137) : corbeille. Un contact ou une campagne supprimés y restent, restaurables 30 jours au moins. Le déclencheur
// sur contact_timeline est le verrou : tout ce qui inscrit dans une séquence part d'une ligne ajoutée à la chronologie, donc rien ne
// repart pendant une restauration. Réglage de transaction `veridian.corbeille`, posé par internal/veridian/corbeille seulement.
// Expand seulement : une table, deux index, un déclencheur qui ne joue que si ce réglage est posé.
func init() {
	Register(Spec{Number: 117, Lot: "Corbeil", Name: "corbeille", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_corbeille (
			id              TEXT NOT NULL,
			genre           TEXT NOT NULL,
			cle             TEXT NOT NULL,
			titre           TEXT NOT NULL DEFAULT '',
			contenu         JSONB NOT NULL,
			supprime_le     TIMESTAMPTZ NOT NULL DEFAULT now(),
			supprime_par    TEXT NOT NULL DEFAULT '',
			garde_au_moins  TIMESTAMPTZ NOT NULL DEFAULT now() + interval '30 days',
			restaure_le     TIMESTAMPTZ,
			restaure_par    TEXT NOT NULL DEFAULT '',
			CONSTRAINT veridian_corbeille_pk PRIMARY KEY (id),
			CONSTRAINT veridian_corbeille_genre_ck CHECK (genre IN ('contact', 'campagne'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_veridian_corbeille_liste ON veridian_corbeille (genre, supprime_le DESC) WHERE restaure_le IS NULL`,
		`CREATE OR REPLACE FUNCTION veridian_corbeille_silence()
		RETURNS TRIGGER AS $$
		BEGIN
			RETURN NULL;
		END;
		$$ LANGUAGE plpgsql`,
		`CREATE OR REPLACE TRIGGER veridian_corbeille_silence BEFORE INSERT ON contact_timeline FOR EACH ROW
			WHEN (current_setting('veridian.corbeille', true) = 'on') EXECUTE FUNCTION veridian_corbeille_silence()`,
	}})
}
