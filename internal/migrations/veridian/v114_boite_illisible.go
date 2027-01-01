package veridian

// V114 (01/01/2027, fiche 134) : date du PREMIER refus d'une boîte de réponses, durable. Une relance ne part pas pendant qu'une
// boîte de réponses refuse son mot de passe depuis plus d'une heure (veridian_retenue_illisible.go). refused_at (V106) est repoussée
// à chaque refus, elle ne dit donc pas depuis quand la boîte est refusée. NULL = refus antérieur à cette migration : aucune retenue
// n'en découle (dans le doute, on envoie comme avant). Expand seulement : une colonne nullable.
//
// Reprise des refus déjà en cours au déploiement : leur date est fixée à leur dernier refus. Un refus se répète au plus toutes les
// 60 minutes (rythme de boxpassword), donc ce dernier refus date de moins d'une heure pour une boîte encore refusée : la retenue
// commence au plus tard une heure après le démarrage, et non jamais. La table ne compte que les boîtes refusées (une ligne par boîte).
func init() {
	Register(Spec{Number: 114, Lot: "Lecture", Name: "boite_illisible", Workspace: []string{
		`ALTER TABLE veridian_box_refusal ADD COLUMN IF NOT EXISTS first_refused_at TIMESTAMPTZ`,
		`UPDATE veridian_box_refusal SET first_refused_at = refused_at WHERE first_refused_at IS NULL`,
	}})
}
