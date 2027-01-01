package tenantdb

import (
	"errors"
	"fmt"
	"strings"
)

// ErrSession : une requête d'espace a voulu toucher à la session ou ouvrir une transaction à la main. Sur la base partagée,
// la porte ne saurait plus ce que porte la connexion, et l'espace suivant pourrait lire celui d'avant : refusé avant l'envoi.
var ErrSession = errors.New("tenantdb: réglage de session ou transaction écrite à la main, interdit sur la base partagée")

// refuse lit le premier mot de chaque instruction, chaînes et commentaires mis à part. Permis dans une transaction :
// SET LOCAL (hors contexte d'espace), SAVEPOINT, RELEASE et ROLLBACK TO.
func refuse(query string, inTx bool) error {
	s := strings.ToLower(bare(query))
	if strings.Contains(s, "set_config") || strings.Contains(s, Setting) {
		return fmt.Errorf("%w : %s", ErrSession, Setting)
	}
	for _, stmt := range strings.Split(s, ";") {
		w := strings.Fields(stmt)
		if len(w) == 0 {
			continue
		}
		second := ""
		if len(w) > 1 {
			second = w[1]
		}
		switch w[0] {
		case "set":
			if inTx && second == "local" {
				continue
			}
		case "rollback":
			if inTx && (second == "to" || len(w) > 2 && w[2] == "to") {
				continue
			}
		case "prepare":
			if second != "transaction" {
				continue
			}
		case "reset", "discard", "begin", "start", "commit", "end", "abort":
		default:
			continue
		}
		return fmt.Errorf("%w : %s", ErrSession, strings.ToUpper(w[0]))
	}
	return nil
}

// bare retire d'un texte SQL ce qui n'est pas du SQL : chaînes, identifiants cités, corps entre dollars, commentaires.
func bare(q string) string {
	if !strings.ContainsAny(q, `'"$-/`) {
		return q
	}
	var b strings.Builder
	b.Grow(len(q))
	for i := 0; i < len(q); {
		if j := skip(q, i); j > i {
			b.WriteByte(' ')
			i = j
			continue
		}
		b.WriteByte(q[i])
		i++
	}
	return b.String()
}

// skip rend la fin de la zone opaque qui commence en i, ou i.
func skip(q string, i int) int {
	until := func(from int, end string) int {
		if k := strings.Index(q[from:], end); k >= 0 {
			return from + k + len(end)
		}
		return len(q)
	}
	word := func(c byte) bool {
		return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	switch q[i] {
	case '\'':
		// E'…\'…' : la barre oblique inverse protège l'apostrophe ; ailleurs elle est un signe ordinaire.
		esc := i > 0 && (q[i-1] == 'E' || q[i-1] == 'e') && (i == 1 || !word(q[i-2]))
		for k := i + 1; k < len(q); k++ {
			if esc && q[k] == '\\' {
				k++
			} else if q[k] == '\'' {
				return k + 1
			}
		}
		return len(q)
	case '"':
		return until(i+1, `"`)
	case '-':
		if strings.HasPrefix(q[i:], "--") {
			return until(i+2, "\n")
		}
	case '/':
		if strings.HasPrefix(q[i:], "/*") {
			return until(i+2, "*/")
		}
	case '$':
		k := i + 1
		for k < len(q) && word(q[k]) {
			k++
		}
		if k < len(q) && q[k] == '$' && (i == 0 || !word(q[i-1])) && (k == i+1 || q[i+1] < '0' || q[i+1] > '9') {
			return until(k+1, q[i:k+1])
		}
	}
	return i
}
