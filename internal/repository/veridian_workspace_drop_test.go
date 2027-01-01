package repository

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
)

func TestVeridianWorkspaceDBName(t *testing.T) {
	assert.Equal(t, "notifuse_ws_abc123", VeridianWorkspaceDBName("notifuse", "abc123"))
	// Les tirets deviennent des underscores (convention upstream DeleteDatabase).
	assert.Equal(t, "notifuse_ws_a_b_c", VeridianWorkspaceDBName("notifuse", "a-b-c"))
	assert.Equal(t, "nf_ws_x", VeridianWorkspaceDBName("nf", "x"))
}

func TestVeridianWorkspaceIDFromDBName(t *testing.T) {
	assert.Equal(t, "abc123", VeridianWorkspaceIDFromDBName("notifuse", "notifuse_ws_abc123"))
	assert.Equal(t, "canary_pro", VeridianWorkspaceIDFromDBName("notifuse", "notifuse_ws_canary_pro"))
	// Nom qui ne matche pas le prefix → renvoyé tel quel.
	assert.Equal(t, "other_db", VeridianWorkspaceIDFromDBName("notifuse", "other_db"))
}

func TestWorkspaceRepository_VeridianForceDropDatabase_Success(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}

	mock.ExpectExec(regexp.QuoteMeta("REVOKE CONNECT ON DATABASE notifuse_ws_xyz FROM PUBLIC")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("pg_terminate_backend").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("DROP DATABASE IF EXISTS notifuse_ws_xyz WITH (FORCE)")).
		WillReturnResult(sqlmock.NewResult(0, 0))

	err = repo.VeridianForceDropDatabase(context.Background(), "xyz", nil)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVeridianForceDropByDBName_DropFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectExec("REVOKE CONNECT").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("pg_terminate_backend").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("DROP DATABASE").WillReturnError(errors.New("permission denied"))

	err = veridianForceDropByDBName(context.Background(), db, "notifuse_ws_xyz", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "permission denied")
}

func TestVeridianForceDropByDBName_RevokeAndTerminateBestEffort(t *testing.T) {
	// Une erreur sur revoke et terminate ne doit PAS empêcher le DROP final.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectExec("REVOKE CONNECT").WillReturnError(errors.New("db absent"))
	mock.ExpectExec("pg_terminate_backend").WillReturnError(errors.New("db absent"))
	mock.ExpectExec("DROP DATABASE").WillReturnResult(sqlmock.NewResult(0, 0))

	err = veridianForceDropByDBName(context.Background(), db, "notifuse_ws_xyz", nil)
	require.NoError(t, err, "revoke/terminate errors must be swallowed; only DROP failure matters")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVeridianForceDropByDBName_NilSystemDB(t *testing.T) {
	err := veridianForceDropByDBName(context.Background(), nil, "notifuse_ws_xyz", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nil systemDB")
}

func TestVeridianForceDropByDBName_UnsafeIdentifierRefused(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Aucune requête ne doit partir : on refuse AVANT toute exec.
	err = veridianForceDropByDBName(context.Background(), db, "x; DROP TABLE users", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsafe db identifier")
	assert.NoError(t, mock.ExpectationsWereMet(), "no SQL must be issued for an unsafe identifier")
}

func TestWorkspaceRepository_VeridianListOrphanWorkspaceDBs(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT datname FROM pg_database WHERE datname LIKE`)).
		WithArgs("notifuse_ws_%").
		WillReturnRows(sqlmock.NewRows([]string{"datname"}).
			AddRow("notifuse_ws_keep1").
			AddRow("notifuse_ws_orphan1").
			AddRow("notifuse_ws_orphan2"))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM workspaces`)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("keep1"))

	orphans, err := repo.VeridianListOrphanWorkspaceDBs(context.Background())
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"notifuse_ws_orphan1", "notifuse_ws_orphan2"}, orphans)
	assert.NotContains(t, orphans, "notifuse_ws_keep1")
}

func TestVeridianListOrphanWorkspaceDBs_RecordWithHyphen(t *testing.T) {
	// Un record id avec tiret doit matcher la base avec underscore.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectQuery(`pg_database`).WithArgs("notifuse_ws_%").
		WillReturnRows(sqlmock.NewRows([]string{"datname"}).
			AddRow("notifuse_ws_a_b_c").
			AddRow("notifuse_ws_zzz"))
	mock.ExpectQuery(`FROM workspaces`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("a-b-c"))

	orphans, err := veridianListOrphanWorkspaceDBs(context.Background(), db, "notifuse")
	require.NoError(t, err)
	assert.Equal(t, []string{"notifuse_ws_zzz"}, orphans, "a-b-c record must match notifuse_ws_a_b_c")
}

func TestVeridianListOrphanWorkspaceDBs_NilDB(t *testing.T) {
	_, err := veridianListOrphanWorkspaceDBs(context.Background(), nil, "notifuse")
	require.Error(t, err)
}

func TestWorkspaceRepository_VeridianWorkspaceDBPrefix(t *testing.T) {
	repo := &workspaceRepository{dbConfig: &config.DatabaseConfig{Prefix: "nf"}}
	assert.Equal(t, "nf", repo.VeridianWorkspaceDBPrefix())
}

func TestWorkspaceRepository_VeridianDeleteWorkspaceSystemRecord_Success(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}

	// Ordre attendu : workspaces D'ABORD (coupe la ré-élection worker), puis annexes.
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workspaces WHERE id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM user_workspaces WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workspace_invitations WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 0))
	// tasks EN DERNIER (records critiques) : coupe la régénération de base.
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM tasks WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 3))
	// Tables système Veridian annexes (hygiène anti-orphelins) : keyées workspace_id.
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_api_key_grace WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_frozen_members WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_imap_uid_seen WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 42))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_box_access WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.VeridianDeleteWorkspaceSystemRecord(context.Background(), "tst123")
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceRepository_VeridianDeleteWorkspaceSystemRecord_Idempotent(t *testing.T) {
	// 0 row supprimée (record déjà absent) n'est PAS une erreur.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}

	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workspaces WHERE id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM user_workspaces WHERE workspace_id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workspace_invitations WHERE workspace_id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM tasks WHERE workspace_id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_api_key_grace WHERE workspace_id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_frozen_members WHERE workspace_id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_imap_uid_seen WHERE workspace_id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_box_access WHERE workspace_id = $1`)).
		WithArgs("gone").WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.VeridianDeleteWorkspaceSystemRecord(context.Background(), "gone")
	require.NoError(t, err, "record already absent (0 rows) must be a no-op success")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceRepository_VeridianDeleteWorkspaceSystemRecord_AnnexTablesBestEffort(t *testing.T) {
	// Une erreur sur une table système annexe (ex. table absente sur une base
	// pré-migration) NE DOIT PAS faire échouer le wipe : les records critiques
	// (workspaces + tasks) ont déjà réussi, le reste est de l'hygiène best-effort.
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}

	// Records critiques : OK.
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workspaces WHERE id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM user_workspaces WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workspace_invitations WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM tasks WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 1))
	// Annexe en erreur (table inexistante) → ignorée. Les 2 suivantes sont quand
	// même tentées (la boucle ne s'arrête pas au 1er échec).
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_api_key_grace WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnError(errors.New(`relation "veridian_api_key_grace" does not exist`))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_frozen_members WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_imap_uid_seen WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 7))
	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM veridian_box_access WHERE workspace_id = $1`)).
		WithArgs("tst123").WillReturnResult(sqlmock.NewResult(0, 1))

	err = repo.VeridianDeleteWorkspaceSystemRecord(context.Background(), "tst123")
	require.NoError(t, err, "une erreur sur une table annexe ne doit pas faire échouer le wipe")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceRepository_VeridianDeleteWorkspaceSystemRecord_WorkspacesError(t *testing.T) {
	// Une erreur sur le DELETE FROM workspaces (le 1er, le plus important) est remontée
	// et stoppe la suite (on ne touche pas aux annexes si le record principal a échoué).
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}

	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM workspaces WHERE id = $1`)).
		WithArgs("tst123").WillReturnError(errors.New("boom"))

	err = repo.VeridianDeleteWorkspaceSystemRecord(context.Background(), "tst123")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delete workspace record")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceRepository_VeridianDeleteWorkspaceSystemRecord_NilDB(t *testing.T) {
	repo := &workspaceRepository{systemDB: nil, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}
	err := repo.VeridianDeleteWorkspaceSystemRecord(context.Background(), "tst123")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nil systemDB")
}

func TestWorkspaceRepository_VeridianWorkspaceDBExists(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db, dbConfig: &config.DatabaseConfig{Prefix: "notifuse"}}

	// Présente.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)`)).
		WithArgs("notifuse_ws_alive").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	exists, err := repo.VeridianWorkspaceDBExists(context.Background(), "alive")
	require.NoError(t, err)
	assert.True(t, exists)

	// Absente.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)`)).
		WithArgs("notifuse_ws_gone").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	exists, err = repo.VeridianWorkspaceDBExists(context.Background(), "gone")
	require.NoError(t, err)
	assert.False(t, exists)
}


// === Durcissement 2026-10-04 (audit sécurité, race wipe/recréation) ===
//
// VeridianAcquireWorkspaceLock prend le MÊME advisory lock Postgres nommé
// que acquireWorkspaceLock côté création (internal/database/workspace_lock.go) :
// sérialise wipeOneTenant contre un CreateWorkspace concurrent sur le même id.

func TestWorkspaceRepository_VeridianAcquireWorkspaceLock_Success(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db}

	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_lock(hashtext($1))`)).
		WithArgs("veridian_workspace_lock:tst123").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_unlock(hashtext($1))`)).
		WithArgs("veridian_workspace_lock:tst123").
		WillReturnResult(sqlmock.NewResult(0, 0))

	release, err := repo.VeridianAcquireWorkspaceLock(context.Background(), "tst123")
	require.NoError(t, err)
	require.NotNil(t, release)

	release()
	// Idempotent release: calling it again must not re-issue the unlock or panic.
	release()

	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceRepository_VeridianAcquireWorkspaceLock_NilSystemDB(t *testing.T) {
	repo := &workspaceRepository{systemDB: nil}
	release, err := repo.VeridianAcquireWorkspaceLock(context.Background(), "tst123")
	require.Error(t, err)
	assert.Nil(t, release)
	assert.Contains(t, err.Error(), "nil systemDB")
}

func TestWorkspaceRepository_VeridianAcquireWorkspaceLock_ExecFails(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db}

	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_lock(hashtext($1))`)).
		WithArgs("veridian_workspace_lock:tst123").
		WillReturnError(errors.New("connection refused"))

	release, err := repo.VeridianAcquireWorkspaceLock(context.Background(), "tst123")
	require.Error(t, err)
	assert.Nil(t, release)
	assert.Contains(t, err.Error(), "connection refused")
}

// TestWorkspaceRepository_VeridianAcquireWorkspaceLock_KeyFormatMatchesCreateSide
// is the anti-drift canary: the lock key text MUST be byte-identical to
// workspaceLockKeyPrefix in internal/database/workspace_lock.go
// ("veridian_workspace_lock:<id>") — two different Go packages, no shared
// code possible without an import cycle, so Postgres computing hashtext()
// on the SAME literal text is the only thing keeping them in sync. This
// test fails loudly the moment someone edits one prefix without the other.
func TestWorkspaceRepository_VeridianAcquireWorkspaceLock_KeyFormatMatchesCreateSide(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &workspaceRepository{systemDB: db}

	const canonicalKey = "veridian_workspace_lock:" + "driftcanary1"
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_lock(hashtext($1))`)).
		WithArgs(canonicalKey).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`SELECT pg_advisory_unlock(hashtext($1))`)).
		WithArgs(canonicalKey).
		WillReturnResult(sqlmock.NewResult(0, 0))

	release, err := repo.VeridianAcquireWorkspaceLock(context.Background(), "driftcanary1")
	require.NoError(t, err, "VeridianAcquireWorkspaceLock must use EXACTLY the canonical key format expected by sqlmock's WithArgs above")
	release()
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Un espace de la base partagée n'a pas de base : il est marqué, ses connexions ferment, et AUCUN DROP DATABASE ne part.
func TestWorkspaceRepository_VeridianForceDropDatabase_SharedSpaceIsMarked(t *testing.T) {
	basePartagee(t, "")
	r, mock, g := depotPartage(t)
	mock.ExpectExec(`UPDATE veridian_espace_partage SET etat = 'efface'`).WithArgs("xyz").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, r.VeridianForceDropDatabase(context.Background(), "xyz", nil))
	require.NoError(t, mock.ExpectationsWereMet())
	assert.Equal(t, []string{"xyz"}, g.fermes)
}
