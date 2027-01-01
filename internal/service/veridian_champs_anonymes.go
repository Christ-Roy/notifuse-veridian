package service

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// veridianMarqueursRefus : ce qu'une valeur anonyme ne peut pas porter. « {{ » et « {% » sont lus par Liquid au rendu,
// « < » et « > » par le balisage des modèles.
var veridianMarqueursRefus = []string{"{{", "{%", "<", ">"}

// veridianChampsAnonymes parcourt la fiche reçue (champs natifs et personnalisés, y compris imbriqués) et refuse la
// première valeur qui porte un marqueur. Rien n'est nettoyé en silence : l'appelant reçoit un refus clair.
func veridianChampsAnonymes(contact domain.Contact) error {
	brut, err := json.Marshal(contact)
	if err != nil {
		return err
	}
	var arbre interface{}
	if err := json.Unmarshal(brut, &arbre); err != nil {
		return err
	}
	return veridianCherche(arbre, "contact")
}

func veridianCherche(v interface{}, chemin string) error {
	switch x := v.(type) {
	case string:
		for _, m := range veridianMarqueursRefus {
			if strings.Contains(x, m) {
				return &domain.ErrChampRefuse{Champ: chemin}
			}
		}
	case map[string]interface{}:
		for k, sub := range x {
			if err := veridianCherche(sub, chemin+"."+k); err != nil {
				return err
			}
		}
	case []interface{}:
		for i, sub := range x {
			if err := veridianCherche(sub, chemin+"["+strconv.Itoa(i)+"]"); err != nil {
				return err
			}
		}
	}
	return nil
}

// veridianContactIntrouvable : seule cette erreur autorise l'écriture d'une fiche. Toute autre erreur de lecture
// (base en panne) est une réponse inconnue : on n'écrit pas à l'aveugle.
func veridianContactIntrouvable(err error) bool {
	return errors.Is(err, domain.ErrContactNotFound)
}
