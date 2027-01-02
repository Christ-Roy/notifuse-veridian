package recontact

import (
	"context"
	"database/sql"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/opposition"
)

// Liste « À recontacter » (fiche 132, V113). UNE requête pour la liste et UNE pour le comptage, quel que soit le nombre
// de personnes : la dernière réponse de confiance de chaque personne est lue par LATERAL (une recherche indexée par
// contact_email, rangé en minuscules : sans lower(), qui prive la base partagée de ses index), le motif se filtre en SQL, et le texte n'est déchiffré que pour les lignes
// rendues. Exclus : les personnes opposées, et les personnes levées depuis leur dernière réponse.

// LimiteListe : nombre maximal de personnes rendues. Le total exact est dans Compte (fenêtre SQL), jamais tronqué.
const LimiteListe = 200

// Requete : ce que les lectures ont besoin d'une base. *sql.DB la satisfait ; les essais y branchent un compteur.
type Requete interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Ouvreur déchiffre le texte d'un message (implémenté par la boîte, mailbox.Store).
type Ouvreur interface {
	OpenText(ws, enc string) (string, error)
}

// Item : une personne de la liste. Suggestion, Reponse et ReponseID ne sortent que pour qui peut lire les messages.
type Item struct {
	Email        string    `json:"email"`
	ReponseLe    time.Time `json:"reponse_le"`
	DatePosee    *string   `json:"date_posee"`
	PosePar      string    `json:"pose_par,omitempty"`
	PoseParGenre string    `json:"pose_par_genre,omitempty"`
	Interet      string    `json:"interet"`
	Suggestion   *string   `json:"suggestion,omitempty"`
	Reponse      *string   `json:"reponse,omitempty"`
	ReponseID    *string   `json:"reponse_message_id,omitempty"`
}

// Compte : totaux exacts pour le jour donné (même filtre que la liste).
type Compte struct {
	Dues     int `json:"dues"`
	SansDate int `json:"sans_date"`
}

// Resultat : la liste bornée et les totaux exacts.
type Resultat struct {
	Dues     []Item
	SansDate []Item
	Compte   Compte
}

// candidatsDe : la source UNIQUE des personnes à recontacter. Liste et comptage la lisent ; rien d'autre ne filtre.
// Trust : une réponse compte si son message_id est connu, ou si son expéditeur vient d'ailleurs que le port 25 public
// (même règle que replystop et que le prédicat Bloque).
const candidatsDe = `
	FROM (
		SELECT r.contact_email AS email,
		       GREATEST(
		           (SELECT MAX(COALESCE(m.received_at, m.occurred_at)) FROM veridian_mail_message m
		             WHERE m.direction = 'in' AND m.kind = 'reply_human' AND m.contact_email = r.contact_email
		               AND (m.link->>'match_type' = 'message_id'
		                    OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), 'mx:')))),
		           MAX(r.replied_at)) AS reponse_le
		FROM veridian_contact_reply r
		WHERE r.reply_type = 'human'
		GROUP BY r.contact_email
	) c
	LEFT JOIN LATERAL (
		SELECT m.id, m.body_text, COALESCE(m.interest_label, '') AS interet
		FROM veridian_mail_message m
		WHERE m.direction = 'in' AND m.kind = 'reply_human' AND m.contact_email = c.email
		  AND (m.link->>'match_type' = 'message_id'
		       OR (m.link->>'match_type' = 'sender' AND NOT starts_with(COALESCE(m.mailbox_integration_id, ''), 'mx:')))
		ORDER BY COALESCE(m.received_at, m.occurred_at) DESC, m.seq DESC
		LIMIT 1
	) dm ON TRUE
	LEFT JOIN veridian_contact_recontact d ON d.contact_email = c.email
	LEFT JOIN veridian_contact_levee l ON l.contact_email = c.email
	WHERE NOT EXISTS (SELECT 1 FROM veridian_contact_opposition o WHERE o.contact_email = c.email AND o.annulee_at IS NULL)
	  AND (l.contact_email IS NULL OR c.reponse_le > l.reponse_vue_le)
	  AND ((d.contact_email IS NOT NULL AND d.recontact_a <= $1::date)
	       OR (d.contact_email IS NULL AND dm.interet = 'plus_tard'))`

// Candidats rend la liste bornée (limite, 0 = LimiteListe) et les totaux, en UNE requête.
// peutLire : la personne peut lire les messages ; sans cela, ni texte, ni suggestion, ni identifiant de message.
func Candidats(ctx context.Context, db Requete, ws string, ouvreur Ouvreur, jour time.Time, peutLire bool, limite int) (Resultat, error) {
	if limite <= 0 || limite > LimiteListe {
		limite = LimiteListe
	}
	jourDate := time.Date(jour.Year(), jour.Month(), jour.Day(), 0, 0, 0, 0, time.UTC)
	rows, err := db.QueryContext(ctx, requeteListe, jourDate, limite)
	if err != nil {
		return Resultat{}, err
	}
	defer rows.Close()
	var res Resultat
	for rows.Next() {
		var (
			email, posePar, genre string
			reponseLe             time.Time
			datePosee             sql.NullTime
			msgID, corps, intret  sql.NullString
			nbDues, nbSans        int
		)
		// Une personne peut n'avoir qu'un signal (réponse rangée sans message dans la boîte) : dm est alors NULL.
		if err := rows.Scan(&email, &reponseLe, &datePosee, &posePar, &genre, &msgID, &corps, &intret, &nbDues, &nbSans); err != nil {
			return Resultat{}, err
		}
		interet := intret.String
		res.Compte = Compte{Dues: nbDues, SansDate: nbSans}
		it := Item{Email: email, ReponseLe: reponseLe.UTC(), PosePar: posePar, PoseParGenre: genre, Interet: interet}
		var texte string
		if peutLire && msgID.Valid && ouvreur != nil {
			// Un message illisible (clé changée, contenu abîmé) ne prive pas des autres : la personne reste dans la liste, sans texte.
			id := msgID.String
			it.ReponseID = &id
			if enClair, err := ouvreur.OpenText(ws, corps.String); err == nil {
				texte = mailbox.ReplyText(opposition.TexteEcrit(enClair), 300)
				it.Reponse = &texte
			}
		}
		if datePosee.Valid {
			d := datePosee.Time.Format("2006-01-02")
			it.DatePosee = &d
			res.Dues = append(res.Dues, it)
			continue
		}
		if peutLire && texte != "" {
			if s, ok := SuggererDate(texte, reponseLe); ok {
				d := s.Format("2006-01-02")
				it.Suggestion = &d
			}
		}
		res.SansDate = append(res.SansDate, it)
	}
	if err := rows.Err(); err != nil {
		return Resultat{}, err
	}
	// Sans ligne, les totaux sont nuls : une fenêtre sur zéro ligne ne rend rien.
	return res, nil
}

// Comptage rend les totaux exacts pour le jour, avec le même filtre que la liste, en UNE requête SQL (COUNT ... FILTER).
func Comptage(ctx context.Context, db Requete, jour time.Time) (Compte, error) {
	jourDate := time.Date(jour.Year(), jour.Month(), jour.Day(), 0, 0, 0, 0, time.UTC)
	var c Compte
	err := db.QueryRowContext(ctx, requeteComptage, jourDate).Scan(&c.Dues, &c.SansDate)
	return c, err
}

// requeteListe et requeteComptage : le SQL exécuté par Candidats et Comptage. Exportés pour l'essai EXPLAIN.
const requeteListe = `
	SELECT c.email, c.reponse_le, d.recontact_a, COALESCE(d.pose_par, ''), COALESCE(d.pose_par_genre, ''),
	       dm.id, dm.body_text, dm.interet,
	       COUNT(*) FILTER (WHERE d.contact_email IS NOT NULL) OVER (),
	       COUNT(*) FILTER (WHERE d.contact_email IS NULL) OVER ()` + candidatsDe + `
	ORDER BY (d.contact_email IS NULL), d.recontact_a, c.reponse_le DESC
	LIMIT $2`

const requeteComptage = `
	SELECT COUNT(*) FILTER (WHERE d.contact_email IS NOT NULL), COUNT(*) FILTER (WHERE d.contact_email IS NULL)` + candidatsDe

// RequeteListe et RequeteComptage rendent le SQL tel qu'exécuté (paramètres $1 = jour, $2 = limite).
func RequeteListe() string    { return requeteListe }
func RequeteComptage() string { return requeteComptage }
