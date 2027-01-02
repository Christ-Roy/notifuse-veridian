package sharedmove

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/lib/pq"
)

// Retour d'un espace de la base partagée vers une base dédiée (espace ramener).
//
// Ordre. Chaque étape est écrite dans veridian_espace_retour (base système) ; un passage suivant décide d'après l'état
// ET les bases qui existent (temporaire, canonique, archive).
//
//	gele      gel de l'espace dans la partagée (rien n'est copié encore)
//	copiee    base TEMPORAIRE notifuse_retour_<espace> construite par le chemin normal, restaurée, comparée par clé,
//	          déclencheurs dédiés reconstruits
//	archivee  l'ancienne base canonique renommée en notifuse_archive_<espace>_<AAAAMMJJHHMM> (s'il y en avait une)
//	canonique la base temporaire renommée au nom canonique
//	(bascule) retrait du placement, dans la même transaction que le bail et l'état : seul geste qui fait du retour un
//	          fait. Une ligne de résidu marque les lignes partagées qui restent ; le gel partagé reste.
//
// Règles : une reprise n'est permise que dans le MÊME gel (la ligne de gel porte le jeton de la copie). Gel levé =
// copie périmée : l'état part avec le gel. Une erreur ordinaire lève le gel et efface l'état. Un COMMIT ambigu se
// relit sur le placement : retiré = basculé ; illisible = rien n'est touché.

// PrefixeArchive et PrefixeRetour : noms des bases d'archive et temporaire. Aucun ne commence par notifuse_ws_, le motif
// du ramassage des orphelines et de la sauvegarde.
const (
	PrefixeArchive = "notifuse_archive_"
	PrefixeRetour  = "notifuse_retour_"
)

// RetourStatements : état du retour et résidus, dans la base système.
var RetourStatements = []string{`CREATE TABLE IF NOT EXISTS veridian_espace_retour (
	workspace_id TEXT PRIMARY KEY,
	etape        TEXT NOT NULL CHECK (etape IN ('gele', 'copiee', 'archivee', 'canonique')),
	base_temp    TEXT NOT NULL,
	base_archive TEXT NOT NULL DEFAULT '',
	gel_outil    TEXT NOT NULL,
	lignes       BIGINT NOT NULL DEFAULT 0,
	depuis       TIMESTAMPTZ NOT NULL DEFAULT now()
)`, `CREATE TABLE IF NOT EXISTS veridian_espace_residu (
	workspace_id TEXT PRIMARY KEY,
	lignes       BIGINT NOT NULL DEFAULT 0,
	depuis       TIMESTAMPTZ NOT NULL DEFAULT now()
)`}

var (
	// ErrRetourPasPlace : rien à ramener, l'espace n'est pas dans la base partagée.
	ErrRetourPasPlace = errors.New("espace non placé dans la base partagée : rien à ramener")
	// ErrEspaceBascule : l'espace a été basculé vers sa base dédiée : l'effacement partiel ne touche plus à ses lignes.
	ErrEspaceBascule = errors.New("espace basculé : seul « espace nettoyer » retire ses lignes partagées")
	// ErrResidu : l'espace a été ramené et des lignes partagées restent : nettoyer avant de le remettre dans la partagée.
	ErrResidu = errors.New("espace ramené : des lignes partagées restent, lancer « espace nettoyer » d'abord")
	// ErrPlacementIllisible : le COMMIT de la bascule a échoué et le placement ne se relit pas : code 2, rien n'est touché.
	ErrPlacementIllisible = errors.New("bascule non abouti : placement illisible après un COMMIT en erreur, rien n'a été touché")
)

// seamRetour : points d'arrêt autour du COMMIT de la bascule, pour les essais (« avant_commit », « apres_commit »).
var seamRetour func(phase string) error

// Retour : ce qu'il faut pour ramener un espace.
type Retour struct {
	Ws string
	// Canonique : nom canonique de la base dédiée de l'espace.
	Canonique string
	// Partagee : rôle notifuse_deplace, lit la partagée.
	Partagee *tenantdb.Pool
	// Admin : propriétaire de la partagée (gel, déclencheurs partagés).
	Admin *sql.DB
	// Systeme : base système (bail, placement, état).
	Systeme *sql.DB
	// Cluster : maintenance (créer, renommer, supprimer des bases).
	Cluster *sql.DB
	// Creer : base vide par le chemin normal, ouverte.
	Creer func(ctx context.Context, nom string) (*sql.DB, error)
	// Ecrire ouvre la base neuve avec le rôle de DÉPLACEMENT, seul à pouvoir suspendre les déclencheurs pendant la copie. Le propriétaire de
	// production ne le peut pas (vu en préproduction le 02/01/2027). Nil : Creer rend déjà une connexion qui le peut (essais).
	Ecrire func(ctx context.Context, nom string) (*sql.DB, error)
	// Archive : fichier d'export, 0600, chemin obligatoire.
	Archive string
	Duree   time.Duration
	etape   func(nom string) bool // essais : true = outil mort à cette étape (aucun nettoyage)

	roleEcriture string // essais : le rôle de déplacement du banc (vide : RoleDeplacement)
}

// RoleDeplacement : le compte qui écrit les copies. Ni propriétaire, ni superutilisateur, ni BYPASSRLS ; jamais celui qui sert les clients.
const RoleDeplacement = "notifuse_deplace"

// ResultatRetour : ce que l'outil rend à la fin.
type ResultatRetour struct {
	Etape string
	// Archive : nom de l'ancienne base conservée (vide si l'espace est né dans la partagée).
	Archive string
	// Taille : octets de cette archive.
	Taille  int64
	Verdict Verdict
}

// nomDeSecours : identifiant d'espace utilisable dans un nom de base (comme le chemin normal).
func nomDeSecours(ws string) string { return strings.ReplaceAll(ws, "-", "_") }

// NomRetour : nom de la base temporaire. Erreur si plus de 63 octets (limite PostgreSQL).
func NomRetour(ws string) (string, error) {
	n := PrefixeRetour + nomDeSecours(ws)
	if len(n) > 63 {
		return "", fmt.Errorf("retour : nom de base temporaire trop long (%d octets)", len(n))
	}
	return n, nil
}

// NomArchive : nom de l'ancienne base conservée, horodatée à la minute.
func NomArchive(ws string, t time.Time) (string, error) {
	n := PrefixeArchive + nomDeSecours(ws) + "_" + t.UTC().Format("200601021504")
	if len(n) > 63 {
		return "", fmt.Errorf("retour : nom d'archive trop long (%d octets)", len(n))
	}
	return n, nil
}

type etatRetour struct {
	etape, temp, archive, gelOutil string
}

func lireRetour(ctx context.Context, sys *sql.DB, ws string) (etatRetour, bool, error) {
	var e etatRetour
	err := sys.QueryRowContext(ctx, `SELECT etape, base_temp, base_archive, gel_outil FROM veridian_espace_retour WHERE workspace_id = $1`, ws).
		Scan(&e.etape, &e.temp, &e.archive, &e.gelOutil)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	return e, err == nil, err
}

// nomArchiveLibre : le nom horodaté, ou ce nom suffixé (_2, _3…) si la même minute en a déjà pris un. Jamais d'écrasement.
func nomArchiveLibre(ctx context.Context, cluster *sql.DB, ws string, t time.Time) (string, error) {
	base, err := NomArchive(ws, t)
	if err != nil {
		return "", err
	}
	nom := base
	for k := 2; ; k++ {
		libre, err := existeBase(ctx, cluster, nom)
		if err != nil {
			return "", err
		}
		if !libre {
			return nom, nil
		}
		nom = fmt.Sprintf("%s_%d", base, k)
		if len(nom) > 63 {
			return "", fmt.Errorf("retour : nom d'archive épuisé pour %s", ws)
		}
	}
}

// existeBase : la base nommée existe-t-elle (maintenance).
func existeBase(ctx context.Context, cluster *sql.DB, nom string) (bool, error) {
	var ok bool
	err := cluster.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, nom).Scan(&ok)
	return ok, err
}

// DelaiRenommage : attente maximale d'une base encore utilisée par une session qu'on n'a pas le droit de couper. L'espace est gelé pendant ce
// temps : au-delà, le retour abandonne, l'espace reste servi là où il est. Variable seulement pour que l'essai puisse la raccourcir.
var DelaiRenommage = 30 * time.Second

// droitRefuse : PostgreSQL refuse de couper cette session (42501) : celle d'un superutilisateur, ou un processus du serveur.
func droitRefuse(err error) bool {
	var pe *pq.Error
	return errors.As(err, &pe) && pe.Code == "42501"
}

// renommerBase : coupe les sessions de l'ancien nom (ALTER DATABASE RENAME exige zéro connexion), puis renomme. Réessaie tant que des connexions
// restent ou reviennent, DelaiRenommage au plus. Le gel de la base (un réglage attaché à la base) suit le nom.
//
// Le propriétaire ne peut couper ni le nettoyage automatique de PostgreSQL (il passe chaque minute), ni la sonde de mesure du cluster : l'outil
// abandonnait à la première (02/01/2027). Le nettoyage n'est plus visé (le renommage l'écarte lui-même) ; une session refusée est attendue.
// « usesysid IS NOT NULL » : une session de quelqu'un. Pas backend_type, que PostgreSQL cache pour les sessions des autres : elles seraient sautées.
func renommerBase(ctx context.Context, cluster *sql.DB, de, vers string) error {
	limite := time.Now().Add(DelaiRenommage)
	for {
		if _, err := cluster.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			WHERE datname = $1 AND pid <> pg_backend_pid() AND usesysid IS NOT NULL`, de); err != nil && !droitRefuse(err) {
			return err
		}
		_, err := cluster.ExecContext(ctx, `ALTER DATABASE `+pq.QuoteIdentifier(de)+` RENAME TO `+pq.QuoteIdentifier(vers))
		if err == nil {
			return nil
		}
		if time.Now().After(limite) {
			return fmt.Errorf("renommage de %s abandonné après %s : %w", de, DelaiRenommage, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// tenirBail : prolonge le bail pendant le retour. Perdu = annule le travail (ctx) et lève le drapeau.
func tenirBail(ctx context.Context, sys *sql.DB, ws, outil string, duree time.Duration, annuler context.CancelFunc) *atomic.Bool {
	perdu := &atomic.Bool{}
	go func() {
		t := time.NewTicker(duree / 3)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				ok, err := renouvelerBail(ctx, sys, ws, outil, duree)
				if err != nil || !ok {
					perdu.Store(true)
					annuler()
					return
				}
			}
		}
	}()
	return perdu
}

// gelDuRetour : le gel partagé de l'espace porte-t-il le jeton donné (même gel que la copie).
func gelDuRetour(ctx context.Context, admin *sql.DB, ws, jeton string) (bool, error) {
	var n int
	err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+sharedschema.GelTable+` WHERE workspace_id = $1 AND outil = $2`, ws, jeton).Scan(&n)
	})
	return n > 0, err
}

// Ramener rend l'espace à sa base dédiée. Relançable : chaque appel reprend au point enregistré, dans le même gel.
func Ramener(ctx context.Context, r Retour) (res ResultatRetour, err error) {
	if r.Ws == "" || r.Canonique == "" || r.Partagee == nil || r.Admin == nil || r.Systeme == nil || r.Cluster == nil ||
		r.Creer == nil || r.Archive == "" {
		return res, errors.New("retour : paramètres requis manquants")
	}
	temp, err := NomRetour(r.Ws)
	if err != nil {
		return res, err
	}
	var placee int64
	if err := r.Systeme.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, r.Ws).Scan(&placee); err != nil {
		return res, fmt.Errorf("placement : %w", err)
	}
	if placee == 0 {
		return res, ErrRetourPasPlace
	}
	duree := r.Duree
	if duree == 0 {
		duree = DureeBail
	}
	outil, err := jeton()
	if err != nil {
		return res, err
	}
	if err := poserBail(ctx, r.Systeme, r.Ws, r.Canonique, outil, duree); err != nil {
		return res, err
	}
	bg := context.Background()
	work, annuler := context.WithCancel(ctx)
	defer annuler()
	perdu := tenirBail(work, r.Systeme, r.Ws, outil, duree, annuler)

	mort, basculee, garderTout := false, false, false
	var gelTok string // jeton du gel que cette passe tient (le sien, ou celui de la copie reprise)
	arret := func(nom string) bool {
		if r.etape != nil && r.etape(nom) {
			mort = true
			return true
		}
		return false
	}
	defer func() {
		if mort {
			return // outil mort : rien ne se nettoie ; le bail échu et LeverGelsPartagesEchus reprennent
		}
		switch {
		case basculee:
			// Fait : le gel partagé reste, l'espace est dédié désormais.
		case garderTout:
			// Placement illisible : on ne touche à rien.
		case err != nil && errors.Is(err, ErrBailPerdu):
			// Bail perdu : un autre tient peut-être le gel. On ne lève rien ; LeverGelsPartagesEchus reprend.
		case err != nil && gelTok != "":
			// Erreur ordinaire, à n'importe quelle étape : gel levé puis état effacé. Le gel levé est celui de CETTE copie.
			if mien, gerr := gelDuRetour(bg, r.Admin, r.Ws, gelTok); gerr != nil {
				err = errors.Join(err, gerr)
			} else if mien {
				if lerr := leverGelEtEtat(bg, r.Admin, r.Systeme, r.Ws); lerr != nil {
					err = errors.Join(err, lerr)
				}
			} else if _, derr := r.Systeme.ExecContext(bg, `DELETE FROM veridian_espace_retour WHERE workspace_id = $1 AND gel_outil = $2`, r.Ws, gelTok); derr != nil {
				err = errors.Join(err, derr)
			}
		}
		if !basculee {
			_ = supprimerBail(bg, r.Systeme, r.Ws, outil)
		}
	}()

	e, ok, err := lireRetour(work, r.Systeme, r.Ws)
	if err != nil {
		return res, err
	}
	if ok {
		// Reprise seulement dans le même gel. Sinon la copie est périmée : on recommence.
		gel, gerr := gelDuRetour(work, r.Admin, r.Ws, e.gelOutil)
		if gerr != nil {
			return res, gerr
		}
		if !gel {
			if err = leverGelEtEtat(work, r.Admin, r.Systeme, r.Ws); err != nil {
				return res, err
			}
			ok = false
		} else {
			gelTok = e.gelOutil
		}
	}
	if !ok {
		// Un gel orphelin (outil mort avant sa ligne d'état) se retire : le bail est à nous.
		var gele bool
		if err = avecProprietaire(work, r.Admin, nil, func(tx *sql.Tx) error {
			return tx.QueryRowContext(work, `SELECT EXISTS (SELECT 1 FROM `+sharedschema.GelTable+` WHERE workspace_id = $1)`, r.Ws).Scan(&gele)
		}); err != nil {
			return res, err
		}
		if gele {
			if err = LeverGelShared(work, r.Admin, r.Ws); err != nil {
				return res, err
			}
		}
		if err = PoserGelShared(work, r.Admin, r.Ws, outil); err != nil {
			return res, fmt.Errorf("gel : %w", err)
		}
		if _, err = r.Systeme.ExecContext(work, `INSERT INTO veridian_espace_retour (workspace_id, etape, base_temp, gel_outil)
			VALUES ($1, 'gele', $2, $3)`, r.Ws, temp, outil); err != nil {
			return res, err
		}
		e = etatRetour{etape: "gele", temp: temp, gelOutil: outil}
		gelTok = outil
	}
	if arret("apres_gel") {
		return res, errors.New("retour arrêté après le gel (essai)")
	}

	for e.etape != "canonique" {
		switch e.etape {
		case "gele":
			var copiees int64
			copiees, err = copier(work, r, e.temp)
			if err != nil {
				return res, err
			}
			e.etape = "copiee"
			if err = setCopie(work, r.Systeme, r.Ws, copiees); err != nil {
				return res, err
			}
			if arret("apres_copie") {
				return res, errors.New("retour arrêté après la copie (essai)")
			}
		case "copiee":
			if err = archiver(work, r, &e); err != nil {
				return res, err
			}
			e.etape = "archivee"
			if err = setEtape(work, r.Systeme, r.Ws, e.etape); err != nil {
				return res, err
			}
			if arret("apres_archivage") {
				return res, errors.New("retour arrêté après l'archivage (essai)")
			}
		case "archivee":
			if err = canoniser(work, r, e); err != nil {
				return res, err
			}
			e.etape = "canonique"
			if err = setEtape(work, r.Systeme, r.Ws, e.etape); err != nil {
				return res, err
			}
			if arret("apres_canonique") {
				return res, errors.New("retour arrêté après le renommage canonique (essai)")
			}
		default:
			return res, fmt.Errorf("retour : état inconnu %q", e.etape)
		}
	}
	res.Etape = e.etape
	res.Archive = e.archive

	if arret("avant_bascule") {
		return res, errors.New("retour arrêté avant la bascule (essai)")
	}
	if perdu.Load() {
		return res, ErrBailPerdu
	}
	bascule, berr := basculerRetour(bg, r.Systeme, r.Ws, outil)
	switch {
	case bascule:
		basculee = true
		if e.archive != "" {
			if err = r.Cluster.QueryRowContext(bg, `SELECT pg_database_size($1)`, e.archive).Scan(&res.Taille); err != nil {
				return res, fmt.Errorf("taille de l'archive : %w", err)
			}
		}
		return res, nil
	case errors.Is(berr, ErrPlacementIllisible):
		garderTout = true
		return res, berr
	default:
		return res, berr
	}
}

// setCopie : l'étape « copiee » et le nombre de lignes copiées, écrits ensemble.
func setCopie(ctx context.Context, sys *sql.DB, ws string, lignes int64) error {
	_, err := sys.ExecContext(ctx, `UPDATE veridian_espace_retour SET etape = 'copiee', lignes = $2 WHERE workspace_id = $1`, ws, lignes)
	return err
}

// setEtape : écrit l'étape dans la base système. Sans cette écriture, un passage suivant ne voit pas l'avancée.
func setEtape(ctx context.Context, sys *sql.DB, ws, etape string) error {
	_, err := sys.ExecContext(ctx, `UPDATE veridian_espace_retour SET etape = $2 WHERE workspace_id = $1`, ws, etape)
	return err
}

// leverGelEtEtat : lève le gel partagé de l'espace puis efface son état. Dans cet ordre : un état sans gel est
// supprimé par le passage suivant, un gel sans état est levé par LeverGelsPartagesEchus.
func leverGelEtEtat(ctx context.Context, admin, sys *sql.DB, ws string) error {
	if err := LeverGelShared(ctx, admin, ws); err != nil {
		return err
	}
	_, err := sys.ExecContext(ctx, `DELETE FROM veridian_espace_retour WHERE workspace_id = $1`, ws)
	return err
}

// copier : construit la base temporaire, restaure l'export de la partagée, compare par clé, pose les déclencheurs dédiés.
func copier(ctx context.Context, r Retour, temp string) (int64, error) {
	if _, err := r.Cluster.ExecContext(ctx, `DROP DATABASE IF EXISTS `+pq.QuoteIdentifier(temp)+` WITH (FORCE)`); err != nil {
		return 0, fmt.Errorf("base temporaire précédente : %w", err)
	}
	dst, err := r.Creer(ctx, temp)
	if err != nil {
		return 0, fmt.Errorf("création de la base temporaire : %w", err)
	}
	defer func() { _ = dst.Close() }()
	lignes, err := verifierCopie(ctx, r, dst)
	if err != nil {
		return 0, err
	}
	if err := avecEspace(ctx, r.Admin, r.Ws, nil, func(tx *sql.Tx) error {
		_, e := poserDeclencheurs(ctx, dst, tx, r.Ws)
		return e
	}); err != nil {
		return 0, fmt.Errorf("déclencheurs : %w", err)
	}
	// La marque se pose en dernier, sur la base comparée clé par clé : elle suit la base au renommage, et une base refaite ne la porte pas.
	if _, err := r.Cluster.ExecContext(ctx, `COMMENT ON DATABASE `+pq.QuoteIdentifier(temp)+` IS `+pq.QuoteLiteral(marqueRetour(r.Ws, lignes))); err != nil {
		return 0, fmt.Errorf("marque de la copie vérifiée : %w", err)
	}
	return lignes, nil
}

// marqueRetour : ce que porte la base d'un espace ramené, et que le nettoyage exige.
func marqueRetour(ws string, lignes int64) string {
	return fmt.Sprintf("retour verifie %s %d", ws, lignes)
}

// verifierCopie : export de la partagée, restauration dans dst, clés étrangères, comparaison par clé. Une seule connexion
// partagée à la fois, détenue le temps de l'export et de la comparaison.
func verifierCopie(ctx context.Context, r Retour, dst *sql.DB) (int64, error) {
	// Le propriétaire exporte et compare la partagée, chaque lecture d'espace dans la transaction de l'espace.
	prop := r.Admin
	var version int64
	if err := avecProprietaire(ctx, prop, nil, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&version)
	}); err != nil {
		return 0, fmt.Errorf("version : %w", err)
	}
	f, err := OuvrirArchive(r.Archive)
	if err != nil {
		return 0, err
	}
	man, err := ExporterVersion(ctx, prop, r.Ws, SourcePartagee, f, version)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(r.Archive)
		return 0, fmt.Errorf("export : %w", err)
	}
	in, err := os.Open(r.Archive)
	if err != nil {
		return 0, err
	}
	rerr := ecrireDansLaNeuve(ctx, r, dst, func(ecriture *sql.DB) error {
		_, e := Restaurer(ctx, dst, r.Ws, in, Options{Version: version, Dediee: true, Ecriture: ecriture})
		return e
	})
	_ = in.Close()
	if rerr != nil {
		return 0, fmt.Errorf("restauration : %w", rerr)
	}
	if _, total, err := Orphelins(ctx, dst, r.Ws); err != nil || total > 0 {
		return 0, fmt.Errorf("clés étrangères après restauration : %d orphelin(s) %v", total, err)
	}
	// La visibilité d'abord : le propriétaire et la porte voient le même nombre de lignes, et l'export n'est pas vide.
	if err := verifierVisibilite(ctx, prop, r.Partagee, r.Ws, man.Lignes); err != nil {
		return 0, err
	}
	var rep Rapport
	if err := avecEspace(ctx, prop, r.Ws, nil, func(tx *sql.Tx) error {
		var e error
		rep, e = Comparer(ctx, tx, r.Ws, dst, r.Ws)
		return e
	}); err != nil {
		return 0, fmt.Errorf("comparaison : %w", err)
	}
	if rep.Verdict != Identique {
		return 0, fmt.Errorf("comparaison %s", rep.Verdict)
	}
	return man.Lignes, nil
}

// ecrireDansLaNeuve ouvre au rôle de déplacement la seule base temporaire du retour, le temps de f, puis lui retire tout. Les droits sont posés par
// le propriétaire de cette base. Jamais une autre base : le nom réel de la connexion est relu avant le premier GRANT.
func ecrireDansLaNeuve(ctx context.Context, r Retour, dst *sql.DB, f func(ecriture *sql.DB) error) (err error) {
	if r.Ecrire == nil {
		return f(nil)
	}
	temp, err := NomRetour(r.Ws)
	if err != nil {
		return err
	}
	if nom, err := nomBase(ctx, dst); err != nil || nom != temp {
		return fmt.Errorf("droits refusés sur la base %q, attendu %q (%v)", nom, temp, err)
	}
	ecriture, err := r.Ecrire(ctx, temp)
	if err != nil {
		return err
	}
	defer func() { _ = ecriture.Close() }()
	role := pq.QuoteIdentifier(RoleDeplacement)
	if r.roleEcriture != "" {
		role = pq.QuoteIdentifier(r.roleEcriture)
	}
	base := pq.QuoteIdentifier(temp)
	defer func() {
		// La base livrée ne garde aucun droit pour ce rôle, échec compris.
		propre := context.WithoutCancel(ctx)
		for _, q := range []string{`REVOKE ALL ON ALL TABLES IN SCHEMA public FROM `, `REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM `, `REVOKE ALL ON SCHEMA public FROM `,
			`REVOKE ALL ON DATABASE ` + base + ` FROM `} {
			if _, e := dst.ExecContext(propre, q+role); e != nil {
				err = errors.Join(err, fmt.Errorf("retrait des droits de copie : %w", e))
			}
		}
	}()
	for _, q := range []string{`GRANT CONNECT ON DATABASE ` + base + ` TO `, `GRANT USAGE ON SCHEMA public TO `, `GRANT SELECT, INSERT ON ALL TABLES IN SCHEMA public TO `,
		`GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO `} {
		if _, e := dst.ExecContext(ctx, q+role); e != nil {
			return fmt.Errorf("droits de copie : %w", e)
		}
	}
	return f(ecriture)
}

// archiver : décide d'après les bases. Canonique absente : rien (déjà archivée, ou espace né dans la partagée).
// Canonique présente : son nom d'archive est écrit AVANT le renommage, puis le renommage a lieu vers ce nom. Une reprise
// après une coupure entre les deux retrouve le nom écrit et renomme vers lui.
func archiver(ctx context.Context, r Retour, e *etatRetour) error {
	existe, err := existeBase(ctx, r.Cluster, r.Canonique)
	if err != nil || !existe {
		return err
	}
	if e.archive == "" {
		arch, err := nomArchiveLibre(ctx, r.Cluster, r.Ws, time.Now())
		if err != nil {
			return err
		}
		if _, err := r.Systeme.ExecContext(ctx, `UPDATE veridian_espace_retour SET base_archive = $2 WHERE workspace_id = $1`, r.Ws, arch); err != nil {
			return err
		}
		e.archive = arch
	}
	return renommerBase(ctx, r.Cluster, r.Canonique, e.archive)
}

// canoniser : la base temporaire prend le nom canonique. Décide d'après les bases : si la temporaire n'existe plus, et
// que la canonique existe après un archivage, le renommage a déjà eu lieu (coupure avant la mise à jour de l'état).
func canoniser(ctx context.Context, r Retour, e etatRetour) error {
	canon, err := existeBase(ctx, r.Cluster, r.Canonique)
	if err != nil {
		return err
	}
	temp, err := existeBase(ctx, r.Cluster, e.temp)
	if err != nil {
		return err
	}
	switch {
	case !temp && canon && e.archive != "":
		return nil // renommage déjà fait
	case !temp:
		return fmt.Errorf("ni base temporaire %s ni canonique : état incohérent", e.temp)
	case canon:
		return fmt.Errorf("base canonique %s présente à côté de la temporaire : archivage incomplet", r.Canonique)
	}
	if err := renommerBase(ctx, r.Cluster, e.temp, r.Canonique); err != nil {
		return err
	}
	var ouverte bool
	if err := r.Cluster.QueryRowContext(ctx, `SELECT has_database_privilege('public', $1, 'CONNECT')`, r.Canonique).Scan(&ouverte); err != nil {
		return err
	}
	if ouverte {
		return fmt.Errorf("base %s ouverte à PUBLIC après renommage", r.Canonique)
	}
	var reglages int
	if err := r.Cluster.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_db_role_setting s JOIN pg_database d ON d.oid = s.setdatabase WHERE d.datname = $1`, r.Canonique).Scan(&reglages); err != nil {
		return err
	}
	if reglages != 0 {
		return fmt.Errorf("base %s porte un réglage hérité (gel ?) : refus", r.Canonique)
	}
	return nil
}

// placementLu : lit le placement (ok = lisible).
func placementLu(ctx context.Context, sys *sql.DB, ws string) (posee, ok bool) {
	var n int
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&n); err != nil {
		return false, false
	}
	return n > 0, true
}

// basculerRetour : retrait du placement sous le verrou du bail, dans une transaction avec le bail, l'état et le résidu.
// COMMIT en erreur : le placement se relit. Retiré = basculé (nil). Présent = non basculé (erreur ordinaire). Illisible =
// ErrPlacementIllisible, rien n'est touché.
func basculerRetour(ctx context.Context, sys *sql.DB, ws, outil string) (bool, error) {
	tx, err := sys.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var valide bool
	err = tx.QueryRowContext(ctx, `SELECT echeance > now() FROM veridian_espace_bail WHERE workspace_id = $1 AND outil = $2 FOR UPDATE`, ws, outil).Scan(&valide)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !valide) {
		return false, ErrBailPerdu
	}
	if err != nil {
		return false, err
	}
	for _, s := range []string{
		`INSERT INTO veridian_espace_residu (workspace_id, lignes) SELECT workspace_id, lignes FROM veridian_espace_retour
			WHERE workspace_id = $1 ON CONFLICT (workspace_id) DO NOTHING`,
		`DELETE FROM veridian_espace_partage WHERE workspace_id = $1`,
		`DELETE FROM veridian_espace_bail WHERE workspace_id = $1`,
		`DELETE FROM veridian_espace_retour WHERE workspace_id = $1`,
	} {
		if _, err := tx.ExecContext(ctx, s, ws); err != nil {
			return false, fmt.Errorf("bascule : %w", err)
		}
	}
	if seamRetour != nil {
		if err := seamRetour("avant_commit"); err != nil {
			return false, err
		}
	}
	cerr := tx.Commit()
	if seamRetour != nil {
		if serr := seamRetour("apres_commit"); serr != nil && cerr == nil {
			cerr = serr
		}
	}
	if cerr == nil {
		return true, nil
	}
	posee, ok := placementLu(ctx, sys, ws)
	switch {
	case !ok:
		return false, fmt.Errorf("%w (%v)", ErrPlacementIllisible, cerr)
	case !posee:
		return true, nil // le COMMIT est passé malgré l'erreur
	default:
		return false, fmt.Errorf("bascule : COMMIT en erreur, placement toujours là : %w", cerr)
	}
}

// LeverGelsPartagesEchus : un gel partagé dont le bail est échu (ou absent) et dont l'espace est encore partagé est levé,
// TOUJOURS ; son état part avec lui (copie périmée). Un espace basculé garde son gel. À appeler par la maintenance.
func LeverGelsPartagesEchus(ctx context.Context, sys, admin *sql.DB) error {
	_, err := LeverGelsPartagesEchusLeves(ctx, sys, admin)
	return err
}

// LeverGelsPartagesEchusLeves : comme LeverGelsPartagesEchus, et rend les espaces dont le gel a été levé (pour le journal).
func LeverGelsPartagesEchusLeves(ctx context.Context, sys, admin *sql.DB) ([]string, error) {
	var leves []string
	// Pas de partagée configurée, ou pas encore de table de gel : aucun gel partagé n'existe, rien à lever.
	if admin == nil {
		return nil, nil
	}
	var present bool
	if err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT to_regclass('`+sharedschema.GelTable+`') IS NOT NULL`).Scan(&present)
	}); err != nil {
		return nil, err
	}
	if !present {
		return nil, nil
	}
	var ws []string
	if err := avecProprietaire(ctx, admin, nil, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT workspace_id FROM `+sharedschema.GelTable)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var w string
			if err := rows.Scan(&w); err != nil {
				return err
			}
			ws = append(ws, w)
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	for _, w := range ws {
		var bailValide, posee bool
		if err := sys.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM veridian_espace_bail WHERE workspace_id = $1 AND echeance > now())`, w).Scan(&bailValide); err != nil {
			return leves, err
		}
		if bailValide {
			continue
		}
		if err := sys.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM veridian_espace_partage WHERE workspace_id = $1)`, w).Scan(&posee); err != nil {
			return leves, err
		}
		if !posee {
			continue // basculé : le gel reste
		}
		if err := leverGelEtEtat(ctx, admin, sys, w); err != nil {
			return leves, fmt.Errorf("levée du gel de %s : %w", w, err)
		}
		leves = append(leves, w)
		_, _ = sys.ExecContext(ctx, `DELETE FROM veridian_espace_bail WHERE workspace_id = $1 AND echeance <= now()`, w)
	}
	return leves, nil
}

// NettoyerResidu retire les lignes partagées d'un espace ramené. Refuse si l'espace est placé, si un bail le tient, ou si
// un retour est en cours. Le gel part d'abord (il bloquerait la suppression), puis les lignes, puis le résidu.
func NettoyerResidu(ctx context.Context, sys, admin *sql.DB, ws string, nouvelle *sql.DB) error {
	var residu int
	var lignes int64
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(lignes), 0) FROM veridian_espace_residu WHERE workspace_id = $1`, ws).Scan(&residu, &lignes); err != nil {
		return err
	}
	if residu == 0 {
		return nil
	}
	var placee int
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&placee); err != nil {
		return err
	}
	if placee > 0 {
		return errors.New("nettoyage refusé : l'espace est placé dans la base partagée")
	}
	var bail, retour int
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_bail WHERE workspace_id = $1 AND echeance > now()`, ws).Scan(&bail); err != nil {
		return err
	}
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_retour WHERE workspace_id = $1`, ws).Scan(&retour); err != nil {
		return err
	}
	if bail > 0 || retour > 0 {
		return errors.New("nettoyage refusé : un déplacement ou un retour tient cet espace")
	}
	// La nouvelle copie doit répondre, ne pas être vide, et être CELLE qui a été comparée clé par clé avant la bascule (sa marque). Pas un nombre de
	// lignes : l'espace vit depuis, une file se vide, un contact se supprime (02/01/2027 : 400 lignes de calcul de segments bloquaient le nettoyage).
	if nouvelle == nil {
		return errors.New("nettoyage refusé : la nouvelle copie n'est pas donnée")
	}
	if err := nouvelle.PingContext(ctx); err != nil {
		return fmt.Errorf("nettoyage refusé : la nouvelle copie ne répond pas : %w", err)
	}
	total, err := comptesToutes(ctx, nouvelle)
	if err != nil {
		return fmt.Errorf("nettoyage refusé : la nouvelle copie ne se lit pas : %w", err)
	}
	if total == 0 {
		return errors.New("nettoyage refusé : la nouvelle copie est vide")
	}
	var marque string
	if err := nouvelle.QueryRowContext(ctx, `SELECT COALESCE(shobj_description(oid, 'pg_database'), '') FROM pg_database WHERE datname = current_database()`).Scan(&marque); err != nil {
		return fmt.Errorf("nettoyage refusé : marque de la nouvelle copie illisible : %w", err)
	}
	if marque != marqueRetour(ws, lignes) {
		return errors.New("nettoyage refusé : cette base n'est pas la copie vérifiée au retour (marque absente ou d'un autre retour)")
	}
	if err := LeverGelShared(ctx, admin, ws); err != nil {
		return err
	}
	if err := avecEspace(ctx, admin, ws, nil, func(tx *sql.Tx) error {
		if _, err := sharedschema.Delete(ctx, tx, ws); err != nil {
			return fmt.Errorf("suppression des lignes partagées : %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	_, err = sys.ExecContext(ctx, `DELETE FROM veridian_espace_residu WHERE workspace_id = $1`, ws)
	return err
}

// comptesToutes : le nombre total de lignes de la base dédiée (elle ne porte qu'un espace), toutes tables non exclues.
func comptesToutes(ctx context.Context, q Querier) (int64, error) {
	tables, err := Catalogue(ctx, q)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, t := range tables {
		if Excluded(t.Name) {
			continue
		}
		var n int64
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteTable(t.Name)).Scan(&n); err != nil {
			return 0, fmt.Errorf("%s : %w", t.Name, err)
		}
		total += n
	}
	return total, nil
}

// verifierPasResidu : l'aller est refusé tant que le résidu d'un retour est là.
func verifierPasResidu(ctx context.Context, sys *sql.DB, ws string) error {
	var n int
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_residu WHERE workspace_id = $1`, ws).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("%w (%s)", ErrResidu, ws)
	}
	return nil
}
