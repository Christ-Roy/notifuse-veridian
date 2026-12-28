package adressesmortes

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"github.com/Notifuse/notifuse/internal/veridian/prospect/prospectsql"
)

// Pièges par DOMAINE, déposés par ODH (environ 4 000, contrat du 28/12/2026). Un domaine bloqué l'est avec ses sous-domaines.
//
// Une erreur ici coupe beaucoup de monde d'un coup. Trois gardes rendent donc le domaine « à relire », sans l'appliquer : messagerie grand
// public, suffixe public ou partagé (github.io, blogspot.com…), ou plus de seuilContacts personnes déjà présentes dans nos espaces.

const seuilContacts = 20

// Raisons d'un renvoi « à relire ».
const (
	RaisonIllisible  = "domaine_illisible"
	RaisonMessagerie = "messagerie_grand_public"
	RaisonSuffixe    = "suffixe_public_partage"
	RaisonContacts   = "trop_de_contacts"
)

// ARelire : un domaine rendu à ODH sans être appliqué.
type ARelire struct {
	Domaine  string `json:"domaine"`
	Raison   string `json:"raison"`
	Contacts int    `json:"contacts,omitempty"`
}

// messageries : premier nom des fournisseurs grand public, quel que soit le pays (yahoo.es, hotmail.be…).
var messageries = map[string]bool{"gmail": true, "googlemail": true, "hotmail": true, "outlook": true, "live": true, "msn": true, "yahoo": true,
	"ymail": true, "rocketmail": true, "aol": true, "icloud": true, "gmx": true, "libero": true, "virgilio": true, "yandex": true, "mail": true,
	"zoho": true, "tutanota": true, "tuta": true, "hey": true, "fastmail": true, "skynet": true, "bluewin": true, "telefonica": true}

var webmails = func() map[string]bool {
	m := map[string]bool{}
	for _, d := range prospectsql.WebmailDomains {
		m[d] = true
	}
	return m
}()

// normaliser rend le domaine en minuscules et en punycode, "" s'il est illisible.
func normaliser(domaine string) string {
	d, err := idna.Lookup.ToASCII(strings.TrimSuffix(strings.Trim(domaine, " \t\r\n"), "."))
	if err != nil || !strings.Contains(d, ".") || strings.ContainsAny(d, "@/: ") {
		return ""
	}
	return strings.ToLower(d)
}

// refuser dit pourquoi un domaine ne s'applique jamais tout seul, "" s'il peut l'être.
func refuser(d string) string {
	suffixe, _ := publicsuffix.PublicSuffix(d)
	if d == suffixe {
		return RaisonSuffixe
	}
	propre, err := publicsuffix.EffectiveTLDPlusOne(d)
	if err != nil {
		return RaisonIllisible
	}
	nom, _, _ := strings.Cut(propre, ".")
	if webmails[d] || webmails[propre] || messageries[nom] {
		return RaisonMessagerie
	}
	return ""
}

// domaineDe : le domaine d'une adresse, normalisé.
func domaineDe(adresse string) string {
	i := strings.LastIndex(adresse, "@")
	if i < 0 {
		return ""
	}
	return normaliser(adresse[i+1:])
}

// lignee : le domaine et ses parents d'au moins deux étiquettes (a.b.c.fr → a.b.c.fr, b.c.fr, c.fr).
func lignee(d string) []string {
	var out []string
	for strings.Contains(d, ".") {
		out = append(out, d)
		_, d, _ = strings.Cut(d, ".")
	}
	return out
}

// domainesPieges rend, parmi ces domaines ou leurs parents, ceux qui sont bloqués.
func (s *Store) domainesPieges(ctx context.Context, domaines []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(domaines) == 0 {
		return out, nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT domaine FROM veridian_domaine_piege WHERE domaine = ANY($1) AND NOT retiree`, pq.Array(domaines))
	if err != nil {
		return nil, fmt.Errorf("lire les domaines pièges : %w", err)
	}
	l, err := lire(rows)
	for _, d := range l {
		out[d] = true
	}
	return out, err
}

func dansUn(domaines map[string]bool, adresse string) bool {
	for _, d := range lignee(domaineDe(adresse)) {
		if domaines[d] {
			return true
		}
	}
	return false
}

// Presence compte, dans tous les espaces, les contacts de chaque domaine ET de ses sous-domaines.
type Presence func(ctx context.Context) (map[string]int, error)

// CompterPresents : une base illisible fait échouer le compte entier, on n'applique rien sur un nombre incomplet.
func CompterPresents(ctx context.Context, bases []*sql.DB) (map[string]int, error) {
	out := map[string]int{}
	for _, db := range bases {
		rows, err := db.QueryContext(ctx, `SELECT lower(split_part(email, '@', 2)), count(*) FROM contacts GROUP BY 1`)
		if err != nil {
			return nil, fmt.Errorf("compter les contacts par domaine : %w", err)
		}
		for rows.Next() {
			var d string
			var n int
			if err := rows.Scan(&d, &n); err != nil {
				rows.Close()
				return nil, err
			}
			for _, p := range lignee(d) {
				out[p] += n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Piege : une ligne déposée par ODH.
type Piege struct {
	Genre     string    `json:"genre"` // adresse | domaine
	Empreinte string    `json:"empreinte,omitempty"`
	Domaine   string    `json:"domaine,omitempty"`
	Motif     string    `json:"motif"`
	Constate  time.Time `json:"constate_le"`
	Retiree   bool      `json:"retiree"`
}

// Depot : ce qu'ODH reçoit en retour. Rejouer le même dépôt ne change rien.
type Depot struct {
	Appliquees int64     `json:"appliquees"`
	Retirees   int64     `json:"retirees"`
	Inchangees int64     `json:"inchangees"`
	ARelire    []ARelire `json:"a_relire"`
}

// Deposer applique un lot de pièges en une transaction. Un piège l'emporte sur tout autre motif ; une levée ne touche que des pièges.
func (s *Store) Deposer(ctx context.Context, lignes []Piege, present Presence) (Depot, error) {
	dep := Depot{ARelire: []ARelire{}}
	var emp, empRet, dom, domRet []string
	var empLe, domLe []time.Time
	var candidats []Piege
	vus := map[string]int{} // la dernière ligne d'une même clé l'emporte
	for i := range lignes {
		if lignes[i].Genre == "domaine" {
			d := normaliser(lignes[i].Domaine)
			if d == "" { // rendu tel qu'ODH l'a écrit, pour qu'il le retrouve
				dep.ARelire = append(dep.ARelire, ARelire{Domaine: lignes[i].Domaine, Raison: RaisonIllisible})
			}
			lignes[i].Domaine = d
		}
		vus[lignes[i].Genre+"|"+lignes[i].Empreinte+lignes[i].Domaine] = i
	}
	for i, l := range lignes {
		if l.Genre == "domaine" && l.Domaine == "" {
			continue
		}
		if vus[l.Genre+"|"+l.Empreinte+l.Domaine] != i {
			dep.Inchangees++
			continue
		}
		switch {
		case l.Genre == "adresse" && l.Retiree:
			empRet = append(empRet, l.Empreinte)
		case l.Genre == "adresse":
			emp, empLe = append(emp, l.Empreinte), append(empLe, l.Constate.UTC())
		case l.Retiree:
			domRet = append(domRet, l.Domaine)
		default:
			if r := refuser(l.Domaine); r != "" {
				dep.ARelire = append(dep.ARelire, ARelire{Domaine: l.Domaine, Raison: r})
				continue
			}
			candidats = append(candidats, l)
		}
	}
	if len(candidats) > 0 {
		n, err := present(ctx)
		if err != nil {
			return dep, err
		}
		for _, l := range candidats {
			if n[l.Domaine] > seuilContacts {
				dep.ARelire = append(dep.ARelire, ARelire{Domaine: l.Domaine, Raison: RaisonContacts, Contacts: n[l.Domaine]})
				continue
			}
			dom, domLe = append(dom, l.Domaine), append(domLe, l.Constate.UTC())
		}
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return dep, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []struct {
		compte *int64
		n      int
		sql    string
		args   []any
	}{
		{&dep.Appliquees, len(emp), `INSERT INTO veridian_adresse_morte AS a (empreinte, motif, constate_le, par)
			SELECT e, 'piege', d, 'odh' FROM unnest($1::text[], $2::timestamptz[]) AS t(e, d)
			ON CONFLICT (empreinte) DO UPDATE SET motif = 'piege', constate_le = EXCLUDED.constate_le, par = 'odh', retiree = FALSE, maj_le = clock_timestamp()
			WHERE a.retiree OR a.motif <> 'piege'`, []any{pq.Array(emp), pq.Array(empLe)}},
		{&dep.Retirees, len(empRet), `UPDATE veridian_adresse_morte SET retiree = TRUE, par = 'odh', maj_le = clock_timestamp()
			WHERE empreinte = ANY($1) AND motif = 'piege' AND NOT retiree`, []any{pq.Array(empRet)}},
		{&dep.Appliquees, len(dom), `INSERT INTO veridian_domaine_piege AS a (domaine, constate_le)
			SELECT e, d FROM unnest($1::text[], $2::timestamptz[]) AS t(e, d)
			ON CONFLICT (domaine) DO UPDATE SET constate_le = EXCLUDED.constate_le, retiree = FALSE, maj_le = clock_timestamp() WHERE a.retiree`, []any{pq.Array(dom), pq.Array(domLe)}},
		{&dep.Retirees, len(domRet), `UPDATE veridian_domaine_piege SET retiree = TRUE, maj_le = clock_timestamp() WHERE domaine = ANY($1) AND NOT retiree`, []any{pq.Array(domRet)}},
	} {
		if q.n == 0 {
			continue
		}
		res, err := tx.ExecContext(ctx, q.sql, q.args...)
		if err != nil {
			return dep, fmt.Errorf("déposer les pièges : %w", err)
		}
		touchees, _ := res.RowsAffected()
		*q.compte += touchees
		dep.Inchangees += int64(q.n) - touchees
	}
	return dep, tx.Commit()
}
