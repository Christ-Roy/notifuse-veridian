// Package corbeille garde ce qu'une personne supprime, contact ou campagne, et le rend (fiche 137, V117). Restaurer ne déclenche rien :
// ni séquence, ni envoi. Rien ne s'y efface tout seul ; « vider » efface pour de bon, à la demande.
package corbeille

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/veridian/refus"
)

const (
	Contact  = "contact"
	Campagne = "campagne"
	efface   = "DELETED_EMAIL" // ce que l'amont écrit à la place de l'adresse dans les journaux
)

var (
	ErrIntrouvable   = errors.New("introuvable")
	ErrDejaRestauree = errors.New("deja_restauree")
)

// Entree : une ligne de la corbeille, sans son contenu.
type Entree struct {
	ID           string    `json:"id"`
	Genre        string    `json:"genre"`
	Cle          string    `json:"cle"`
	Titre        string    `json:"titre"`
	SupprimeLe   time.Time `json:"supprime_le"`
	SupprimePar  string    `json:"supprime_par,omitempty"`
	GardeAuMoins time.Time `json:"garde_au_moins"`
}

// Tables d'un contact recopiées telles quelles, dans l'ordre où elles se remettent.
var tablesContact = []string{"contacts", "contact_lists", "contact_segments", "veridian_liste_origine", "veridian_contact_reply",
	"veridian_contact_opposition", "veridian_contact_levee", "veridian_contact_recontact"}

func colonneAdresse(table string) string {
	if strings.HasPrefix(table, "veridian_contact_") {
		return "contact_email"
	}
	return "email"
}

func transaction(ctx context.Context, db *sql.DB, f func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// JeterContact range un contact et garde ses refus (fiche 136), d'un seul tenant, AVANT son effacement. En erreur, rien n'a bougé et
// l'effacement ne doit pas continuer.
func JeterContact(ctx context.Context, db *sql.DB, email, par string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	err := transaction(ctx, db, func(tx *sql.Tx) error {
		var existe bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE email = $1)`, email).Scan(&existe); err != nil {
			return err
		}
		if existe {
			id := uuid.NewString()
			champs := []string{
				`'veridian_refus', (SELECT jsonb_agg(to_jsonb(x)) FROM veridian_refus x WHERE x.empreinte = ` + refus.EmpreinteSQL("$2::text") + `)`,
				`'messages', (SELECT jsonb_agg(x.id) FROM message_history x WHERE x.contact_email = $2)`,
				`'rebonds', (SELECT jsonb_agg(x.id) FROM inbound_webhook_events x WHERE x.recipient_email = $2)`,
			}
			for _, t := range tablesContact {
				champs = append(champs, `'`+t+`', (SELECT jsonb_agg(to_jsonb(x)) FROM `+t+` x WHERE x.`+colonneAdresse(t)+` = $2)`)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_corbeille (id, genre, cle, titre, supprime_par, contenu)
				SELECT $1, 'contact', $2, COALESCE((SELECT concat_ws(' ', c.first_name, c.last_name) FROM contacts c WHERE c.email = $2), ''), $3,
				       jsonb_build_object(`+strings.Join(champs, ", ")+`)`, id, email, par); err != nil {
				return err
			}
			// La chronologie change de nom au lieu d'être effacée : un UPDATE n'inscrit personne dans une séquence, un INSERT le ferait.
			if _, err := tx.ExecContext(ctx, `UPDATE contact_timeline SET email = 'corbeille:' || $1 WHERE email = $2`, id, email); err != nil {
				return err
			}
		}
		return refus.RetenirDans(ctx, tx, email)
	})
	if err != nil {
		return fmt.Errorf("corbeille : %w", err)
	}
	return nil
}

// JeterCampagne range une campagne avant sa suppression.
func JeterCampagne(ctx context.Context, db *sql.DB, id, par string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO veridian_corbeille (id, genre, cle, titre, supprime_par, contenu)
		SELECT $1, 'campagne', b.id, b.name, $3, jsonb_build_object('broadcasts', jsonb_build_array(to_jsonb(b))) FROM broadcasts b WHERE b.id = $2`,
		uuid.NewString(), id, par)
	if err != nil {
		return fmt.Errorf("corbeille : %w", err)
	}
	return nil
}

// Liste rend les entrées d'un genre, la plus récente d'abord.
func Liste(ctx context.Context, db *sql.DB, genre, recherche string, limite int) ([]Entree, error) {
	if limite <= 0 || limite > 200 {
		limite = 200
	}
	rows, err := db.QueryContext(ctx, `SELECT id, genre, cle, titre, supprime_le, supprime_par, garde_au_moins FROM veridian_corbeille
		WHERE genre = $1 AND restaure_le IS NULL AND ($2 = '' OR position(lower($2) in lower(cle || ' ' || titre)) > 0)
		ORDER BY supprime_le DESC, id LIMIT $3`, genre, strings.TrimSpace(recherche), limite)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Entree{}
	for rows.Next() {
		var e Entree
		if err := rows.Scan(&e.ID, &e.Genre, &e.Cle, &e.Titre, &e.SupprimeLe, &e.SupprimePar, &e.GardeAuMoins); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Genre dit de quel genre est une entrée : le droit exigé en dépend.
func Genre(ctx context.Context, db *sql.DB, id string) (string, error) {
	var g string
	err := db.QueryRowContext(ctx, `SELECT genre FROM veridian_corbeille WHERE id = $1`, id).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrIntrouvable
	}
	return g, err
}

// Restaurer remet une entrée. Ce qui a été recréé entre-temps sous la même adresse fait foi et n'est pas écrasé.
func Restaurer(ctx context.Context, db *sql.DB, id, par string) (Entree, error) {
	var e Entree
	err := transaction(ctx, db, func(tx *sql.Tx) error {
		var brut []byte
		var deja sql.NullTime
		err := tx.QueryRowContext(ctx, `SELECT id, genre, cle, titre, supprime_le, supprime_par, garde_au_moins, contenu, restaure_le FROM veridian_corbeille
			WHERE id = $1 FOR UPDATE`, id).Scan(&e.ID, &e.Genre, &e.Cle, &e.Titre, &e.SupprimeLe, &e.SupprimePar, &e.GardeAuMoins, &brut, &deja)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIntrouvable
		}
		if err != nil {
			return err
		}
		if deja.Valid {
			return ErrDejaRestauree
		}
		var contenu map[string]json.RawMessage
		if err := json.Unmarshal(brut, &contenu); err != nil {
			return err
		}
		// La marque tait la chronologie de cette adresse pendant que ses lignes reviennent (V118) : rien ne réinscrit personne. Retirée plus bas.
		if _, err := tx.ExecContext(ctx, `UPDATE veridian_corbeille SET en_cours = true WHERE id = $1`, id); err != nil {
			return err
		}
		if e.Genre == Campagne {
			err = remettreCampagne(ctx, tx, contenu)
		} else {
			err = remettreContact(ctx, tx, e, contenu)
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE veridian_corbeille SET en_cours = false, restaure_le = now(), restaure_par = $2, contenu = '{}' WHERE id = $1`, id, par)
		return err
	})
	return e, err
}

func remettreContact(ctx context.Context, tx *sql.Tx, e Entree, contenu map[string]json.RawMessage) error {
	// Les refus nés de CETTE suppression (même transaction, donc même date) repartent : la fiche les porte de nouveau.
	for _, q := range []string{
		`DELETE FROM veridian_refus WHERE empreinte = ` + refus.EmpreinteSQL("$1::text") + ` AND garde_le = (SELECT supprime_le FROM veridian_corbeille WHERE id = $2)`,
		`DELETE FROM veridian_contact_reply WHERE contact_email = ` + refus.EmpreinteSQL("$1::text") + ` AND $2::text <> ''`,
		`UPDATE contact_timeline SET email = $1 WHERE email = 'corbeille:' || $2`,
	} {
		if _, err := tx.ExecContext(ctx, q, e.Cle, e.ID); err != nil {
			return err
		}
	}
	for _, t := range append(append([]string{}, tablesContact...), "veridian_refus") {
		if err := remettre(ctx, tx, t, contenu[t]); err != nil {
			return fmt.Errorf("%s : %w", t, err)
		}
	}
	for champ, q := range map[string]string{
		"messages": `UPDATE message_history SET contact_email = $1 WHERE contact_email = $2 AND id = ANY($3)`,
		"rebonds":  `UPDATE inbound_webhook_events SET recipient_email = $1 WHERE recipient_email = $2 AND id::text = ANY($3)`,
	} {
		var ids []string
		if err := json.Unmarshal(ouNull(contenu[champ]), &ids); err != nil {
			return err
		}
		if len(ids) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, q, e.Cle, efface, pq.Array(ids)); err != nil {
			return fmt.Errorf("%s : %w", champ, err)
		}
	}
	return nil
}

// Une campagne restaurée n'envoie rien : programmée ou en pause, elle revient en brouillon si rien n'était parti, annulée sinon.
func remettreCampagne(ctx context.Context, tx *sql.Tx, contenu map[string]json.RawMessage) error {
	var lignes []map[string]any
	if err := json.Unmarshal(ouNull(contenu["broadcasts"]), &lignes); err != nil {
		return err
	}
	for _, l := range lignes {
		switch l["status"] {
		case "draft", "processed", "cancelled", "failed":
		default:
			l["status"] = "draft"
			if l["started_at"] != nil {
				l["status"] = "cancelled"
			}
		}
		if s, ok := l["schedule"].(map[string]any); ok && l["status"] == "draft" {
			s["is_scheduled"] = false
		}
	}
	b, err := json.Marshal(lignes)
	if err != nil {
		return err
	}
	return remettre(ctx, tx, "broadcasts", b)
}

func ouNull(b json.RawMessage) []byte {
	if len(b) == 0 {
		return []byte("null")
	}
	return b
}

// remettre réinsère des lignes gardées. Les colonnes sont celles que la ligne ET la table ont aujourd'hui : une colonne ajoutée depuis prend
// son défaut, une colonne disparue est ignorée (et un espace passé d'une base à l'autre retrouve sa colonne d'espace).
func remettre(ctx context.Context, tx *sql.Tx, table string, lignes json.RawMessage) error {
	var n sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum) FROM pg_attribute a
		WHERE a.attrelid = to_regclass($1) AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''
		  AND jsonb_typeof($2::jsonb) = 'array' AND ($2::jsonb->0) ? a.attname`, table, string(ouNull(lignes))).Scan(&n); err != nil {
		return err
	}
	if !n.Valid {
		return nil // rien à remettre
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (`+n.String+`) SELECT `+n.String+` FROM jsonb_populate_recordset(NULL::`+table+`, $1::jsonb)
		ON CONFLICT DO NOTHING`, string(lignes))
	return err
}

// Vider efface pour de bon une entrée, et ce qu'elle retenait. Les refus gardés (empreinte seule) restent.
func Vider(ctx context.Context, db *sql.DB, id string) error {
	return transaction(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM contact_timeline WHERE email = 'corbeille:' || $1`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM veridian_corbeille WHERE id = $1 AND restaure_le IS NULL`, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrIntrouvable)
		}
		return nil
	})
}
