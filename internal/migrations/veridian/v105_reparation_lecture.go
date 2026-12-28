package veridian

// V105 (28/12/2026, fiche 123) : ce que Mail a essayé pour lire une boîte refusée. Une ligne par boîte et par mot de passe d'envoi : un essai
// refusé ne se rejoue jamais, ni après un redémarrage, ni par une seconde copie de l'app (Google bloque un compte trop souvent refusé).
// Aucun mot de passe en clair : une empreinte HMAC de celui de l'envoi, et l'ancien mot de passe de lecture chiffré avec la clé de l'instance.
func init() {
	Register(Spec{Number: 105, Lot: "Lecture", Name: "reparation_lecture", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_box_repair (
			integration_id      VARCHAR(36) NOT NULL,
			sending_fingerprint CHAR(64) NOT NULL CHECK (sending_fingerprint ~ '^[0-9a-f]{64}$'),
			outcome             TEXT NOT NULL CHECK (outcome IN ('trying', 'accepted', 'refused', 'unclear')),
			tried_at            TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
			attempts            INTEGER NOT NULL DEFAULT 1,
			previous_password   TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (integration_id, sending_fingerprint)
		)`,
	}})
}
