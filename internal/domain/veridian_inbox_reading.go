package domain

import (
	"context"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

// Une même adresse a deux réglages : le profil SMTP qui envoie et la boîte IMAP qui lit, chacun avec son mot de passe. Du 14/11 au
// 28/12/2026, un client n'a plus reçu aucune réponse : le mot de passe d'envoi avait été changé, pas celui de lecture, et rien ne le
// montrait. L'état de lecture se CALCULE à chaque affichage, donc il vaut pour tous les chemins d'écriture (console, API, CLI,
// provisionnement). Fiche 123.

// États de lecture d'une boîte de retour.
const (
	VeridianInboxReadingOK       = "ok"
	VeridianInboxReadingRefused  = "refused"  // le serveur refuse l'identifiant ou le mot de passe : rien ne se répare seul
	VeridianInboxReadingFailing  = "failing"  // injoignable ou en erreur depuis veridianInboxFailingAfter
	VeridianInboxReadingChecking = "checking" // réglage modifié depuis la dernière relève : on attend la prochaine
	VeridianInboxReadingUnknown  = "unknown"  // jamais relevée, ou état illisible : jamais présenté comme bon
)

// veridianInboxFailingAfter : une coupure réseau de quelques relèves n'est pas une panne à montrer.
const veridianInboxFailingAfter = 2 * time.Hour

const veridianInboxRepairedShown = 30 * 24 * time.Hour

// VeridianInboxSync : la dernière relève d'une boîte (table veridian_mail_sync_state).
type VeridianInboxSync struct {
	LastRunAt *time.Time
	LastOKAt  *time.Time
	LastError string
}

// VeridianBoxCatchUpStore : les boîtes qui attendent leur rattrapage (V114), et leur effacement par un cycle « rattrapé ».
type VeridianBoxCatchUpStore interface {
	// BoxesAwaitingCatchUp rend, par identifiant d'intégration, le moment depuis lequel la boîte attend.
	BoxesAwaitingCatchUp(ctx context.Context, workspaceID string) (map[string]time.Time, error)
	// ClearCatchUp efface l'attente : la boîte a été relue en entier, rien de neuf ne reste.
	ClearCatchUp(ctx context.Context, workspaceID, integrationID string) error
}

// VeridianInboxSyncReader lit la dernière relève de chaque boîte d'un espace, par identifiant d'intégration.
type VeridianInboxSyncReader interface {
	InboxSyncs(ctx context.Context, workspaceID string) (map[string]VeridianInboxSync, error)
}

// VeridianInboxReading : ce que l'écran et la CLI disent de la lecture d'une boîte. Aucun secret : seulement « différent ou non ».
type VeridianInboxReading struct {
	State    string     `json:"state"`
	LastOKAt *time.Time `json:"last_ok_at"`
	// SendingProfileID : profil SMTP du MÊME compte (même identifiant, même fournisseur), dont le mot de passe peut servir à lire.
	SendingProfileID string `json:"sending_profile_id,omitempty"`
	// PasswordDiffers : ce profil et cette boîte n'ont pas le même mot de passe enregistré.
	PasswordDiffers bool `json:"password_differs"`
	// RepairedAt : Mail lit depuis cette date avec le mot de passe d'envoi, l'ancien étant refusé. Dit au client pendant veridianInboxRepairedShown.
	RepairedAt *time.Time `json:"repaired_at,omitempty"`
}

// veridianIMAPNotAPassword : réponses NO d'un serveur occupé ou en panne (RFC 5530, et les phrases de Gmail et de Dovecot).
var veridianIMAPNotAPassword = []string{"[unavailable]", "[inuse]", "[limit]", "[serverbug]", "too many", "temporar", "try again"}

// VeridianIMAPAuthRefused reconnaît un refus d'identifiant dans l'erreur d'une relève (« authentification IMAP: imap: NO … » pour la boîte
// de réception, « imap login …: imap: NO … » pour les rebonds et les réponses). Une coupure pendant la connexion porte le même préfixe sans
// la réponse NO, et un serveur saturé répond NO à un bon mot de passe : ni l'un ni l'autre n'est un refus.
func VeridianIMAPAuthRefused(lastError string) bool {
	e := strings.ToLower(lastError)
	if strings.Contains(e, "authenticationfailed") {
		return true
	}
	if !strings.Contains(e, "authentification imap: imap: no") && !(strings.Contains(e, "imap login ") && strings.Contains(e, ": imap: no")) {
		return false
	}
	for _, busy := range veridianIMAPNotAPassword {
		if strings.Contains(e, busy) {
			return false
		}
	}
	return true
}

func veridianMailProvider(host string) string {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	d, err := publicsuffix.EffectiveTLDPlusOne(h)
	if err != nil {
		return "" // adresse IP, nom d'une seule étiquette : fournisseur inconnu, jamais « le même »
	}
	return d
}

// VeridianSameMailAccount : le même compte chez le même fournisseur (smtp.gmail.com et imap.gmail.com). Le même identifiant chez deux
// hébergeurs, ce sont deux comptes. OAuth écarté : il n'y a pas de mot de passe à partager.
func VeridianSameMailAccount(smtp *SMTPSettings, box *IMAPSettings) bool {
	if smtp == nil || box == nil || smtp.AuthType == "oauth2" {
		return false
	}
	user, provider := strings.TrimSpace(smtp.Username), veridianMailProvider(smtp.Host)
	return user != "" && provider != "" && strings.EqualFold(user, strings.TrimSpace(box.Username)) && provider == veridianMailProvider(box.Host)
}

// veridianOfficialIMAPHosts : serveurs de lecture des grands fournisseurs. Personne d'autre qu'eux ne répond sous ces noms.
var veridianOfficialIMAPHosts = map[string]bool{
	"imap.gmail.com": true, "imap.googlemail.com": true, "outlook.office365.com": true, "imap-mail.outlook.com": true, "imap.mail.yahoo.com": true,
	"imap.mail.me.com": true, "imap.orange.fr": true, "imap.free.fr": true, "imap.laposte.net": true, "imap.sfr.fr": true, "imap4.bouygtel.fr": true,
	"imap.bbox.fr": true, "imap.aol.com": true, "imap.gmx.com": true, "imap.gmx.net": true, "imap.mail.ovh.net": true, "ssl0.ovh.net": true,
	"mail.infomaniak.com": true, "imap.ionos.fr": true, "imap.ionos.com": true, "mail.gandi.net": true, "imap.hostinger.com": true,
	"imap.zoho.com": true, "imap.zoho.eu": true,
}

// VeridianMayReadWithSendingPassword : le mot de passe d'envoi peut-il partir SEUL, sans clic, vers ce serveur de lecture ? Le même
// compte ne suffit pas : chez un hébergeur, « vps-1.ovh.net » porte le même domaine que « imap.mail.ovh.net », et un simple membre de
// l'espace peut saisir l'hôte d'une boîte. Il faut le serveur qui reçoit déjà ce mot de passe à l'envoi, l'hôte officiel d'un grand
// fournisseur, ou un serveur du domaine de l'adresse elle-même. Ailleurs, un administrateur clique (package boxpassword).
func VeridianMayReadWithSendingPassword(smtp *SMTPSettings, box *IMAPSettings) bool {
	if !VeridianSameMailAccount(smtp, box) || !box.UseTLS {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(box.Host), "."))
	if host == strings.ToLower(strings.TrimSuffix(strings.TrimSpace(smtp.Host), ".")) || veridianOfficialIMAPHosts[host] {
		return true
	}
	_, own, _ := strings.Cut(strings.TrimSpace(box.Username), "@")
	return veridianMailProvider(own) != "" && veridianMailProvider(own) == veridianMailProvider(host)
}

// veridianSamePassword : Google affiche ses mots de passe d'application en quatre groupes ; les espaces ne comptent pas chez lui.
func veridianSamePassword(host, a, b string) bool {
	if veridianMailProvider(host) == "gmail.com" {
		a, b = strings.ReplaceAll(a, " ", ""), strings.ReplaceAll(b, " ", "")
	}
	return a == b
}

// VeridianSendingTwin rend le profil d'envoi du même compte que la boîte, et dit si son mot de passe est différent. Un profil qui
// diffère passe devant (c'est lui qui a quelque chose à dire), puis celui qui est lié à la boîte. Demande des secrets déchiffrés.
func (w *Workspace) VeridianSendingTwin(box *Integration) (twin *Integration, differs bool) {
	if w == nil || box == nil || box.Type != IntegrationTypeIMAP || box.IMAPSettings == nil {
		return nil, false
	}
	best := -1
	for i := range w.Integrations {
		p := &w.Integrations[i]
		if p.Type != IntegrationTypeEmail || p.EmailProvider.Kind != EmailProviderKindSMTP || !VeridianSameMailAccount(p.EmailProvider.SMTP, box.IMAPSettings) ||
			p.EmailProvider.SMTP.Password == "" {
			continue
		}
		d := !veridianSamePassword(box.IMAPSettings.Host, p.EmailProvider.SMTP.Password, box.IMAPSettings.Password)
		rank := 0
		if d {
			rank += 2
		}
		if p.EmailProvider.VeridianReturnIMAPIntegrationID == box.ID {
			rank++
		}
		if rank > best {
			best, twin, differs = rank, p, d
		}
	}
	return twin, differs
}

// VeridianInboxReadingOf : l'état de lecture d'une boîte. sync nil = aucune relève connue.
func (w *Workspace) VeridianInboxReadingOf(box *Integration, sync *VeridianInboxSync, now time.Time) *VeridianInboxReading {
	r := &VeridianInboxReading{State: VeridianInboxReadingUnknown}
	if twin, differs := w.VeridianSendingTwin(box); twin != nil {
		r.SendingProfileID, r.PasswordDiffers = twin.ID, differs
		if since := box.IMAPSettings.VeridianReadWithSendingSince; since != nil && !differs && now.Sub(*since) < veridianInboxRepairedShown {
			r.RepairedAt = since
		}
	}
	if sync == nil || sync.LastRunAt == nil {
		return r
	}
	r.LastOKAt = sync.LastOKAt
	switch {
	case sync.LastError == "":
		r.State = VeridianInboxReadingOK
	case box != nil && box.UpdatedAt.After(*sync.LastRunAt):
		r.State = VeridianInboxReadingChecking
	case VeridianIMAPAuthRefused(sync.LastError):
		r.State = VeridianInboxReadingRefused
	case sync.LastOKAt == nil || now.Sub(*sync.LastOKAt) >= veridianInboxFailingAfter:
		r.State = VeridianInboxReadingFailing
	default:
		r.State = VeridianInboxReadingOK
	}
	return r
}
