package reservoir

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Retrait d'une liste de ce qu'une app y avait mis (fiche 126, VER-323). Mail décide lui-même, au moment du retrait : l'origine, les séquences en
// cours, la file et les oppositions se lisent ici, jamais dans la demande. La fiche, l'historique et les autres listes ne bougent pas.

// MaxDetach : références par appel (accord du Hub, 01/01/2027).
const MaxDetach = 1000

// Motifs d'un contact gardé.
const (
	KeptUnknown  = "origine_inconnue"
	KeptAbsent   = "deja_absent"
	KeptReadded  = "remis_par_un_autre"
	KeptSequence = "sequence_en_cours"
	KeptQueued   = "mail_en_file"
)

// ErrWouldEmpty : le retrait viderait la liste et l'appel ne l'a pas confirmé. Rien n'est écrit.
var ErrWouldEmpty = errors.New("ce retrait viderait la liste : rien n'a été écrit, à confirmer avec allow_empty")

var (
	appName   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)
	reference = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// DetachRequest : POST /api/veridian/reservoir.detach.
type DetachRequest struct {
	WorkspaceID string   `json:"workspace_id"`
	ListID      string   `json:"list_id"`
	App         string   `json:"app"`
	References  []string `json:"references"`
	AllowEmpty  bool     `json:"allow_empty"`
	DryRun      bool     `json:"dry_run"`
}

// DetachResult : un sort par référence. Aucune adresse n'est rendue.
type DetachResult struct {
	DryRun   bool           `json:"dry_run"`
	Received int            `json:"received"`
	Removed  []string       `json:"removed"`
	Kept     map[string]int `json:"kept"`
	Details  []DetachDetail `json:"details"`
}

// DetachDetail : une référence gardée, et pourquoi.
type DetachDetail struct {
	Reference string `json:"reference"`
	Motif     string `json:"motif"`
}

// Detach retire d'une liste les contacts que l'app y avait mis.
func (s *Service) Detach(ctx context.Context, req DetachRequest) (*DetachResult, error) {
	ctx, err := s.authorize(ctx, req.WorkspaceID, listsWrite)
	if err != nil {
		return nil, err
	}
	refs := cleanIDs(req.References)
	switch {
	case req.ListID == "":
		return nil, invalid("list_id est requis")
	case !appName.MatchString(req.App):
		return nil, invalid("app est requise")
	case len(refs) == 0 || len(refs) > MaxDetach:
		return nil, invalid("1 à %d références par appel", MaxDetach)
	}
	for _, r := range refs {
		if !reference.MatchString(r) {
			return nil, invalid("référence illisible")
		}
	}
	miss, err := s.Store.MissingLists(ctx, req.WorkspaceID, []string{req.ListID})
	if err != nil {
		return nil, err
	}
	if len(miss) > 0 {
		return nil, invalid("liste inconnue : %s", req.ListID)
	}
	by := ""
	if u, ok := ctx.Value(domain.UserIDKey).(string); ok {
		by = u
	}
	res, err := s.Store.Detach(ctx, req, refs, by)
	if err != nil {
		return nil, err
	}
	s.Log.WithFields(map[string]interface{}{"workspace_id": req.WorkspaceID, "list_id": req.ListID, "app": req.App, "received": res.Received,
		"removed": len(res.Removed), "kept": res.Kept, "dry_run": req.DryRun}).Info("reservoir: retrait d'une liste")
	return res, nil
}

// inFlightSQL : la personne a une séquence en cours (toutes séquences), ou un mail qui attend dans la file.
const (
	inSequenceSQL = `EXISTS (SELECT 1 FROM contact_automations ca WHERE ca.contact_email = cl.email AND ca.status IN ('active', 'sending'))`
	inQueueSQL    = `EXISTS (SELECT 1 FROM email_queue q WHERE q.contact_email = cl.email AND (q.status IN ('pending', 'processing', 'paused') OR (q.status = 'failed' AND q.next_retry_at IS NOT NULL)))`
)

// Detach : vérification, retrait et trace dans une seule transaction.
func (s *Store) Detach(ctx context.Context, req DetachRequest, refs []string, by string) (*DetachResult, error) {
	db, err := s.WS.GetConnection(ctx, req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: req.DryRun})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('veridian_liste_origine:' || $1 || ':' || $2))`, req.WorkspaceID, req.ListID); err != nil {
		return nil, err
	}

	// 1. Ce que l'app a mis ici, et où chacun en est. Une opposition notée dans une AUTRE liste vaut pour tout l'espace (blockedSQL).
	motif, emailOf, emails := map[string]string{}, map[string]string{}, []string{}
	err = scan(ctx, tx, func(v []string) {
		ref, email, state := v[0], v[1], v[2]
		if state == "" {
			emailOf[ref] = email
			emails = append(emails, email)
			delete(motif, ref)
		} else if emailOf[ref] == "" {
			motif[ref] = state
		}
	}, 3, `
		SELECT o.reference, o.email, CASE
			WHEN cl.email IS NULL OR cl.deleted_at IS NOT NULL THEN '`+KeptAbsent+`'
			WHEN o.retire_le IS NOT NULL THEN '`+KeptReadded+`'
			WHEN `+inSequenceSQL+` THEN '`+KeptSequence+`'
			WHEN `+inQueueSQL+` THEN '`+KeptQueued+`'
			ELSE '' END
		FROM veridian_liste_origine o LEFT JOIN contact_lists cl ON cl.email = o.email AND cl.list_id = o.list_id
		WHERE o.list_id = $1 AND o.app = $2 AND o.reference = ANY($3)`, req.ListID, req.App, pq.Array(refs))
	if err != nil {
		return nil, fmt.Errorf("origine des contacts : %w", err)
	}
	opposed := map[string]string{}
	if err := scan(ctx, tx, func(v []string) {
		if opposed[v[0]] == "" {
			opposed[v[0]] = v[1]
		}
	}, 2, blockedSQL, pq.Array(emails)); err != nil {
		return nil, fmt.Errorf("oppositions : %w", err)
	}
	out := []string{}
	for ref, e := range emailOf {
		if r := opposed[e]; r != "" {
			motif[ref] = r
			delete(emailOf, ref)
			continue
		}
		out = append(out, e)
	}

	// 2. Vider une liste est presque toujours une erreur de l'app (un segment devenu vide) : il faut l'avoir confirmé.
	if len(out) > 0 && !req.AllowEmpty {
		var left int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM contact_lists WHERE list_id = $1 AND deleted_at IS NULL AND status = 'active' AND NOT (email = ANY($2))`,
			req.ListID, pq.Array(out)).Scan(&left); err != nil {
			return nil, err
		}
		if left == 0 {
			return nil, ErrWouldEmpty
		}
	}

	// 3. Le retrait redit ses conditions : une séquence démarrée depuis la lecture garde la personne.
	gone := map[string]bool{}
	if req.DryRun {
		for _, e := range out {
			gone[e] = true
		}
	} else if len(out) > 0 {
		if err := scan(ctx, tx, func(v []string) { gone[v[0]] = true }, 1, `
			UPDATE contact_lists cl SET deleted_at = NOW(), updated_at = NOW()
			WHERE cl.list_id = $1 AND cl.email = ANY($2) AND cl.deleted_at IS NULL AND cl.status NOT IN ('unsubscribed', 'bounced', 'complained')
			  AND NOT `+inSequenceSQL+` AND NOT `+inQueueSQL+` RETURNING cl.email`, req.ListID, pq.Array(out)); err != nil {
			return nil, fmt.Errorf("retrait : %w", err)
		}
		removed := make([]string, 0, len(gone))
		for e := range gone {
			removed = append(removed, e)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE veridian_liste_origine SET retire_le = NOW(), retire_par = NULLIF($4, '') WHERE list_id = $1 AND app = $2 AND email = ANY($3)`,
			req.ListID, req.App, pq.Array(removed), by); err != nil {
			return nil, fmt.Errorf("trace du retrait : %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}

	res := &DetachResult{DryRun: req.DryRun, Received: len(refs), Removed: []string{}, Kept: map[string]int{}, Details: []DetachDetail{}}
	for _, ref := range refs {
		e, chosen := emailOf[ref]
		m := motif[ref]
		switch {
		case chosen && gone[e]:
			res.Removed = append(res.Removed, ref)
			continue
		case chosen:
			m = KeptSequence
		case m == "":
			m = KeptUnknown
		}
		res.Kept[m]++
		res.Details = append(res.Details, DetachDetail{Reference: ref, Motif: m})
	}
	return res, nil
}

// SubscribeFrom inscrit comme Subscribe et note l'app, pour les seules inscriptions qu'elle vient de faire : un contact déjà dans la liste y a
// été mis par quelqu'un d'autre, l'app ne pourra pas l'en retirer.
func (s *Store) SubscribeFrom(ctx context.Context, ws string, emails, lists []string, app string, refs map[string]string) (int, error) {
	if len(emails) == 0 || len(lists) == 0 {
		return 0, nil
	}
	db, err := s.WS.GetConnection(ctx, ws)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var mail, list, ref []string
	n := 0
	if err := scan(ctx, tx, func(v []string) {
		n++
		if r := refs[v[0]]; r != "" {
			mail, list, ref = append(mail, v[0]), append(list, v[1]), append(ref, r)
		}
	}, 2, subscribeSQL+` RETURNING email, list_id`, pq.Array(emails), pq.Array(lists)); err != nil {
		return 0, err
	}
	if len(mail) > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO veridian_liste_origine (email, list_id, app, reference)
			SELECT e, l, $4, r FROM unnest($1::text[], $2::text[], $3::text[]) AS t(e, l, r)
			ON CONFLICT ON CONSTRAINT veridian_liste_origine_pkey DO UPDATE SET reference = EXCLUDED.reference, ajoute_le = clock_timestamp(), retire_le = NULL, retire_par = NULL`,
			pq.Array(mail), pq.Array(list), pq.Array(ref), app); err != nil {
			return 0, fmt.Errorf("origine des inscriptions : %w", err)
		}
	}
	return n, tx.Commit()
}

func (h *Handler) detach(w http.ResponseWriter, r *http.Request) {
	var req DetachRequest
	if !decode(w, r, &req) {
		return
	}
	res, err := h.Svc.Detach(r.Context(), req)
	if errors.Is(err, ErrWouldEmpty) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "viderait_la_liste"})
		return
	}
	if err != nil {
		h.fail(w, err, "retrait d'une liste")
		return
	}
	writeJSON(w, http.StatusOK, res)
}
