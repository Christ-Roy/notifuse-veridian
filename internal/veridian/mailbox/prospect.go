package mailbox

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"
)

// Périmètre de la boîte (fiche 105). La règle « entrant de prospect » est dans prospectsql.RuleSQL : une seule source.
const (
	ScopeProspect = "prospect"
	ScopeOutside  = "hors_prospection"
	ScopeAll      = "all"
)

// ValidScope dit si s est un périmètre connu (vide accepté : l'appelant choisit le défaut).
func ValidScope(s string) bool {
	switch s {
	case "", ScopeProspect, ScopeOutside, ScopeAll:
		return true
	}
	return false
}

// ProspectOf applique la règle à un entrant qui vient d'être lu. contact est l'expéditeur (ou le contact visé par un
// rebond), subject son objet, to ses destinataires et copies, linked dit qu'il est rattaché à un de nos envois.
func (s *Store) ProspectOf(ctx context.Context, ws, contact, subject string, to []string, linked bool) (bool, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return false, err
	}
	var ok bool
	err = db.QueryRowContext(ctx, `SELECT `+prospectsql.RuleSQL("$1::text", "$2::text", "$3::boolean", "$4::text[]", "$5::text[]"),
		strings.ToLower(contact), subject, linked, pq.Array(to), pq.Array(s.identityAddrs(ctx))).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("règle entrant de prospect: %w", err)
	}
	return ok, nil
}

// originesOf rend, pour chaque message id, notre message d'origine : l'envoi rattaché par Message-ID, à défaut le dernier
// envoi à ce contact. Les ids sans origine n'apparaissent pas.
func (s *Store) originesOf(ctx context.Context, ws string, db *sql.DB, ids []string) (map[string]Origine, error) {
	out := map[string]Origine{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT mi.id,
		COALESCE(lnk.id, rec.id), CASE WHEN lnk.id IS NOT NULL THEN 'lien' ELSE 'dernier_envoi' END
		FROM veridian_mail_message mi
		LEFT JOIN LATERAL (SELECT o.id FROM veridian_mail_message o
			WHERE mi.link IS NOT NULL AND o.direction = 'out' AND o.kind = 'sent'
			  AND (o.id = mi.link->>'sent_message_id' OR o.sent_ref = mi.link->>'sent_message_id')
			LIMIT 1) lnk ON TRUE
		LEFT JOIN LATERAL (SELECT o.id FROM veridian_mail_message o
			WHERE o.direction = 'out' AND o.kind = 'sent' AND o.contact_email = mi.contact_email
			ORDER BY o.occurred_at DESC LIMIT 1) rec ON TRUE
		WHERE mi.id = ANY($1) AND COALESCE(lnk.id, rec.id) IS NOT NULL`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("origine des réponses: %w", err)
	}
	type pick struct{ mine, sent, mode string }
	var picks []pick
	for rows.Next() {
		var p pick
		if err := rows.Scan(&p.mine, &p.sent, &p.mode); err != nil {
			rows.Close()
			return nil, err
		}
		picks = append(picks, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sentIDs := make([]string, 0, len(picks))
	for _, p := range picks {
		sentIDs = append(sentIDs, p.sent)
	}
	// Sans envoi dans cet espace : si le mail est adressé à une identité de campagne, il répond à un envoi fait depuis un
	// autre espace (fiche 105, v94). L'origine le dit, sans lien : notre message n'est pas dans cette base.
	if len(sentIDs) == 0 {
		return out, s.setIdentityOrigines(ctx, ws, db, ids, out)
	}
	srows, err := db.QueryContext(ctx, `SELECT id, from_addr, subject, occurred_at, COALESCE(link->>'automation_id', '') FROM veridian_mail_message WHERE id = ANY($1)`, pq.Array(sentIDs))
	if err != nil {
		return nil, fmt.Errorf("envois d'origine: %w", err)
	}
	defer srows.Close()
	byID := map[string]Origine{}
	for srows.Next() {
		var o Origine
		if err := srows.Scan(&o.ID, &o.From, &o.Subject, &o.OccurredAt, &o.AutomationID); err != nil {
			return nil, err
		}
		byID[o.ID] = o
	}
	if err := srows.Err(); err != nil {
		return nil, err
	}
	for _, p := range picks {
		o, ok := byID[p.sent]
		if !ok {
			continue
		}
		o.Mode = p.mode
		o.Lien = "/inbox?message=" + o.ID + "&onglet=conversation"
		out[p.mine] = o
	}
	return out, s.setIdentityOrigines(ctx, ws, db, ids, out)
}

// identHit : une adresse d'envoi reconnue dans un message, et les espaces qui la déclarent (une identité peut l'être par
// plusieurs espaces : il faut chercher notre envoi dans chacun).
type identHit struct {
	addr   string
	owners []string
}

// setIdentityOrigines pose, pour les messages sans envoi trouvé dans cet espace mais adressés à une identité de
// campagne, l'origine : notre envoi retrouvé dans un espace propriétaire par In-Reply-To / References (mode « reference »),
// à défaut « identite » (adresse seulement). Fiche 105, lot a et ce lot.
func (s *Store) setIdentityOrigines(ctx context.Context, ws string, db *sql.DB, ids []string, out map[string]Origine) error {
	hits, err := s.campaignIdentityOf(ctx, db, ids)
	if err != nil {
		return err
	}
	for id, h := range hits {
		// Un envoi cité par In-Reply-To est plus sûr que « le dernier envoi à ce contact » : il l'emporte.
		if prev, ok := out[id]; ok && prev.Mode != "dernier_envoi" {
			continue
		}
		if o, ok := s.referenceOrigine(ctx, ws, db, id, h.owners); ok {
			out[id] = o
			continue
		}
		if _, ok := out[id]; !ok {
			out[id] = Origine{From: h.addr, Mode: "identite"}
		}
	}
	return nil
}

// referenceOrigine retrouve notre message d'origine : son Message-ID est cité par In-Reply-To ou References du mail reçu,
// et il est dans un des espaces qui déclarent l'identité. Le Message-ID est stocké avec ses chevrons (forme RFC) ou sous
// la forme interne « <espace>_<uuid> » : les deux sont cherchés. Absent : false (le mode identité reste).
func (s *Store) referenceOrigine(ctx context.Context, ws string, db *sql.DB, id string, owners []string) (Origine, bool) {
	var inReply sql.NullString
	var refs pq.StringArray
	if err := db.QueryRowContext(ctx, `SELECT in_reply_to, references_ids FROM veridian_mail_message WHERE id = $1`, id).Scan(&inReply, &refs); err != nil {
		return Origine{}, false
	}
	cands := CandidateIDs(inReply.String, []string(refs))
	if len(cands) == 0 {
		return Origine{}, false
	}
	for _, owner := range owners {
		odb, err := s.db(ctx, owner)
		if err != nil {
			continue
		}
		forms := append(append([]string{}, cands...), storedFormsOf(owner, cands)...)
		var o Origine
		err = odb.QueryRowContext(ctx, `SELECT id, from_addr, subject, occurred_at, COALESCE(link->>'automation_id', '') FROM veridian_mail_message
			WHERE direction = 'out' AND kind = 'sent' AND message_id = ANY($1)
			ORDER BY occurred_at DESC LIMIT 1`, pq.Array(forms)).Scan(&o.ID, &o.From, &o.Subject, &o.OccurredAt, &o.AutomationID)
		if err == nil {
			o.Mode = "reference"
			if owner != ws {
				o.AutomationID = "" // la séquence d'un autre espace ne veut rien dire ici
			}
			return o, true
		}
	}
	return Origine{}, false
}

// attachOrigines pose l'origine sur les entrants de prospect d'une liste.
func (s *Store) attachOrigines(ctx context.Context, ws string, db *sql.DB, rows []Summary) error {
	var ids []string
	for i := range rows {
		if rows[i].Direction == DirectionIn && rows[i].Prospect != nil && *rows[i].Prospect {
			ids = append(ids, rows[i].ID)
		}
	}
	orig, err := s.originesOf(ctx, ws, db, ids)
	if err != nil {
		return err
	}
	for i := range rows {
		if o, ok := orig[rows[i].ID]; ok {
			oc := o
			rows[i].Origine = &oc
		}
	}
	return nil
}

// campaignIdentityOf rend, pour chaque message adressé à une identité de campagne, l'adresse et les espaces qui la déclarent.
func (s *Store) campaignIdentityOf(ctx context.Context, db *sql.DB, ids []string) (map[string]identHit, error) {
	out := map[string]identHit{}
	owners := s.identityOwners(ctx)
	rows, err := db.QueryContext(ctx, `SELECT id, to_addrs FROM veridian_mail_message WHERE id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, fmt.Errorf("identités d'envoi: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var to pq.StringArray
		if err := rows.Scan(&id, &to); err != nil {
			return nil, err
		}
		for _, a := range to {
			key := strings.ToLower(strings.TrimSpace(a))
			if os, ok := owners[key]; ok {
				out[id] = identHit{addr: key, owners: os}
			}
		}
	}
	return out, rows.Err()
}

// OrigineOf rend l'origine d'un entrant de prospect (détail d'un message), nil sinon.
func (s *Store) OrigineOf(ctx context.Context, ws, id string) (*Origine, error) {
	db, err := s.db(ctx, ws)
	if err != nil {
		return nil, err
	}
	var dir string
	var prospect sql.NullBool
	if err := db.QueryRowContext(ctx, `SELECT direction, prospect FROM veridian_mail_message WHERE id = $1`, id).Scan(&dir, &prospect); err != nil {
		return nil, err
	}
	if dir != string(DirectionIn) || (prospect.Valid && !prospect.Bool) {
		return nil, nil
	}
	orig, err := s.originesOf(ctx, ws, db, []string{id})
	if err != nil {
		return nil, err
	}
	if o, ok := orig[id]; ok {
		return &o, nil
	}
	return nil, nil
}
