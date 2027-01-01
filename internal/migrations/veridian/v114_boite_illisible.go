package veridian

// V114 (01/01/2027, fiche 134) : attente de rattrapage d'une boîte de réponses, durable. Une ligne par boîte qui a refusé son mot de
// passe et n'a pas encore été relue en entier : « depuis » est le premier refus, et ne bouge plus tant que la ligne existe. Ni un
// redémarrage, ni un changement de chef, ni un nouveau mot de passe ne la remettent à zéro. Effacée seulement par un cycle « rattrapé ».
//
// Reprise au déploiement : une ligne par boîte aujourd'hui refusée (veridian_box_refusal), datée de son dernier refus : au plus tard
// une heure après le démarrage, la retenue peut commencer (le refus se répète au plus toutes les 60 minutes). Expand seulement.
func init() {
	Register(Spec{Number: 114, Lot: "Lecture", Name: "boite_illisible", Workspace: []string{
		`CREATE TABLE IF NOT EXISTS veridian_box_catch_up (
			integration_id TEXT PRIMARY KEY,
			depuis         TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`INSERT INTO veridian_box_catch_up (integration_id, depuis)
			SELECT integration_id, refused_at FROM veridian_box_refusal
			ON CONFLICT DO NOTHING`,
	}})
}
