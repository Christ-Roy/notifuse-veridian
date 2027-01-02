package tenantdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lib/pq"
)

// borrowTimeout (variable pour les essais) borne l'attente d'une connexion de la base partagée. Sans elle, un appelant sans délai attendrait
// pour toujours un pool épuisé ; l'erreur nomme alors la cause au lieu d'un blocage muet.
var borrowTimeout = 30 * time.Second

// ErrPoolExhausted : aucune connexion de la base partagée ne s'est libérée à temps.
var ErrPoolExhausted = errors.New("tenantdb: base partagée, aucune connexion libre à temps")

// Plafonds posés sur CHAQUE session physique de la base partagée (fiche 119, « Ce qui peut gêner les voisins ») : sans eux,
// une requête trop longue d'un client tient une connexion commune sans fin, et un ALTER attend derrière elle et bloque
// tout ce qui arrive après. Variables pour que les essais les abaissent ; 0 les retire (contre-épreuve).
var (
	statementTimeout = 30 * time.Second // au-delà, PostgreSQL annule la requête (SQLSTATE 57014)
	lockTimeout      = 10 * time.Second // verrou non obtenu à temps : erreur, au lieu d'une attente muette (SQLSTATE 55P03)
)

// Codes stables : ce qu'une réponse ou un journal doit citer, en français et en anglais.
const (
	CodeRequeteTropLongue = "VERIDIAN_REQUETE_TROP_LONGUE"
	CodeVerrouTropLong    = "VERIDIAN_VERROU_TROP_LONG"
)

// ErrRequeteTropLongue : PostgreSQL a coupé la requête au-delà du délai. Le travail n'a pas abouti.
var ErrRequeteTropLongue = errors.New(CodeRequeteTropLongue + " : requête trop longue, coupée par la base partagée / query too long, cancelled by the shared database")

// ErrVerrouTropLong : un verrou n'a pas été obtenu dans le délai ; une opération de schéma tient peut-être la table.
var ErrVerrouTropLong = errors.New(CodeVerrouTropLong + " : verrou non obtenu à temps / lock not acquired in time")

// traduit ajoute un code stable à une erreur PostgreSQL de délai. L'erreur d'origine reste enveloppée (%w deux fois) : errors.As
// sur *pq.Error et errors.Is sur context.DeadlineExceeded continuent de marcher en amont. Une annulation demandée par l'appelant
// (page fermée, contexte annulé) porte aussi le code 57014 côté PostgreSQL : elle n'est PAS un délai, elle sort telle quelle.
func traduit(ctx context.Context, err error) error {
	var pe *pq.Error
	if err == nil || ctx.Err() != nil || !errors.As(err, &pe) {
		return err
	}
	switch pe.Code {
	case "57014":
		return fmt.Errorf("%w: %w", ErrRequeteTropLongue, err)
	case "55P03":
		return fmt.Errorf("%w: %w", ErrVerrouTropLong, err)
	}
	return err
}

// Pool tient les vraies connexions de la base partagée. Il ne les rend JAMAIS nues : une connexion garde l'espace de
// son dernier emprunt, seul Workspace la met à l'espace de l'appelant avant de s'en servir.
//
// À NE JAMAIS FAIRE : placer devant cette base un répartiteur en mode transaction (PgBouncer, CNPG Pooler). Le
// réglage vit sur la session : la connexion du serveur passerait d'un client à l'autre sans que la porte le sache.
type Pool struct {
	db   *sql.DB
	idle atomic.Int64

	// Équité (fiche 119) : la PREMIÈRE connexion d'un espace est toujours accordée ; une SUIVANTE ne l'est que s'il reste plus de
	// deuxiemeReserve(max) places, et si moins de deuxiemeReserve(max) suivantes sont déjà tenues, tous espaces confondus. Un client seul
	// garde toute sa vitesse ; douze gros espaces ne prennent pas tout, quel que soit l'ordre d'arrivée. Les places sont comptées ICI, à
	// l'accord : sql.DB.Stats() ne voit une connexion qu'une fois ouverte, et laissait passer une rafale (02/01/2027).
	mu        sync.Mutex
	tient     map[string]int // places accordées par espace
	accordees int            // somme de tient
	suivantes int            // places accordées au-delà de la première de chaque espace
	maxOpen   int
}

// deuxiemeReserve : places gardées libres avant qu'un espace prenne sa seconde connexion. Variable pour la contre-épreuve.
var deuxiemeReserve = func(max int) int { return max / 4 }

// reserveActive : la réserve est ÉTEINTE par défaut. Une transaction qui demande une seconde connexion sans la réserve peut attendre
// la même base : avec la réserve, un double emprunt oublié devient une panne plus fréquente. Réglage VERIDIAN_SHARED_RESERVE=on.
var reserveActive atomic.Bool

// ActiverReserve allume ou éteint la réserve de la seconde connexion.
func ActiverReserve(on bool) { reserveActive.Store(on) }

// NewPool ouvre le pool de la base partagée sur un connecteur physique.
func NewPool(inner driver.Connector, maxOpen, maxIdle int, lifetime, idleTime time.Duration) *Pool {
	p := &Pool{db: sql.OpenDB(&sessions{inner: inner}), tient: map[string]int{}, maxOpen: maxOpen}
	p.idle.Store(int64(maxIdle))
	p.db.SetMaxOpenConns(maxOpen)
	p.db.SetMaxIdleConns(maxIdle)
	p.db.SetConnMaxLifetime(lifetime)
	p.db.SetConnMaxIdleTime(idleTime)
	return p
}

// Stats : les vraies connexions (celles d'un pool d'espace ne sont que des coquilles).
func (p *Pool) Stats() sql.DBStats { return p.db.Stats() }

// Ping vérifie que la base répond.
func (p *Pool) Ping(ctx context.Context) error { return p.db.PingContext(ctx) }

// Close ferme les vraies connexions.
func (p *Pool) Close() error { return p.db.Close() }

// purge ferme les connexions au repos. Après une bascule de la base, elles sont toutes mortes : sans purge, chaque
// nouvel essai en tirerait une autre, morte aussi.
func (p *Pool) purge() {
	p.db.SetMaxIdleConns(-1)
	p.db.SetMaxIdleConns(int(p.idle.Load()))
}

// Workspace rend le *sql.DB d'un espace. Mille espaces au repos ne tiennent aucune connexion. SetMaxOpenConns sur le
// résultat borne ce qu'UN espace prend à la fois : c'est l'équité entre clients.
func (p *Pool) Workspace(workspaceID string) (*sql.DB, error) {
	if err := check(workspaceID); err != nil {
		return nil, err
	}
	return sql.OpenDB(&shell{pool: p, ws: workspaceID}), nil
}

// --- Connexion physique : elle sait quel espace elle porte.

type sessions struct{ inner driver.Connector }

func (s *sessions) Driver() driver.Driver { return s.inner.Driver() }

func (s *sessions) Connect(ctx context.Context) (driver.Conn, error) {
	c, err := s.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	p, ok := c.(physical)
	if !ok {
		_ = c.Close()
		return nil, fmt.Errorf("tenantdb: le pilote %T ne sait pas porter le contexte d'espace", c)
	}
	for _, q := range []string{
		fmt.Sprintf("SET statement_timeout = %d", statementTimeout.Milliseconds()),
		fmt.Sprintf("SET lock_timeout = %d", lockTimeout.Milliseconds()),
	} {
		if _, err := p.ExecContext(ctx, q, nil); err != nil {
			_ = c.Close()
			return nil, err
		}
	}
	return &session{physical: p}, nil
}

// physical : ce que le pilote doit savoir faire (lib/pq le fait).
type physical interface {
	driver.Conn
	driver.QueryerContext
	driver.ExecerContext
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// session : ws et la connexion vivent dans le même objet, ils ne peuvent pas se désaccorder.
type session struct {
	physical
	ws     string
	broken bool
}

func (s *session) IsValid() bool { return !s.broken && s.physical.IsValid() }

// use met la connexion à l'espace demandé, hors de toute transaction (un ROLLBACK annulerait le réglage). Elle le porte
// déjà : rien ne part. Le réglage échoue : la connexion est perdue, on ne sait plus ce qu'elle porte.
func (s *session) use(ctx context.Context, ws string) error {
	if s.ws == ws {
		return nil
	}
	s.ws = ""
	if _, err := s.ExecContext(ctx, "SET "+Setting+" = '"+ws+"'", nil); err != nil {
		s.broken = true
		return err
	}
	s.ws = ws
	return nil
}

// --- Coquille : la connexion que voit database/sql pour un espace.

type shell struct {
	pool *Pool
	ws   string
}

func (c *shell) Driver() driver.Driver { return c.pool.db.Driver() }
func (c *shell) Connect(context.Context) (driver.Conn, error) {
	return &conn{pool: c.pool, ws: c.ws}, nil
}

type conn struct {
	pool *Pool
	ws   string
	held *sql.Conn // connexion empruntée, nil au repos
	phys *session
	inTx bool
}

var (
	_ driver.QueryerContext     = (*conn)(nil)
	_ driver.ExecerContext      = (*conn)(nil)
	_ driver.ConnBeginTx        = (*conn)(nil)
	_ driver.ConnPrepareContext = (*conn)(nil)
	_ driver.Pinger             = (*conn)(nil)
	_ driver.SessionResetter    = (*conn)(nil)
)

// take emprunte une connexion et la met à l'espace. sql.Conn la réserve jusqu'à give : personne d'autre ne s'en sert,
// pas même le ménage du pool, qui ne touche qu'aux connexions libres.
func (c *conn) take(ctx context.Context) error {
	if c.held != nil {
		return errors.New("tenantdb: connexion déjà empruntée")
	}
	wait, cancel := context.WithTimeout(ctx, borrowTimeout)
	defer cancel()
	if err := c.pool.place(wait, c.ws); err != nil {
		if ctx.Err() == nil && wait.Err() != nil {
			return ErrPoolExhausted
		}
		return err
	}
	h, err := c.pool.db.Conn(wait)
	if err != nil {
		c.pool.libere(c.ws)
		if ctx.Err() == nil && wait.Err() != nil {
			return ErrPoolExhausted
		}
		return err
	}
	c.held = h
	if err := h.Raw(func(dc any) error { c.phys = dc.(*session); return nil }); err != nil {
		c.give()
		return err
	}
	if err := c.phys.use(ctx, c.ws); err != nil {
		dead := c.lost(ctx, err)
		c.give()
		if dead { // rien de l'appelant n'est parti : database/sql peut rejouer sans risque
			return driver.ErrBadConn
		}
		return err
	}
	return nil
}

// give rend la connexion. Abîmée, ou transaction peut-être encore ouverte : elle est jetée, aucun autre espace ne l'aura.
func (c *conn) give() {
	if c.held == nil {
		return
	}
	if c.phys == nil || c.inTx || !c.phys.IsValid() {
		_ = c.held.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = c.held.Close()
	c.pool.libere(c.ws)
	c.held, c.phys, c.inTx = nil, nil, false
}

// lost dit si l'échec vient d'une connexion morte (coupure, bascule de la base), et purge alors les autres connexions au
// repos, mortes du même coup. Un appelant qui annule abîme aussi sa connexion, mais ne dit rien des autres.
func (c *conn) lost(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil || !errors.Is(err, driver.ErrBadConn) && c.phys.physical.IsValid() {
		return false
	}
	c.phys.broken = true
	c.pool.purge()
	return true
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := refuse(query, c.inTx); err != nil {
		return nil, err
	}
	if c.inTx {
		res, err := c.phys.ExecContext(ctx, query, args)
		return res, traduit(ctx, err)
	}
	if err := c.take(ctx); err != nil {
		return nil, err
	}
	defer c.give()
	res, err := c.phys.ExecContext(ctx, query, args)
	c.lost(ctx, err)
	return res, traduit(ctx, err)
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := refuse(query, c.inTx); err != nil {
		return nil, err
	}
	if c.inTx {
		r, err := c.phys.QueryContext(ctx, query, args)
		return r, traduit(ctx, err)
	}
	if err := c.take(ctx); err != nil {
		return nil, err
	}
	r, err := c.phys.QueryContext(ctx, query, args)
	if err != nil {
		c.lost(ctx, err)
		c.give()
		return nil, traduit(ctx, err)
	}
	return &rows{Rows: r, c: c, ctx: ctx}, nil
}

func (c *conn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := c.take(ctx); err != nil {
		return nil, err
	}
	t, err := c.phys.BeginTx(ctx, opts)
	if err != nil {
		c.lost(ctx, err)
		c.give()
		return nil, traduit(ctx, err)
	}
	c.inTx = true
	return &tx{Tx: t, c: c}, nil
}

// Begin : obligatoire dans driver.Conn, jamais appelé par database/sql quand BeginTx existe.
func (c *conn) Begin() (driver.Tx, error) { return c.BeginTx(context.Background(), driver.TxOptions{}) }

func (c *conn) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

// PrepareContext : dans une transaction, la vraie préparation. Hors transaction, la requête est gardée
// et jouée directe à chaque exécution, puisque la connexion change ; une faute de syntaxe se voit alors à l'exécution.
func (c *conn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := refuse(query, c.inTx); err != nil {
		return nil, err
	}
	if c.inTx {
		return c.phys.PrepareContext(ctx, query)
	}
	return &stmt{c: c, query: query}, nil
}

func (c *conn) Close() error                       { c.give(); return nil }
func (c *conn) Ping(ctx context.Context) error     { return c.pool.Ping(ctx) }
func (c *conn) ResetSession(context.Context) error { return nil }

type tx struct {
	driver.Tx
	c *conn
}

func (t *tx) Commit() error   { return t.end(t.Tx.Commit) }
func (t *tx) Rollback() error { return t.end(t.Tx.Rollback) }

func (t *tx) end(f func() error) error {
	defer t.c.give()
	err := f()
	t.c.inTx = false // après coup : si f panique, give jette la connexion
	return err
}

type stmt struct {
	c     *conn
	query string
}

var errSansContexte = errors.New("tenantdb: exécution sans contexte")

func (s *stmt) Close() error                               { return nil }
func (s *stmt) NumInput() int                              { return -1 } // le serveur juge
func (s *stmt) Exec([]driver.Value) (driver.Result, error) { return nil, errSansContexte }
func (s *stmt) Query([]driver.Value) (driver.Rows, error)  { return nil, errSansContexte }
func (s *stmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.c.ExecContext(ctx, s.query, args)
}
func (s *stmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.c.QueryContext(ctx, s.query, args)
}

// rows rend la connexion empruntée quand la lecture se ferme (database/sql la ferme aussi à la dernière ligne).
type rows struct {
	driver.Rows
	c    *conn
	ctx  context.Context
	done bool
}

func (r *rows) Close() error {
	if r.done {
		return nil
	}
	r.done = true
	defer r.c.give()
	return r.Rows.Close()
}

// Next traduit un délai survenu pendant la lecture des lignes (la requête a pu tourner longtemps).
func (r *rows) Next(dest []driver.Value) error { return traduit(r.ctx, r.Rows.Next(dest)) }

func (r *rows) HasNextResultSet() bool {
	n, ok := r.Rows.(driver.RowsNextResultSet)
	return ok && n.HasNextResultSet()
}

func (r *rows) NextResultSet() error {
	if n, ok := r.Rows.(driver.RowsNextResultSet); ok {
		return n.NextResultSet()
	}
	return io.EOF
}

func (r *rows) ColumnTypeScanType(i int) reflect.Type {
	if t, ok := r.Rows.(driver.RowsColumnTypeScanType); ok {
		return t.ColumnTypeScanType(i)
	}
	return reflect.TypeOf((*any)(nil)).Elem()
}

func (r *rows) ColumnTypeDatabaseTypeName(i int) string {
	if t, ok := r.Rows.(driver.RowsColumnTypeDatabaseTypeName); ok {
		return t.ColumnTypeDatabaseTypeName(i)
	}
	return ""
}

func (r *rows) ColumnTypeLength(i int) (int64, bool) {
	if t, ok := r.Rows.(driver.RowsColumnTypeLength); ok {
		return t.ColumnTypeLength(i)
	}
	return 0, false
}

func (r *rows) ColumnTypePrecisionScale(i int) (int64, int64, bool) {
	if t, ok := r.Rows.(driver.RowsColumnTypePrecisionScale); ok {
		return t.ColumnTypePrecisionScale(i)
	}
	return 0, 0, false
}

// place accorde une connexion à l'espace. La première est immédiate ; une suivante attend que la réserve soit libre (ou le délai).
func (p *Pool) place(ctx context.Context, ws string) error {
	for {
		p.mu.Lock()
		n := p.tient[ws]
		if detecteur.on() {
			if n > 0 && !doubleAttendu(ctx) {
				// Un double emprunt : refus immédiat, pile du premier emprunt et du second dans l'erreur.
				err := detecteur.double(ws)
				p.mu.Unlock()
				return err
			}
			// Premier emprunt, ou double que l'essai a marqué comme voulu : la pile est tenue, la place comptée.
			detecteur.tenu(ws)
			p.accorder(ws)
			p.mu.Unlock()
			return nil
		}
		if n == 0 || !reserveActive.Load() || p.suivantePermise() {
			p.accorder(ws)
			p.mu.Unlock()
			return nil
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
}

// accorder compte une place de plus pour l'espace. Verrou tenu par l'appelant.
func (p *Pool) accorder(ws string) {
	if p.tient[ws] > 0 {
		p.suivantes++
	}
	p.tient[ws]++
	p.accordees++
}

// suivantePermise : une connexion au-delà de la première peut-elle être accordée maintenant ? Verrou tenu par l'appelant.
func (p *Pool) suivantePermise() bool {
	r := deuxiemeReserve(p.maxOpen)
	return p.accordees < p.maxOpen-r && p.suivantes < max(r, 1) // toujours une possible : un très petit pool ne se bloque pas
}

// libere rend la place d'un espace.
func (p *Pool) libere(ws string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if detecteur.on() {
		detecteur.rendu(ws)
	}
	switch n := p.tient[ws]; {
	case n == 0:
		return
	case n == 1:
		delete(p.tient, ws)
	default:
		p.tient[ws] = n - 1
		p.suivantes--
	}
	p.accordees--
}

// --- Détecteur de doubles emprunts (fiche 119, point 1). ESSAI SEULEMENT : éteint par défaut, jamais en production.
//
// Une transaction ou une lecture ouverte tient une connexion de l'espace ; toute seconde connexion demandée pendant ce temps
// attend la première (blocage si la base est pleine). Avec le détecteur actif, cette seconde demande échoue tout de suite, et
// l'erreur nomme le coupable : la pile de l'emprunt qui tient encore et la pile du nouvel emprunt. Un double emprunt est aussi
// enregistré, pour qu'un appelant qui avale l'erreur ne le cache pas.

type detecteurEmprunts struct {
	mu      sync.Mutex
	actif   bool
	piles   map[string][]string // pile de chaque emprunt tenu, par espace
	doubles []string
}

var detecteur = &detecteurEmprunts{piles: map[string][]string{}}

// ErrDoubleEmprunt : un espace a demandé une seconde connexion pendant qu'il en tenait une.
var ErrDoubleEmprunt = errors.New("tenantdb: double emprunt, un espace a demandé une seconde connexion pendant qu'il en tient une")

// ActiverDetecteurDoubles : essai seulement. Remet à zéro la liste des doubles emprunts.
func ActiverDetecteurDoubles() {
	detecteur.mu.Lock()
	defer detecteur.mu.Unlock()
	detecteur.actif = true
	detecteur.piles = map[string][]string{}
	detecteur.doubles = nil
}

// DoublesEmprunts : les doubles emprunts relevés depuis l'activation, chacun avec les deux piles.
func DoublesEmprunts() []string {
	detecteur.mu.Lock()
	defer detecteur.mu.Unlock()
	return append([]string(nil), detecteur.doubles...)
}

// DesactiverDetecteurDoubles : retour au régime de production.
func DesactiverDetecteurDoubles() {
	detecteur.mu.Lock()
	defer detecteur.mu.Unlock()
	detecteur.actif = false
}

func (d *detecteurEmprunts) on() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.actif
}

// tenu : appelé sous le verrou du pool, à chaque emprunt accordé.
func (d *detecteurEmprunts) tenu(ws string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.piles[ws] = append(d.piles[ws], string(debug.Stack()))
}

// rendu : appelé sous le verrou du pool, au retour d'une connexion.
func (d *detecteurEmprunts) rendu(ws string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p := d.piles[ws]; len(p) > 1 {
		d.piles[ws] = p[:len(p)-1]
	} else {
		delete(d.piles, ws)
	}
}

// double : appelé sous le verrou du pool, quand un espace demande une seconde connexion.
func (d *detecteurEmprunts) double(ws string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	premier := ""
	if p := d.piles[ws]; len(p) > 0 {
		premier = p[0]
	}
	msg := "ESPACE " + ws + "\n--- PREMIER EMPRUNT (tenu encore) ---\n" + premier +
		"\n--- SECOND EMPRUNT (refusé) ---\n" + string(debug.Stack())
	d.doubles = append(d.doubles, msg)
	return fmt.Errorf("%w (espace %s) :\n%s", ErrDoubleEmprunt, ws, strings.TrimSpace(msg))
}

// BorrowTimeoutPourEssai règle le délai d'emprunt d'un essai et rend l'ancienne valeur.
func BorrowTimeoutPourEssai(d time.Duration) time.Duration {
	old := borrowTimeout
	borrowTimeout = d
	return old
}

// --- Double attendu (essai seulement). Un essai qui veut VOIR une écriture attendre le verrou de la base pendant qu'il tient une
// transaction de l'espace marque cet appel. Le marquage est porté par le contexte, pour ce seul appel ; il n'existe pas en production.

type cleDoubleAttendu struct{}

// AutoriseDoubleEmpruntPourEssai : contexte dont le prochain emprunt du même espace est un double VOULU (voir le détecteur).
func AutoriseDoubleEmpruntPourEssai(ctx context.Context) context.Context {
	return context.WithValue(ctx, cleDoubleAttendu{}, true)
}

func doubleAttendu(ctx context.Context) bool {
	v, _ := ctx.Value(cleDoubleAttendu{}).(bool)
	return v
}

// AvecDelai exécute f dans UNE transaction dont le délai de requête est celui donné (SET LOCAL, fiche 119, point 3). Pour les
// travaux légitimement longs (rattrapage de masse, par exemple) : le plafond par défaut reste celui des autres requêtes.
// Le délai ne vaut que pour cette transaction : la connexion rend ensuite son réglage habituel.
func AvecDelai(ctx context.Context, db *sql.DB, delai time.Duration, f func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return traduit(ctx, err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL statement_timeout = %d", delai.Milliseconds())); err != nil {
		return traduit(ctx, err)
	}
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
