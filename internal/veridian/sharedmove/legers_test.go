package sharedmove

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Essais légers : des INSERT écrits à la main, pour les seules tables utiles (email_queue, veridian_mail_message).
// Pas de générateur : la fixture n'a pas à connaître les 55 tables.

// colonneWS : la table porte-t-elle workspace_id (base partagée) ?
func colonneWS(t *testing.T, db Querier, table string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, db.QueryRowContext(context.Background(), `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = $1 AND column_name = 'workspace_id')`, table).Scan(&ok))
	return ok
}

// fileManuelle : n lignes « pending » de file d'envoi, écrites à la main (email_queue n'a ni CHECK ni clé étrangère).
func fileManuelle(t *testing.T, db *sql.DB, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("file-%03d", i)
		_, err := db.ExecContext(context.Background(), `INSERT INTO email_queue (id, status, source_type, source_id, integration_id,
			provider_kind, contact_email, message_id, template_id, payload)
			VALUES ($1, 'pending', 'broadcast', $2, 'integ-1', 'smtp', $3, $4, 'tpl-1', $5)`,
			id, fmt.Sprintf("src-%03d", i), fmt.Sprintf("p%03d@exemple.fr", i), fmt.Sprintf("<m%03d@exemple.fr>", i),
			`{"sujet":"Bonjour é'x \"q\""}`)
		require.NoError(t, err)
		ids = append(ids, id)
	}
	return ids
}

// insereMessage : un message sortant, écrit à la main. ws vide : base dédiée (pas de workspace_id).
func insereMessage(db *sql.DB, ws, id string) error {
	ctx := context.Background()
	var err error
	if ws == "" {
		_, err = db.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at) VALUES ($1, 'out', 'sent', $2, $3)`,
			id, "fil-"+id, time.Now().UTC())
	} else {
		_, err = db.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id) VALUES ($1, 'out', 'sent', $2, $3, $4)`,
			id, "fil-"+id, time.Now().UTC(), ws)
	}
	return err
}

// messagesManuels : n messages écrits à la main, dans la base (avec ou sans workspace_id selon la table).
func messagesManuels(t *testing.T, db *sql.DB, ws, prefix string, n int) {
	t.Helper()
	avec := ws != ""
	if !avec {
		avec = colonneWS(t, db, "veridian_mail_message")
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("%s-%03d", prefix, i)
		if avec {
			require.NoError(t, insereMessage(db, ws, id))
		} else {
			require.NoError(t, insereMessage(db, "", id))
		}
	}
}

// compteurs : lignes par table d'un espace, lues par un rôle qui voit tout (superutilisateur).
func compteurs(t *testing.T, db *sql.DB, ws string, shared bool) map[string]int64 {
	t.Helper()
	tables, err := Catalogue(context.Background(), db)
	require.NoError(t, err)
	out := map[string]int64{}
	for _, tb := range tables {
		query := "SELECT COUNT(*) FROM " + quoteTable(tb.Name)
		var args []any
		if shared && tb.HasWS {
			query += " WHERE " + `"workspace_id"` + " = $1"
			args = append(args, ws)
		}
		var n int64
		require.NoError(t, db.QueryRow(query, args...).Scan(&n), query)
		out[tb.Name] = n
	}
	return out
}
