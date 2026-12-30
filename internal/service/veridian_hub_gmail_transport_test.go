package service

import (
	"context"
	"errors"
	netmail "net/mail"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

type fauxHubMail struct {
	envois [][]string
	err    error
}

func (f *fauxHubMail) Comptes(context.Context, string) (*domain.VeridianHubGmailAccounts, error) {
	return &domain.VeridianHubGmailAccounts{}, nil
}
func (f *fauxHubMail) Deconnecter(context.Context, string, string) error { return nil }
func (f *fauxHubMail) Send(_ context.Context, u, a string, mime []byte, k string) error {
	f.envois = append(f.envois, []string{u, a, string(mime), k})
	return f.err
}

func hubProvider() *domain.EmailProvider {
	return &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP,
		SMTP: &domain.SMTPSettings{Host: domain.VeridianHubGmailHost, Port: 443, Username: "r@gmail.com",
			VeridianHubUserID: "u1", VeridianHubMailAccountID: "acc1"}}
}

func TestVeridianSendViaHub_ProfilOrdinaireLaisseLeSMTP(t *testing.T) {
	f := &fauxHubMail{}
	SetVeridianHubMail(f)
	defer SetVeridianHubMail(nil)
	p := &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{Host: "smtp.exemple.fr", Port: 587}}
	handled, err := veridianSendViaHub(context.Background(), domain.SendEmailProviderRequest{Provider: p, MessageID: "m"}, []byte("x"))
	assert.False(t, handled)
	assert.NoError(t, err)
	assert.Empty(t, f.envois)
}

func TestVeridianSendViaHub_RemetLeMIMEAuHub(t *testing.T) {
	f := &fauxHubMail{}
	SetVeridianHubMail(f)
	defer SetVeridianHubMail(nil)
	handled, err := veridianSendViaHub(context.Background(), domain.SendEmailProviderRequest{Provider: hubProvider(), MessageID: "msg-1"}, []byte("MIME"))
	require.True(t, handled)
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"u1", "acc1", "MIME", "msg-1"}}, f.envois)
}

func TestVeridianSendViaHub_ErreursRemonteesSansRepliSMTP(t *testing.T) {
	f := &fauxHubMail{err: domain.ErrHubGmailNeedsReauth}
	SetVeridianHubMail(f)
	handled, err := veridianSendViaHub(context.Background(), domain.SendEmailProviderRequest{Provider: hubProvider(), MessageID: "m"}, []byte("x"))
	assert.True(t, handled, "un profil Hub ne retombe jamais sur un SMTP")
	assert.True(t, errors.Is(err, domain.ErrHubGmailNeedsReauth))

	SetVeridianHubMail(nil)
	handled, err = veridianSendViaHub(context.Background(), domain.SendEmailProviderRequest{Provider: hubProvider(), MessageID: "m"}, []byte("x"))
	assert.True(t, handled)
	assert.True(t, errors.Is(err, domain.ErrHubMailUnavailable), "client non branché : erreur franche")
}

func TestBuildProfile_GmailHubSansMotDePasseEtPlafondGmail(t *testing.T) {
	req := domain.VeridianCreateEmailProfileRequest{WorkspaceID: "ws", Type: domain.VeridianCreateProfileTypeGmailHub,
		SenderEmail: "r@gmail.com", GmailAccountType: "personal", HubUserID: "u1", HubMailAccountID: "acc1"}
	require.NoError(t, req.Validate())
	p, imap, err := veridianBuildProfileFromRequest(req)
	require.NoError(t, err)
	assert.Nil(t, imap)
	assert.True(t, p.VeridianIsHubGmailProfile())
	assert.True(t, p.VeridianIsGmailProfile(), "les plafonds Gmail s'appliquent")
	assert.Equal(t, domain.VeridianGmailDefaultDailyCap, p.VeridianProfileDailyCap)
	assert.Equal(t, "", p.SMTP.Password)
	p.VeridianProfileDailyCap = 451
	assert.Error(t, p.Validate("passphrase-de-test-32-caracteres!"), "plafond gratuit borné à 450")
	p.VeridianProfileDailyCap = 450
	assert.NoError(t, p.Validate("passphrase-de-test-32-caracteres!"))

	req.HubMailAccountID = ""
	_, _, err = veridianBuildProfileFromRequest(req)
	assert.Error(t, err, "jamais de profil Hub sans compte résolu")
}

func TestVeridianDefaultReplyTo_ReponsesSurNotreDomaine(t *testing.T) {
	SetVeridianReplyDomain("reponses.veridian.site")
	defer SetVeridianReplyDomain("")
	req := domain.SendEmailProviderRequest{Provider: hubProvider(), IntegrationID: "4F1C-2a"}
	assert.Equal(t, "4f1c2a@reponses.veridian.site", veridianDefaultReplyTo(req))
	req.EmailOptions.ReplyTo = "moi@client.fr"
	assert.Equal(t, "moi@client.fr", veridianDefaultReplyTo(req), "un Reply-To choisi est respecté")
	ordinaire := domain.SendEmailProviderRequest{IntegrationID: "x",
		Provider: &domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, SMTP: &domain.SMTPSettings{Host: "smtp.exemple.fr"}}}
	assert.Equal(t, "", veridianDefaultReplyTo(ordinaire), "un profil SMTP garde ses réponses")
	SetVeridianReplyDomain("")
	assert.Equal(t, "", veridianDefaultReplyTo(domain.SendEmailProviderRequest{Provider: hubProvider(), IntegrationID: "a"}))
}

// VER-297 : le Reply-To d'un envoi porte le jeton de CET envoi (UUID nu, préfixe d'espace retiré) ; le domaine de
// réponse est celui du domaine (source unique), éteint = aucun Reply-To imposé.
func TestVeridianDefaultReplyTo_JetonDeLEnvoi(t *testing.T) {
	SetVeridianReplyDomain("reponses.veridian.site")
	defer SetVeridianReplyDomain("")
	assert.Equal(t, "reponses.veridian.site", veridianReplyDomainNow())
	req := domain.SendEmailProviderRequest{Provider: hubProvider(), IntegrationID: "f13750fc-807a-4ff3-9365-d414db051d19",
		MessageID: "robertbrunon_1b2c3d4e-0000-4000-8000-00000000abcd"}
	assert.Equal(t, "f13750fc807a+1b2c3d4e-0000-4000-8000-00000000abcd@reponses.veridian.site", veridianDefaultReplyTo(req))
	SetVeridianReplyDomain("")
	assert.Equal(t, "", veridianReplyDomainNow())
	assert.Equal(t, "", veridianDefaultReplyTo(req), "domaine de réponse éteint : rien n'est imposé")
}

// 30/12/2026 : le Gmail lu en plus reçoit aussi la réponse ; l'adresse à jeton reste, pour le rattachement exact.
func TestVeridianReplyTo_GmailAussiQuandIlEstLu(t *testing.T) {
	SetVeridianReplyDomain("reponses.veridian.site")
	defer SetVeridianReplyDomain("")
	const jeton = "f13750fc807a+1b2c3d4e-0000-4000-8000-00000000abcd@reponses.veridian.site"
	mime := func(t *testing.T, change func(*domain.SendEmailProviderRequest)) *netmail.Message {
		t.Helper()
		f := &fauxHubMail{}
		SetVeridianHubMail(f)
		defer SetVeridianHubMail(nil)
		req := domain.SendEmailProviderRequest{WorkspaceID: "ws", IntegrationID: "f13750fc-807a-4ff3-9365-d414db051d19",
			MessageID: "ws_1b2c3d4e-0000-4000-8000-00000000abcd", FromAddress: "r@gmail.com", FromName: "R", To: "p@exemple.fr",
			Subject: "Bonjour", Content: "<p>Bonjour</p>", Provider: hubProvider()}
		if change != nil {
			change(&req)
		}
		require.NoError(t, NewSMTPService(&noopLogger{}).SendEmail(context.Background(), req))
		require.Len(t, f.envois, 1)
		m, err := netmail.ReadMessage(strings.NewReader(f.envois[0][2]))
		require.NoError(t, err)
		require.Len(t, m.Header["Reply-To"], 1, "un seul en-tête Reply-To")
		return m
	}
	adresses := func(t *testing.T, m *netmail.Message) (out []string) {
		l, err := m.Header.AddressList("Reply-To")
		require.NoError(t, err)
		for _, a := range l {
			out = append(out, a.Address)
		}
		return out
	}
	lu := func(r *domain.SendEmailProviderRequest) { r.Provider.VeridianReturnIMAPIntegrationID = "boite" }

	assert.Equal(t, []string{jeton}, adresses(t, mime(t, nil)), "Gmail non lu : notre adresse seule, comme avant")
	deux := adresses(t, mime(t, lu))
	assert.Equal(t, []string{"r@gmail.com", jeton}, deux)
	assert.Equal(t, []string{"1b2c3d4e-0000-4000-8000-00000000abcd"}, domain.VeridianReplyTokensIn(deux), "la copie lue dans Gmail porte aussi le jeton")
	assert.Equal(t, []string{"moi@client.fr"}, adresses(t, mime(t, func(r *domain.SendEmailProviderRequest) {
		lu(r)
		r.EmailOptions.ReplyTo = "moi@client.fr"
	})), "un Reply-To choisi est respecté")
}
