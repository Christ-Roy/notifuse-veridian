package service

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/wneessen/go-mail"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Veridian fork — profil « Gmail (Hub) » (19/12/2026, VER-289, fiche 112). Un profil dont l'hôte SMTP est
// domain.VeridianHubGmailHost ne parle à aucun serveur SMTP : son MIME, construit et signé comme tout envoi,
// est remis au Hub (POST /api/mail/gmail/envoyer), qui l'envoie par l'API Gmail avec le jeton qu'il garde.

var (
	veridianHubMailMu sync.RWMutex
	veridianHubMail   domain.VeridianHubMail
)

// SetVeridianHubMail branche le client du Hub (internal/veridian/hubmail), une fois, au câblage.
func SetVeridianHubMail(h domain.VeridianHubMail) {
	veridianHubMailMu.Lock()
	defer veridianHubMailMu.Unlock()
	veridianHubMail = h
}

// veridianSendViaHub : handled=false pour tout profil qui n'est pas « Gmail (Hub) » (le SMTP suit son cours).
func veridianSendViaHub(ctx context.Context, request domain.SendEmailProviderRequest, mime []byte) (handled bool, err error) {
	p := request.Provider
	if !p.VeridianIsHubGmailProfile() {
		return false, nil
	}
	veridianHubMailMu.RLock()
	h := veridianHubMail
	veridianHubMailMu.RUnlock()
	if h == nil {
		return true, fmt.Errorf("failed to send email: %w (client du Hub non branché)", domain.ErrHubMailUnavailable)
	}
	if p.VeridianHubUser() == "" || p.VeridianHubAccount() == "" {
		return true, fmt.Errorf("failed to send email: profil Gmail (Hub) sans compte relié")
	}
	if err := h.Send(ctx, p.VeridianHubUser(), p.VeridianHubAccount(), mime, request.MessageID); err != nil {
		return true, fmt.Errorf("failed to send email: %w", err)
	}
	return true, nil
}

// Adresse de réponse sur notre domaine (VER-296, VER-297, fiche 112). Les réponses à un profil « Gmail (Hub) »
// arriveraient dans Gmail, que Notifuse ne lit pas (pas de CASA) : elles vont donc à
// <profil>+<envoi>@VERIDIAN_REPLY_DOMAIN, que le MX de Notifuse reçoit, range dans la boîte du profil et rattache à son
// envoi par le jeton. Un Reply-To choisi par l'utilisateur est respecté.

// SetVeridianReplyDomain pose le domaine de réponse (VERIDIAN_REPLY_DOMAIN), au câblage.
func SetVeridianReplyDomain(d string) { domain.SetVeridianReplyDomain(d) }

// veridianReplyDomainNow : le domaine de réponse en vigueur ("" = éteint).
func veridianReplyDomainNow() string { return domain.VeridianReplyDomain() }

// veridianDefaultReplyTo rend le Reply-To à poser : celui de la demande s'il existe, sinon, pour un profil Gmail (Hub),
// l'adresse de réponse de CET envoi (jeton = id du message, VER-297).
func veridianDefaultReplyTo(request domain.SendEmailProviderRequest) string {
	if request.EmailOptions.ReplyTo != "" || !request.Provider.VeridianIsHubGmailProfile() {
		return request.EmailOptions.ReplyTo
	}
	return domain.VeridianReplyAddressFor(request.IntegrationID, request.MessageID, veridianReplyDomainNow())
}

// veridianSetReplyTo pose le Reply-To. Quand la personne fait AUSSI lire son Gmail (30/12/2026, boîte de lecture liée au profil), la réponse
// doit y arriver : l'en-tête porte alors son adresse, puis l'adresse à jeton. Le prospect répond aux deux ; la copie du MX garde le
// rattachement exact à l'envoi même si le mot de passe d'application est révoqué, et les deux copies (même Message-ID) n'en font qu'une.
func veridianSetReplyTo(msg *mail.Msg, request domain.SendEmailProviderRequest) error {
	replyTo := request.EmailOptions.ReplyTo
	if err := msg.ReplyTo(replyTo); err != nil { // valide l'adresse, dans tous les cas
		return err
	}
	p := request.Provider
	if !p.VeridianIsHubGmailProfile() || p.VeridianReturnIMAPIntegrationID == "" {
		return nil
	}
	own := strings.ToLower(strings.TrimSpace(p.SMTP.Username))
	if _, _, ours := domain.VeridianParseReplyAddress(replyTo, veridianReplyDomainNow()); !ours || !strings.Contains(own, "@") {
		return nil // Reply-To choisi par la personne : respecté tel quel
	}
	return msg.SetAddrHeader(mail.HeaderReplyTo, "<"+own+">", "<"+replyTo+">")
}
