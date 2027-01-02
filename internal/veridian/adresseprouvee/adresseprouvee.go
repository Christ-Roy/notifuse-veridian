// Package adresseprouvee garde, pour chaque personne, l'adresse que le Hub a attestée (fiche 139). Le Hub n'atteste pas toutes celles qu'il envoie :
// l'administration ouvre des espaces avant la première connexion, et change des adresses sans que la personne ait rien confirmé.
// Seule l'empreinte est gardée, et elle part avec la personne. Une adresse qui change après coup n'est plus attestée, sans rien à écrire.
package adresseprouvee

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"strings"
)

// JointureSQL rattache `p` à la personne `u` quand son adresse ACTUELLE est celle que le Hub a attestée.
const JointureSQL = `LEFT JOIN veridian_adresse_prouvee p ON p.user_id = u.id AND p.empreinte = encode(sha256(convert_to(lower(btrim(u.email)), 'UTF8')), 'hex')`

// Noter enregistre l'attestation : adresse est celle que le Hub a présentée, pas celle de notre fiche.
func Noter(ctx context.Context, systeme *sql.DB, userID, adresse string) error {
	a := strings.ToLower(strings.TrimSpace(adresse))
	if systeme == nil || userID == "" || a == "" {
		return nil
	}
	h := sha256.Sum256([]byte(a))
	_, err := systeme.ExecContext(ctx, `INSERT INTO veridian_adresse_prouvee (user_id, empreinte) VALUES ($1, $2)
		ON CONFLICT ON CONSTRAINT veridian_adresse_prouvee_pk DO UPDATE SET empreinte = EXCLUDED.empreinte, prouvee_le = now()
		WHERE veridian_adresse_prouvee.empreinte <> EXCLUDED.empreinte`, userID, hex.EncodeToString(h[:]))
	return err
}
