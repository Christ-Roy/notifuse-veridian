package mailapi

import (
	"strings"
	"testing"
)

// Les consignes arrivent à l'IA : chaque réglage posé se lit dans le texte rendu (fiche 84, Brique 2).
func TestRenderDraftInstructions_ConsignesRendues(t *testing.T) {
	s := DefaultDraftSettings()
	s.Ton = "tu"
	s.Offre = "Audit gratuit de votre catalogue"
	s.Signature = "Hugo, ASD"
	s.PhrasesInterdites = []string{"à bientôt"}
	s.Cas = []string{"devis"}
	s.Consignes = "Ne jamais citer de prix"
	out := RenderDraftInstructions(s, "espace", "")
	for _, want := range []string{"Ton : tutoiement", "Audit gratuit de votre catalogue", "tiret cadratin", "à bientôt",
		"Hugo, ASD", "une demande de devis ou de tarif", "Ne jamais citer de prix", "Tu PRÉPARES", "ne l'envoies jamais"} {
		if !strings.Contains(out, want) {
			t.Errorf("consigne absente du texte rendu : %q", want)
		}
	}
	s.TiretCadratinInterdit = false
	if strings.Contains(RenderDraftInstructions(s, "espace", ""), "tiret cadratin") {
		t.Error("tiret autorisé : aucune interdiction rendue")
	}
}

func TestCheckDraftSettings_Bornes(t *testing.T) {
	ok := DefaultDraftSettings()
	if _, err := checkDraftSettings(ok); err != nil {
		t.Fatalf("défauts valides : %v", err)
	}
	bad := DefaultDraftSettings()
	bad.Longueur = "infini"
	if _, err := checkDraftSettings(bad); err == nil {
		t.Error("longueur hors liste refusée")
	}
	bad = DefaultDraftSettings()
	bad.Cas = []string{"toutes", "devis"}
	if got, err := checkDraftSettings(bad); err != nil || len(got.Cas) != 1 || got.Cas[0] != "toutes" {
		t.Errorf("toutes exclut les autres cas : %v %v", got.Cas, err)
	}
}
