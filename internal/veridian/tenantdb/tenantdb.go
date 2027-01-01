// Package tenantdb pose le contexte d'espace sous toute requête d'espace (fiche 119).
//
// Les 227 sites qui demandent la base d'un espace reçoivent un *sql.DB. Le contexte ne se pose donc pas site par
// site, où un seul oubli ferait une fuite entre clients, mais SOUS le *sql.DB :
//   - base dédiée : la connexion ne sert qu'un espace, elle le porte dès son ouverture (WithContext) ;
//   - base partagée : chaque espace a un *sql.DB sans connexion à lui, qui emprunte une vraie connexion le temps
//     d'une requête ou d'une transaction, après l'avoir mise à son espace (Pool).
//
// Mail et sa base sont à 5 à 9 ms l'un de l'autre (mesuré le 01/01/2027) : le contexte coûte zéro aller-retour dans
// le premier cas, un au plus dans le second. Une transaction par requête (BEGIN, SET LOCAL, COMMIT) en coûtait deux.
package tenantdb

import (
	"fmt"
	"regexp"
	"strings"
)

// Setting : le réglage PostgreSQL que lisent le défaut des colonnes workspace_id et les politiques RLS.
const Setting = "app.workspace_id"

// L'identifiant part dans du texte (DSN, SET n'accepte pas de paramètre) : rien d'autre que ces signes.
var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func check(workspaceID string) error {
	if !validID.MatchString(workspaceID) {
		return fmt.Errorf("tenantdb: identifiant d'espace refusé (%d caractères)", len(workspaceID))
	}
	return nil
}

// WithContext ajoute l'espace au DSN (forme URL) d'une base qui ne sert que lui : chaque connexion naît avec.
func WithContext(dsn, workspaceID string) (string, error) {
	if err := check(workspaceID); err != nil {
		return "", err
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + Setting + "=" + workspaceID, nil
}
