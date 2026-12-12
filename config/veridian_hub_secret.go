package config

// veridianHubAPISecret : secret Hub <-> Mail en service. Rotation sans coupure (VER-283, étape c) : HUB_API_SECRET_COURANT,
// posé au chemin de la tâche, l'emporte sur HUB_API_SECRET (Variable du job, l'ancien) ; absent, rien ne change.
// Le choix vit dans le code : un gabarit Nomad à variables imbriquées a rendu HUB_API_SECRET vide en prod (12/12/2026).
func veridianHubAPISecret(courant, job string) string {
	if courant != "" {
		return courant
	}
	return job
}
