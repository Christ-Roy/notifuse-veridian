package imapgate

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/boxaccess"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/draftsql"
	"github.com/Notifuse/notifuse/internal/veridian/testpg"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/ratelimiter"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// stubDrafts : le dossier Drafts sans contenu (les épreuves qui ne le touchent pas). appendErr : erreur rendue à APPEND.
type stubDrafts struct{ appendErr error }

func (s stubDrafts) DraftIndex(context.Context, string, string) ([]mailbox.BoxEntry, int64, error) {
	return nil, 1, nil
}
func (s stubDrafts) DraftRaw(context.Context, string, string, []string) (map[string][]byte, error) {
	return nil, nil
}
func (s stubDrafts) DraftAppend(context.Context, string, string, []byte, []string, time.Time) (int64, error) {
	return 0, s.appendErr
}
func (s stubDrafts) DraftSetFlags(context.Context, string, string, string, []string) error {
	return nil
}
func (s stubDrafts) DraftDelete(context.Context, string, string, string) error { return nil }

// prepDrafts : les tables du dossier Drafts, sur une base neuve.
func prepDrafts(db *sql.DB) error {
	for _, q := range draftsql.Statements {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

// newDraftBench sert la passerelle avec le vrai stockage des brouillons (PostgreSQL). Deux espaces : ws (deux boîtes) et ws2.
func newDraftBench(t *testing.T) *bench {
	t.Helper()
	db1 := testpg.System(t, prepDrafts)
	db2 := testpg.System(t, prepDrafts)
	store := mailbox.NewStore(func(_ context.Context, ws string) (*sql.DB, error) {
		switch ws {
		case "ws":
			return db1, nil
		case "ws2":
			return db2, nil
		}
		return nil, errors.New("espace inconnu")
	}, func(context.Context, string) (string, error) { return "cle-test-brouillons", nil })
	auth := &fakeAuth{accs: map[string]*boxaccess.Access{
		"jc@boite.fr|bon":     {ID: "a1", WorkspaceID: "ws", ProfileID: "pJC", Address: "jc@boite.fr"},
		"autre@boite.fr|bon":  {ID: "a2", WorkspaceID: "ws", ProfileID: "pAutre", Address: "autre@boite.fr"},
		"intrus@boite.fr|bon": {ID: "a3", WorkspaceID: "ws2", ProfileID: "pJC", Address: "intrus@boite.fr"},
	}, revoked: map[string]bool{}}
	boxes := &fakeBoxes{msgs: map[string]*fakeMsg{}}
	rl := ratelimiter.NewRateLimiter()
	rl.SetPolicy(LimitIP, TriesPerIP, LimitWindow)
	rl.SetPolicy(LimitAddress, TriesPerAddr, LimitWindow)
	t.Cleanup(rl.Stop)
	srv, err := New(Config{TLSConfig: selfSigned(t), Auth: auth, Boxes: boxes, Drafts: store, Limiter: rl, Logger: logger.NewLogger()})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := &startedListener{Listener: ln, ready: make(chan struct{})}
	go func() { _ = srv.Serve(started) }()
	<-started.ready
	t.Cleanup(func() { _ = srv.Close() })
	return &bench{addr: ln.Addr().String(), auth: auth, boxes: boxes, srv: srv}
}

func draftMail(tag string) []byte {
	return []byte("From: jc@boite.fr\r\nTo: client@exemple.fr\r\nSubject: " + tag + "\r\n\r\nBrouillon « " + tag + " » à l'accent.\r\n")
}

func appendDraft(t *testing.T, c *imapclient.Client, folder string, raw []byte) (*imap.AppendData, error) {
	t.Helper()
	cmd := c.Append(folder, int64(len(raw)), &imap.AppendOptions{Flags: []imap.Flag{imap.FlagDraft, imap.FlagSeen}, Time: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)})
	if _, err := cmd.Write(raw); err != nil {
		t.Fatalf("écriture du littéral: %v", err)
	}
	if err := cmd.Close(); err != nil {
		t.Fatalf("fin du littéral: %v", err)
	}
	return cmd.Wait()
}

// TestDrafts_BoutEnBout : un vrai client go-imap sur le vrai stockage. Chaque étape est vue réussir ou échouer.
func TestDrafts_BoutEnBout(t *testing.T) {
	b := newDraftBench(t)
	c := b.login(t, "jc@boite.fr")

	if _, ok := c.Caps()[imap.CapSpecialUse]; !ok {
		t.Fatalf("SPECIAL-USE non annoncé")
	}
	list, err := c.List("", "*", nil).Collect()
	if err != nil {
		t.Fatal(err)
	}
	if !hasDraftsAttr(list) {
		t.Fatalf("LIST ne montre pas Drafts \\Drafts : %+v", list)
	}

	raw1, raw2, raw3 := draftMail("TEST-1"), draftMail("TEST-2"), draftMail("TEST-3")
	d1, err := appendDraft(t, c, "Drafts", raw1)
	if err != nil || d1.UID != 1 {
		t.Fatalf("APPEND 1: uid=%v err=%v", d1, err)
	}
	sel, err := c.Select("Drafts", nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	if sel.NumMessages != 1 || sel.UIDNext != 2 || sel.UIDValidity != d1.UIDValidity {
		t.Fatalf("SELECT Drafts: %+v", sel)
	}
	if got := fetchBody(t, c, 1); string(got) != string(raw1) {
		t.Fatalf("FETCH rend un autre brouillon:\n%q\n%q", got, raw1)
	}
	msgs, err := c.Fetch(imap.UIDSetNum(1), &imap.FetchOptions{UID: true, Flags: true, RFC822Size: true, InternalDate: true}).Collect()
	if err != nil || len(msgs) != 1 {
		t.Fatalf("FETCH métadonnées: %v %d", err, len(msgs))
	}
	if msgs[0].RFC822Size != int64(len(raw1)) || !hasFlag(msgs[0].Flags, imap.FlagDraft) || !hasFlag(msgs[0].Flags, imap.FlagSeen) {
		t.Fatalf("taille ou drapeaux: %d %v", msgs[0].RFC822Size, msgs[0].Flags)
	}

	// Remplacement comme Mail : APPEND du neuf, STORE \Deleted sur l'ancien, EXPUNGE.
	if d2, err := appendDraft(t, c, "Drafts", raw2); err != nil || d2.UID != 2 {
		t.Fatalf("APPEND 2: %v %v", d2, err)
	}
	if err := c.Store(imap.UIDSetNum(1), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		t.Fatalf("STORE \\Deleted: %v", err)
	}
	if exp, err := c.Expunge().Collect(); err != nil || len(exp) != 1 || exp[0] != 1 {
		t.Fatalf("EXPUNGE: %v %v", exp, err)
	}
	if st, err := c.Status("Drafts", &imap.StatusOptions{NumMessages: true, UIDNext: true}).Wait(); err != nil || *st.NumMessages != 1 || st.UIDNext != 3 {
		t.Fatalf("STATUS après remplacement: %+v %v", st, err)
	}
	if _, err := c.Select("Drafts", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if got := fetchBody(t, c, 2); string(got) != string(raw2) {
		t.Fatalf("il ne reste pas que le neuf: %q", got)
	}

	// Isolement : un autre accès de l'espace (autre boîte) et la même adresse dans un autre espace ne voient rien.
	for _, who := range []string{"autre@boite.fr", "intrus@boite.fr"} {
		o := b.login(t, who)
		if !hasDraftsAttr(mustList(t, o)) {
			t.Fatalf("%s : Drafts absent du LIST (le dossier doit exister partout)", who)
		}
		if s, err := o.Select("Drafts", nil).Wait(); err != nil || s.NumMessages != 0 {
			t.Fatalf("%s voit des brouillons: %+v %v", who, s, err)
		}
	}

	// Corbeille : MOVE d'un brouillon vers Trash l'efface pour de bon, et le compteur ne redescend pas.
	if d3, err := appendDraft(t, c, "Drafts", raw3); err != nil || d3.UID != 3 {
		t.Fatalf("APPEND 3: %v %v", d3, err)
	}
	if _, err := c.Select("Drafts", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Move(imap.UIDSetNum(3), "Trash").Wait(); err != nil {
		t.Fatalf("MOVE vers Trash: %v", err)
	}
	if st, err := c.Status("Drafts", &imap.StatusOptions{NumMessages: true, UIDNext: true}).Wait(); err != nil || *st.NumMessages != 1 || st.UIDNext != 4 {
		t.Fatalf("après MOVE : %+v %v", st, err)
	}

	// Refus : rien ne se range ni ne se déplace hors des règles, CREATE/DELETE/RENAME restent fermés.
	if _, err := c.Move(imap.UIDSetNum(2), "INBOX").Wait(); err == nil {
		t.Fatalf("MOVE d'un brouillon vers INBOX accepté")
	}
	if _, err := appendDraft(t, c, "Brouillons", draftMail("x")); !hasCode(err, imap.ResponseCodeTryCreate) {
		t.Fatalf("APPEND vers un dossier inconnu : %v, attendu TRYCREATE", err)
	}
	if err := c.Create("Autre", nil).Wait(); err == nil {
		t.Fatalf("CREATE accepté")
	}
	if err := c.Delete("Drafts").Wait(); err == nil {
		t.Fatalf("DELETE de Drafts accepté")
	}
	if err := c.Rename("Drafts", "Ailleurs", nil).Wait(); err == nil {
		t.Fatalf("RENAME de Drafts accepté")
	}
}

func mustList(t *testing.T, c *imapclient.Client) []*imap.ListData {
	t.Helper()
	l, err := c.List("", "*", nil).Collect()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func hasDraftsAttr(list []*imap.ListData) bool {
	for _, l := range list {
		if l.Mailbox != "Drafts" {
			continue
		}
		for _, a := range l.Attrs {
			if a == imap.MailboxAttrDrafts {
				return true
			}
		}
	}
	return false
}

func hasFlag(fs []imap.Flag, f imap.Flag) bool {
	for _, x := range fs {
		if x == f {
			return true
		}
	}
	return false
}

func hasCode(err error, code imap.ResponseCode) bool {
	var ie *imap.Error
	return errors.As(err, &ie) && ie.Code == code
}

func fetchBody(t *testing.T, c *imapclient.Client, uid uint32) []byte {
	t.Helper()
	msgs, err := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{UID: true,
		BodySection: []*imap.FetchItemBodySection{{Peek: true}}}).Collect()
	if err != nil || len(msgs) != 1 {
		t.Fatalf("FETCH uid %d: %v (%d messages)", uid, err, len(msgs))
	}
	return msgs[0].FindBodySection(&imap.FetchItemBodySection{Peek: true})
}

// TestDrafts_QuotaRefusedWithReason : une borne atteinte se dit en LIMIT, jamais en avalant le dépôt.
func TestDrafts_QuotaRefusedWithReason(t *testing.T) {
	auth := &fakeAuth{accs: map[string]*boxaccess.Access{
		"jc@boite.fr|bon": {ID: "a1", WorkspaceID: "ws", ProfileID: "pJC", Address: "jc@boite.fr"},
	}, revoked: map[string]bool{}}
	boxes := &fakeBoxes{msgs: map[string]*fakeMsg{}}
	rl := ratelimiter.NewRateLimiter()
	rl.SetPolicy(LimitIP, TriesPerIP, LimitWindow)
	rl.SetPolicy(LimitAddress, TriesPerAddr, LimitWindow)
	t.Cleanup(rl.Stop)
	srv, err := New(Config{TLSConfig: selfSigned(t), Auth: auth, Boxes: boxes, Drafts: stubDrafts{appendErr: mailbox.ErrDraftsFull}, Limiter: rl, Logger: logger.NewLogger()})
	if err != nil {
		t.Fatal(err)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	started := &startedListener{Listener: ln, ready: make(chan struct{})}
	go func() { _ = srv.Serve(started) }()
	<-started.ready
	t.Cleanup(func() { _ = srv.Close() })
	c, err := imapclient.DialTLS(ln.Addr().String(), &imapclient.Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Login("jc@boite.fr", "bon").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := appendDraft(t, c, "Drafts", draftMail("plein")); !hasCode(err, imap.ResponseCodeLimit) {
		t.Fatalf("borne atteinte : %v, attendu LIMIT", err)
	}
}
