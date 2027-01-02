package mcp

import (
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Corbeille (fiche 137). Le droit exact dépend du genre (contacts ou campagnes) : la route le vérifie.
var corbeilleTools = []tool{
	{Name: "trash_list", Description: "Liste les contacts ou les campagnes supprimes, restaurables 30 jours au moins.", Resource: domain.PermissionResourceContacts,
		Method: http.MethodGet, Path: "/api/veridian/corbeille.list",
		Props: map[string]any{"genre": str("contact ou campagne"), "recherche": str("adresse, nom ou identifiant")}, Required: []string{"genre"}},
	{Name: "trash_restore", Description: "Restaure un contact ou une campagne supprimes, avec listes, historique et refus. Aucun mail ne part, aucune sequence ne demarre.",
		Resource: domain.PermissionResourceContacts, Write: true, Method: http.MethodPost, Path: "/api/veridian/corbeille.restaurer",
		Props: map[string]any{"id": str("entree de la corbeille (trash_list)")}, Required: []string{"id"}},
	{Name: "trash_empty", Description: "Efface pour de bon une entree de la corbeille : plus aucune restauration possible. Exige confirme=true.",
		Resource: domain.PermissionResourceContacts, Write: true, Destructive: true, Method: http.MethodPost, Path: "/api/veridian/corbeille.vider",
		Props: map[string]any{"id": str("entree de la corbeille"), "confirme": map[string]any{"type": "boolean", "description": "true : effacement definitif voulu"}}, Required: []string{"id", "confirme"}},
}

func init() { catalog = append(catalog, corbeilleTools...) }
