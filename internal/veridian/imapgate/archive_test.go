package imapgate

import (
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
	"github.com/emersion/go-imap/v2"
)

// Archive et Junk de bout en bout avec un client go-imap (fiche 84) : les dossiers sont annoncés, MOVE range et restaure,
// les refus sont dits en clair (CANNOT), et chaque boîte ne voit que la sienne.

func TestArchiveJunk_MoveAndRefusals(t *testing.T) {
	b := newBench(t)
	id1 := b.boxes.add(10, "pJC", mailbox.BoxInbox, "Archiver moi", "a", true)
	b.boxes.add(11, "pJC", mailbox.BoxInbox, "Indesirable", "b", true)
	c := b.login(t, "jc@boite.fr")

	if !hasFolderAttr(mustList(t, c), "Archive", imap.MailboxAttrArchive) || !hasFolderAttr(mustList(t, c), "Junk", imap.MailboxAttrJunk) {
		t.Fatalf("Archive (\\Archive) ou Junk (\\Junk) non annoncé")
	}
	count := func(folder string) uint32 {
		t.Helper()
		s, err := c.Select(folder, nil).Wait()
		if err != nil {
			t.Fatalf("SELECT %s: %v", folder, err)
		}
		return s.NumMessages
	}
	if count("INBOX") != 2 {
		t.Fatalf("réception de départ: %d", count("INBOX"))
	}
	// Archiver (MOVE) : sort de la réception, entre dans Archive.
	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Move(imap.UIDSetNum(imap.UID(10)), "Archive").Wait(); err != nil {
		t.Fatalf("MOVE vers Archive: %v", err)
	}
	if count("INBOX") != 1 || count("Archive") != 1 {
		t.Fatalf("après archivage: INBOX %d, Archive %d", count("INBOX"), count("Archive"))
	}
	if !b.boxes.msgs[id1].handled {
		t.Fatalf("archiver doit marquer traité dans la boîte unifiée")
	}
	// Indésirable (MOVE) : sort de la réception, entre dans Junk.
	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Move(imap.UIDSetNum(imap.UID(11)), "Junk").Wait(); err != nil {
		t.Fatalf("MOVE vers Junk: %v", err)
	}
	if count("INBOX") != 0 || count("Junk") != 1 {
		t.Fatalf("après indésirable: INBOX %d, Junk %d", count("INBOX"), count("Junk"))
	}
	// Restaurer depuis Archive vers la réception : à traiter de nouveau.
	if _, err := c.Select("Archive", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Move(imap.UIDSetNum(imap.UID(10)), "INBOX").Wait(); err != nil {
		t.Fatalf("MOVE Archive vers INBOX: %v", err)
	}
	if count("INBOX") != 1 || count("Archive") != 0 || b.boxes.msgs[id1].handled {
		t.Fatalf("retour réception: INBOX %d, Archive %d", count("INBOX"), count("Archive"))
	}
	// Supprimer depuis Archive : on réarchive depuis la réception, puis EXPUNGE : le message part à la corbeille.
	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Move(imap.UIDSetNum(imap.UID(10)), "Archive").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select("Archive", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if err := c.Store(imap.UIDSetNum(imap.UID(10)), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Expunge().Collect(); err != nil {
		t.Fatal(err)
	}
	if count("Archive") != 0 || count("Trash") != 1 {
		t.Fatalf("supprimé depuis Archive: Archive %d, Trash %d", count("Archive"), count("Trash"))
	}

	// Refus clairs : COPY vers Archive/Junk, MOVE vers un dossier fixe, création, suppression ou renommage de dossier.
	b.boxes.add(12, "pJC", mailbox.BoxInbox, "Refus", "c", true)
	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Move(imap.UIDSetNum(imap.UID(12)), "Rejets").Wait(); err == nil {
		t.Fatalf("MOVE vers Rejets accepté")
	}
	if count("INBOX") != 1 {
		t.Fatalf("un MOVE refusé a touché la réception: %d", count("INBOX"))
	}
	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Copy(imap.UIDSetNum(imap.UID(12)), "Archive").Wait(); !hasCode(err, imap.ResponseCodeCannot) || !strings.Contains(err.Error(), "MOVE") {
		t.Fatalf("COPY vers Archive : %v, attendu CANNOT avec le conseil MOVE", err)
	}
	if err := c.Create("Perso", nil).Wait(); !hasCode(err, imap.ResponseCodeCannot) {
		t.Fatalf("CREATE : %v, attendu CANNOT avec un texte", err)
	}
	if err := c.Delete("Archive").Wait(); !hasCode(err, imap.ResponseCodeCannot) {
		t.Fatalf("DELETE Archive : %v", err)
	}
	if err := c.Rename("Junk", "Spam", nil).Wait(); !hasCode(err, imap.ResponseCodeCannot) {
		t.Fatalf("RENAME Junk : %v", err)
	}
	// Isolement : une autre boîte ne voit pas ces dossiers remplis.
	o := b.login(t, "autre@boite.fr")
	s, err := o.Select("Archive", nil).Wait()
	if err != nil || s.NumMessages != 0 {
		t.Fatalf("autre boîte voit l'archive: %+v %v", s, err)
	}
}

func hasFolderAttr(list []*imap.ListData, folder string, attr imap.MailboxAttr) bool {
	for _, l := range list {
		if l.Mailbox != folder {
			continue
		}
		for _, a := range l.Attrs {
			if a == attr {
				return true
			}
		}
	}
	return false
}
