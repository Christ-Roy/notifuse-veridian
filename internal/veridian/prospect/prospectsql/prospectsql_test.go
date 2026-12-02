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

// Chaque branche de la règle apparaît une fois : un copier-coller qui en double une change le résultat sans bruit.
func TestRuleSQL_CinqBranches(t *testing.T) {
	sql := RuleSQL("$1::text", "$2::text", "$3::boolean", "$4::text[]", "$5::text[]")
	for _, morceau := range []string{"o.kind = 'sent' AND lower(o.contact_email)", "h.contact_email) = lower($1::text)", "NOT veridian_webmail_domain", "veridian_own_domain", "veridian_subject_key($2::text) IN"} {
		if n := strings.Count(sql, morceau); n != 1 {
			t.Errorf("%q apparaît %d fois, attendu 1", morceau, n)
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
