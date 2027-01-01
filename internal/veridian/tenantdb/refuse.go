package tenantdb

import (
	"errors"
	"fmt"
	"strings"
)

// ErrSession : une requête d'espace a voulu toucher à la session, ouvrir une transaction à la main, ou jouer autre chose qu'une
// lecture ou une écriture. Sur la base partagée, la porte ne saurait plus ce que porte la connexion, et l'espace suivant pourrait
// lire celui d'avant : refusé avant l'envoi.
var ErrSession = errors.New("tenantdb: instruction interdite sur la base partagée (réglage de session, transaction à la main, ou ni lecture ni écriture)")

// permis : les seuls premiers mots d'une instruction. Une liste de ce qui est permis, jamais de ce qui est interdit : DO, CREATE, CALL,
// EXECUTE, COPY et ceux que PostgreSQL ajoutera sont refusés sans qu'on y pense (relecture de l'infra, 01/01/2027).
var permis = map[string]bool{"select": true, "insert": true, "update": true, "delete": true, "with": true, "values": true}

// dangereux : noms qui changent l'espace de la session, ou qui exécutent un texte SQL reçu en argument, donc hors de la vue de la porte.
// Cherchés dans le texte ENTIER, chaînes comprises.
var dangereux = []string{"set_config", "pg_settings", "query_to_xml", "cursor_to_xml", "ts_stat", "ts_rewrite", "dblink"}

// localPermis : ce qu'un SET LOCAL peut régler dans une transaction.
var localPermis = map[string]bool{"lock_timeout": true, "statement_timeout": true}

// refuse juge chaque instruction. Permis en plus dans une transaction : SET LOCAL d'un délai, SAVEPOINT, RELEASE et ROLLBACK TO.
// Second verrou, dans PostgreSQL : scripts/base-partagee/creer.sql retire au rôle applicatif set_config et l'usage de plpgsql (DO).
func refuse(query string, inTx bool) error {
	brut := strings.ToLower(query)
	for _, nom := range dangereux {
		if contientMot(brut, nom) {
			return fmt.Errorf("%w : %s", ErrSession, nom)
		}
	}
	nu, ok := bare(query)
	if !ok {
		return fmt.Errorf("%w : écriture ambiguë", ErrSession)
	}
	s := strings.ToLower(nu)
	if strings.Contains(s, Setting) {
		return fmt.Errorf("%w : %s", ErrSession, Setting)
	}
	n := 0
	for _, stmt := range strings.Split(s, ";") {
		stmt = strings.Trim(stmt, blancs+"(")
		if stmt == "" {
			continue
		}
		// Une instruction par appel : c'est par une seconde instruction qu'une injection jouerait un SET, que PostgreSQL ne sait pas interdire.
		if n++; n > 1 {
			return fmt.Errorf("%w : deux instructions dans un appel", ErrSession)
		}
		first, rest := mot(stmt)
		if permis[first] {
			continue
		}
		if inTx {
			second, rest := mot(rest)
			switch first {
			case "set":
				nom, _ := mot(rest)
				if second == "local" && localPermis[nom] {
					continue
				}
			case "savepoint", "release":
				continue
			case "rollback":
				third, _ := mot(rest)
				if second == "to" || (second == "work" || second == "transaction") && third == "to" {
					continue
				}
			}
		}
		return fmt.Errorf("%w : %.20q", ErrSession, stmt)
	}
	return nil
}

// blancs : ce que PostgreSQL tient pour un espace, et rien d'autre (une espace insécable est une lettre pour lui).
const blancs = " \t\n\r\f\v"

// mot rend le premier mot et la suite.
func mot(s string) (string, string) {
	s = strings.TrimLeft(s, blancs)
	i := 0
	for i < len(s) && lettre(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

// contientMot cherche nom en début de mot ; ce qui suit est libre (query_to_xmlschema, dblink_exec).
func contientMot(s, nom string) bool {
	for from := 0; ; {
		k := strings.Index(s[from:], nom)
		if k < 0 {
			return false
		}
		k += from
		if k == 0 || !lettre(s[k-1]) {
			return true
		}
		from = k + 1
	}
}

func debut(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
func lettre(c byte) bool { return debut(c) || c >= '0' && c <= '9' || c == '$' }

// bare lit le texte comme le lexeur de PostgreSQL. Chaînes, corps entre dollars et commentaires deviennent un blanc ; un identifiant cité
// garde ses lettres ("set_config" se voit). ok est faux quand une écriture rare ferait diverger les deux lectures : U&"…" (des lettres en
// code), ou une chaîne E'…' continuée à la ligne. La requête est alors refusée, jamais devinée.
func bare(q string) (string, bool) {
	var b strings.Builder
	b.Grow(len(q))
	for i := 0; i < len(q); {
		c := q[i]
		switch {
		case debut(c):
			k := i + 1
			for k < len(q) && lettre(q[k]) {
				k++
			}
			nom := q[i:k]
			if k < len(q) && q[k] == '\'' && (nom == "e" || nom == "E") {
				fin := chaine(q, k, true)
				if suite := strings.TrimLeft(q[fin:], blancs); strings.HasPrefix(suite, "'") || strings.HasPrefix(suite, "--") {
					return "", false
				}
				b.WriteByte(' ')
				i = fin
				continue
			}
			if (nom == "u" || nom == "U") && strings.HasPrefix(q[k:], `&"`) {
				return "", false
			}
			b.WriteString(nom)
			i = k
		case c >= '0' && c <= '9': // un nombre, ou la fin de $1 : un dollar qui suit ouvre un corps, il n'en fait pas partie
			b.WriteByte(c)
			i++
		case c == '\'':
			b.WriteByte(' ')
			i = chaine(q, i, false)
		case c == '"':
			if n := b.Len(); n > 0 && lettre(b.String()[n-1]) {
				b.WriteByte(' ')
			}
			k := i + 1
			for k < len(q) && q[k] != '"' {
				if lettre(q[k]) || q[k] == '.' {
					b.WriteByte(q[k])
				} else {
					b.WriteByte('_')
				}
				k++
			}
			i = k + 1
			if i < len(q) && (lettre(q[i]) || q[i] == '"') {
				b.WriteByte(' ')
			}
		case strings.HasPrefix(q[i:], "--"):
			b.WriteByte(' ')
			if k := strings.IndexAny(q[i:], "\n\r"); k >= 0 {
				i += k
			} else {
				i = len(q)
			}
		case strings.HasPrefix(q[i:], "/*"): // PostgreSQL emboîte les commentaires
			b.WriteByte(' ')
			n := 1
			for i += 2; i < len(q) && n > 0; {
				switch {
				case strings.HasPrefix(q[i:], "/*"):
					n, i = n+1, i+2
				case strings.HasPrefix(q[i:], "*/"):
					n, i = n-1, i+2
				default:
					i++
				}
			}
		case c == '$':
			k := i + 1
			if k < len(q) && debut(q[k]) {
				for k < len(q) && lettre(q[k]) && q[k] != '$' {
					k++
				}
			}
			if k < len(q) && q[k] == '$' {
				tag := q[i : k+1]
				b.WriteByte(' ')
				if f := strings.Index(q[k+1:], tag); f >= 0 {
					i = k + 1 + f + len(tag)
				} else {
					i = len(q)
				}
				continue
			}
			b.WriteByte(c)
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), true
}

// chaine rend la fin de la chaîne dont l'apostrophe ouvrante est en i. esc : la barre oblique inverse protège le signe suivant (E'…').
func chaine(q string, i int, esc bool) int {
	for k := i + 1; k < len(q); k++ {
		if esc && q[k] == '\\' {
			k++
		} else if q[k] == '\'' {
			if k+1 < len(q) && q[k+1] == '\'' { // apostrophe doublée
				k++
				continue
			}
			return k + 1
		}
	}
	return len(q)
}
