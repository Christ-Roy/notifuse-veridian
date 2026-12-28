package domain

import (
	"context"
	"net"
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

// VeridianInboxSync : la dernière relève d'une boîte (table veridian_mail_sync_state).
type VeridianInboxSync struct {
	LastRunAt *time.Time
	LastOKAt  *time.Time
	LastError string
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
}

// VeridianIMAPAuthRefused reconnaît un refus d'identifiant dans l'erreur d'une relève (mailbox.Dial : « authentification IMAP: imap: NO … »).
// Une coupure pendant la connexion porte le même préfixe sans la réponse NO : ce n'est pas un refus.
func VeridianIMAPAuthRefused(lastError string) bool {
	e := strings.ToLower(lastError)
	return strings.Contains(e, "authentification imap: imap: no") || strings.Contains(e, "authenticationfailed")
}

func veridianMailProvider(host string) string {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if net.ParseIP(h) != nil {
		return "" // la liste des suffixes rendrait « 0.1 » pour 10.0.0.1 : deux machines deviendraient le même fournisseur
	}
	d, err := publicsuffix.EffectiveTLDPlusOne(h)
	if err != nil {
		return ""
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
