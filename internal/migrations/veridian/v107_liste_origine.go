package veridian

// V107 (01/01/2027, fiche 126) : quelle app a mis ce contact dans cette liste. `listes.retirer` ne retire que ce que la même app y avait mis,
// et la ligne garde la trace du retrait. `reference` : l'identifiant donné par l'app (le SIREN pour Prospection). Ce qui était dans une liste
// avant cette table n'a pas d'origine connue : il ne se retire pas par cette voie.
//
// L'origine suit contact_lists, quel que soit l'écran ou l'API qui écrit : sorti de la liste, un déclencheur la ferme (remis ensuite à la main,
// l'app ne peut plus le retirer) ; ligne supprimée avec le contact, la clé étrangère l'emporte et l'adresse ne reste pas ici.
func init() {
	Register(Spec{Number: 107, Lot: "Actions", Name: "liste_origine", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_liste_origine (
			email      VARCHAR(255) NOT NULL,
			list_id    VARCHAR(32) NOT NULL,
			app        VARCHAR(64) NOT NULL,
			reference  VARCHAR(64) NOT NULL,
			ajoute_le  TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
			retire_le  TIMESTAMPTZ,
			retire_par VARCHAR(36),
			CONSTRAINT veridian_liste_origine_pkey PRIMARY KEY (email, list_id, app),
			CONSTRAINT veridian_liste_origine_liste_fkey FOREIGN KEY (email, list_id) REFERENCES contact_lists (email, list_id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_veridian_liste_origine_reference ON veridian_liste_origine (list_id, app, reference)`,
		`CREATE OR REPLACE FUNCTION veridian_liste_origine_suivre()
		RETURNS TRIGGER AS $$
		BEGIN
			UPDATE veridian_liste_origine SET retire_le = clock_timestamp() WHERE email = NEW.email AND list_id = NEW.list_id AND retire_le IS NULL;
			RETURN NULL;
		END;
		$$ LANGUAGE plpgsql`,
		`CREATE OR REPLACE TRIGGER veridian_liste_origine_sortie AFTER UPDATE OF deleted_at ON contact_lists FOR EACH ROW
			WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION veridian_liste_origine_suivre()`,
	}})
}
