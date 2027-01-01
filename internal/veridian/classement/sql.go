// Package classement porte le classement du fournisseur destinataire À L'ÉCRITURE d'un contact (02/12/2026, fiche 106).
//
// Avant : la classe vivait dans custom_string_5, remplie seulement si l'importeur la fournissait ; le worker la
// recalculait à l'envoi, mais le stock, les plafonds et le fusible lisaient le champ vide. L'invariant « classes » la
// réparait après coup : un contournement, pas une correction.
//
// Maintenant, un trigger BEFORE INSERT/UPDATE sur contacts pose la classe dans la même transaction que l'écriture, quel
// que soit le chemin (upsert, import, API, MCP, réservoir, CLI, Hub) : aucun chemin à oublier. Les domaines connus
// (table de suffixes) sont classés tout de suite ; les autres prennent la classe MX dès que le worker l'a résolue
// (worker.go), via la table veridian_domaine_classe.
//
// Une seule source : la table Go (domain.VeridianDomainesClassesCertains et domain.VeridianAllProviderClasses) est
// écrite en SQL par ce fichier, à la migration. Un test PostgreSQL relit chaque domaine pour prouver l'égalité.
package classement

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// NomTableDomaines : une ligne par domaine vu dans les contacts, classe certaine ou résolue par MX.
const NomTableDomaines = "veridian_domaine_classe"

// domaineSQL extrait le domaine comme veridianDomainFromEmail : après le DERNIER '@', minuscules, sans blancs ni point final.
const domaineSQL = `lower(btrim(rtrim(regexp_replace(%s, '^.*@', ''), '.')))`

func sqlLit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// Schema : instructions de la migration V95 (espace de travail). Expand seulement : tables et index IF NOT EXISTS,
// fonctions et trigger en CREATE OR REPLACE, rattrapage en UPDATE idempotent (SET email = email, pour que le trigger
// fasse seul le travail, sans seconde règle).
func Schema() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS ` + NomTableDomaines + ` (
			domaine   TEXT PRIMARY KEY,
			classe    TEXT,
			essais    INT NOT NULL DEFAULT 0,
			vu_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			resolu_at TIMESTAMPTZ
		)`,
		`CREATE INDEX IF NOT EXISTS idx_veridian_domaine_classe_a_resoudre ON ` + NomTableDomaines + ` (vu_at) WHERE classe IS NULL`,
		`CREATE INDEX IF NOT EXISTS idx_contacts_domaine_classe ON contacts ((` + fmt.Sprintf(domaineSQL, "email") + `))`,
		fonctionDomaineConnu(),
		fonctionClasseCanonique(),
		fonctionTrigger(),
		`CREATE OR REPLACE TRIGGER trg_veridian_classe_contact BEFORE INSERT OR UPDATE OF email, custom_string_5 ON contacts
			FOR EACH ROW EXECUTE FUNCTION veridian_classe_contact()`,
	}
}

// Rattrapage : à exécuter après Schema, une fois. Enregistre les domaines inconnus des contacts sans classe, puis rejoue
// le trigger sur les seuls contacts dont la classe certaine manque ou contredit le domaine. Le MX des autres domaines
// est résolu ensuite par le worker.
func Rattrapage() []string {
	return []string{
		`INSERT INTO ` + NomTableDomaines + ` (domaine)
			SELECT DISTINCT ` + fmt.Sprintf(domaineSQL, "email") + ` FROM contacts
			WHERE COALESCE(btrim(custom_string_5), '') = '' AND veridian_classe_domaine_connu(` + fmt.Sprintf(domaineSQL, "email") + `) IS NULL
			ON CONFLICT ON CONSTRAINT ` + NomTableDomaines + `_pkey DO NOTHING`,
		`UPDATE contacts SET email = email
			WHERE veridian_classe_domaine_connu(` + fmt.Sprintf(domaineSQL, "email") + `) IS NOT NULL
			AND (COALESCE(btrim(custom_string_5), '') = '' OR veridian_classe_canonique(custom_string_5))
			AND lower(btrim(COALESCE(custom_string_5, ''))) IS DISTINCT FROM veridian_classe_domaine_connu(` + fmt.Sprintf(domaineSQL, "email") + `)`,
	}
}

// fonctionDomaineConnu : classe certaine d'un domaine (table Go), NULL sinon. IMMUTABLE : la table ne change qu'avec une
// migration (Schema est rejoué quand la table Go change, et le test de parité le vérifie).
func fonctionDomaineConnu() string {
	certains := domain.VeridianDomainesClassesCertains()
	doms := make([]string, 0, len(certains))
	for d := range certains {
		doms = append(doms, d)
	}
	sort.Strings(doms)
	var b strings.Builder
	b.WriteString("CREATE OR REPLACE FUNCTION veridian_classe_domaine_connu(d TEXT) RETURNS TEXT LANGUAGE SQL IMMUTABLE AS $f$\n\tSELECT CASE d\n")
	for _, d := range doms {
		fmt.Fprintf(&b, "\t\tWHEN %s THEN %s\n", sqlLit(d), sqlLit(certains[d]))
	}
	b.WriteString("\t\tELSE NULL END\n$f$")
	return b.String()
}

// fonctionClasseCanonique : vrai si la valeur est une classe du moteur (tout l'ensemble, freemail_fr compris).
func fonctionClasseCanonique() string {
	classes := domain.VeridianAllProviderClasses()
	lits := make([]string, len(classes))
	for i, c := range classes {
		lits[i] = sqlLit(c)
	}
	return "CREATE OR REPLACE FUNCTION veridian_classe_canonique(t TEXT) RETURNS BOOLEAN LANGUAGE SQL IMMUTABLE AS $f$\n" +
		"\tSELECT lower(btrim(COALESCE(t, ''))) IN (" + strings.Join(lits, ", ") + ")\n$f$"
}

// fonctionTrigger : la règle, une seule fois. Domaine connu → sa classe. Domaine d'entreprise → la classe MX déjà
// résolue, sinon rien (le worker la posera). Une valeur vide reçoit la classe ; une classe canonique qui contredit une
// classe CERTAINE est corrigée (la trace est celle du journal de contact, trigger v19). Une classe MX n'écrase jamais
// une étiquette de l'importeur, et un texte libre (espace qui se sert du champ pour autre chose) n'est jamais touché.
func fonctionTrigger() string {
	dom := fmt.Sprintf(domaineSQL, "NEW.email")
	return `CREATE OR REPLACE FUNCTION veridian_classe_contact() RETURNS TRIGGER LANGUAGE plpgsql AS $f$
DECLARE d TEXT; cls TEXT; certaine BOOLEAN; tag TEXT;
BEGIN
	IF NEW.email IS NULL OR position('@' IN NEW.email) = 0 THEN
		RETURN NEW;
	END IF;
	d := ` + dom + `;
	IF d IS NULL OR d = '' THEN
		RETURN NEW;
	END IF;
	cls := veridian_classe_domaine_connu(d);
	certaine := cls IS NOT NULL;
	IF NOT certaine THEN
		SELECT classe INTO cls FROM ` + NomTableDomaines + ` WHERE domaine = d;
		IF NOT FOUND THEN
			INSERT INTO ` + NomTableDomaines + ` (domaine) VALUES (d) ON CONFLICT ON CONSTRAINT ` + NomTableDomaines + `_pkey DO NOTHING;
		END IF;
		IF cls IS NULL THEN
			RETURN NEW;
		END IF;
	END IF;
	tag := lower(btrim(COALESCE(NEW.custom_string_5, '')));
	IF tag = '' THEN
		NEW.custom_string_5 := cls;
	ELSIF certaine AND tag <> cls AND veridian_classe_canonique(tag) THEN
		NEW.custom_string_5 := cls;
	END IF;
	RETURN NEW;
END
$f$`
}
