package veridian

// V106 (29/12/2026, fiche 123) : une boîte dont le serveur refuse le mot de passe est relevée de moins en moins souvent. L'état est en base :
// ni un redémarrage ni un changement de copie meneuse ne remet le rythme à zéro. La ligne disparaît dès que la boîte est lue.
func init() {
	Register(Spec{Number: 106, Lot: "Lecture", Name: "releves_espacees", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_box_refusal (
			integration_id VARCHAR(36) PRIMARY KEY,
			fingerprint    CHAR(64) NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
			refusals       INTEGER NOT NULL CHECK (refusals > 0),
			refused_at     TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
			next_try_at    TIMESTAMPTZ NOT NULL
		)`,
	}})
}
