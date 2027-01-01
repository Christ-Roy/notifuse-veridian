package opposition

import (
	"strings"
	"testing"
)

// Jeu inventé (aucune donnée réelle). Chaque cas : la phrase de l'expéditeur, et si elle doit être une opposition.
var cas = []struct {
	nom     string
	texte   string
	attendu bool
}{
	// Oppositions explicites (doivent être reconnues).
	{"ne_m_ecrivez_plus", "Merci de ne plus m'écrire, ce n'est pas pour nous.", true},
	{"ne_me_contactez_plus", "Ne me contactez plus.", true},
	{"ne_plus_me_contacter", "Je vous remercie de ne plus me contacter à l'avenir.", true},
	{"ne_m_envoyez_plus", "Ne m'envoyez plus rien s'il vous plaît.", true},
	{"ne_jamais_nous_solliciter", "Merci de ne plus jamais nous solliciter.", true},
	{"ne_souhaite_plus_recevoir", "Je ne souhaite plus recevoir vos mails.", true},
	{"ne_veux_pas_etre_relance", "Je ne veux pas être relancé, merci.", true},
	{"retirez_moi_listes", "Retirez-moi de vos listes, merci.", true},
	{"retirez_moi_base", "Veuillez me retirer de votre base.", true},
	{"desinscrivez_moi", "Désinscrivez-moi immédiatement.", true},
	{"je_me_desinscris", "Je me désinscris de vos envois.", true},
	{"demande_desinscription", "Je vous demande une désinscription définitive.", true},
	{"rgpd_supprimez", "Conformément au RGPD, supprimez mes données.", true},
	{"rgpd_effacez_fiche", "Au titre du RGPD, effacez ma fiche de votre fichier.", true},
	{"supprimez_moi", "Supprimez-moi de votre fichier.", true},
	{"opposition_prospection", "Je fais opposition à toute prospection de votre part.", true},
	{"je_m_oppose", "Je m'oppose à l'utilisation de mon adresse.", true},
	{"stop_seul", "Stop", true},
	{"stop_seul_point", "stop !", true},
	{"arretez_de_m_ecrire", "Arrêtez de m'écrire.", true},
	{"stop_aux_mails", "Stop aux mails commerciaux, merci.", true},
	{"en_unsubscribe", "Please unsubscribe me from this list.", true},
	{"en_remove_me", "Remove me from your mailing list.", true},
	{"en_stop_emailing", "Stop emailing me, thanks.", true},
	{"en_do_not_contact", "Do not contact me again.", true},
	{"en_gdpr_delete", "Under GDPR, please delete my personal data.", true},

	// Refus simples et cas douteux : JAMAIS une opposition.
	{"pas_interesse", "Merci, mais nous ne sommes pas intéressés.", false},
	{"pas_maintenant", "Pas maintenant, peut-être plus tard.", false},
	{"pas_le_moment", "Ce n'est pas le moment pour nous.", false},
	{"rappelez_moi", "Rappelez-moi dans six mois.", false},
	{"rappelez_moi_en_mars", "Recontactez-moi en mars, on verra.", false},
	{"pour_le_moment", "Pour le moment on a déjà un prestataire.", false},
	{"ne_me_contactez_pas_maintenant", "Ne me contactez pas maintenant, revenez à la rentrée.", false},
	{"ne_m_appelez_pas", "Ne m'appelez pas, envoyez-moi un mail.", false},
	{"pas_de_budget", "Nous n'avons pas de budget cette année.", false},
	{"deja_client", "Nous travaillons déjà avec un autre cabinet.", false},
	{"question_tarif", "Combien coûte votre offre par mois ?", false},
	{"positif_rdv", "Oui, je suis intéressé, on peut se voir jeudi ?", false},
	{"positif_stop_mot", "Stop, c'est parfait, on est intéressés, parlons-en.", false},
	{"positif_stop_sens", "Stop la prospection, mais pas vos offres de formation : envoyez le devis.", false},
	{"desinscrit_autre_liste", "Je me suis désinscrit de la newsletter de Bouygues, pas de la vôtre.", false},
	{"desinscrit_passe", "Je me suis désinscrit depuis longtemps de ce type d'envoi.", false},
	{"pas_desinscrire", "Je ne souhaite pas me désinscrire, merci pour les infos.", false},
	{"je_ne_me_desinscris_pas", "Je ne me désinscris pas, je suis curieux.", false},
	{"supprimer_rdv", "Merci de supprimer le rendez-vous de jeudi de mon agenda.", false},
	{"rgpd_question", "Êtes-vous conformes au RGPD pour l'hébergement ?", false},
	{"rgpd_sans_donnees", "Notre DPO doit valider le RGPD avant tout échange.", false},
	{"en_positive", "Yes, interested. Let's talk next week.", false},
	{"en_not_now", "Not now, maybe next quarter.", false},
	{"absence", "Je suis en congés jusqu'au 10, je répondrai à mon retour.", false},
	{"retirer_candidature", "Je souhaite retirer ma candidature de l'annonce.", false},
	{"retirez_moi_rdv", "Retirez-moi le rendez-vous de 14h de l'agenda, j'ai un empêchement.", false},
	{"nouvel_contact", "Transférez le message à Madame Dupont, elle s'en occupe.", false},
	{"mot_unsubscribe_hors_sujet", "Vous m'avez envoyé ce mail par erreur, merci de corriger votre base.", false},
	{"stop_phrase_longue", "Arrêtez les frais de port gratuits et on en reparle.", false},
	{"vide", "", false},
	{"deux_phrases_refus", "Pas intéressés. Merci.", false},
	{"stop_sans_virgule_positif", "Stop à la hausse des prix, nous sommes preneurs d'une offre.", false},
	{"rappel_et_ne_plus_ecrire", "Rappelez-moi en mars. Ne m'écrivez plus d'ici là.", true},
	{"ne_plus_ecrire_tard", "Je vous demande de ne plus m'écrire, merci.", true},
	{"entete_urgence", "URGENT : ne plus jamais nous écrire.", true},
	{"apostrophe_typo", "Ne m’écrivez plus.", true},
	{"casse", "NE ME CONTACTEZ PLUS", true},
	{"ne_pas_me_contacter", "Merci de ne pas me contacter.", true},
	{"ne_pas_nous_contacter", "Merci de ne pas nous contacter davantage.", true},
	{"ecrire_plus", "Merci de ne plus écrire à cette adresse.", true},
	{"desinscription_sans_moi", "Procédez à ma désinscription de votre liste, merci.", true},
	{"merci_de_me_desinscrire", "Merci de me désinscrire.", true},
	{"supprimez_mon_adresse", "Supprimez mon adresse de vos fichiers.", true},
	{"effacez_mes_donnees", "Effacez mes données personnelles sans délai.", true},
	{"droit_oubli", "Je fais valoir mon droit à l'oubli, merci de le respecter.", false},
	{"rgpd_droit_oubli", "RGPD : je demande l'effacement de mes données.", true},
	{"en_do_not_email", "Do not email me anymore.", true},
	{"en_dont_write", "Please don't write to me again.", true},
	{"en_opt_out", "I opt out of further messages.", true},
	{"en_unsubscribe_seul", "Unsubscribe", true},
	{"en_remove_me_liste", "Remove me from your mailing list.", true},
	{"en_please_unsubscribe_liste", "Please unsubscribe me from this list.", true},
	{"en_remove_me_reunion", "Remove me from the meeting invite, I can't make it.", false},
	{"pas_de_relance_merci", "Pas de relance merci, on vous recontacte si besoin.", true},
	{"pas_de_mail_recu", "Pas de mail reçu, pouvez-vous le renvoyer ?", false},
}

func TestDetect_jeu(t *testing.T) {
	var fauxPositifs, fauxNegatifs []string
	for _, c := range cas {
		v := Detect(c.texte)
		if v.Oppose != c.attendu {
			if v.Oppose {
				fauxPositifs = append(fauxPositifs, c.nom+" ("+v.Motif+")")
			} else {
				fauxNegatifs = append(fauxNegatifs, c.nom)
			}
		}
		if v.Oppose && v.Phrase == "" {
			t.Errorf("%s : opposition sans phrase", c.nom)
		}
	}
	if len(fauxPositifs) > 0 {
		t.Errorf("faux positifs : %s", strings.Join(fauxPositifs, ", "))
	}
	if len(fauxNegatifs) > 0 {
		t.Errorf("faux négatifs : %s", strings.Join(fauxNegatifs, ", "))
	}
}

// Notre pied de page, cité par la réponse, ne doit jamais compter, cité avec « > » ou sans.
func TestDetect_citationNeCompteJamais(t *testing.T) {
	pied := "Vous recevez ce message car vous êtes dans notre liste. Se désinscrire : cliquez ici. Ne plus recevoir nos envois : ne m'écrivez plus."
	cas := map[string]string{
		"cite_avec_chevron":  "Merci pour ces précisions.\n\nLe mar. 5 janv. 2027 à 10:00, Robert <r@veridian.invalid> a écrit :\n> " + pied,
		"cite_sans_chevron":  "Merci, on regarde.\n\nLe mar. 5 janv. 2027 à 10:00, Robert <r@veridian.invalid> a écrit :\n" + pied,
		"en_tete_transfert":  "Bien reçu.\n\nDe : Robert <r@veridian.invalid>\nEnvoyé : mardi 5 janvier 2027\nObjet : offre\n" + pied,
		"separateur_outlook": "Pas intéressés.\n\n________________________________\n" + pied,
		"signature":          "Pas intéressés.\n-- \n" + pied,
		"message_origine":    "Pas intéressés.\n-----Original Message-----\n" + pied,
	}
	for nom, texte := range cas {
		if v := Detect(texte); v.Oppose {
			t.Errorf("%s : le pied cité a compté (%s, « %s »)", nom, v.Motif, v.Phrase)
		}
	}
}

// Une opposition écrite AVANT la citation compte, même si la citation suit.
func TestDetect_avantCitation(t *testing.T) {
	texte := "Ne me contactez plus.\n\nLe mar. 5 janv. 2027 à 10:00, Robert a écrit :\n> Bonjour"
	v := Detect(texte)
	if !v.Oppose || v.Motif != MotifNePlusEcrire {
		t.Fatalf("attendu ne_plus_ecrire, reçu %+v", v)
	}
	if v.Phrase != "Ne me contactez plus" {
		t.Errorf("phrase exacte attendue, reçu %q", v.Phrase)
	}
}

func TestDetect_phraseTronquee(t *testing.T) {
	long := strings.Repeat("é", 400) + " ne me contactez plus."
	// La phrase d'opposition est courte ; une phrase très longue avant la règle ne doit pas casser la troncature.
	v := Detect("Ne me contactez plus " + long)
	if !v.Oppose {
		t.Fatalf("attendu opposition")
	}
	if n := len([]rune(v.Phrase)); n > maxPhrase {
		t.Errorf("phrase trop longue : %d", n)
	}
}

func TestSenderText_coupeAvantCitation(t *testing.T) {
	got := senderText("Bonjour.\n> cité\nLe lun a écrit :\nsuite")
	if strings.Contains(got, "suite") || strings.Contains(got, "cité") {
		t.Errorf("citation gardée : %q", got)
	}
}

// Ce que la personne a écrit, sans la ligne qui annonce le mail cité, même coupée en deux par la messagerie.
func TestTexteEcrit(t *testing.T) {
	for nom, c := range map[string]struct{ corps, attendu string }{
		"une ligne":                    {"Rappelez-moi en mars.\n\nLe 1 janv. 2027, Jean Test a écrit :\n> Bonjour", "Rappelez-moi en mars."},
		"deux lignes":                  {"Rappelez-moi en mars.\n\nLe ven. 1 janv. 2027 à 10:00, Jean Test <jean@exemple.test> a\nécrit :\n> Bonjour", "Rappelez-moi en mars."},
		"deux lignes, anglais":         {"Call me in March.\n\nOn Fri, Jan 1, 2027 at 10:00 AM Jean Test <jean@exemple.test>\nwrote:\n> Hello", "Call me in March."},
		"une phrase en « Le » reste":   {"Le plus simple est le 3 mars.\nMon collègue vous rappelle.", "Le plus simple est le 3 mars.\nMon collègue vous rappelle."},
		"citation seule : corps rendu": {"Le 1 janv. 2027, Jean Test a écrit :", "Le 1 janv. 2027, Jean Test a écrit :"},
	} {
		if got := strings.TrimSpace(TexteEcrit(c.corps)); got != c.attendu {
			t.Errorf("%s : %q, attendu %q", nom, got, c.attendu)
		}
	}
}
