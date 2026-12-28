// Package prospectsql porte la règle « entrant de prospect » (fiche 105) : une seule expression SQL, utilisée à
// l'ingestion (mailbox) et au rattrapage de l'historique (migrations V93 et V94). Ne jamais recopier cette expression ailleurs.
//
// Règle : un entrant est un mail de prospect si l'une des conditions suivantes est vraie. Un prospect ne naît que
// d'un ENVOI COMMERCIAL (campagne ou automation de prospection, jamais un envoi manuel, transactionnel ou logistique) ou
// d'une identité COMMERCIALE (adresse d'un profil d'usage commercial, registre ou amorce). Fournisseur et logistique
// restent hors prospection (fiche 105, 02/12 : commandes ASD classées « Réponse à une campagne »).
//  1. il est rattaché à un envoi commercial (lien à un Message-ID d'envoi campagne ou automation) ;
//  2. son expéditeur a déjà reçu un envoi commercial de l'espace (journal message_history campagne ou automation) ;
//  3. son domaine n'est ni une messagerie grand public ni un domaine Veridian, et une adresse contactée par un envoi
//     commercial a ce domaine (cas du collègue qui répond) ;
//  4. son objet commence par une marque de réponse (Re, Fwd, TR, AW, SV, réponse automatique, avec ou sans espace
//     insécable devant les deux-points) et reprend l'objet d'un envoi commercial de l'espace ;
//  5. son objet commence par une marque de réponse et il est adressé à une de nos adresses (domaine Veridian) ;
//  6. il est adressé à une identité commerciale (adresse d'envoi d'un profil commercial, tous espaces confondus) : une
//     réponse à cette adresse répond à un de nos envois, même quand l'envoi a été fait depuis un autre espace (fiche 105,
//     mesure du 02/12 : réponses « Gravure laser » dans robertbrunon, envois dans greenbeamcraft).
//
// Le reste est « hors prospection » : rien n'est supprimé, tout reste lisible derrière un filtre.
package prospectsql

import (
	"fmt"
	"strings"
)

// WebmailDomains : messageries grand public et domaines propres de Veridian. Un domaine de cette liste ne prouve
// jamais qu'un expéditeur est « le même organisme » qu'un contact.
var WebmailDomains = []string{
	"gmail.com", "googlemail.com", "outlook.com", "outlook.fr", "hotmail.com", "hotmail.fr", "hotmail.co.uk",
	"live.com", "live.fr", "msn.com", "yahoo.com", "yahoo.fr", "yahoo.co.uk", "aol.com", "icloud.com", "me.com",
	"mac.com", "free.fr", "orange.fr", "wanadoo.fr", "sfr.fr", "neuf.fr", "laposte.net", "bbox.fr", "numericable.fr",
	"bouyguestelecom.fr", "club-internet.fr", "gmx.fr", "gmx.com", "gmx.net", "web.de", "t-online.de",
	"proton.me", "protonmail.com", "pm.me", "orange.com",
	"veridian.site", "agences-veridian.fr", "agence-veridian.fr", "veridian.fr", "messagerie-nord-776.fr",
}

// OwnDomains : domaines d'adresses d'envoi Veridian (une réponse qui leur est adressée répond à un de nos mails).
var OwnDomains = []string{"veridian.site", "agences-veridian.fr", "agence-veridian.fr", "veridian.fr", "messagerie-nord-776.fr"}

// CampaignIdentities : amorce du rattrapage historique V94 seulement (une migration SQL n'a pas accès au registre).
// La règle à l'ingestion reçoit les identités du registre (mailbox.IdentityRegistry : intégrations de tous les
// espaces) en paramètre ; cette liste n'y entre jamais. Une nouvelle identité d'envoi n'a donc pas besoin d'ajout ici.
var CampaignIdentities = []string{"jean-claude.benard@messagerie-nord-776.fr"}

// IdentitesCommerciales : amorce du reclassement V96 (02/12/2026) : adresses d'envoi des profils d'usage commercial de
// tous les espaces à cette date (relevé prod : profiles:overview + integrations:list). Le logistique « Logistique ASD »
// n'y figure plus (usage transactionnel). Le registre à l'ingestion reste la source : une nouvelle identité commerciale
// n'a pas besoin d'ajout ici.
var IdentitesCommerciales = []string{
	"arnaud.capitaine07@gmail.com", "arthur.herve@gmail.com", "arthur@contacto.ilumphotos.es", "arthur@ilumphotos.es",
	"commerciale@animalsd.fr", "communication@animalsd.fr", "guilhem.jacquet@lamaisondelaplomberie.com",
	"hugo.bourdat@animalservicedistribution.fr", "hugo.bourdat@contact.animal-services-distribution.fr",
	"jean-claude.benard@messagerie-nord-776.fr", "killian@k-success.fr", "nkierikillian@gmail.com",
	"r.brunon@agence-veridian.fr", "r.brunon@messagerie-nord-776.fr", "robert.brunon@messagerie-nord-776.fr",
	"robert@agences-veridian.fr",
}

// lienCommercial : vrai si le lien (colonne JSON) pointe un envoi campagne ou automation. Le lien d'un entrant recopie
// broadcast_id et automation_id de l'envoi cité ; un envoi manuel, transactionnel ou logistique n'en porte aucun.
func lienCommercial(lien string) string {
	return `(COALESCE(` + lien + `->>'broadcast_id', '') <> '' OR COALESCE(` + lien + `->>'automation_id', '') <> '')`
}

// historiqueCommercial : une ligne du journal d'envoi est commerciale si elle vient d'une campagne ou d'une automation.
const historiqueCommercial = `(h.broadcast_id IS NOT NULL OR h.automation_id IS NOT NULL)`

// technicalSenders : expéditeurs techniques exclus de la règle « adressé à une identité » (rapports DMARC, rebonds,
// notifications automatiques) : leur adresse n'est pas une conversation avec un prospect.
const technicalSenders = `^(no-?reply|noreply|notifications?|dmarc|dmarcreports?|postmaster|mailer-daemon|bounces?)`

// Espaces insécables et fines (Outlook FR écrit « Re<NBSP>: »), à traiter comme des espaces.
const nbspChars = "   "

// reMarque : marque de réponse ou de transfert au début de l'objet, espaces insécables compris (en minuscules).
const reMarque = `^[ \t` + nbspChars + `]*(re|fwd?|fw|tr|aw|sv|réponse automatique|automatic reply)[ \t` + nbspChars + `]*(\[\d+\])?[ \t` + nbspChars + `]*:`

// Statements : schéma (colonne, index, fonctions) puis rattrapage de l'historique. Expand seulement : la colonne est NULL
// tant que la ligne n'a pas été calculée ; une ligne NULL reste visible (aucun faux négatif). Les fonctions sont
// recréées à chaque version (CREATE OR REPLACE) : V94 les reprend pour les bases déjà migrées.
var Statements = append([]string{
	`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS prospect BOOLEAN`,
	`CREATE INDEX IF NOT EXISTS idx_vmm_prospect ON veridian_mail_message (prospect, occurred_at DESC)`,
}, append(Functions, `UPDATE veridian_mail_message m SET prospect = `+RuleSQL("m.contact_email", "m.subject", "(m.link IS NOT NULL)", "(m.to_addrs || m.cc_addrs)", "'{}'::text[]")+`
		WHERE m.direction = 'in' AND m.prospect IS NULL`)...)

// Functions : les fonctions SQL de la règle, recréées à chaque version.
var Functions = []string{
	`CREATE OR REPLACE FUNCTION veridian_webmail_domain(d TEXT) RETURNS BOOLEAN LANGUAGE SQL IMMUTABLE AS $$
		SELECT lower(COALESCE(d, '')) = ANY (ARRAY[` + sqlList(WebmailDomains) + `]::text[]) $$`,
	`CREATE OR REPLACE FUNCTION veridian_own_domain(d TEXT) RETURNS BOOLEAN LANGUAGE SQL IMMUTABLE AS $$
		SELECT lower(COALESCE(d, '')) = ANY (ARRAY[` + sqlList(OwnDomains) + `]::text[]) $$`,
	`CREATE OR REPLACE FUNCTION veridian_subject_key(s TEXT) RETURNS TEXT LANGUAGE SQL IMMUTABLE AS $$
		SELECT lower(btrim(regexp_replace(translate(COALESCE(s, ''), '` + nbspChars + `', '   '),
			'^(\s*(re|fwd?|fw|tr|aw|sv|réf|ref|réponse automatique|automatic reply)\s*(\[\d+\])?\s*:\s*)+', '', 'i'))) $$`,
}

// Rattrapage (V94, 02/12/2026) : recrée les fonctions et ne fait que promouvoir. Un entrant déjà marqué prospect
// ne redevient jamais hors prospection ici : aucun faux négatif introduit par le rattrapage.
var Rattrapage = append(append([]string{}, Functions...), `UPDATE veridian_mail_message m SET prospect = TRUE
		WHERE m.direction = 'in' AND m.prospect IS NOT TRUE AND `+RuleSQL("m.contact_email", "m.subject", "(m.link IS NOT NULL)", "(m.to_addrs || m.cc_addrs)", "ARRAY["+sqlList(CampaignIdentities)+"]::text[]"))

// Reclassement (V96, 02/12/2026) : recalcule TOUS les entrants, dans les deux sens. Un entrant qui n'était prospect que
// par un envoi manuel, transactionnel ou logistique (ou par une identité désormais non commerciale) sort ; le reste
// reste. Identités : amorce IdentitesCommerciales (le registre prend le relais à l'ingestion).
var Reclassement = append(append([]string{}, Functions...), `UPDATE veridian_mail_message m SET prospect = `+RuleSQL("m.contact_email", "m.subject", lienCommercial("m.link"), "(m.to_addrs || m.cc_addrs)", "ARRAY["+sqlList(IdentitesCommerciales)+"]::text[]")+`
		WHERE m.direction = 'in'`)

// adressePersonnelle : l'identité d'envoi `a` est le Gmail (ou équivalent) d'une personne. Tout son courrier y arrive : une publicité
// adressée à elle n'est pas une réponse de prospect. Il faut alors une marque de réponse dans l'objet (28/12/2026 : 744 publicités
// affichées comme réponses chez arnaudcapitaine07, 6 610 chez nkierikillian). Nos propres domaines figurent dans la liste des
// messageries pour une autre raison (deux collègues n'y sont pas des collègues) : ils ne comptent pas ici.
const adressePersonnelle = `(veridian_webmail_domain(split_part(lower(a), '@', 2)) AND NOT veridian_own_domain(split_part(lower(a), '@', 2)))`

// Publicites (V103) : retire la marque « prospect » aux mails que seule cette branche avait marqués, et à eux seuls : aucun lien avec
// un envoi, adressés uniquement à des adresses personnelles, sans marque de réponse.
var Publicites = []string{`UPDATE veridian_mail_message m SET prospect = FALSE
		WHERE m.direction = 'in' AND m.prospect AND m.kind = 'other' AND cardinality(m.to_addrs || m.cc_addrs) > 0
		  AND NOT EXISTS (SELECT 1 FROM unnest(m.to_addrs || m.cc_addrs) a WHERE NOT ` + adressePersonnelle + `)
		  AND lower(m.subject) !~ '` + reMarque + `'
		  AND NOT ` + RuleSQL("m.contact_email", "m.subject", "(m.link IS NOT NULL)", "(m.to_addrs || m.cc_addrs)", "'{}'::text[]")}

// RuleSQL rend l'expression booléenne de la règle. contact, subject, linked, to (destinataires et copie, text[]) et
// identities (adresses d'envoi, text[]) sont des fragments SQL (paramètres $n ou colonnes) : l'ingestion et le rattrapage
// évaluent exactement la même règle.
func RuleSQL(contact, subject, linked, to, identities string) string {
	dom := "split_part(lower(" + contact + "), '@', 2)"
	envoi := "o.direction = 'out' AND o.kind = 'sent' AND " + lienCommercial("o.link")
	return fmt.Sprintf(`((%[3]s)
		OR EXISTS (SELECT 1 FROM message_history h WHERE lower(h.contact_email) = lower(%[1]s) AND %[10]s)
		OR EXISTS (SELECT 1 FROM veridian_mail_message o WHERE %[9]s AND lower(o.contact_email) = lower(%[1]s))
		OR (%[2]s <> '' AND NOT veridian_webmail_domain(%[2]s) AND %[2]s IN (SELECT split_part(lower(h.contact_email), '@', 2) FROM message_history h WHERE %[10]s))
		OR (lower(%[4]s) ~ '%[6]s' AND veridian_subject_key(%[4]s) <> ''
			AND veridian_subject_key(%[4]s) IN (SELECT veridian_subject_key(o.subject) FROM veridian_mail_message o WHERE %[9]s))
		OR (lower(%[4]s) ~ '%[6]s' AND EXISTS (SELECT 1 FROM unnest(%[5]s) a WHERE veridian_own_domain(split_part(lower(a), '@', 2))))
		OR (EXISTS (SELECT 1 FROM unnest(%[5]s) a WHERE lower(a) = ANY (%[7]s) AND (NOT `+adressePersonnelle+` OR lower(%[4]s) ~ '%[6]s'))
			AND lower(split_part(%[1]s, '@', 1)) !~ '%[8]s'))`,
		contact, dom, linked, subject, to, reMarque, identities, technicalSenders, envoi, historiqueCommercial)
}

func sqlList(vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return strings.Join(q, ", ")
}
