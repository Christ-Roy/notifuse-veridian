package mailbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/evenementshub"
)

// Contrat des événements Hub (fiche 129) sur un vrai PostgreSQL : origine de message.received, message.classified, rejeu.

const evHub = "hub"

var evMaintenant = time.Now().UTC().Truncate(time.Second)

var (
	evIMAP = BoxInfo{IntegrationID: "imap1", Address: "hugo.bourdat@animalservicedistribution.fr", ProfileID: "prof1", Folder: "INBOX"}
	evMX   = BoxInfo{IntegrationID: "mx:prof1", Address: "hugo.bourdat@animalservicedistribution.fr", ProfileID: "prof1", Folder: "MX"}
)

func evRefIMAP(uid uint32) MailboxRef {
	return MailboxRef{IntegrationID: "imap1", Folder: "INBOX", UIDValidity: 7, UID: uid}
}

func evRefMX(uid uint32) MailboxRef {
	return MailboxRef{IntegrationID: "mx:prof1", Folder: "MX", UIDValidity: 9, UID: uid}
}

type evLivraison struct {
	Sub, Event string
	Data       map[string]any
}

// evMail : un message reçu. inReplyTo vide = nouveau mail. auth : verdict posé par le port 25 (vide = aucun).
func evMail(from, msgID, inReplyTo, auth string) []byte {
	h := ""
	if auth != "" {
		h += "Authentication-Results: " + auth + "\n"
	}
	h += "From: " + from + "\nTo: hugo.bourdat@animalservicedistribution.fr\nSubject: Question produit\n"
	h += "Date: Thu, 29 Oct 2026 10:15:00 +0100\nMessage-ID: " + msgID + "\n"
	if inReplyTo != "" {
		h += "In-Reply-To: " + inReplyTo + "\n"
	}
	h += "MIME-Version: 1.0\nContent-Type: text/plain; charset=utf-8\n\nBonjour, une question.\n"
	return crlf(h)
}

func evAbonne(t *testing.T, db *sql.DB, id string, enabled bool, events ...string) {
	t.Helper()
	q := make([]string, 0, len(events))
	for _, e := range events {
		q = append(q, `"`+e+`"`)
	}
	if _, err := db.Exec(`INSERT INTO webhook_subscriptions (id, enabled, settings) VALUES ($1,$2,$3)`,
		id, enabled, `{"event_types":[`+strings.Join(q, ",")+`]}`); err != nil {
		t.Fatal(err)
	}
}

func evLivraisons(t *testing.T, db *sql.DB, event string) []evLivraison {
	t.Helper()
	rows, err := db.Query(`SELECT subscription_id, event_type, payload::text FROM webhook_deliveries WHERE event_type LIKE $1`, event+"%")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []evLivraison
	for rows.Next() {
		var l evLivraison
		var raw string
		if err := rows.Scan(&l.Sub, &l.Event, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(raw), &l.Data); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func evUne(t *testing.T, db *sql.DB, event string) evLivraison {
	t.Helper()
	ls := evLivraisons(t, db, event)
	if len(ls) != 1 {
		t.Fatalf("%s : une livraison attendue, %d : %v", event, len(ls), ls)
	}
	return ls[0]
}

func evLivraisonsVers(ls []evLivraison, sub string) []evLivraison {
	var out []evLivraison
	for _, l := range ls {
		if l.Sub == sub {
			out = append(out, l)
		}
	}
	return out
}

func evOrigine(l evLivraison) map[string]any {
	o, _ := l.Data["origine"].(map[string]any)
	return o
}

// evEnvoi enregistre un envoi de l'espace à une date. Rend son identifiant interne et son Message-ID.
func evEnvoi(t *testing.T, g *Ingestor, db *sql.DB, mh, contact string, at time.Time) (string, string) {
	t.Helper()
	ok, err := g.RecordSent(context.Background(), SentInput{WorkspaceID: "ws1", MessageHistoryID: mh, ContactEmail: contact,
		FromAddress: "hugo.bourdat@animalservicedistribution.fr", Subject: "Présentation", SentAt: at, BodySource: BodyCaptured})
	if err != nil || !ok {
		t.Fatalf("envoi %s : %v %v", mh, ok, err)
	}
	var id, msgID string
	if err := db.QueryRow(`SELECT id, message_id FROM veridian_mail_message WHERE direction = 'out' AND contact_email = $1
		ORDER BY occurred_at DESC LIMIT 1`, contact).Scan(&id, &msgID); err != nil {
		t.Fatal(err)
	}
	return id, msgID
}

func evRecu(t *testing.T, g *Ingestor, box BoxInfo, r MailboxRef, raw []byte, at time.Time) *Message {
	t.Helper()
	m, ins, err := g.IngestRaw(context.Background(), "ws1", box, r, raw, at, false)
	if err != nil || !ins || m == nil {
		t.Fatalf("ingestion : inséré=%v %v", ins, err)
	}
	return m
}

// Origine : lien par l'envoi rattaché, dernier envoi sinon, borné à la réception.

func TestEvenements_ReponseRattacheeDonneLien(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	evAbonne(t, db, evHub, true, "message.received")
	id, msgID := evEnvoi(t, g, db, "ws1_env1", "marie@exemple.fr", evMaintenant.Add(-48*time.Hour))
	m := evRecu(t, g, evIMAP, evRefIMAP(1), evMail("Marie <marie@exemple.fr>", "<r1@exemple.fr>", msgID, ""), evMaintenant)
	l := evUne(t, db, "message.received")
	if l.Data["message_id"] != m.ID {
		t.Fatalf("message_id : %v", l.Data["message_id"])
	}
	o := evOrigine(l)
	if o == nil || o["mode"] != "lien" || o["message_id"] != id {
		t.Fatalf("origine attendue lien vers %s : %v", id, o)
	}
	if _, ok := o["occurred_at"].(string); !ok {
		t.Fatalf("occurred_at de l'envoi absent : %v", o)
	}
	for k := range o {
		if k != "mode" && k != "message_id" && k != "occurred_at" {
			t.Fatalf("champ d'origine hors contrat : %s", k)
		}
	}
}

func TestEvenements_NouveauMailDonneDernierEnvoi(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	evAbonne(t, db, evHub, true, "message.received")
	id, _ := evEnvoi(t, g, db, "ws1_env2", "paul@exemple.fr", evMaintenant.Add(-48*time.Hour))
	evRecu(t, g, evIMAP, evRefIMAP(2), evMail("Paul <paul@exemple.fr>", "<n1@exemple.fr>", "", ""), evMaintenant)
	o := evOrigine(evUne(t, db, "message.received"))
	if o == nil || o["mode"] != "dernier_envoi" || o["message_id"] != id {
		t.Fatalf("nouveau mail : origine dernier_envoi vers %s attendue : %v", id, o)
	}
}

func TestEvenements_AucunEnvoiChampAbsent(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	evAbonne(t, db, evHub, true, "message.received")
	evRecu(t, g, evIMAP, evRefIMAP(3), evMail("Inconnu <inconnu@exemple.fr>", "<n2@exemple.fr>", "", ""), evMaintenant)
	l := evUne(t, db, "message.received")
	if _, ok := l.Data["origine"]; ok {
		t.Fatalf("aucun envoi : le champ origine est absent, pas nul : %v", l.Data["origine"])
	}
}

// Un envoi postérieur à la réception ne compte pas, ni à l'arrivée ni au rejeu (la borne est dans l'événement).
func TestEvenements_EnvoiPosterieurIgnore(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	evAbonne(t, db, evHub, true, "message.received")
	m := evRecu(t, g, evIMAP, evRefIMAP(4), evMail("Luc <luc@exemple.fr>", "<n3@exemple.fr>", "", ""), evMaintenant.Add(-time.Hour))
	evEnvoi(t, g, db, "ws1_env3", "luc@exemple.fr", evMaintenant)
	if _, ok := evUne(t, db, "message.received").Data["origine"]; ok {
		t.Fatal("envoi postérieur à la réception : origine présente à l'arrivée")
	}
	if _, err := evenementshub.Replay(context.Background(), db, evHub, m.ID); err != nil {
		t.Fatal(err)
	}
	ls := evLivraisons(t, db, "message.received")
	if len(ls) != 2 {
		t.Fatalf("deux livraisons attendues (arrivée et rejeu) : %d", len(ls))
	}
	for _, l := range ls {
		if _, ok := l.Data["origine"]; ok {
			t.Fatal("rejeu : l'envoi postérieur à la réception ne doit pas devenir l'origine")
		}
	}
}

// Port 25 : le dernier envoi n'est retenu que si l'expéditeur a été vérifié à l'arrivée (même garde que le repli faible).
func TestEvenements_Port25VerifieOuNon(t *testing.T) {
	cas := []struct {
		nom, auth string
		verifie   bool
	}{
		{"dmarc pass", "mx.veridian.site; dmarc=pass header.from=exemple.fr", true},
		{"dmarc fail", "mx.veridian.site; dmarc=fail header.from=exemple.fr", false},
		{"sans verdict", "", false},
	}
	for i, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			s, db := testStore(t)
			g := testIngestor(s)
			evAbonne(t, db, evHub, true, "message.received")
			id, _ := evEnvoi(t, g, db, "ws1_mx", "pierre@exemple.fr", evMaintenant.Add(-48*time.Hour))
			m := evRecu(t, g, evMX, evRefMX(uint32(i+1)), evMail("Pierre <pierre@exemple.fr>", "<p1@exemple.fr>", "", c.auth), evMaintenant)
			var v sql.NullBool
			if err := db.QueryRow(`SELECT expediteur_verifie FROM veridian_mail_message WHERE id = $1`, m.ID).Scan(&v); err != nil {
				t.Fatal(err)
			}
			if !v.Valid || v.Bool != c.verifie {
				t.Fatalf("expediteur_verifie = %v, attendu %v", v, c.verifie)
			}
			o := evOrigine(evUne(t, db, "message.received"))
			if c.verifie && (o == nil || o["mode"] != "dernier_envoi" || o["message_id"] != id) {
				t.Fatalf("vérifié : origine dernier_envoi attendue : %v", o)
			}
			if !c.verifie && o != nil {
				t.Fatalf("non vérifié : origine interdite : %v", o)
			}
		})
	}
}

// Étiquette : message.classified part à la pose et au changement de valeur, jamais pour une reposée, une copie ou un refus.

func TestEvenements_MessageClassifie(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	ctx := context.Background()
	evAbonne(t, db, evHub, true, "message.received", "message.classified")
	m := evRecu(t, g, evIMAP, evRefIMAP(10), evMail("Jo <jo@exemple.fr>", "<c1@exemple.fr>", "", ""), evMaintenant)
	score := 0.91
	if n, err := s.SaveInterest(ctx, "ws1", []InterestResult{{ID: m.ID, Label: "rdv", Score: &score, Model: "m1"}}); err != nil || n != 1 {
		t.Fatalf("pose de l'étiquette : %d %v", n, err)
	}
	classes := evLivraisons(t, db, "message.classified")
	if len(classes) != 1 {
		t.Fatalf("pose : un message.classified attendu, %d", len(classes))
	}
	c := classes[0]
	if len(c.Data) != 3 || c.Data["message_id"] != m.ID || c.Data["interest_label"] != "rdv" || c.Data["interest_at"] == nil {
		t.Fatalf("charge utile hors contrat : %v", c.Data)
	}
	if _, err := db.Exec(`UPDATE veridian_mail_message SET interest_label = 'rdv' WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 1 {
		t.Fatalf("valeur reposée à l'identique : %d événements", n)
	}
	if _, err := db.Exec(`UPDATE veridian_mail_message SET interest_label = 'refus' WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 2 {
		t.Fatalf("valeur changée : %d événements, 2 attendus", n)
	}
	copie := evRecu(t, g, evIMAP, evRefIMAP(11), evMail("Kim <kim@exemple.fr>", "<c2@exemple.fr>", "", ""), evMaintenant)
	if _, err := db.Exec(`UPDATE veridian_mail_message SET duplicate_of = $2, interest_label = 'achat' WHERE id = $1`, copie.ID, m.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 2 {
		t.Fatalf("copie : aucun événement attendu, %d au total", n)
	}
	refuse := evRecu(t, g, evIMAP, evRefIMAP(12), evMail("Ida <ida@exemple.fr>", "<c3@exemple.fr>", "", ""), evMaintenant)
	if err := s.MarkRefused(ctx, "ws1", refuse.ID, 400); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 2 {
		t.Fatalf("classement refusé : aucun événement attendu, %d au total", n)
	}
}

// Éteint par défaut : un abonnement qui ne demande que message.received ne reçoit jamais message.classified.
func TestEvenements_ClassifieEteintSansDemande(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	evAbonne(t, db, evHub, true, "message.received")
	m := evRecu(t, g, evIMAP, evRefIMAP(20), evMail("Ana <ana@exemple.fr>", "<e1@exemple.fr>", "", ""), evMaintenant)
	if _, err := s.SaveInterest(context.Background(), "ws1", []InterestResult{{ID: m.ID, Label: "rdv", Model: "m1"}}); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 0 {
		t.Fatalf("abonnement sans la demande : %d événements", n)
	}
}

// Panne : une fonction cassée ne bloque ni le mail ni l'étiquette.
func TestEvenements_PanneNeBloqueNiMailNiEtiquette(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	evAbonne(t, db, evHub, true, "message.received", "message.classified")
	for _, q := range []string{
		`ALTER FUNCTION veridian_evh_payload_received(veridian_mail_message) RENAME TO evh_casse_recu`,
		`ALTER FUNCTION veridian_evh_payload_classified(veridian_mail_message) RENAME TO evh_casse_classe`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	m := evRecu(t, g, evIMAP, evRefIMAP(30), evMail("Eva <eva@exemple.fr>", "<f1@exemple.fr>", "", ""), evMaintenant)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE id = $1`, m.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("le mail doit être rangé malgré la panne : %d %v", n, err)
	}
	if _, err := db.Exec(`UPDATE veridian_mail_message SET interest_label = 'rdv', interest_at = NOW() WHERE id = $1`, m.ID); err != nil {
		t.Fatalf("la pose de l'étiquette ne doit jamais échouer : %v", err)
	}
	var label sql.NullString
	if err := db.QueryRow(`SELECT interest_label FROM veridian_mail_message WHERE id = $1`, m.ID).Scan(&label); err != nil || label.String != "rdv" {
		t.Fatalf("étiquette non enregistrée : %v %v", label, err)
	}
	if n := len(evLivraisons(t, db, "message")); n != 0 {
		t.Fatalf("panne : aucune livraison attendue, %d", n)
	}
}

// Rejeu : une livraison neuve vers le Hub seulement, même contenu que le déclencheur.

func TestEvenements_RejeuUnMessageVersLeHubSeulement(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	ctx := context.Background()
	evAbonne(t, db, evHub, true, "message.received")
	evAbonne(t, db, "client", true, "message.received")
	m := evRecu(t, g, evIMAP, evRefIMAP(40), evMail("Gus <gus@exemple.fr>", "<g1@exemple.fr>", "", ""), evMaintenant)
	if n := len(evLivraisons(t, db, "message.received")); n != 2 {
		t.Fatalf("arrivée : une livraison par abonnement, %d", n)
	}
	var declencheur evLivraison
	for _, l := range evLivraisons(t, db, "message.received") {
		if l.Sub == evHub {
			declencheur = l
		}
	}
	// Sans étiquette : le même contenu que le déclencheur.
	if _, err := evenementshub.Replay(ctx, db, evHub, m.ID); err != nil {
		t.Fatal(err)
	}
	ls := evLivraisons(t, db, "message.received")
	if len(ls) != 3 {
		t.Fatalf("rejeu : une livraison neuve, %d au total", len(ls))
	}
	nouvelle := ls[2]
	if n := len(evLivraisonsVers(ls, "client")); n != 1 {
		t.Fatalf("le rejeu ne touche pas l'abonnement client : %d livraisons client, 1 attendue (arrivée)", n)
	}
	if nouvelle.Sub != evHub || !reflect.DeepEqual(nouvelle.Data, declencheur.Data) {
		t.Fatalf("rejeu : contenu différent du déclencheur\n%v\n%v", nouvelle.Data, declencheur.Data)
	}
	// Avec étiquette : interest_label et interest_at s'ajoutent.
	if _, err := db.Exec(`UPDATE veridian_mail_message SET interest_label = 'achat', interest_at = NOW() WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := evenementshub.Replay(ctx, db, evHub, m.ID); err != nil {
		t.Fatal(err)
	}
	ls = evLivraisons(t, db, "message.received")
	last := ls[len(ls)-1]
	if last.Data["interest_label"] != "achat" || last.Data["interest_at"] == nil {
		t.Fatalf("rejeu avec étiquette : %v", last.Data)
	}
	// Double rejeu : deux livraisons, le même message ; le Hub dédoublonne.
	if _, err := evenementshub.Replay(ctx, db, evHub, m.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.received")); n != 5 {
		t.Fatalf("double rejeu : %d livraisons, 5 attendues", n)
	}
}

func TestEvenements_RejeuRefuseClairement(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	ctx := context.Background()
	evAbonne(t, db, evHub, true, "message.received")
	envoiID, msgID := evEnvoi(t, g, db, "ws1_env9", "hana@exemple.fr", evMaintenant.Add(-48*time.Hour))
	m := evRecu(t, g, evIMAP, evRefIMAP(50), evMail("Hana <hana@exemple.fr>", "<h1@exemple.fr>", msgID, ""), evMaintenant)
	avant := len(evLivraisons(t, db, "message"))
	refus := func(nom string, id, sub string, want error) {
		t.Helper()
		_, err := evenementshub.Replay(ctx, db, sub, id)
		if !errors.Is(err, want) {
			t.Fatalf("%s : refus %v attendu, reçu %v", nom, want, err)
		}
	}
	refus("identifiant inconnu", "inconnu", evHub, evenementshub.ErrUnknownMessage)
	refus("message sortant", envoiID, evHub, evenementshub.ErrNotIncoming)
	refus("abonnement du Hub absent", m.ID, "absent", evenementshub.ErrHubOff)
	if _, err := db.Exec(`UPDATE veridian_mail_message SET headers = headers || '{"X-Sieve-Redirected-From": ["relais"]}' WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	refus("copie Sieve", m.ID, evHub, evenementshub.ErrCopy)
	if _, err := db.Exec(`UPDATE veridian_mail_message SET headers = '{}', duplicate_of = $2 WHERE id = $1`, m.ID, envoiID); err != nil {
		t.Fatal(err)
	}
	refus("copie (duplicate_of)", m.ID, evHub, evenementshub.ErrCopy)
	if _, err := db.Exec(`UPDATE veridian_mail_message SET duplicate_of = NULL WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE webhook_subscriptions SET enabled = false WHERE id = $1`, evHub); err != nil {
		t.Fatal(err)
	}
	refus("abonnement désactivé", m.ID, evHub, evenementshub.ErrHubOff)
	if _, err := db.Exec(`UPDATE webhook_subscriptions SET enabled = true, settings = '{"event_types":["message.classified"]}' WHERE id = $1`, evHub); err != nil {
		t.Fatal(err)
	}
	refus("abonnement sans message.received", m.ID, evHub, evenementshub.ErrHubOff)
	if n := len(evLivraisons(t, db, "message")); n != avant {
		t.Fatalf("un refus n'ajoute aucune livraison : %d au lieu de %d", n, avant)
	}
}

// Index : les recherches du déclencheur et de l'origine utilisent un index (plan mesuré, parcours séquentiel interdit).
func TestEvenements_IndexUtilises(t *testing.T) {
	_, db := testStore(t)
	if _, err := db.Exec(`SET enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ requete, index string }{
		{`SELECT o.id FROM veridian_mail_message o WHERE o.direction = 'out' AND o.kind = 'sent' AND o.contact_email = 'x@y.fr' AND o.occurred_at < NOW() ORDER BY o.occurred_at DESC LIMIT 1`, "idx_vmm_dernier_envoi"},
		{`SELECT o.id FROM veridian_mail_message o WHERE o.direction = 'out' AND o.kind = 'sent' AND (o.id = 'x' OR o.sent_ref = 'x') LIMIT 1`, "Index"},
		{`SELECT o.id FROM veridian_mail_message o WHERE o.sent_ref = 'x'`, "idx_vmm_sent_ref"},
	} {
		rows, err := db.Query(`EXPLAIN ` + c.requete)
		if err != nil {
			t.Fatal(err)
		}
		var plan strings.Builder
		for rows.Next() {
			var ligne string
			if err := rows.Scan(&ligne); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(ligne + "\n")
		}
		rows.Close()
		if !strings.Contains(plan.String(), c.index) || strings.Contains(plan.String(), "Seq Scan on veridian_mail_message") {
			t.Fatalf("index %s attendu, plan :\n%s\nrequête : %s", c.index, plan.String(), c.requete)
		}
	}
}

// Copie pas encore marquée (ingestion en deux temps) : le classement ne part pas, comme message.received à l'arrivée.
func TestEvenements_ClassifieNeSortPasPourCopieNonMarquee(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	ctx := context.Background()
	evAbonne(t, db, evHub, true, "message.received", "message.classified")
	orig := evRecu(t, g, evIMAP, evRefIMAP(60), evMail("Nina <nina@exemple.fr>", "<dup1@exemple.fr>", "", ""), evMaintenant)
	copie := evRecu(t, g, evIMAP, evRefIMAP(61), evMail("Nina <nina@exemple.fr>", "<dup1@exemple.fr>", "", ""), evMaintenant)
	var dupOf sql.NullString
	if err := db.QueryRow(`SELECT duplicate_of FROM veridian_mail_message WHERE id = $1`, copie.ID).Scan(&dupOf); err != nil || !dupOf.Valid {
		t.Fatalf("la seconde arrivée doit être une copie : %v %v", dupOf, err)
	}
	// Simule la fenêtre : la copie n'est pas encore marquée quand le classement la touche.
	if _, err := db.Exec(`UPDATE veridian_mail_message SET duplicate_of = NULL WHERE id = $1`, copie.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveInterest(ctx, "ws1", []InterestResult{{ID: copie.ID, Label: "rdv", Model: "m1"}}); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 0 {
		t.Fatalf("copie non marquée : %d classés émis, 0 attendu", n)
	}
	if _, err := s.SaveInterest(ctx, "ws1", []InterestResult{{ID: orig.ID, Label: "rdv", Model: "m1"}}); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 1 {
		t.Fatalf("l'original part : %d classés, 1 attendu", n)
	}
}

// En-tête Sieve : ni message.received ni message.classified (le Hub ne reçoit jamais une copie Sieve).
func TestEvenements_ClassifieNeSortPasPourSieve(t *testing.T) {
	s, db := testStore(t)
	g := testIngestor(s)
	evAbonne(t, db, evHub, true, "message.received", "message.classified")
	m := evRecu(t, g, evIMAP, evRefIMAP(62), evMail("Ola <ola@exemple.fr>", "<sv1@exemple.fr>", "", ""), evMaintenant)
	if _, err := db.Exec(`UPDATE veridian_mail_message SET headers = headers || '{"X-Sieve-Redirected-From": ["relais"]}' WHERE id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveInterest(context.Background(), "ws1", []InterestResult{{ID: m.ID, Label: "rdv", Model: "m1"}}); err != nil {
		t.Fatal(err)
	}
	if n := len(evLivraisons(t, db, "message.classified")); n != 0 {
		t.Fatalf("en-tête Sieve : %d classés émis, 0 attendu", n)
	}
}
