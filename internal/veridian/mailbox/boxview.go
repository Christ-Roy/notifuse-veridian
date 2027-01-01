package mailbox

import (
	"context"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// Vue « client mail » de la boîte d'un profil (fiche 84) : mêmes messages que l'API, rangés en dossiers, avec des drapeaux
// propres au profil (lu, répondu, suivi). Un message retiré par le client est masqué, jamais supprimé.

// BoxFolder : dossier vu d'un client mail.
type BoxFolder string

const (
	BoxInbox   BoxFolder = "INBOX"
	BoxSent    BoxFolder = "Sent"
	BoxRejects BoxFolder = "Rejets"
	BoxTrash   BoxFolder = "Trash"
	// BoxDrafts : dossier des brouillons, servi par DraftIndex (pas par BoxIndex).
	BoxDrafts BoxFolder = "Drafts"
	// BoxArchive : messages traités (handled_at), hors de la réception. BoxJunk : indésirables marqués par le client.
	BoxArchive BoxFolder = "Archive"
	BoxJunk    BoxFolder = "Junk"
)

// BoxMaxMessages : un dossier montre au plus ses N messages les plus récents.
const BoxMaxMessages = 20000

// boxPurgedFlag marque un message vidé de la corbeille (invisible, conservé).
const boxPurgedFlag = "$purged"

var boxFolderWhere = map[BoxFolder]string{
	// La réception = à traiter : un message traité (ou archivé depuis un client) n'y est plus, il est dans Archive.
	// TOUT le courrier stocké s'y voit (11/12) : la passerelle est la boîte du client. Le périmètre prospect
	// (fiche 105) est un filtre de la console, jamais de la passerelle : un devis reçu en copie cachée y restait invisible.
	BoxInbox: `m.direction = 'in' AND m.kind IN ('reply_human','reply_auto','other') AND m.handled_at IS NULL
		AND NOT COALESCE(f.hidden, FALSE) AND NOT COALESCE(f.junk, FALSE)`,
	BoxArchive: `m.direction = 'in' AND m.kind IN ('reply_human','reply_auto','other') AND m.handled_at IS NOT NULL
		AND NOT COALESCE(f.hidden, FALSE) AND NOT COALESCE(f.junk, FALSE)`,
	BoxJunk: `m.direction = 'in' AND m.kind IN ('reply_human','reply_auto','other') AND COALESCE(f.junk, FALSE)
		AND NOT COALESCE(f.hidden, FALSE)`,
	BoxRejects: `m.direction = 'in' AND m.kind IN ('bounce_hard','bounce_soft','dsn') AND NOT COALESCE(f.hidden, FALSE)`,
	BoxSent:    `m.direction = 'out' AND NOT COALESCE(f.hidden, FALSE)`,
	BoxTrash:   `COALESCE(f.hidden, FALSE) AND NOT ('` + boxPurgedFlag + `' = ANY(COALESCE(f.flags, '{}')))`,
}

// BoxEntry : une ligne d'un dossier, sans corps.
type BoxEntry struct {
	Seq   int64
	ID    string
	At    time.Time
	Size  int64 // 0 : à mesurer sur le message rendu (envoi reconstitué, message brut absent)
	Flags []string
}

// BoxIndex rend les messages d'un dossier, par numéro croissant. Les lignes de moins de 2 s attendent le passage suivant :
// le numéro est attribué avant la validation, un numéro plus petit peut encore apparaître.
func (s *Store) BoxIndex(ctx context.Context, ws, profileID string, folder BoxFolder) ([]BoxEntry, error) {
	where, ok := boxFolderWhere[folder]
	if !ok {
		return nil, ErrNotFound
	}
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT * FROM (
		SELECT m.seq, m.id, m.occurred_at,
		       CASE WHEN m.direction = 'in' AND m.raw_eml IS NOT NULL AND m.raw_eml <> '' AND NOT m.truncated THEN m.size_bytes ELSE 0 END,
		       COALESCE(f.flags, '{}')
		FROM veridian_mail_message m
		LEFT JOIN veridian_mail_box_flag f ON f.profile_id = $1 AND f.message_id = m.id
		WHERE m.profile_id = $1 AND m.duplicate_of IS NULL AND m.created_at <= NOW() - INTERVAL '2 seconds' AND `+where+`
		ORDER BY m.seq DESC LIMIT $2) t ORDER BY 1`, profileID, BoxMaxMessages)
	if err != nil {
		return nil, fmt.Errorf("lecture du dossier: %w", err)
	}
	defer rows.Close()
	var out []BoxEntry
	for rows.Next() {
		var e BoxEntry
		if err := rows.Scan(&e.Seq, &e.ID, &e.At, &e.Size, pq.Array(&e.Flags)); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// BoxMessages lit des messages entiers d'un profil. Un id d'un autre profil est ignoré : le cloisonnement se fait ici aussi.
func (s *Store) BoxMessages(ctx context.Context, ws, profileID string, ids []string) (map[string]*Message, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+msgColumns+` FROM veridian_mail_message WHERE profile_id = $1 AND id = ANY($2)`, profileID, pq.Array(nonNilStr(ids)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*Message{}
	for rows.Next() {
		m, err := scanFull(rows, s)
		if err != nil {
			return nil, err
		}
		m.WorkspaceID = ws
		out[m.ID] = m
	}
	return out, rows.Err()
}

// BoxSetFlags remplace les drapeaux d'un message du profil ; hidden nil = inchangé. Un message d'un autre profil : sans effet.
func (s *Store) BoxSetFlags(ctx context.Context, ws, profileID, id string, flags []string, hidden *bool) error {
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO veridian_mail_box_flag (profile_id, message_id, flags, hidden, updated_at)
		SELECT $1::varchar, m.id, $3, COALESCE($4, FALSE), NOW() FROM veridian_mail_message m WHERE m.id = $2 AND m.profile_id = $1::text
		ON CONFLICT ON CONSTRAINT veridian_mail_box_flag_pkey DO UPDATE SET flags = EXCLUDED.flags,
			hidden = COALESCE($4, veridian_mail_box_flag.hidden), updated_at = NOW()`,
		profileID, id, pq.Array(nonNilStr(flags)), hidden)
	return err
}

// BoxPurge vide un message de la corbeille du client (il reste en base et dans l'API).
func (s *Store) BoxPurge(ctx context.Context, ws, profileID, id string, flags []string) error {
	yes := true
	return s.BoxSetFlags(ctx, ws, profileID, id, append(append([]string{}, flags...), boxPurgedFlag), &yes)
}

// BoxSentKnown dit si un envoi du profil porte l'un de ces Message-ID (copie « Envoyés » déposée par un client mail).
func (s *Store) BoxSentKnown(ctx context.Context, ws, profileID string, messageIDs []string) (bool, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return false, err
	}
	var known bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM veridian_mail_message
		WHERE profile_id = $1 AND direction = 'out' AND message_id = ANY($2))`, profileID, pq.Array(nonNilStr(messageIDs))).Scan(&known)
	return known, err
}

// BoxRaw rend le message tel qu'un client mail le lit : les octets reçus, sinon le rendu reconstitué (identique d'une
// lecture à l'autre), fins de ligne CRLF.
func BoxRaw(m *Message) []byte {
	raw := m.RawEML
	if len(raw) == 0 {
		raw = Reconstruct(m)
	}
	return toCRLF(raw)
}

func toCRLF(b []byte) []byte {
	bare := 0
	for i, c := range b {
		if c == '\n' && (i == 0 || b[i-1] != '\r') {
			bare++
		}
	}
	if bare == 0 {
		return b
	}
	out := make([]byte, 0, len(b)+bare)
	for i, c := range b {
		if c == '\n' && (i == 0 || b[i-1] != '\r') {
			out = append(out, '\r')
		}
		out = append(out, c)
	}
	return out
}

// BoxMove range un message du profil dans un dossier de la boîte (MOVE du client). L'état partagé suit la console :
//   - Archive : « traité » (handled_at, par « by ») ; INBOX : « à traiter » (handled_at vidé) ; hors de la réception.
//   - Junk : drapeau indésirable du profil seulement (l'état partagé ne bouge pas) ; INBOX et Archive l'excluent.
//   - Trash : masqué (rien n'est supprimé, purger vide la corbeille).
//
// Un message d'un autre profil, ou absent, est sans effet (ErrNotFound). Le drapeau et l'état traité s'écrivent dans une
// même transaction, sinon l'écran et la boîte divergeraient à une panne près.
func (s *Store) BoxMove(ctx context.Context, ws, profileID, id string, flags []string, dest BoxFolder, by string) error {
	db, err := s.db(ctx, ws)
	if err != nil {
		return err
	}
	var hidden, junk bool
	var handled *bool // nil : inchangé
	switch dest {
	case BoxInbox:
		h := false
		handled = &h
	case BoxArchive:
		h := true
		handled = &h
	case BoxJunk:
		junk = true
	case BoxTrash:
		hidden = true
	default:
		return ErrNotFound
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM veridian_mail_message WHERE id = $1 AND profile_id = $2)`,
		id, profileID).Scan(&owned); err != nil {
		return err
	}
	if !owned {
		return ErrNotFound
	}
	if handled != nil {
		if *handled {
			_, err = tx.ExecContext(ctx, `UPDATE veridian_mail_message SET handled_at = COALESCE(handled_at, NOW()), handled_by = $2, updated_at = NOW()
				WHERE id = $1 OR (dedup_key IS NOT NULL AND dedup_key = (SELECT dedup_key FROM veridian_mail_message WHERE id = $1))`, id, by)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE veridian_mail_message SET handled_at = NULL, handled_by = NULL, updated_at = NOW()
				WHERE id = $1 OR (dedup_key IS NOT NULL AND dedup_key = (SELECT dedup_key FROM veridian_mail_message WHERE id = $1))`, id)
		}
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO veridian_mail_box_flag (profile_id, message_id, flags, hidden, junk, updated_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT ON CONSTRAINT veridian_mail_box_flag_pkey DO UPDATE SET flags = EXCLUDED.flags, hidden = EXCLUDED.hidden, junk = EXCLUDED.junk, updated_at = NOW()`,
		profileID, id, pq.Array(nonNilStr(flags)), hidden, junk); err != nil {
		return err
	}
	return tx.Commit()
}
