package prospectsql

import (
	"strings"
	"testing"
)

// La règle est une expression SQL assemblée par fmt : une parenthèse de trop casse la migration (vu le 02/12).
func TestRuleSQL_ParenthesesEquilibrees(t *testing.T) {
	for _, sql := range []string{RuleSQL("$1::text", "$2::text", "$3::boolean", "$4::text[]", "$5::text[]"), RuleSQL("m.contact_email", "m.subject", "(m.link IS NOT NULL)", "(m.to_addrs || m.cc_addrs)", "ARRAY[]::text[]")} {
		depth := 0
		for _, c := range sql {
			switch c {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth < 0 {
				t.Fatalf("parenthèse fermée en trop : %s", sql)
			}
		}
		if depth != 0 {
			t.Fatalf("parenthèses non équilibrées (%d) : %s", depth, sql)
		}
	}
}

// Chaque branche de la règle apparaît le nombre de fois attendu : un copier-coller qui en double une change le résultat
// sans bruit. Les branches « envoi » (journal et envois enregistrés) ne comptent que les envois commerciaux (fiche 105, V96).
func TestRuleSQL_CinqBranches(t *testing.T) {
	sql := RuleSQL("$1::text", "$2::text", "$3::boolean", "$4::text[]", "$5::text[]")
	attendu := map[string]int{
		"h.contact_email) = lower($1::text) AND (h.broadcast_id IS NOT NULL OR h.automation_id IS NOT NULL)": 1, // branche 2 (journal)
		"lower(o.contact_email) = lower($1::text))":                                                          1, // branche 2 (envoi enregistré)
		"NOT veridian_webmail_domain":                                                                        1, // branche 3
		"veridian_subject_key($2::text) IN":                                                                  1, // branche 4
		"veridian_own_domain(split_part(lower(a), '@', 2))))":                                                1, // branche 5
		"AND (NOT (veridian_webmail_domain(split_part(lower(a), '@', 2)) AND NOT veridian_own_domain":        1, // branche 7 : adresse personnelle
		"o.kind = 'sent' AND (COALESCE(o.link->>'broadcast_id'":                                              2, // branches 2 et 4
	}
	for morceau, n := range attendu {
		if got := strings.Count(sql, morceau); got != n {
			t.Errorf("%q apparaît %d fois, attendu %d", morceau, got, n)
		}
	}
}

// Une liste de domaines sans doublon : un domaine répété ne change rien, mais c'est une erreur de copie.
func TestDomainesSansDoublon(t *testing.T) {
	for nom, liste := range map[string][]string{"webmail": WebmailDomains, "propres": OwnDomains} {
		vus := map[string]bool{}
		for _, d := range liste {
			if vus[d] {
				t.Errorf("%s : domaine en double %q", nom, d)
			}
			vus[d] = true
		}
	}
}
