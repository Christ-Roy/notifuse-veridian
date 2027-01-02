package mailbox

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"
)

// Tests PostgreSQL de la règle « entrant de prospect » (fiche 105) : une cellule par branche, les faux positifs
// qu'on refuse (Instagram, Google, newsletter, collègue webmail), la migration V93 et le périmètre de l'API.

// fixedIdentities : registre de test (adresses d'envoi de tous les espaces). Une seconde identité, d'un autre espace,
// est ajoutée ici sans toucher au code de la règle (test « seconde identité reconnue sans code »).
type fixedIdentities map[string]string

func (f fixedIdentities) Owners(context.Context) (map[string][]string, error) {
	out := map[string][]string{}
	for k, v := range f {
		out[k] = []string{v}
	}
	return out, nil
}

// fixedIdentitiesMulti : une identité déclarée par plusieurs espaces.
type fixedIdentitiesMulti map[string][]string

func (f fixedIdentitiesMulti) Owners(context.Context) (map[string][]string, error) { return f, nil }

var identitesTest = fixedIdentities{"jean-claude.benard@messagerie-nord-776.fr": "greenbeamcraft", "relance@autre-espace.fr": "autre-espace", "client.perso@gmail.com": "client"}

// seedHistorique : ce que l'espace a déjà écrit. Les contacts « campagne » ont reçu un envoi de campagne (broadcast_id) ;
// « manuel@zeta.fr » a reçu un envoi sans campagne (manuel ou transactionnel) : il ne crée jamais de prospect (fiche 105, V96).
func seedHistorique(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, c := range []string{"client@acme.fr", "jean@gmail.com", "bounce@cible.fr"} {
		if _, err := db.Exec(`INSERT INTO message_history (id, contact_email, broadcast_id) VALUES ($1, $2, 'bc-test')`, "mh-"+c, c); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO message_history (id, contact_email) VALUES ('mh-manuel', 'manuel@zeta.fr')`); err != nil {
		t.Fatal(err)
	}
	// env-1 : envoi d'automation de prospection (commercial). env-2 : envoi manuel, sans campagne.
	if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, link)
		VALUES ('env-1', 'out', 'sent', 't-env', 'autre@beta.fr', 'nous@veridian.site', 'Gravure laser pour Pompes Funebres', NOW(), '{"automation_id":"auto-test"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at)
		VALUES ('env-2', 'out', 'sent', 't-env2', 'manuel@zeta.fr', 'logistique@boutique-essai.example', 'Devis manuel', NOW())`); err != nil {
		t.Fatal(err)
	}
}

// entrant : une ligne entrante, sans calcul (prospect NULL), comme une ligne d'avant V93.
func entrant(t *testing.T, db *sql.DB, id, kind, from, subject string, linkedTo string) {
	t.Helper()
	var link any
	if linkedTo != "" {
		link = `{"sent_message_id":"` + linkedTo + `","match_type":"message_id"}`
	}
	if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, link)
		VALUES ($1, 'in', $2, 't-'||$1, $3, $3, $4, NOW(), $5)`, id, kind, from, subject, link); err != nil {
		t.Fatal(err)
	}
}

func TestProspect_Regle(t *testing.T) {
	s, db := testStore(t)
	s.SetIdentities(identitesTest)
	seedHistorique(t, db)
	ctx := context.Background()
	cas := []struct {
		nom, contact, subject string
		linked                bool
		want                  bool
		to                    []string
	}{
		{"rattache a un envoi", "inconnu@x.fr", "Votre devis", true, true, nil},
		{"expediteur deja contacte (journal)", "client@acme.fr", "Bonjour", false, true, nil},
		{"expediteur deja ecrit (envoi enregistre)", "autre@beta.fr", "Oui", false, true, nil},
		{"collegue d'un domaine contacte", "martin@acme.fr", "Devis", false, true, nil},
		{"webmail : pas un collegue de jean@gmail.com", "marie@gmail.com", "Salut", false, false, nil},
		{"webmail deja ecrit lui-meme (sa propre adresse)", "jean@gmail.com", "Salut", false, true, nil},
		{"Re: reprenant notre objet", "essai.olivier@laposte.net", "Re: Gravure laser pour Pompes Funebres", false, true, nil},
		{"sans Re: meme objet : hors prospection", "essai.olivier@laposte.net", "Gravure laser pour Pompes Funebres", false, false, nil},
		{"envoi manuel sans campagne : son destinataire repond, hors prospection", "manuel@zeta.fr", "Re: Devis manuel", false, false, nil},
		{"journal sans campagne (transactionnel) : son expediteur n'est pas un prospect", "manuel@zeta.fr", "Bonjour", false, false, nil},
		{"fournisseur qui repond a notre logistique (identite non commerciale) : hors prospection", "adv@fournisseur-essai.example", "RE: CDE 026 ASD- CONFIRMATION DE COMMANDE", false, false, []string{"logistique@boutique-essai.example"}},
		{"Instagram", "no-reply@mail.instagram.com", "Bienvenue", false, false, nil},
		{"Google", "no-reply@accounts.google.com", "Alerte de securite", false, false, nil},
		{"newsletter", "news@newsletter-bouygues.fr", "Offres du mois", false, false, nil},
		{"adresse vide", "", "Re: x", false, false, nil},
		{"Re: adresse a notre domaine, envoi fait depuis un autre espace (Gravure)", "essai.olivier@laposte.net", "Re: Gravure laser pour Pompes Funebres", false, true, []string{"jean-claude.benard@messagerie-nord-776.fr"}},
		{"Re: adresse a un tiers : pas de signal", "x@laposte.net", "Re: Bonjour", false, false, []string{"quelquun@exemple.org"}},
		{"Re avec espace insecable devant les deux-points (Outlook FR), adresse a notre domaine", "info@vin-essai.example", "Re\u00a0: Re: Cave de Saint Chinian : un graveur laser", false, true, []string{"jean-claude.benard@messagerie-nord-776.fr"}},
		{"Re insecable, sans identite : seule la marque de reponse prouve la reponse (adresse a notre domaine)", "info@vin-essai.example", "Re\u00a0: Cave de Saint Chinian", false, true, []string{"robert@veridian.site"}},
		{"RE : avec espace fine insecable, sans destinataire reconnu", "x@laposte.net", "RE\u202f: Cave", false, false, []string{"quelquun@exemple.org"}},
		{"sans objet, expediteur ecrit depuis une identite de campagne d'un autre espace", "contact@domaine-essai.example", "", false, true, []string{"jean-claude.benard@messagerie-nord-776.fr"}},
		{"reponse automatique a une identite de campagne", "hotel-labrador@exemple.fr", "Réponse automatique : Hotel", false, true, []string{"jean-claude.benard@messagerie-nord-776.fr"}},
		{"DMARC a l'adresse de Robert : pas une identite de campagne", "dmarc@microsoft.com", "Report Domain: messagerie-nord-776.fr", false, false, []string{"robert.brunon@messagerie-nord-776.fr"}},
		{"Fwd: d'un prospect a notre adresse", "takai@free.fr", "Fwd: Takai Karate : un graveur laser", false, true, []string{"robert.brunon@veridian.site"}},
		{"reponse automatique a notre adresse", "mediateur@mediateur-essai.example", "Réponse automatique : Speedy : un graveur laser", false, true, []string{"r.brunon@agence-veridian.fr"}},
		{"newsletter a notre adresse sans prefixe de reponse", "news@newsletter-x.fr", "Offres du mois", false, false, []string{"robert.brunon@veridian.site"}},
		{"publicite au Gmail personnel d'un client : pas une reponse (744 chez arnaudcapitaine07)", "promo@eu.temuemail.com", "Votre colis gratuit", false, false, []string{"client.perso@gmail.com"}},
		{"reponse sans reference, au Gmail personnel : la marque de reponse suffit", "pdg@inconnu.fr", "Re: candidature", false, true, []string{"client.perso@gmail.com"}},
		{"contact deja ecrit, mail neuf au Gmail personnel", "client@acme.fr", "Votre proposition", false, true, []string{"client.perso@gmail.com"}},
	}
	for _, c := range cas {
		got, err := s.ProspectOf(ctx, "ws1", c.contact, c.subject, c.to, c.linked)
		if err != nil {
			t.Fatalf("%s: %v", c.nom, err)
		}
		if got != c.want {
			t.Errorf("%s: prospect=%v, attendu %v", c.nom, got, c.want)
		}
	}
}

// Rattrapage (migration V93) : la même règle, appliquée aux lignes déjà en base, sans toucher aux sorties.
func TestProspect_Rattrapage(t *testing.T) {
	_, db := testStore(t)
	seedHistorique(t, db)
	entrant(t, db, "r-rebond", "bounce_hard", "bounce@cible.fr", "Undelivered", "")
	entrant(t, db, "r-auto", "reply_auto", "client@acme.fr", "Absence", "")
	entrant(t, db, "r-insta", "other", "no-reply@mail.instagram.com", "Bienvenue", "")
	entrant(t, db, "r-lie", "reply_human", "inconnu@x.fr", "Devis", "env-1")
	entrant(t, db, "r-gravure", "other", "essai.olivier@laposte.net", "Re: Gravure laser pour Pompes Funebres", "")
	if _, err := db.Exec(`UPDATE veridian_mail_message SET to_addrs = '{"jean-claude.benard@messagerie-nord-776.fr"}' WHERE id = 'r-gravure'`); err != nil {
		t.Fatal(err)
	}
	last := prospectsql.Statements[len(prospectsql.Statements)-1]
	if _, err := db.Exec(last); err != nil {
		t.Fatalf("rattrapage: %v", err)
	}
	// V94 : une ligne hors prospection que la règle élargie reconnaît (identité de campagne) est promue, jamais l'inverse.
	entrant(t, db, "r-identite", "other", "contact@domaine-essai.example", "", "")
	if _, err := db.Exec(`UPDATE veridian_mail_message SET to_addrs = '{"jean-claude.benard@messagerie-nord-776.fr"}', prospect = FALSE WHERE id = 'r-identite'`); err != nil {
		t.Fatal(err)
	}
	for _, q := range prospectsql.Rattrapage {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("V94 rattrapage: %v", err)
		}
	}
	var promu, reste sql.NullBool
	db.QueryRow(`SELECT prospect FROM veridian_mail_message WHERE id='r-identite'`).Scan(&promu)
	db.QueryRow(`SELECT prospect FROM veridian_mail_message WHERE id='r-insta'`).Scan(&reste)
	if !promu.Valid || !promu.Bool {
		t.Errorf("V94 : r-identite doit être promu prospect, obtenu %v", promu)
	}
	if !reste.Valid || reste.Bool {
		t.Errorf("V94 ne doit jamais rétrograder ni promouvoir le bruit : r-insta = %v", reste)
	}
	want := map[string]bool{"r-rebond": true, "r-auto": true, "r-insta": false, "r-lie": true, "r-gravure": true}
	for id, w := range want {
		var got sql.NullBool
		if err := db.QueryRow(`SELECT prospect FROM veridian_mail_message WHERE id=$1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if !got.Valid || got.Bool != w {
			t.Errorf("%s: prospect=%v, attendu %v", id, got, w)
		}
	}
	// Une sortie n'est jamais calculée.
	var sortie sql.NullBool
	if err := db.QueryRow(`SELECT prospect FROM veridian_mail_message WHERE id='env-1'`).Scan(&sortie); err != nil {
		t.Fatal(err)
	}
	if sortie.Valid {
		t.Errorf("une sortie ne porte pas de prospect, obtenu %v", sortie)
	}
}

// Périmètre de la liste et origine : la réponse « other » d'un contact écrit reste visible, le hors prospection
// est lisible à part, et chaque réponse de prospect montre notre message d'origine.
func TestProspect_PerimetreEtOrigine(t *testing.T) {
	s, db := testStore(t)
	seedHistorique(t, db)
	ctx := context.Background()
	entrant(t, db, "p-other", "other", "client@acme.fr", "Pour info", "")
	entrant(t, db, "p-lie", "reply_human", "inconnu@x.fr", "Re: Gravure laser pour Pompes Funebres", "env-1")
	entrant(t, db, "h-insta", "other", "no-reply@mail.instagram.com", "Bienvenue", "")
	if _, err := db.Exec(`UPDATE veridian_mail_message SET prospect = (id <> 'h-insta') WHERE direction='in'`); err != nil {
		t.Fatal(err)
	}
	defaut, _, err := s.List(ctx, "ws1", Filter{Direction: DirectionIn, Scope: ScopeProspect, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if ids := summaryIDs(defaut); len(ids) != 2 {
		t.Errorf("prospect : %v, attendu p-other et p-lie", ids)
	}
	horsProspection, _, err := s.List(ctx, "ws1", Filter{Direction: DirectionIn, Scope: ScopeOutside, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if ids := summaryIDs(horsProspection); len(ids) != 1 || ids[0] != "h-insta" {
		t.Errorf("hors prospection : %v, attendu h-insta seul", ids)
	}
	tout, _, err := s.List(ctx, "ws1", Filter{Direction: DirectionIn, Scope: ScopeAll, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(tout) != 3 {
		t.Errorf("tout : %d, attendu 3", len(tout))
	}
	for _, m := range defaut {
		if m.ID == "p-lie" && (m.Origine == nil || m.Origine.ID != "env-1" || m.Origine.Mode != "lien" || m.Origine.AutomationID != "auto-test") {
			t.Errorf("origine de p-lie : %+v, attendu env-1 par lien", m.Origine)
		}
		if m.ID == "p-other" && m.Origine != nil {
			// client@acme.fr n'a aucun envoi enregistré dans cette base : pas d'origine à montrer.
			t.Errorf("origine de p-other : %+v, attendu aucune", m.Origine)
		}
	}
	prio, _, err := s.Priorities(ctx, "ws1", PriorityFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	ids := priorityIDs(prio)
	if len(ids) != 2 {
		t.Errorf("priorités : %v, attendu p-other et p-lie (kind other de prospect inclus)", ids)
	}
}

// Mutant « réponse en other d'un contact écrit cachée » : sans l'inclusion de other dans les priorités, p-other disparaît.
// Mutant « domaine webmail pris comme collègue » : marie@gmail.com (jean@gmail.com écrit) doit rester hors prospection.
// Origine « identite » : un entrant adressé à une identité de campagne, envoyé depuis un autre espace, n'a pas de lien
// (notre message n'est pas dans cette base) mais dit à quelle identité on avait écrit.
func TestProspect_OrigineIdentite(t *testing.T) {
	s, db := testStore(t)
	s.SetIdentities(identitesTest)
	seedHistorique(t, db)
	ctx := context.Background()
	entrant(t, db, "i-gbc", "other", "contact@domaine-essai.example", "", "")
	if _, err := db.Exec(`UPDATE veridian_mail_message SET to_addrs = '{"jean-claude.benard@messagerie-nord-776.fr"}', prospect = TRUE WHERE id = 'i-gbc'`); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.List(ctx, "ws1", Filter{Direction: DirectionIn, Scope: ScopeProspect, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Origine == nil || got[0].Origine.Mode != "identite" || got[0].Origine.From != "jean-claude.benard@messagerie-nord-776.fr" {
		t.Fatalf("origine en liste : %+v", got)
	}
	o, err := s.OrigineOf(ctx, "ws1", "i-gbc")
	if err != nil {
		t.Fatal(err)
	}
	if o == nil || o.Mode != "identite" || o.Lien != "" {
		t.Fatalf("origine du détail : %+v, attendu identite sans lien", o)
	}
}

func TestProspect_Mutants(t *testing.T) {
	s, db := testStore(t)
	s.SetIdentities(identitesTest)
	seedHistorique(t, db)
	ctx := context.Background()
	entrant(t, db, "m-webmail", "other", "marie@gmail.com", "Salut", "")
	if _, err := db.Exec(`UPDATE veridian_mail_message SET prospect = FALSE WHERE id = 'm-webmail'`); err != nil {
		t.Fatal(err)
	}
	ok, err := s.ProspectOf(ctx, "ws1", "marie@gmail.com", "Salut", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("un domaine webmail ne doit jamais faire de collègue")
	}
}

// Seconde identité, d'un autre espace, sans code : la règle la reconnaît dès qu'elle figure dans le registre.
func TestProspect_SecondeIdentiteReconnue(t *testing.T) {
	s, db := testStore(t)
	seedHistorique(t, db)
	s.SetIdentities(fixedIdentities{"relance@autre-espace.fr": "autre-espace"})
	ok, err := s.ProspectOf(context.Background(), "ws1", "client@nouveau.fr", "Oui", []string{"relance@autre-espace.fr"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("une identité du registre doit être reconnue sans changement de code")
	}
	s.SetIdentities(fixedIdentities{})
	ok, _ = s.ProspectOf(context.Background(), "ws1", "client@nouveau.fr", "Oui", []string{"relance@autre-espace.fr"}, false)
	if ok {
		t.Fatal("sans identité dans le registre, la règle ne doit pas la reconnaître")
	}
}

// DMARC et rapports techniques adressés à une identité ne sont jamais prospects.
func TestProspect_TechniquesExclus(t *testing.T) {
	s, db := testStore(t)
	seedHistorique(t, db)
	s.SetIdentities(identitesTest)
	for _, from := range []string{"dmarc@microsoft.com", "noreply@service.example", "postmaster@fai.example", "mailer-daemon@relay.example"} {
		ok, err := s.ProspectOf(context.Background(), "ws1", from, "Report", []string{"jean-claude.benard@messagerie-nord-776.fr"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			t.Errorf("%s : rapport technique adressé à une identité, ne doit pas être prospect", from)
		}
	}
}

// Origine résolue par In-Reply-To : notre envoi, dans l'espace propriétaire de l'identité, donne l'objet, la date et l'adresse.
func TestProspect_OrigineParReference(t *testing.T) {
	s, db := testStore(t)
	s.SetIdentities(identitesTest)
	ctx := context.Background()
	if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, message_id)
		VALUES ('envoi-vin', 'out', 'sent', 't-vin', 'info@vin-essai.example', 'jean-claude.benard@messagerie-nord-776.fr',
		'Gravure laser pour Cave de Saint Chinian', '2026-11-20T10:00:00Z', 'greenbeamcraft_3f1c2a9e-7b4d-4e8f-9a1b-2c3d4e5f6a7b')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, to_addrs, in_reply_to, prospect)
		VALUES ('reponse-vin', 'in', 'other', 't-vin', 'info@vin-essai.example', 'info@vin-essai.example', 'Re : Gravure laser pour Cave de Saint Chinian',
		NOW(), '{"jean-claude.benard@messagerie-nord-776.fr"}', '<3f1c2a9e-7b4d-4e8f-9a1b-2c3d4e5f6a7b@messagerie-nord-776.fr>', TRUE)`); err != nil {
		t.Fatal(err)
	}
	o, err := s.OrigineOf(ctx, "ws1", "reponse-vin")
	if err != nil {
		t.Fatal(err)
	}
	if o == nil || o.Mode != "reference" || o.ID != "envoi-vin" || o.Subject != "Gravure laser pour Cave de Saint Chinian" || o.From != "jean-claude.benard@messagerie-nord-776.fr" || o.OccurredAt.IsZero() {
		t.Fatalf("origine par référence : %+v", o)
	}
	// Notre envoi introuvable : le mode identité reste, sans sujet ni date inventés.
	if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, to_addrs, in_reply_to, prospect)
		VALUES ('reponse-orpheline', 'in', 'other', 't-orph', 'x@exemple.fr', 'x@exemple.fr', 'Re : autre', NOW(), '{"jean-claude.benard@messagerie-nord-776.fr"}', '<inconnu@ailleurs.fr>', TRUE)`); err != nil {
		t.Fatal(err)
	}
	o, err = s.OrigineOf(ctx, "ws1", "reponse-orpheline")
	if err != nil {
		t.Fatal(err)
	}
	if o == nil || o.Mode != "identite" || o.Subject != "" || !o.OccurredAt.IsZero() {
		t.Fatalf("message introuvable : %+v, attendu mode identite sans sujet ni date", o)
	}
}

// Cas réel (02/12) : l'identité jean-claude@… est déclarée par DEUX espaces (robertbrunon en premier, greenbeamcraft), l'envoi
// est dans greenbeamcraft et son Message-ID est stocké avec chevrons. La réponse, dans robertbrunon, doit retrouver l'envoi.
func TestProspect_OrigineIdentiteDansDeuxEspaces(t *testing.T) {
	sA, dbA := testStore(t) // espace qui reçoit (robertbrunon)
	_, dbB := testStore(t)  // espace qui a envoyé (greenbeamcraft)
	if _, err := dbB.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, message_id, link)
		VALUES ('68099f93-envoi', 'out', 'sent', 't-vin', 'info@vin-essai.example', 'jean-claude.benard@messagerie-nord-776.fr',
		'Re: Cave de Saint Chinian : un graveur laser à Sèvres ?', '2026-11-19T13:26:40Z', '<c4569e27-accd-4e73-8028-8ebfb1b3e382@messagerie-nord-776.fr>', '{"automation_id":"ailleurs"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := dbA.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, subject, occurred_at, to_addrs, in_reply_to, prospect)
		VALUES ('reponse-vin-2', 'in', 'other', 't-vin', 'info@vin-essai.example', 'info@vin-essai.example', 'Re : Cave de Saint Chinian : un graveur laser à Sèvres ?',
		NOW(), '{"jean-claude.benard@messagerie-nord-776.fr"}', '<c4569e27-accd-4e73-8028-8ebfb1b3e382@messagerie-nord-776.fr>', TRUE)`); err != nil {
		t.Fatal(err)
	}
	// Un espace qui n'a pas l'envoi vient en premier pour l'identité : la recherche doit aller jusqu'au bon.
	combined := NewStore(func(_ context.Context, ws string) (*sql.DB, error) {
		if ws == "greenbeamcraft" {
			return dbB, nil
		}
		return dbA, nil
	}, func(context.Context, string) (string, error) { return "cle-de-test", nil })
	_ = sA
	combined.SetIdentities(fixedIdentitiesMulti{"jean-claude.benard@messagerie-nord-776.fr": {"robertbrunon", "greenbeamcraft"}})
	o, err := combined.OrigineOf(context.Background(), "robertbrunon", "reponse-vin-2")
	if err != nil {
		t.Fatal(err)
	}
	if o == nil || o.Mode != "reference" || o.ID != "68099f93-envoi" || o.Subject == "" || o.OccurredAt.IsZero() {
		t.Fatalf("origine (cas réel) : %+v, attendu mode reference avec l'envoi du second espace", o)
	}
	if o.AutomationID != "" {
		t.Errorf("séquence d'un autre espace rendue : %q", o.AutomationID)
	}
}

// Reclassement (migration V96, fiche 105) : un fournisseur classé prospect à tort sort ; une vraie réponse à une identité
// commerciale reste. Le test joue le SQL de V96 tel quel, sur les lignes déjà en base.
func TestProspect_Reclassement(t *testing.T) {
	_, db := testStore(t)
	seedHistorique(t, db)
	lignes := []struct{ id, from, subject, to, link string }{
		{"r-fournisseur", "adv@fournisseur-essai.example", "RE: CDE 026 ASD- CONFIRMATION DE COMMANDE", "logistique@boutique-essai.example", `{"sent_message_id":"env-2"}`},
		{"r-vrai", "vrai@client.fr", "Re: Gravure laser pour Pompes Funebres", "nous@veridian.site", `{"automation_id":"auto-test"}`},
		{"r-campagne", "info@vin-essai.example", "Re : Re: Cave de Saint Chinian", "jean-claude.benard@messagerie-nord-776.fr", ""},
	}
	for _, l := range lignes {
		var link any
		if l.link != "" {
			link = l.link
		}
		if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, to_addrs, subject, occurred_at, link, prospect)
			VALUES ($1, 'in', 'reply_human', 't-'||$1, $2, $2, ARRAY[$3]::text[], $4, NOW(), $5, TRUE)`, l.id, l.from, l.to, l.subject, link); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range prospectsql.Reclassement {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("V96: %v", err)
		}
	}
	want := map[string]bool{"r-fournisseur": false, "r-vrai": true, "r-campagne": true}
	for id, w := range want {
		var got bool
		if err := db.QueryRow(`SELECT prospect FROM veridian_mail_message WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("%s : prospect=%v, attendu %v", id, got, w)
		}
	}
}

// V103 : les publicités déjà rangées comme réponses sortent, et elles seules.
func TestProspect_PublicitesHorsProspection(t *testing.T) {
	_, db := testStore(t)
	seedHistorique(t, db)
	perso, pro := "client.perso@gmail.com", "jean-claude.benard@messagerie-nord-776.fr"
	for _, l := range []struct {
		id, kind, from, subject, to string
		want                        bool
	}{
		{"pub", "other", "promo@eu.temuemail.com", "Votre colis gratuit", perso, false},
		{"re", "other", "pdg@inconnu.fr", "Re: candidature", perso, true},
		{"contact", "other", "client@acme.fr", "Votre proposition", perso, true},
		{"collegue", "other", "martin@acme.fr", "Devis", perso, true},
		{"identite-pro", "other", "contact@domaine-essai.example", "Bonjour", pro, true},
		{"reponse", "reply_human", "autre@inconnu.fr", "Merci", perso, true},
	} {
		if _, err := db.Exec(`INSERT INTO veridian_mail_message (id, direction, kind, thread_id, contact_email, from_addr, to_addrs, subject, occurred_at, prospect)
			VALUES ($1, 'in', $2, 't-'||$1, $3, $3, ARRAY[$4]::text[], $5, NOW(), TRUE)`, l.id, l.kind, l.from, l.to, l.subject); err != nil {
			t.Fatal(err)
		}
		defer func(id string, want bool) {
			var got bool
			if err := db.QueryRow(`SELECT prospect FROM veridian_mail_message WHERE id = $1`, id).Scan(&got); err != nil || got != want {
				t.Errorf("%s : prospect=%v, attendu %v (%v)", id, got, want, err)
			}
		}(l.id, l.want)
	}
	for _, q := range prospectsql.Publicites {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("V103: %v", err)
		}
	}
}
