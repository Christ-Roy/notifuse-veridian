package classement

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Table contacts minimale : mêmes colonnes utiles que l'espace (email, custom_string_5, updated_at).
const contactsDDL = `CREATE TABLE contacts (
	email VARCHAR(255) PRIMARY KEY,
	custom_string_5 VARCHAR(255),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW())`

// fauxMX : résolveur MX de test (zéro DNS). Un domaine absent répond NXDOMAIN, donc classe corporate_selfhost, définitif.
type fauxMX map[string][]string

func (f fauxMX) LookupMXHosts(_ context.Context, d string) ([]string, error) {
	if h, ok := f[d]; ok {
		return h, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: d, IsNotFound: true}
}

// newDB crée une base jetable, avec la table contacts, puis lui applique le DDL donné.
func newDB(t *testing.T, statements ...string) *sql.DB {
	t.Helper()
	dsn := testpg.DSN(t, "VERIDIAN_CLASSEMENT_TEST_DSN")
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	name := fmt.Sprintf("classement_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + pq.QuoteIdentifier(name))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + pq.QuoteIdentifier(name) + " WITH (FORCE)")
		_ = admin.Close()
	})
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(contactsDDL)
	require.NoError(t, err)
	for _, s := range statements {
		_, err := db.Exec(s)
		require.NoError(t, err, s)
	}
	return db
}

func classeDe(t *testing.T, db *sql.DB, email string) sql.NullString {
	t.Helper()
	var c sql.NullString
	require.NoError(t, db.QueryRow(`SELECT custom_string_5 FROM contacts WHERE email = $1`, email).Scan(&c))
	return c
}

// Parité : pour chaque domaine de la table Go, la fonction SQL rend la même classe. Un domaine inconnu rend NULL.
func TestParite_TableSQLEgaleTableGo(t *testing.T) {
	db := newDB(t, Schema()...)
	for d, want := range domain.VeridianDomainesClassesCertains() {
		var got sql.NullString
		require.NoError(t, db.QueryRow(`SELECT veridian_classe_domaine_connu($1)`, d).Scan(&got))
		assert.Equal(t, want, got.String, d)
		assert.True(t, got.Valid, d)
	}
	var inconnu sql.NullString
	require.NoError(t, db.QueryRow(`SELECT veridian_classe_domaine_connu('entreprise-inconnue.fr')`).Scan(&inconnu))
	assert.False(t, inconnu.Valid)
}

// Mutant vu rouge : une table SQL qui oublie gmail.com fait échouer la parité. Sans cette preuve, le test ne prouve rien.
func TestParite_MutantGmailOublieEstVuRouge(t *testing.T) {
	mutant := strings.Replace(fonctionDomaineConnu(), "WHEN 'gmail.com' THEN 'google'", "", 1)
	require.NotEqual(t, fonctionDomaineConnu(), mutant, "le mutant doit changer la fonction")
	db := newDB(t, Schema()[:3]...)
	_, err := db.Exec(mutant)
	require.NoError(t, err)
	var got sql.NullString
	require.NoError(t, db.QueryRow(`SELECT veridian_classe_domaine_connu('gmail.com')`).Scan(&got))
	assert.False(t, got.Valid, "le mutant doit rendre NULL pour gmail.com, sinon la parité ne sert à rien")
}

// Chemins d'écriture : tout passe par le trigger, donc un seul test par forme d'écriture SQL (les chemins Go finissent
// tous en INSERT / UPDATE / ON CONFLICT sur contacts).
func TestEcriture_ConnuClasseDansLaMemeTransaction(t *testing.T) {
	db := newDB(t, Schema()...)
	cas := map[string]string{
		"a@gmail.com":   "google",
		"b@orange.fr":   "orange",
		"c@wanadoo.fr":  "orange",
		"d@outlook.com": "microsoft",
	}
	for email := range cas {
		_, err := db.Exec(`INSERT INTO contacts (email) VALUES ($1)`, email) // import sans classe
		require.NoError(t, err)
	}
	for email, want := range cas {
		assert.Equal(t, want, classeDe(t, db, email).String, email)
	}
}

func TestEcriture_UpsertEtUpdateEmail(t *testing.T) {
	db := newDB(t, Schema()...)
	_, err := db.Exec(`INSERT INTO contacts (email) VALUES ('x@free.fr') ON CONFLICT (email) DO UPDATE SET updated_at = NOW()`)
	require.NoError(t, err)
	assert.Equal(t, "free", classeDe(t, db, "x@free.fr").String)
	_, err = db.Exec(`UPDATE contacts SET email = 'y@sfr.fr' WHERE email = 'x@free.fr'`)
	require.NoError(t, err)
	assert.Equal(t, "sfr_altice", classeDe(t, db, "y@sfr.fr").String)
}

// Une étiquette de l'importeur qui contredit une classe CERTAINE est corrigée ; un texte libre ne l'est jamais.
func TestEcriture_ContradictionCorrigeeTexteLibreRespecte(t *testing.T) {
	db := newDB(t, Schema()...)
	_, err := db.Exec(`INSERT INTO contacts (email, custom_string_5) VALUES ('a@gmail.com', 'freemail_fr'), ('b@gmail.com', 'rénovation et dépannage')`)
	require.NoError(t, err)
	assert.Equal(t, "google", classeDe(t, db, "a@gmail.com").String)
	assert.Equal(t, "rénovation et dépannage", classeDe(t, db, "b@gmail.com").String)
}

// Domaine d'entreprise : vide tant que le MX n'est pas résolu ; la classe MX posée par le worker s'applique aux contacts
// existants et aux nouveaux, sans toucher à une étiquette de l'importeur.
func TestEntreprise_MXPoseLaClasseSansEcraserLImportateur(t *testing.T) {
	db := newDB(t, Schema()...)
	_, err := db.Exec(`INSERT INTO contacts (email) VALUES ('p@cabinet-dupont.fr'), ('q@cabinet-dupont.fr')`)
	require.NoError(t, err)
	assert.False(t, classeDe(t, db, "p@cabinet-dupont.fr").Valid, "avant MX : pas de classe")
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM veridian_domaine_classe WHERE domaine = 'cabinet-dupont.fr' AND classe IS NULL`).Scan(&n))
	assert.Equal(t, 1, n, "le domaine est en attente de MX")

	mx := domain.NewVeridianMXClassifier(fauxMX{"cabinet-dupont.fr": {"aspmx.l.google.com."}})
	resolus, err := ResolvePending(context.Background(), db, mx, 20)
	require.NoError(t, err)
	assert.Equal(t, 1, resolus)
	assert.Equal(t, "google", classeDe(t, db, "p@cabinet-dupont.fr").String)
	assert.Equal(t, "google", classeDe(t, db, "q@cabinet-dupont.fr").String)

	_, err = db.Exec(`INSERT INTO contacts (email, custom_string_5) VALUES ('r@cabinet-dupont.fr', 'ovh')`)
	require.NoError(t, err)
	assert.Equal(t, "ovh", classeDe(t, db, "r@cabinet-dupont.fr").String, "l'étiquette de l'importeur n'est pas écrasée par la classe MX")
}

// Rattrapage : des contacts écrits avant le trigger reçoivent leur classe certaine, et leur domaine d'entreprise passe en attente.
func TestRattrapage_ContactsExistantsClasses(t *testing.T) {
	db := newDB(t)
	_, err := db.Exec(`INSERT INTO contacts (email) VALUES ('a@gmail.com'), ('b@orange.fr'), ('c@entreprise-rattrapage.fr')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO contacts (email, custom_string_5) VALUES ('d@free.fr', 'freemail_fr')`)
	require.NoError(t, err)
	for _, s := range Schema() {
		_, err := db.Exec(s)
		require.NoError(t, err, s)
	}
	for _, s := range Rattrapage() {
		_, err := db.Exec(s)
		require.NoError(t, err, s)
	}
	assert.Equal(t, "google", classeDe(t, db, "a@gmail.com").String)
	assert.Equal(t, "orange", classeDe(t, db, "b@orange.fr").String)
	assert.Equal(t, "free", classeDe(t, db, "d@free.fr").String)
	assert.False(t, classeDe(t, db, "c@entreprise-rattrapage.fr").Valid)
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM veridian_domaine_classe WHERE domaine = 'entreprise-rattrapage.fr'`).Scan(&n))
	assert.Equal(t, 1, n)
	// Idempotent : rejouer ne change rien.
	for _, s := range Rattrapage() {
		_, err := db.Exec(s)
		require.NoError(t, err)
	}
	assert.Equal(t, "google", classeDe(t, db, "a@gmail.com").String)
}
