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
)

// Retour d'un espace de la base partagée vers une base dédiée (espace ramener).
//
// Ordre, chaque étape persistée dans veridian_espace_retour (base système) pour qu'un outil tué reprenne où il était :
//
//	gele      gel de l'espace dans la partagée (rien n'est copié encore)
//	copiee    base TEMPORAIRE notifuse_retour_<espace> construite par le chemin normal, restaurée, comparée par clé,
//	          déclencheurs dédiés reconstruits
//	archivee  l'ancienne base canonique renommée en notifuse_archive_<espace>_<AAAAMMJJHHMM> (s'il y en avait une)
//	canonique la base temporaire renommée au nom canonique
//	(bascule) retrait du placement : seul geste qui fait du retour un fait. Le gel partagé reste (espace dédié désormais).
//
// Tant que la bascule n'a pas eu lieu, le placement dit « partagé » et personne n'ouvre la base canonique.

// PrefixeArchive et PrefixeRetour : noms des bases d'archive et temporaire. Aucun ne commence par notifuse_ws_, le motif
// du ramassage des orphelines et de la sauvegarde.
const (
	PrefixeArchive = "notifuse_archive_"
	PrefixeRetour  = "notifuse_retour_"
)

// RetourStatements : table d'état du retour, dans la base système.
var RetourStatements = []string{`CREATE TABLE IF NOT EXISTS veridian_espace_retour (
	workspace_id TEXT PRIMARY KEY,
	etape        TEXT NOT NULL CHECK (etape IN ('gele', 'copiee', 'archivee', 'canonique')),
	base_temp    TEXT NOT NULL,
	base_archive TEXT NOT NULL DEFAULT '',
	depuis       TIMESTAMPTZ NOT NULL DEFAULT now()
)`}

// ErrRetourPasPlace : rien à ramener, l'espace n'est pas dans la base partagée.
var ErrRetourPasPlace = errors.New("espace non placé dans la base partagée : rien à ramener")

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
	// Archive : fichier d'export, 0600, chemin obligatoire.
	Archive string
	Duree   time.Duration
	etape   func(nom string) bool // essais : true = outil mort à cette étape (aucun nettoyage)
}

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
	etape, temp, archive string
}

func lireRetour(ctx context.Context, sys *sql.DB, ws string) (etatRetour, bool, error) {
	var e etatRetour
	err := sys.QueryRowContext(ctx, `SELECT etape, base_temp, base_archive FROM veridian_espace_retour WHERE workspace_id = $1`, ws).
		Scan(&e.etape, &e.temp, &e.archive)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	return e, err == nil, err
}

// existeBase : la base nommée existe-t-elle (maintenance).
func existeBase(ctx context.Context, cluster *sql.DB, nom string) (bool, error) {
	var ok bool
	err := cluster.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, nom).Scan(&ok)
	return ok, err
}

// renommerBase : coupe les sessions de l'ancien nom (ALTER DATABASE RENAME exige zéro connexion), puis renomme.
// Réessaie tant que des connexions reviennent. Le gel de la base (un réglage attaché à la base) suit le nom.
func renommerBase(ctx context.Context, cluster *sql.DB, de, vers string) error {
	var err error
	for i := 0; i < 20; i++ {
		if _, terr := cluster.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			WHERE datname = $1 AND pid <> pg_backend_pid()`, de); terr != nil {
			return terr
		}
		_, err = cluster.ExecContext(ctx, `ALTER DATABASE `+quoteTable(de)+` RENAME TO `+quoteTable(vers))
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("renommage de %s : %w", de, err)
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

// Ramener rend l'espace à sa base dédiée. Relançable : chaque appel reprend à l'état enregistré.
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

	mort, basculee := false, false
	arret := func(nom string) bool {
		if r.etape != nil && r.etape(nom) {
			mort = true
			return true
		}
		return false
	}
	defer func() {
		if mort {
			return // outil mort : rien ne se nettoie, l'état enregistré et le gel reprennent au passage suivant
		}
		if err != nil && !basculee {
			// Rien copié encore : le gel se lève (l'espace reste partagé, donc ouvert). Une copie faite garde son gel.
			if e, ok, _ := lireRetour(bg, r.Systeme, r.Ws); !ok || e.etape == "gele" {
				if lerr := LeverGelShared(bg, r.Admin, r.Ws); lerr != nil {
					err = errors.Join(err, lerr)
				} else if ok {
					if _, derr := r.Systeme.ExecContext(bg, `DELETE FROM veridian_espace_retour WHERE workspace_id = $1`, r.Ws); derr != nil {
						err = errors.Join(err, derr)
					}
				}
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
	if !ok {
		// Un gel orphelin (outil mort avant sa ligne d'état) se retire : le bail est à nous.
		var gele bool
		if err = r.Admin.QueryRowContext(work, `SELECT EXISTS (SELECT 1 FROM `+sharedschema.GelTable+` WHERE workspace_id = $1)`, r.Ws).Scan(&gele); err != nil {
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
		if _, err = r.Systeme.ExecContext(work, `INSERT INTO veridian_espace_retour (workspace_id, etape, base_temp) VALUES ($1, 'gele', $2)`, r.Ws, temp); err != nil {
			return res, err
		}
		e = etatRetour{etape: "gele", temp: temp}
	}
	if arret("apres_gel") {
		return res, errors.New("retour arrêté après le gel (essai)")
	}

	for e.etape != "canonique" {
		switch e.etape {
		case "gele":
			if err = copier(work, r, e.temp); err != nil {
				return res, err
			}
			if _, err = r.Systeme.ExecContext(work, `UPDATE veridian_espace_retour SET etape = 'copiee' WHERE workspace_id = $1`, r.Ws); err != nil {
				return res, err
			}
			e.etape = "copiee"
			if arret("apres_copie") {
				return res, errors.New("retour arrêté après la copie (essai)")
			}
		case "copiee":
			if err = archiver(work, r, &e); err != nil {
				return res, err
			}
			e.etape = "archivee"
			if arret("apres_archivage") {
				return res, errors.New("retour arrêté après l'archivage (essai)")
			}
		case "archivee":
			if err = canoniser(work, r, e); err != nil {
				return res, err
			}
			if _, err = r.Systeme.ExecContext(work, `UPDATE veridian_espace_retour SET etape = 'canonique' WHERE workspace_id = $1`, r.Ws); err != nil {
				return res, err
			}
			e.etape = "canonique"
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
	if err = basculerRetour(bg, r.Systeme, r.Ws, outil); err != nil {
		return res, err
	}
	basculee = true
	if e.archive != "" {
		if err = r.Cluster.QueryRowContext(bg, `SELECT pg_database_size($1)`, e.archive).Scan(&res.Taille); err != nil {
			return res, fmt.Errorf("taille de l'archive : %w", err)
		}
	}
	return res, nil
}

// copier : construit la base temporaire, restaure l'export de la partagée, compare par clé, pose les déclencheurs dédiés.
func copier(ctx context.Context, r Retour, temp string) error {
	if _, err := r.Cluster.ExecContext(ctx, `DROP DATABASE IF EXISTS `+quoteTable(temp)+` WITH (FORCE)`); err != nil {
		return fmt.Errorf("base temporaire précédente : %w", err)
	}
	dst, err := r.Creer(ctx, temp)
	if err != nil {
		return fmt.Errorf("création de la base temporaire : %w", err)
	}
	defer func() { _ = dst.Close() }()
	if err := verifierCopie(ctx, r, dst); err != nil {
		return err
	}
	if _, err := poserDeclencheurs(ctx, dst, r.Admin, r.Ws); err != nil {
		return fmt.Errorf("déclencheurs : %w", err)
	}
	return nil
}

// verifierCopie : export de la partagée, restauration dans dst, clés étrangères, comparaison par clé. Une seule connexion
// partagée à la fois, détenue le temps de l'export et de la comparaison.
func verifierCopie(ctx context.Context, r Retour, dst *sql.DB) error {
	db, err := r.Partagee.Workspace(r.Ws)
	if err != nil {
		return err
	}
	f, err := OuvrirArchive(r.Archive)
	if err != nil {
		return err
	}
	_, err = Exporter(ctx, db, r.Ws, SourcePartagee, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(r.Archive)
		return fmt.Errorf("export : %w", err)
	}
	var version int64
	if err := r.Admin.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&version); err != nil {
		return fmt.Errorf("version : %w", err)
	}
	in, err := os.Open(r.Archive)
	if err != nil {
		return err
	}
	_, rerr := Restaurer(ctx, dst, r.Ws, in, Options{Version: version})
	_ = in.Close()
	if rerr != nil {
		return fmt.Errorf("restauration : %w", rerr)
	}
	if _, total, err := Orphelins(ctx, dst, r.Ws); err != nil || total > 0 {
		return fmt.Errorf("clés étrangères après restauration : %d orphelin(s) %v", total, err)
	}
	rep, err := Comparer(ctx, db, r.Ws, dst, r.Ws)
	if err != nil || rep.Verdict != Identique {
		return fmt.Errorf("comparaison %s : %v", rep.Verdict, err)
	}
	return nil
}

// archiver : l'ancienne base canonique (s'il y en a une) part en archive. Son nom est écrit AVANT le renommage, pour
// qu'un passage suivant sache qu'il est censé exister.
func archiver(ctx context.Context, r Retour, e *etatRetour) error {
	if e.archive != "" {
		return nil // déjà fait par un passage précédent
	}
	existe, err := existeBase(ctx, r.Cluster, r.Canonique)
	if err != nil || !existe {
		return err
	}
	arch, err := NomArchive(r.Ws, time.Now())
	if err != nil {
		return err
	}
	if _, err := r.Systeme.ExecContext(ctx, `UPDATE veridian_espace_retour SET base_archive = $2 WHERE workspace_id = $1`, r.Ws, arch); err != nil {
		return err
	}
	e.archive = arch
	return renommerBase(ctx, r.Cluster, r.Canonique, arch)
}

// canoniser : la base temporaire prend le nom canonique. Contrôles : PUBLIC fermé, aucun réglage de base hérité.
func canoniser(ctx context.Context, r Retour, e etatRetour) error {
	canon, err := existeBase(ctx, r.Cluster, r.Canonique)
	if err != nil {
		return err
	}
	if canon {
		return fmt.Errorf("base canonique %s encore présente : archivage incomplet", r.Canonique)
	}
	temp, err := existeBase(ctx, r.Cluster, e.temp)
	if err != nil {
		return err
	}
	if !temp {
		return fmt.Errorf("ni base temporaire %s ni canonique : état incohérent", e.temp)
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

// basculerRetour : retrait du placement sous le verrou du bail, dans une seule transaction avec le bail et l'état.
func basculerRetour(ctx context.Context, sys *sql.DB, ws, outil string) error {
	tx, err := sys.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var valide bool
	err = tx.QueryRowContext(ctx, `SELECT echeance > now() FROM veridian_espace_bail WHERE workspace_id = $1 AND outil = $2 FOR UPDATE`, ws, outil).Scan(&valide)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !valide) {
		return ErrBailPerdu
	}
	if err != nil {
		return err
	}
	for _, s := range []string{
		`DELETE FROM veridian_espace_partage WHERE workspace_id = $1`,
		`DELETE FROM veridian_espace_bail WHERE workspace_id = $1`,
		`DELETE FROM veridian_espace_retour WHERE workspace_id = $1`,
	} {
		if _, err := tx.ExecContext(ctx, s, ws); err != nil {
			return fmt.Errorf("bascule : %w", err)
		}
	}
	return tx.Commit()
}
