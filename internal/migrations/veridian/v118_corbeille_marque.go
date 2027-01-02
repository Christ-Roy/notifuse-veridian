package veridian

// V118 (02/01/2027, fiche 137) : la marque « en cours de restauration » est portée par la ligne de la corbeille, plus par un réglage de
// transaction. La base partagée interdit tout réglage posé par le code des espaces : c'est la barrière entre clients, elle ne s'élargit pas
// pour une fonction. La marque est posée puis retirée dans la même transaction : aucune autre ne la voit, un arrêt en route l'annule.
// Expand seulement : une colonne avec défaut, un index partiel (vide hors restauration), la fonction et le déclencheur de V117 remplacés.
func init() {
	Register(Spec{Number: 118, Lot: "Corbeil", Name: "corbeille_marque", Workspace: []string{
		`ALTER TABLE veridian_corbeille ADD COLUMN IF NOT EXISTS en_cours BOOLEAN NOT NULL DEFAULT false`,
		`CREATE INDEX IF NOT EXISTS idx_veridian_corbeille_en_cours ON veridian_corbeille (cle) WHERE en_cours`,
		`CREATE OR REPLACE FUNCTION veridian_corbeille_silence()
		RETURNS TRIGGER AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM veridian_corbeille WHERE en_cours AND cle = NEW.email) THEN
				RETURN NULL;
			END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql`,
		`CREATE OR REPLACE TRIGGER veridian_corbeille_silence BEFORE INSERT ON contact_timeline FOR EACH ROW
			EXECUTE FUNCTION veridian_corbeille_silence()`,
	}})
}
