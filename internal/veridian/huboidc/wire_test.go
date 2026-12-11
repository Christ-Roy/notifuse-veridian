package huboidc

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestEnvOrRepliEnDefaut(t *testing.T) {
	t.Setenv("VERIDIAN_HUB_OIDC_TEST_VAR", "")
	if got := envOr("VERIDIAN_HUB_OIDC_TEST_VAR", "defaut"); got != "defaut" {
		t.Fatalf("variable vide : %q", got)
	}
	_ = os.Setenv("VERIDIAN_HUB_OIDC_TEST_VAR", "valeur")
	if got := envOr("VERIDIAN_HUB_OIDC_TEST_VAR", "defaut"); got != "valeur" {
		t.Fatalf("variable posée : %q", got)
	}
}

func newSQLAccounts(t *testing.T) (*SQLAccounts, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &SQLAccounts{DB: db}, mock
}

func TestSQLAccountsLitParIdentifiantHub(t *testing.T) {
	s, mock := newSQLAccounts(t)
	mock.ExpectQuery(`hub_user_id = \$1`).WithArgs(testSub).
		WillReturnRows(sqlmock.NewRows([]string{"id", "email", "hub_user_id", "closed"}).AddRow("u-1", "a@x.org", testSub, false))
	a, err := s.ByHubUserID(context.Background(), testSub)
	if err != nil || a.UserID != "u-1" || a.HubUserID != testSub || a.Closed {
		t.Fatalf("compte relié : %+v, %v", a, err)
	}
	mock.ExpectQuery(`hub_user_id = \$1`).WithArgs("inconnu").WillReturnError(sql.ErrNoRows)
	if _, err := s.ByHubUserID(context.Background(), "inconnu"); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("inconnu : %v", err)
	}
}

func TestSQLAccountsLienSeulementSurCompteNonRelie(t *testing.T) {
	s, mock := newSQLAccounts(t)
	mock.ExpectExec(`SET hub_user_id = \$2`).WithArgs("u-1", testSub).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := s.Link(context.Background(), "u-1", testSub); err != nil {
		t.Fatalf("lien sur compte non relié : %v", err)
	}
	// Déjà relié (ou supprimé) : aucune ligne ne bouge, donc refus.
	mock.ExpectExec(`SET hub_user_id = \$2`).WithArgs("u-1", testSub).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := s.Link(context.Background(), "u-1", testSub); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("compte déjà relié : %v", err)
	}
}

func TestSQLAccountsRevoqueLesSessions(t *testing.T) {
	s, mock := newSQLAccounts(t)
	mock.ExpectExec(`DELETE FROM user_sessions WHERE user_id = \$1`).WithArgs("u-1").WillReturnResult(sqlmock.NewResult(0, 2))
	if err := s.RevokeSessions(context.Background(), "u-1"); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
