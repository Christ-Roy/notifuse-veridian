package veridian

// V116 (02/01/2027, fiche 136) : ce qui reste d'un refus quand la fiche du contact est effacée. Une empreinte de l'adresse (celle de
// adressesmortes.Empreinte), un motif, une date : ni adresse, ni nom. Le déclencheur rend son statut à une adresse qui revient dans une
// liste, quel que soit le chemin (console, API, import, réservoir, autre app) ; une ligne qui existe déjà fait foi et n'est pas touchée.
// « pending » passe pour une désinscription : c'est la personne qui se réinscrit, et elle doit confirmer.
// Expand seulement : une table, un index, un déclencheur. Une image antérieure lit et écrit comme avant.
func init() {
	Register(Spec{Number: 116, Lot: "Refus", Name: "refus_empreinte", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_refus (
			empreinte   TEXT NOT NULL,
			motif       TEXT NOT NULL,
			list_id     TEXT NOT NULL DEFAULT '',
			constate_le TIMESTAMPTZ NOT NULL,
			garde_le    TIMESTAMPTZ NOT NULL DEFAULT now(),
			CONSTRAINT veridian_refus_pk PRIMARY KEY (empreinte, motif, list_id),
			CONSTRAINT veridian_refus_motif_ck CHECK (motif IN ('desinscrit', 'plainte', 'rebond', 'reponse', 'opposition')),
			CONSTRAINT veridian_refus_liste_ck CHECK ((motif = 'desinscrit') = (list_id <> ''))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_vmm_reponse_humaine_de ON veridian_mail_message (from_addr, COALESCE(received_at, occurred_at) DESC)
			WHERE direction = 'in' AND kind = 'reply_human'`,
		`CREATE OR REPLACE FUNCTION veridian_refus_rendre()
		RETURNS TRIGGER AS $$
		DECLARE garde TEXT;
		BEGIN
			SELECT r.motif INTO garde FROM veridian_refus r
			 WHERE r.empreinte = encode(sha256(convert_to(lower(btrim(NEW.email, E' \t\r\n')), 'UTF8')), 'hex')
			   AND (r.motif IN ('plainte', 'rebond') OR (r.motif = 'desinscrit' AND r.list_id = NEW.list_id))
			 ORDER BY CASE r.motif WHEN 'plainte' THEN 0 WHEN 'rebond' THEN 1 ELSE 2 END LIMIT 1;
			IF garde IS NULL OR (garde = 'desinscrit' AND NEW.status = 'pending')
			   OR EXISTS (SELECT 1 FROM contact_lists cl WHERE cl.email = NEW.email AND cl.list_id = NEW.list_id) THEN
				RETURN NEW;
			END IF;
			NEW.status := CASE garde WHEN 'plainte' THEN 'complained' WHEN 'rebond' THEN 'bounced' ELSE 'unsubscribed' END;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql`,
		`CREATE OR REPLACE TRIGGER veridian_refus_rendre BEFORE INSERT ON contact_lists FOR EACH ROW
			WHEN (NEW.status IN ('active', 'pending')) EXECUTE FUNCTION veridian_refus_rendre()`,
	}})
}
