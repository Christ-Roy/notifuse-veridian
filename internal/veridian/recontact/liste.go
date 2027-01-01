package recontact

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
)

// Liste « À recontacter » (fiche 132, V113) : les personnes dont la date posée est arrivée, et les réponses « plus tard »
// sans date. Un seul filtre, lu par la liste ET par le comptage. Exclus : les personnes opposées, et les personnes
// levées depuis leur dernière réponse (elles sont remises dans la séquence par la levée). Rien ici n'envoie quoi que ce soit.

// Ouvreur déchiffre le texte d'un message (implémenté par la boîte, mailbox.Store).
type Ouvreur interface {
	OpenText(ws, enc string) (string, error)
}

// Item : une personne de la liste. Suggestion et Reponse ne sortent que pour qui peut lire le message.
type Item struct {
	Email      string    `json:"email"`
	ReponseLe  time.Time `json:"reponse_le"`
	DatePosee  *string   `json:"date_posee"`
	PosePar    string    `json:"pose_par,omitempty"`
	Interet    string    `json:"interet"`
	Suggestion *string   `json:"suggestion,omitempty"`
	Reponse    *string   `json:"reponse,omitempty"`
	ReponseID  *string   `json:"reponse_message_id,omitempty"`
}

// Compte : le nombre de personnes pour le jour donné (même filtre que la liste).
type Compte struct {
	Dues     int `json:"dues"`
	SansDate int `json:"sans_date"`
}

// Candidat : une personne du filtre SQL, avant le tri par date et par motif.
type candidat struct {
	email     string
	reponseLe time.Time
	datePosee sql.NullTime
	posePar   string
}

// candidatsSQL : personnes qui ont répondu humainement, sans opposition, et dont la levée ne couvre pas la dernière
// réponse. Le tri fin (date, « plus tard ») se fait ensuite, en Go, sur la dernière réponse de confiance.
// Même provenance que le prédicat Bloque (recueSQL) : un doublon volontaire, vérifié par les essais.
const candidatsSQL = `
	WITH reponses AS (
		SELECT r.contact_email AS email,
		       GREATEST(
		           (SELECT MAX(COALESCE(m.received_at, m.occurred_at)) FROM veridian_mail_message m
		             WHERE m.direction = 'in' AND m.kind = 'reply_human' AND lower(m.contact_email) = r.contact_email
		               AND (m.link->>'match_type' = 'message_id'
		                    OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), 'mx:')))),
		           MAX(r.replied_at)) AS reponse_le
		FROM veridian_contact_reply r
		WHERE r.reply_type = 'human'
		GROUP BY r.contact_email
	)
	SELECT c.email, c.reponse_le, d.recontact_a, COALESCE(d.pose_par, '')
	FROM reponses c
	LEFT JOIN veridian_contact_recontact d ON d.contact_email = c.email
	LEFT JOIN veridian_contact_levee l ON l.contact_email = c.email
	WHERE NOT EXISTS (SELECT 1 FROM veridian_contact_opposition o WHERE o.contact_email = c.email AND o.annulee_at IS NULL)
	  AND (l.contact_email IS NULL OR c.reponse_le > l.reponse_vue_le)
	  AND (
	       (d.contact_email IS NOT NULL AND d.recontact_a <= $1::date)
	    OR (d.contact_email IS NULL AND EXISTS (SELECT 1 FROM veridian_mail_message p
	          WHERE p.direction = 'in' AND p.kind = 'reply_human' AND lower(p.contact_email) = c.email))
	  )`

// dernierMessageSQL : la dernière réponse de confiance d'une personne (texte chiffré, motif d'intérêt).
const dernierMessageSQL = `
	SELECT m.id, COALESCE(m.body_text, ''), COALESCE(m.interest_label, '')
	FROM veridian_mail_message m
	WHERE m.direction = 'in' AND m.kind = 'reply_human' AND lower(m.contact_email) = $1
	  AND (m.link->>'match_type' = 'message_id'
	       OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), 'mx:')))
	ORDER BY COALESCE(m.received_at, m.occurred_at) DESC, m.seq DESC
	LIMIT 1`

// Candidats rend les deux listes pour le jour donné : dues (date posée arrivée) et sans date (« plus tard »).
// peutLire : la personne peut lire les messages ; sans cela, ni texte, ni suggestion, ni identifiant de message.
func Candidats(ctx context.Context, db *sql.DB, ws string, ouvreur Ouvreur, jour time.Time, peutLire bool) (dues, sansDate []Item, err error) {
	jourDate := time.Date(jour.Year(), jour.Month(), jour.Day(), 0, 0, 0, 0, time.UTC)
	rows, err := db.QueryContext(ctx, candidatsSQL, jourDate)
	if err != nil {
		return nil, nil, err
	}
	var cands []candidat
	for rows.Next() {
		var c candidat
		if err := rows.Scan(&c.email, &c.reponseLe, &c.datePosee, &c.posePar); err != nil {
			rows.Close()
			return nil, nil, err
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()

	for _, c := range cands {
		var msgID, corps, interet string
		err := db.QueryRowContext(ctx, dernierMessageSQL, c.email).Scan(&msgID, &corps, &interet)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}
		it := Item{Email: c.email, ReponseLe: c.reponseLe.UTC(), Interet: interet, PosePar: c.posePar}
		var texte string
		if peutLire && msgID != "" && ouvreur != nil {
			enClair, err := ouvreur.OpenText(ws, corps)
			if err != nil {
				return nil, nil, err
			}
			texte = mailbox.ReplyText(enClair, 300)
			id := msgID
			it.ReponseID = &id
			it.Reponse = &texte
		}
		if c.datePosee.Valid {
			d := c.datePosee.Time.Format("2006-01-02")
			it.DatePosee = &d
			dues = append(dues, it)
			continue
		}
		// Sans date : seulement une réponse dont le dernier motif est « plus tard ».
		if interet != "plus_tard" {
			continue
		}
		if peutLire && texte != "" {
			if s, ok := SuggererDate(texte, c.reponseLe); ok {
				d := s.Format("2006-01-02")
				it.Suggestion = &d
			}
		}
		sansDate = append(sansDate, it)
	}
	return dues, sansDate, nil
}

// Comptage rend le nombre de personnes à recontacter pour le jour, avec le même filtre que la liste.
func Comptage(ctx context.Context, db *sql.DB, ws string, ouvreur Ouvreur, jour time.Time) (Compte, error) {
	dues, sans, err := Candidats(ctx, db, ws, ouvreur, jour, false)
	if err != nil {
		return Compte{}, err
	}
	return Compte{Dues: len(dues), SansDate: len(sans)}, nil
}

// PoseDate pose la date « Recontacter à partir du… » d'une personne qui a répondu. Refus : opposition (409
// opposition_active), aucune réponse (409 pas_de_reponse). Ne lève rien, n'envoie rien.
func PoseDate(ctx context.Context, db *sql.DB, email string, jour time.Time, par string, at time.Time) error {
	email = strings.ToLower(strings.TrimSpace(email))
	par = strings.TrimSpace(par)
	if email == "" || par == "" {
		return errors.New("email et personne requis")
	}
	opposed, err := opposition.Active(ctx, db, email)
	if err != nil {
		return err
	}
	if opposed {
		return ErrOpposee
	}
	var rangee bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM veridian_contact_reply WHERE contact_email = $1 AND reply_type = 'human')`, email).Scan(&rangee); err != nil {
		return err
	}
	if !rangee {
		return ErrPasDeReponse
	}
	jourDate := time.Date(jour.Year(), jour.Month(), jour.Day(), 0, 0, 0, 0, time.UTC)
	_, err = db.ExecContext(ctx, `INSERT INTO veridian_contact_recontact (contact_email, recontact_a, pose_par, pose_le)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT ON CONSTRAINT veridian_contact_recontact_pk DO UPDATE SET
			recontact_a = EXCLUDED.recontact_a, pose_par = EXCLUDED.pose_par, pose_le = EXCLUDED.pose_le`,
		email, jourDate, par, at.UTC())
	return err
}

// RetirePoseDate retire la date posée. Sans effet si aucune date n'est posée.
func RetirePoseDate(ctx context.Context, db *sql.DB, email string) error {
	_, err := db.ExecContext(ctx, `DELETE FROM veridian_contact_recontact WHERE contact_email = $1`, strings.ToLower(strings.TrimSpace(email)))
	return err
}
