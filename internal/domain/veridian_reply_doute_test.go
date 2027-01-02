package domain

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
)

// Messages fabriqués. cite : le message répond à un de nos mails ; sinon il vient d'un contact connu, sans citer.
func TestVeridianClassifyReply_DansLesDeuxSens(t *testing.T) {
	const h, a = VeridianReplyTypeHuman, VeridianReplyTypeAuto
	const pied = "\r\n\r\nLe 4 janv. 2027, Paul <paul@nous.fr> a écrit :\r\n> Bonjour\r\n> Je suis absent le lundi. Répondez stop pour ne plus recevoir de mail, ou se désinscrire ici.\r\n"
	cas := []struct {
		nom, de, objet, entetes, corps string
		cite                           bool
		veut                           VeridianReplyType
	}{
		// Une personne : l'envoi s'arrête.
		{"court, rappelez-moi", "", "Re: Votre site", "", "Bonjour, rappelez-moi mardi." + pied, true, h},
		{"court, sans citation, contact connu", "", "Votre message", "", "Bonjour, rappelez-moi svp. Jean", false, h},
		{"un mot", "", "Re: Votre site", "", "ok" + pied, true, h},
		{"stop seul", "", "Re: Votre site", "", "STOP" + pied, true, h},
		{"stop, sans citation", "", "stop", "", "Stop.", false, h},
		{"stop malgré Precedence", "", "Re: x", "Precedence: bulk\r\n", "Ne m'écrivez plus." + pied, true, h},
		{"stop et absence", "", "Re: x", "", "Je suis en congés. Retirez-moi de votre liste." + pied, true, h},
		{"réponse humaine qui porte List-Unsubscribe", "", "Re: Votre blog", "List-Unsubscribe: <mailto:u@x.fr>\r\n", "Bonjour, voici nos tarifs." + pied, true, h},
		{"parle d'une facture en réponse", "", "Re: facture", "", "Je vous réponds pour la facture." + pied, false, h},
		{"objet en « avoir »", "", "Merci d'avoir pensé à nous", "", "Bonjour, parlons-en.", false, h},
		{"parle de ses congés", "", "Re: Votre site", "", "Oui, voyons-nous après mes congés, le 12." + pied, true, h},
		{"notre pied de page cité ne compte pas", "", "Re: Votre site", "", "Pourquoi pas." + pied, true, h},

		// Un automate, ou un courrier qui n'est pas une réponse : l'envoi continue.
		{"absence, en-tête", "", "Re: Votre site", "Auto-Submitted: auto-replied\r\n", "Je suis absent." + pied, true, a},
		{"absence, sans en-tête", "", "Re: Votre site", "", "Bonjour, je suis actuellement absente jusqu'au 12 janvier." + pied, true, a},
		{"absence, anglais", "", "Re: Your site", "", "I am out of the office until Monday." + pied, true, a},
		{"fermeture", "", "Re: Votre site", "", "Notre cabinet est fermé du 24 au 2." + pied, true, a},
		{"accusé", "", "Re: Votre site", "", "Nous avons bien reçu votre message et vous répondrons sous 48 h." + pied, true, a},
		{"lettre d'information d'un contact", "", "Nos nouveautés de janvier", "List-Unsubscribe: <https://x.fr/u>\r\n", "Découvrez… Pour ne plus recevoir nos mails, se désinscrire.", false, a},
		{"facture d'un contact", "", "Facture F-2027-001", "", "Veuillez trouver ci-joint votre facture.", false, a},
		{"adresse de service", "no-reply@exemple.fr", "Votre compte", "", "Votre mot de passe expire.", false, a},
		{"automate qui écrit stop", "", "Re: x", "Auto-Submitted: auto-generated\r\n", "stop", true, a},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			de := c.de
			if de == "" {
				de = "jean@exemple.fr"
			}
			for codage, corps := range map[string]string{
				"8bit":   c.corps,
				"base64": base64.StdEncoding.EncodeToString([]byte(c.corps)),
			} {
				brut := "From: " + de + "\r\nSubject: x\r\n" + c.entetes + "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: " + codage + "\r\n\r\n" + corps
				require.Equal(t, c.veut, VeridianClassifyReply(&VeridianIMAPMessage{From: de, Subject: c.objet, RawBody: []byte(brut)}, c.cite), codage)
			}
			html := "From: " + de + "\r\nSubject: x\r\n" + c.entetes + "Content-Type: multipart/alternative; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + c.corps + "\r\n--b\r\nContent-Type: text/html\r\n\r\n<p>x</p>\r\n--b--\r\n"
			require.Equal(t, c.veut, VeridianClassifyReply(&VeridianIMAPMessage{From: de, Subject: c.objet, RawBody: []byte(html)}, c.cite), "multipart")
		})
	}
	require.Equal(t, h, VeridianClassifyReply(nil, true))
}
