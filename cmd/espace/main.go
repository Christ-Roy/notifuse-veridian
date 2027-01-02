// Command espace déplace un espace client entre sa base dédiée et la base partagée de Mail (fiche 128).
//
//	espace exporter  <espace> <archive> [--partagee]   export (0600, jamais dans /tmp)
//	espace restaurer <espace> <archive> [--reprendre]  archive vers la base partagée, espace vide
//	espace comparer  <espace> [--archive-partagee]     par clé ; 0 identique, 1 différent, 2 non abouti
//	espace deplacer  <espace> <archive>                enchaînement complet : gel réel, retour arrière si écart
//	espace degeler   <espace>                          retour arrière seulement : lève le gel de la base dédiée
//	espace ramener   <espace> <archive>                retour vers la base dédiée (temporaire, archive, renommage, bascule)
//	espace droits    notifuse_deplace                  pose les droits du rôle de déplacement (propriétaire)
//	espace nettoyer  <espace>                          retire les lignes partagées d'un espace ramené (refuse si placé)
//
// Depuis le bastion : scripts/base-partagee/espace.py. Dans un conteneur de Mail, les variables manquantes viennent des réglages de
// l'application (connexions.go). Connexions par variables d'environnement, jamais par argument, jamais affichées :
//
//	ESPACE_DEDIEE_DSN       base dédiée de l'espace (lecture suffit pour exporter et comparer)
//	ESPACE_DEDIEE_ADMIN_DSN base dédiée, propriétaire ou rôle pouvant ALTER DATABASE (gel, dégel)
//	ESPACE_PARTAGEE_DSN    base partagée, rôle de déplacement notifuse_deplace (jamais notifuse_app)
//	ESPACE_ADMIN_DSN       base partagée, propriétaire (registre des versions)
//	ESPACE_SYSTEME_DSN  base système (table veridian_espace_partage)
//	ESPACE_CLUSTER_DSN  maintenance du cluster (postgres, droit CREATEDB) : créer, renommer, supprimer les bases du retour
//	ESPACE_BASE_CANONIQUE  nom canonique de la base dédiée de l'espace, ex. notifuse_ws_<espace> (ramener)
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/veridian/sharedmove"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/lib/pq"
)

func main() {
	if err := executer(os.Args[1:]); err != nil {
		code := 2 // non abouti : rien n'est jugé
		if v, ok := err.(errVerdict); ok {
			code = int(v.v)
		} else {
			fmt.Fprintln(os.Stderr, "espace :", err)
		}
		os.Exit(code)
	}
}

type errVerdict struct{ v sharedmove.Verdict }

func (e errVerdict) Error() string { return "verdict " + e.v.String() }

func executer(args []string) error {
	if len(args) < 2 {
		return errors.New("usage : espace {exporter|restaurer|comparer|deplacer} <espace> [archive] [options]")
	}
	cmd, ws := args[0], args[1]
	rest := args[2:]
	ctx := context.Background()
	if err := fermeEnProduction(cmd, os.Getenv("DEPLOY_ENV"), os.Getenv("ENVIRONMENT")); err != nil {
		return err
	}
	if err := completer(ws, os.Getenv, os.Setenv, os.Stdin); err != nil {
		return err
	}
	switch cmd {
	case "droits":
		// Le rôle de déplacement reçoit les mêmes tables que l'application ; à rejouer après une migration qui en ajoute. GrantAppRole refuse un
		// superutilisateur, un rôle qui contourne la séparation, ou un propriétaire.
		if ws != roleDeplacement {
			return errors.New("usage : espace droits " + roleDeplacement)
		}
		admin, err := ouvrir(os.Getenv("ESPACE_ADMIN_DSN"))
		if err != nil {
			return err
		}
		defer admin.Close()
		if err := sharedschema.GrantAppRole(ctx, admin, ws); err != nil {
			return err
		}
		fmt.Println("droits posés :", ws)
		return nil

	case "exporter":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		partagee := fs.Bool("partagee", false, "exporter depuis la base partagée (sinon la base dédiée)")
		chemin, err := argChemin(fs, rest)
		if err != nil {
			return err
		}
		db, err := ouvrir(os.Getenv(map[bool]string{true: "ESPACE_PARTAGEE_DSN", false: "ESPACE_DEDIEE_DSN"}[*partagee]))
		if err != nil {
			return err
		}
		defer db.Close()
		src := sharedmove.SourceDediee
		var q *sql.DB = db
		if *partagee {
			src = sharedmove.SourcePartagee
			pool, err := poolPartage()
			if err != nil {
				return err
			}
			defer pool.Close()
			if q, err = pool.Workspace(ws); err != nil {
				return err
			}
		}
		f, err := sharedmove.OuvrirArchive(chemin)
		if err != nil {
			return err
		}
		m, err := sharedmove.Exporter(ctx, q, ws, src, f)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(chemin)
			return err
		}
		fmt.Printf("exporté : %d tables, %d lignes, version %d\n", len(m.Tables), m.Lignes, m.Version)
		return nil

	case "restaurer":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		reprendre := fs.Bool("reprendre", false, "reprendre une restauration coupée")
		chemin, err := argChemin(fs, rest)
		if err != nil {
			return err
		}
		pool, err := poolPartage()
		if err != nil {
			return err
		}
		defer pool.Close()
		admin, err := ouvrir(os.Getenv("ESPACE_ADMIN_DSN"))
		if err != nil {
			return err
		}
		defer admin.Close()
		version, err := versionAdmin(ctx, admin)
		if err != nil {
			return err
		}
		in, err := os.Open(chemin)
		if err != nil {
			return err
		}
		defer in.Close()
		q, err := pool.Workspace(ws)
		if err != nil {
			return err
		}
		b, err := sharedmove.Restaurer(ctx, q, ws, in, sharedmove.Options{Reprendre: *reprendre, Version: version})
		if err != nil {
			return err
		}
		fmt.Printf("restauré : %d tables, %d lignes\n", len(b.Tables), b.Lignes)
		return nil

	case "comparer":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		archivePartagee := fs.Bool("archive-partagee", false, "source = la base partagée (filtrée) et non la dédiée")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		dedie, err := ouvrir(os.Getenv("ESPACE_DEDIEE_DSN"))
		if err != nil {
			return err
		}
		defer dedie.Close()
		pool, err := poolPartage()
		if err != nil {
			return err
		}
		defer pool.Close()
		dst, err := pool.Workspace(ws)
		if err != nil {
			return err
		}
		var src sharedmove.Querier = dedie
		srcWS := ""
		if *archivePartagee {
			admin, err := ouvrir(os.Getenv("ESPACE_ADMIN_DSN"))
			if err != nil {
				return err
			}
			defer admin.Close()
			src, srcWS = admin, ws
		}
		rep, err := sharedmove.Comparer(ctx, src, srcWS, dst, ws)
		if err != nil {
			fmt.Println("non abouti :", err)
			return errVerdict{sharedmove.NonAbouti}
		}
		for _, e := range rep.Ecarts {
			fmt.Printf("%s : %d manquante(s), %d en trop, %d différente(s)\n", e.Table, e.Manquantes, e.EnTrop, e.Differentes)
			for _, x := range e.Exemples {
				fmt.Println("  ", x)
			}
		}
		fmt.Printf("%s : %d tables, %d lignes lues\n", rep.Verdict, rep.Tables, rep.Lignes)
		if rep.Verdict != sharedmove.Identique {
			return errVerdict{rep.Verdict}
		}
		return nil

	case "degeler":
		if len(rest) != 0 {
			return errors.New("usage : espace degeler <espace> (retour arrière)")
		}
		dedieAdm, err := ouvrir(os.Getenv("ESPACE_DEDIEE_ADMIN_DSN"))
		if err != nil {
			return err
		}
		defer dedieAdm.Close()
		nom, err := sharedmove.NomBase(ctx, dedieAdm)
		if err != nil {
			return err
		}
		sys, err := ouvrir(os.Getenv("ESPACE_SYSTEME_DSN"))
		if err != nil {
			return err
		}
		defer sys.Close()
		return sharedmove.DegelerEspace(ctx, dedieAdm, sys, ws, nom)

	case "deplacer":
		chemin, err := argChemin(flag.NewFlagSet(cmd, flag.ContinueOnError), rest)
		if err != nil {
			return err
		}
		dedie, err := ouvrir(os.Getenv("ESPACE_DEDIEE_DSN"))
		if err != nil {
			return err
		}
		defer dedie.Close()
		dedieAdm, err := ouvrir(os.Getenv("ESPACE_DEDIEE_ADMIN_DSN"))
		if err != nil {
			return err
		}
		defer dedieAdm.Close()
		pool, err := poolPartage()
		if err != nil {
			return err
		}
		defer pool.Close()
		sys, err := ouvrir(os.Getenv("ESPACE_SYSTEME_DSN"))
		if err != nil {
			return err
		}
		defer sys.Close()
		admin, err := ouvrir(os.Getenv("ESPACE_ADMIN_DSN"))
		if err != nil {
			return err
		}
		defer admin.Close()
		// Le rôle de déplacement (SET ON PARAMETER, RLS limitée à l'espace) écrit la restauration ; le propriétaire ne le reçoit pas.
		ecriture, err := ouvrir(os.Getenv("ESPACE_PARTAGEE_DSN"))
		if err != nil {
			return err
		}
		defer ecriture.Close()
		res, err := sharedmove.Deplacer(ctx, sharedmove.Deplacement{Ws: ws, Dediee: dedie, DedieeAdm: dedieAdm,
			Partagee: pool, Systeme: sys, Admin: admin, Ecriture: ecriture, Archive: chemin})
		fmt.Printf("verdict %s, %d lignes, %d déclencheurs, base dédiée gardée (gelée) : %s\n", res.Verdict, res.Lignes, res.Declencheurs, res.BaseGardee)
		if res.Retour != "" {
			fmt.Println(res.Retour)
		}
		if err != nil {
			return err
		}
		return nil
	case "nettoyer":
		if len(rest) != 0 {
			return errors.New("usage : espace nettoyer <espace>")
		}
		admin, err := ouvrir(os.Getenv("ESPACE_ADMIN_DSN"))
		if err != nil {
			return err
		}
		defer admin.Close()
		sys, err := ouvrir(os.Getenv("ESPACE_SYSTEME_DSN"))
		if err != nil {
			return err
		}
		defer sys.Close()
		// La nouvelle copie (base dédiée canonique) : sans elle, le nettoyage refuse. Le propriétaire de la base dédiée la lit.
		canon := os.Getenv("ESPACE_BASE_CANONIQUE")
		if canon == "" || !strings.HasSuffix(canon, "_ws_"+strings.ReplaceAll(ws, "-", "_")) {
			return errors.New("ESPACE_BASE_CANONIQUE doit être le nom canonique de l'espace (…_ws_<espace>)")
		}
		cfg, err := configCluster(os.Getenv("ESPACE_CLUSTER_DSN"))
		if err != nil {
			return err
		}
		nouvelle, err := ouvrir(database.DSNBase(cfg, canon))
		if err != nil {
			return err
		}
		defer nouvelle.Close()
		if err := sharedmove.NettoyerResidu(ctx, sys, admin, ws, nouvelle); err != nil {
			return err
		}
		fmt.Printf("nettoyé : lignes partagées de %s retirées (espace non placé, sans bail ni retour)\n", ws)
		return nil

	case "ramener":
		chemin, err := argChemin(flag.NewFlagSet(cmd, flag.ContinueOnError), rest)
		if err != nil {
			return err
		}
		canon := os.Getenv("ESPACE_BASE_CANONIQUE")
		if canon == "" || !strings.HasSuffix(canon, "_ws_"+strings.ReplaceAll(ws, "-", "_")) {
			return errors.New("ESPACE_BASE_CANONIQUE doit être le nom canonique de l'espace (…_ws_<espace>)")
		}
		cfg, err := configCluster(os.Getenv("ESPACE_CLUSTER_DSN"))
		if err != nil {
			return err
		}
		cluster, err := ouvrir(os.Getenv("ESPACE_CLUSTER_DSN"))
		if err != nil {
			return err
		}
		defer cluster.Close()
		pool, err := poolPartage()
		if err != nil {
			return err
		}
		defer pool.Close()
		sys, err := ouvrir(os.Getenv("ESPACE_SYSTEME_DSN"))
		if err != nil {
			return err
		}
		defer sys.Close()
		admin, err := ouvrir(os.Getenv("ESPACE_ADMIN_DSN"))
		if err != nil {
			return err
		}
		defer admin.Close()
		creer := func(ctx context.Context, nom string) (*sql.DB, error) {
			// Le chemin normal de création : CREATE DATABASE, fermeture à PUBLIC, schéma et migrations.
			if err := database.CreerBaseNommee(cfg, nom, ws); err != nil {
				return nil, err
			}
			return sql.Open("postgres", database.DSNBase(cfg, nom))
		}
		res, err := sharedmove.Ramener(ctx, sharedmove.Retour{Ws: ws, Canonique: canon, Partagee: pool, Admin: admin,
			Systeme: sys, Cluster: cluster, Creer: creer, Archive: chemin,
			// La copie s'écrit avec le rôle de déplacement : le propriétaire ne peut pas suspendre les déclencheurs.
			Ecrire: func(_ context.Context, nom string) (*sql.DB, error) {
				dsn, err := surBase(os.Getenv("ESPACE_PARTAGEE_DSN"), nom)
				if err != nil {
					return nil, err
				}
				return ouvrir(dsn)
			}})
		if err != nil {
			return err
		}
		fmt.Printf("ramené : base %s ; ancienne base conservée : %q (%d octets). Aucune archive n'est supprimée par l'outil.\n",
			canon, res.Archive, res.Taille)
		return nil
	}
	return fmt.Errorf("commande inconnue %q", cmd)
}

// argChemin lit le chemin obligatoire (après les options) et le valide.
func argChemin(fs *flag.FlagSet, rest []string) (string, error) {
	if err := fs.Parse(rest); err != nil {
		return "", err
	}
	if fs.NArg() != 1 {
		return "", errors.New("un chemin d'archive est obligatoire")
	}
	return sharedmove.CheminArchive(fs.Arg(0))
}

func ouvrir(dsn string) (*sql.DB, error) {
	if dsn == "" {
		return nil, errors.New("variable d'environnement de connexion vide")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, errors.New("connexion impossible (DSN non affiché)")
	}
	db.SetMaxOpenConns(4)
	return db, nil
}

func poolPartage() (*tenantdb.Pool, error) {
	dsn := os.Getenv("ESPACE_PARTAGEE_DSN")
	if dsn == "" {
		return nil, errors.New("ESPACE_PARTAGEE_DSN vide")
	}
	c, err := pq.NewConnector(dsn)
	if err != nil {
		return nil, errors.New("connexion partagée impossible (DSN non affiché)")
	}
	return tenantdb.NewPool(c, 8, 4, time.Minute, 30*time.Second), nil
}

func versionAdmin(ctx context.Context, admin *sql.DB) (int64, error) {
	var v int64
	err := admin.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&v)
	return v, err
}

// configCluster lit la connexion maintenance (ESPACE_CLUSTER_DSN) au format attendu par le chemin normal de création.
func configCluster(dsn string) (*config.DatabaseConfig, error) {
	if dsn == "" {
		return nil, errors.New("variable d'environnement de connexion vide")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, errors.New("ESPACE_CLUSTER_DSN illisible")
	}
	port := 5432
	if p := u.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil {
			return nil, errors.New("ESPACE_CLUSTER_DSN : port illisible")
		}
	}
	pw, _ := u.User.Password()
	ssl := u.Query().Get("sslmode")
	if ssl == "" {
		return nil, errors.New("ESPACE_CLUSTER_DSN : sslmode requis")
	}
	return &config.DatabaseConfig{Host: u.Hostname(), Port: port, User: u.User.Username(), Password: pw, SSLMode: ssl, Prefix: "notifuse"}, nil
}
