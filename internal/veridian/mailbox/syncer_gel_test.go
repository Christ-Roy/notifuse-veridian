package mailbox

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Fiche 128, point 4 : relève IMAP pendant un gel. LE GEL EST SIMULÉ ici par un déclencheur qui refuse l'écriture avec
// 25006 tant qu'une ligne de gel existe (le même code que le gel réel de la base partagée, mais sans sa table). Attendu :
// l'ingestion échoue, le curseur n'avance pas sur le message non rangé, et le dégel range chaque message une seule fois.
func TestSyncer_GelNeFaitPasAvancerLeCurseur(t *testing.T) {
	s, db := testStore(t)
	ctx := context.Background()
	addSent(t, db, j0uuid, "marie@exemple-animaux.fr")

	_, err := db.ExecContext(ctx, `CREATE TABLE essai_gel (x INT)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE FUNCTION essai_gel_controle() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
	IF EXISTS (SELECT 1 FROM essai_gel) THEN
		RAISE EXCEPTION 'espace gelé' USING ERRCODE = '25006';
	END IF;
	RETURN NULL;
END $f$`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TRIGGER essai_gel BEFORE INSERT ON veridian_mail_message FOR EACH STATEMENT EXECUTE FUNCTION essai_gel_controle()`)
	require.NoError(t, err)

	box := newFakeBox()
	box.msgs[10] = replyN(10)
	box.msgs[11] = replyN(11)
	ws, integ := testWorkspace()
	log := logger.NewLoggerWithLevel("disabled")
	sy := NewSyncer(s, NewIngestor(s, log, nil), box, nil, log)

	avant := countRows(t, s)
	_, err = db.ExecContext(ctx, `INSERT INTO essai_gel (x) VALUES (1)`)
	require.NoError(t, err)

	sy.SyncBox(ctx, ws, integ)
	require.Equal(t, avant, countRows(t, s), "pendant le gel, rien n'est rangé")
	st, _ := s.GetSync(ctx, "ws1", "imap1", "INBOX")
	require.True(t, st == nil || st.LastUID == 0, "le curseur n'avance pas sur un message non rangé : %+v", st)

	_, err = db.ExecContext(ctx, `DELETE FROM essai_gel`)
	require.NoError(t, err)
	sy.SyncBox(ctx, ws, integ)
	require.Equal(t, avant+2, countRows(t, s), "après le dégel, chaque message est rangé une fois")
	var doublons int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) - COUNT(DISTINCT id) FROM veridian_mail_message`).Scan(&doublons))
	require.Zero(t, doublons, "aucun message rangé deux fois")
	st, _ = s.GetSync(ctx, "ws1", "imap1", "INBOX")
	require.NotNil(t, st)
	require.EqualValues(t, 11, st.LastUID)
}
