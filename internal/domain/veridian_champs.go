package domain

// ErrChampRefuse : une valeur reçue sans identité d'opérateur porte un modèle ou du balisage. Refus 400, sans stockage.
type ErrChampRefuse struct {
	Champ string
}

func (e *ErrChampRefuse) Error() string {
	return "champ refusé : " + e.Champ + " contient un modèle ou du balisage, ce qui n'est pas accepté ici"
}
