package sharedmove

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/sharedtriggers"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/lib/pq"
)

// Deplacement : les accès et le chemin de l'archive.
type Deplacement struct {
	Ws        string
	Dediee    *sql.DB        // base dédiée, en lecture (export, comparaison)
	DedieeAdm *sql.DB        // base dédiée, propriétaire : gel, dégel, bail
	Partagee  *tenantdb.Pool // base partagée, rôle notifuse_deplace (jamais notifuse_app)
	Systeme   *sql.DB        // base système : placement et bail
	Admin     *sql.DB        // base partagée, propriétaire : registre des versions, gel, lectures de l'outil
	// Ecriture : rôle de déplacement (sans la porte) : écrit les lignes de la restauration dans la partagée. Nil : le propriétaire.
	Ecriture *sql.DB
	Archive  string        // chemin absolu de l'archive, créée en 0600
	Duree    time.Duration // durée du bail (0 : DureeBail)

	// etape, pour les tests : appelé à chaque point d'arrêt. Rend true : l'outil « meurt » ici (aucun nettoyage, le
	// bail et l'échéance font le travail). Un point « avant_bascule » peut aussi dormir pour simuler un outil lent.
	etape func(nom string) bool
}

// Resultat : l'issue, toujours rendue avec le verdict atteint.
type Resultat struct {
	Verdict      Verdict
	Archive      string
	Lignes       int64
	Declencheurs int
	BaseGardee   string
	Retour       string
}

// ErrEnEnvoi : l'espace a de l'envoi prêt à partir (campagne ou file). Le déplacement attend.
var ErrEnEnvoi = errors.New("espace en envoi : campagne en cours ou file prête à partir, déplacement refusé")

// Deplacer : bail, gel réel, export, restauration, clés étrangères, comparaison, déclencheurs, bascule, contrôle.
//
// LE GEL : `default_transaction_read_only = on` sur la base DÉDIÉE et fin des sessions existantes. Les deux
// exemplaires de Mail partagent cette base : aucune écriture ne passe, et un envoi ne prend pas sa ligne de file (c'est
// une écriture), donc ne part pas. LE BAIL : une ligne de veridian_espace_bail, prolongée pendant le travail. Si l'outil
// meurt, l'échéance passe et LeverGelsExpires lève le gel. La bascule revérifie le bail dans la même transaction que le
// placement : un outil lent dont le bail a expiré ne bascule jamais.
//
// Toute étape ratée (outil vivant) : lignes copiées effacées, placement retiré, bail rendu, gel LEVÉ.
// Après une bascule réussie, la base dédiée RESTE gelée : un exemplaire qui garderait l'ancien placement ne peut plus
// y écrire.
func Deplacer(ctx context.Context, d Deplacement) (res Resultat, err error) {
	res = Resultat{Verdict: NonAbouti, Archive: d.Archive}
	// Opérations d'outil sur la base partagée : le propriétaire, jamais la porte (elle n'accepte que lecture et écriture).
	if d.Admin == nil {
		return res, errors.New("base partagée propriétaire requise")
	}
	db := d.Admin
	var deja int64
	if err := d.Systeme.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, d.Ws).Scan(&deja); err != nil {
		return res, fmt.Errorf("placement : %w", err)
	}
	if deja > 0 {
		return res, errors.New("espace déjà placé dans la base partagée : rien à faire")
	}
	if err := verifierPasResidu(ctx, d.Systeme, d.Ws); err != nil {
		return res, err
	}
	if d.DedieeAdm == nil || d.Admin == nil {
		return res, errors.New("base dédiée propriétaire et base partagée propriétaire requises")
	}
	nom, err := nomBase(ctx, d.DedieeAdm)
	if err != nil {
		return res, err
	}
	res.BaseGardee = nom
	duree := d.Duree
	if duree == 0 {
		duree = DureeBail
	}
	for _, s := range BailStatements {
		if _, err := d.Systeme.ExecContext(ctx, s); err != nil {
			return res, fmt.Errorf("table de bail : %w", err)
		}
	}
	outil, err := jeton()
	if err != nil {
		return res, err
	}
	if err := poserBail(ctx, d.Systeme, d.Ws, nom, outil, duree); err != nil {
		return res, err
	}

	// Sous contrôle : le renouvellement s'arrête avec l'outil (défer cancel) ou si le bail est perdu.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var perdu atomic.Bool // bail perdu : la cause est l'expiration, pas l'annulation du contexte
	go func() {
		t := time.NewTicker(duree / 3)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				ok, rerr := renouvelerBail(ctx, d.Systeme, d.Ws, outil, duree)
				if rerr != nil || !ok {
					perdu.Store(true)
					cancel()
					return
				}
			}
		}
	}()

	mort, gele, basculee, garderGel := false, false, false, false
	bg := context.Background()
	defer func() {
		if mort {
			return // outil mort : rien ne se nettoie, le bail fait le travail
		}
		if err != nil && gele && !basculee && !garderGel {
			// Un seul chemin de nettoyage, gardé par le bail : effacer, dégeler, rendre le bail. Un bail qui n'est pas à
			// nous, ou un espace placé, refusent : rien n'est touché et le gel reste.
			if nerr := annulerGarde(bg, db, d.Systeme, d.Ws, outil, func() error { return degeler(bg, d.DedieeAdm, nom) }); nerr != nil {
				err = errors.Join(err, nerr)
			}
		}
		if !basculee {
			_ = supprimerBail(bg, d.Systeme, d.Ws, outil)
		}
	}()
	arret := func(nom string) bool {
		if d.etape != nil && d.etape(nom) {
			mort = true
			return true
		}
		return false
	}

	gele = true
	liberer, gerr := geler(ctx, d.DedieeAdm, nom)
	if gerr != nil {
		err = fmt.Errorf("gel : %w", gerr)
		return res, err
	}
	if err = liberer(); err != nil {
		return res, fmt.Errorf("gel, libération du verrou : %w", err)
	}
	if arret("apres_gel") {
		return res, errors.New("outil arrêté après le gel (essai)")
	}
	if err = verifierPasDEnvoi(ctx, d.Dediee); err != nil {
		return res, err
	}
	var version int64
	if err = avecProprietaire(ctx, d.Admin, nil, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&version)
	}); err != nil {
		return res, fmt.Errorf("version de la base partagée : %w", err)
	}
	if err = exporterVers(ctx, d); err != nil {
		return res, err
	}
	// Copie partielle d'un outil mort : elle n'est pas autoritaire (l'espace n'est pas placé, gel et bail sont à nous).
	// On l'efface avant de recopier, sinon la restauration heurte des clés déjà présentes.
	if err = effacerCopiePartielle(ctx, d.Systeme, db, d.Ws); err != nil {
		return res, err
	}
	in, err := os.Open(d.Archive)
	if err != nil {
		return res, err
	}
	bilan, rerr := Restaurer(ctx, db, d.Ws, in, Options{Version: version, Ecriture: d.Ecriture})
	_ = in.Close()
	if rerr != nil {
		err = fmt.Errorf("restauration : %w", rerr)
		return res, err
	}
	res.Lignes = bilan.Lignes
	// Après restauration : le propriétaire et la porte voient la même chose, et autant de lignes que l'archive.
	if d.Partagee == nil {
		return res, errors.New("porte de la base partagée requise pour vérifier la visibilité")
	}
	if err = verifierVisibilite(ctx, db, d.Partagee, d.Ws, bilan.Lignes); err != nil {
		return res, err
	}

	var orph map[string]int64
	var total int64
	oerr := avecEspace(ctx, db, d.Ws, nil, func(tx *sql.Tx) error {
		var e error
		orph, total, e = Orphelins(ctx, tx, d.Ws)
		return e
	})
	if oerr != nil || total > 0 {
		err = fmt.Errorf("clés étrangères après restauration : %d orphelin(s) %v %v", total, orph, oerr)
		return res, err
	}
	var rep Rapport
	cerr := avecEspace(ctx, db, d.Ws, nil, func(tx *sql.Tx) error {
		var e error
		rep, e = Comparer(ctx, d.Dediee, "", tx, d.Ws)
		return e
	})
	if cerr != nil || rep.Verdict != Identique {
		res.Verdict = rep.Verdict
		err = fmt.Errorf("comparaison %s : %v", rep.Verdict, cerr)
		return res, err
	}
	res.Verdict = Identique
	var n int
	derr := avecEspace(ctx, db, d.Ws, nil, func(tx *sql.Tx) error {
		var e error
		n, e = poserDeclencheurs(ctx, d.Dediee, tx, d.Ws)
		return e
	})
	res.Declencheurs = n
	if derr != nil {
		err = fmt.Errorf("déclencheurs : %w", derr)
		return res, err
	}

	if arret("avant_bascule") {
		return res, errors.New("outil arrêté avant la bascule (essai)")
	}
	if perdu.Load() {
		err = ErrBailPerdu
		return res, err
	}
	if berr := basculer(ctx, d.Systeme, d.Ws, outil); berr != nil {
		posee, lisible := placementPose(bg, d.Systeme, d.Ws)
		switch {
		case !lisible:
			// Placement illisible : on ne touche à RIEN. Le COMMIT a pu passer.
			garderGel = true
			return res, fmt.Errorf("non abouti : bascule en erreur (%v) et placement illisible : rien n'est touché, "+
				"base dédiée %q reste gelée. Geste : lire le placement de %s dans la base système ; posé = bascule faite "+
				"(ne pas dégeler) ; absent = espace degeler puis relancer", berr, nom, d.Ws)
		case !posee:
			// Le COMMIT n'a pas eu lieu : rien n'est posé, on annule ce qui a été copié, gel levé.
			err = berr
			return res, err
		default:
			// Placement posé : la bascule a eu lieu malgré l'erreur. On continue comme une bascule réussie.
		}
	}
	basculee = true
	if d.etape != nil {
		d.etape("apres_bascule") // essai : l'application écrit déjà dans la base partagée
	}
	// Après bascule : plus aucune comparaison, plus de nettoyage, plus de dégel. On relit seulement le placement.
	if posee, lisible := placementPose(bg, d.Systeme, d.Ws); !lisible || !posee {
		garderGel = true
		return res, fmt.Errorf("bascule faite, placement à relire en échec (posé=%v, lisible=%v) : rien n'est effacé, "+
			"base dédiée %q reste gelée. Geste : vérifier le placement de %s dans la base système", posee, lisible, nom, d.Ws)
	}
	res.Retour = fmt.Sprintf("retour : espace ramener %s (commande à venir) ; la base dédiée %q reste gelée", d.Ws, nom)
	return res, nil
}

// jeton : identifiant aléatoire de l'outil, pour que seul le bail de CE déplacement puisse être prolongé ou rendu.
func jeton() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func nomBase(ctx context.Context, dediee *sql.DB) (string, error) {
	var nom string
	err := dediee.QueryRowContext(ctx, `SELECT current_database()`).Scan(&nom)
	return nom, err
}

// NomBase : le nom de la base à laquelle la connexion est ouverte.
func NomBase(ctx context.Context, db *sql.DB) (string, error) { return nomBase(ctx, db) }

// ErrEnvoiEnCours : des prises en charge restent ouvertes après le délai : le gel n'est pas posé, rien n'est copié.
var ErrEnvoiEnCours = errors.New("envoi en cours : des prises en charge restent ouvertes, gel non posé")

var errOccupe = errors.New("prises en charge ouvertes")

// geler pose le gel d'une base dédiée SANS envoi en vol. Ordre (le vrai) :
//  1. transaction qui tient LOCK TABLE email_queue IN SHARE ROW EXCLUSIVE MODE (bloque toute prise en charge et toute
//     mise en file) ;
//  2. sous ce verrou, compte les lignes « processing », même vieilles : s'il y en a, ROLLBACK, attente, nouvel essai ;
//  3. zéro « processing » : ALTER DATABASE … default_transaction_read_only = on par une autre connexion, puis coupure des
//     sessions (sauf celle du verrou et celle de l'ALTER). Une prise en charge qui attendait le verrou meurt AVANT le SMTP ;
//  4. attente qu'aucune transaction d'écriture ne reste ouverte, contrôle du réglage ;
//  5. seulement alors, libération du verrou (la fonction rendue).
//
// Le gel ne peut donc pas tomber entre un SMTP parti et sa ligne marquée « envoyé » : une ligne « processing » empêche le
// gel. Borné : après 2 minutes, ErrEnvoiEnCours.
func geler(ctx context.Context, admin *sql.DB, nom string) (func() error, error) {
	for tour := 0; ; tour++ {
		liberer, err := tenterGel(ctx, admin, nom)
		if err == nil {
			return liberer, nil
		}
		// Une connexion du pool coupée par un gel précédent est réessayée : ce n'est pas un échec du gel.
		if !errors.Is(err, errOccupe) && !errors.Is(err, driver.ErrBadConn) {
			return nil, err
		}
		if tour >= 120 {
			return nil, ErrEnvoiEnCours
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// jeter : sort une connexion du pool. Une session qui a vu un réglage d'avant le gel (ou qui a tenu le verrou) ne doit
// jamais revenir servir une écriture : database/sql la réutiliserait sinon avec son ancien réglage.
func jeter(c *sql.Conn) {
	_ = c.Raw(func(any) error { return driver.ErrBadConn })
	_ = c.Close()
}

func tenterGel(ctx context.Context, admin *sql.DB, nom string) (func() error, error) {
	vc, err := admin.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := vc.ExecContext(ctx, `SET default_transaction_read_only = off`); err != nil {
		jeter(vc)
		return nil, err
	}
	verrou, err := vc.BeginTx(ctx, nil)
	if err != nil {
		jeter(vc)
		return nil, err
	}
	fermer := func() {
		_ = verrou.Rollback()
		jeter(vc)
	}
	if _, err := verrou.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		fermer()
		return nil, err
	}
	if _, err := verrou.ExecContext(ctx, `LOCK TABLE email_queue IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		fermer()
		return nil, errOccupe // délai de verrou dépassé : une écriture de la file est en cours
	}
	var encours int64
	if err := verrou.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_queue WHERE status = 'processing'`).Scan(&encours); err != nil {
		fermer()
		return nil, err
	}
	if encours > 0 {
		fermer()
		return nil, errOccupe
	}
	// Grâce, verrou tenu : le worker écrit encore après son MarkAsSent (historique, automation). Le verrou n'empêche
	// pas ces écritures (elles ne touchent pas email_queue) : on les laisse finir avant la lecture seule.
	select {
	case <-ctx.Done():
		fermer()
		return nil, ctx.Err()
	case <-time.After(GraceVidange):
	}
	var pidVerrou int
	if err := verrou.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pidVerrou); err != nil {
		fermer()
		return nil, err
	}
	conn, err := admin.Conn(ctx)
	if err != nil {
		fermer()
		return nil, err
	}
	defer jeter(conn)
	if _, err := conn.ExecContext(ctx, `SET default_transaction_read_only = off`); err != nil {
		fermer()
		return nil, err
	}
	var pidAlter int
	if err := conn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pidAlter); err != nil {
		fermer()
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `ALTER DATABASE `+pq.QuoteIdentifier(nom)+` SET default_transaction_read_only = on`); err != nil {
		fermer()
		return nil, err
	}
	// Toutes les sessions de quelqu'un : une seule qu'on ne peut pas couper arrête le gel. Le nettoyage automatique (usesysid nul) n'écrit rien du client.
	if _, err := conn.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND usesysid IS NOT NULL AND pid NOT IN ($1, $2)`, pidVerrou, pidAlter); err != nil {
		fermer()
		return nil, fmt.Errorf("fin des sessions : %w", err)
	}
	for i := 0; ; i++ {
		var ouvertes int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database()
			AND pid NOT IN ($1, $2) AND backend_xid IS NOT NULL`, pidVerrou, pidAlter).Scan(&ouvertes); err != nil {
			fermer()
			return nil, err
		}
		if ouvertes == 0 {
			break
		}
		if i >= 120 {
			fermer()
			return nil, fmt.Errorf("%d transaction(s) d'écriture encore ouverte(s) après 2 minutes", ouvertes)
		}
		select {
		case <-ctx.Done():
			fermer()
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	// Contrôle sur une session NOUVELLE : le réglage ne vaut que pour les sessions qui commencent après l'ALTER.
	// Les sessions d'avant ont été coupées ; le pool ouvre donc une connexion neuve, lue en lecture seule.
	chk, err := admin.Conn(ctx)
	if err != nil {
		fermer()
		return nil, err
	}
	var ro string
	err = chk.QueryRowContext(ctx, `SELECT current_setting('default_transaction_read_only')`).Scan(&ro)
	jeter(chk)
	if err != nil {
		fermer()
		return nil, err
	}
	if ro != "on" {
		fermer()
		return nil, fmt.Errorf("lecture seule non posée sur une session neuve (réglage lu : %q)", ro)
	}
	return func() error {
		err := verrou.Commit()
		jeter(vc)
		return err
	}, nil
}

// degeler lève le gel. Ordre (le même verrou que le gel, pour qu'aucune prise en charge ne soit possible pendant) :
//
//	a. transaction qui tient LOCK TABLE email_queue IN SHARE ROW EXCLUSIVE MODE, sur une session remise en écriture ;
//	b. ALTER DATABASE … RESET default_transaction_read_only, par une autre session en écriture ;
//	c. coupure de TOUTES les autres sessions de la base : une session ouverte pendant le gel garde son réglage de
//	   lecture seule à l'ouverture, et ne doit plus servir (un MarkAsSent sur elle échouerait, et la ligne resterait
//	   « processing », donc repartirait deux minutes plus tard) ;
//	d. relâchement du verrou.
//
// LeverGelsExpires et la commande publique passent par cette fonction.
func degeler(ctx context.Context, admin *sql.DB, nom string) error {
	var err error
	for essai := 0; essai < 5; essai++ {
		// Une connexion du pool coupée par un gel précédent : on réessaie, ce n'est pas un échec du dégel.
		if err = degelerUnefois(ctx, admin, nom); err == nil || !errors.Is(err, driver.ErrBadConn) {
			return err
		}
	}
	return err
}

func degelerUnefois(ctx context.Context, admin *sql.DB, nom string) error {
	vc, err := admin.Conn(ctx)
	if err != nil {
		return err
	}
	defer jeter(vc)
	if _, err := vc.ExecContext(ctx, `SET default_transaction_read_only = off`); err != nil {
		return err
	}
	var pidVerrou int
	if err := vc.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pidVerrou); err != nil {
		return err
	}
	verrou, err := vc.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	fermer := func() { _ = verrou.Rollback() }
	if _, err := verrou.ExecContext(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		fermer()
		return err
	}
	if _, err := verrou.ExecContext(ctx, `LOCK TABLE email_queue IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		fermer()
		return fmt.Errorf("dégel : verrou de la file : %w", err)
	}
	c, err := admin.Conn(ctx)
	if err != nil {
		fermer()
		return err
	}
	defer jeter(c)
	if _, err := c.ExecContext(ctx, `SET default_transaction_read_only = off`); err != nil {
		fermer()
		return err
	}
	var pidDegel int
	if err := c.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pidDegel); err != nil {
		fermer()
		return err
	}
	if _, err := c.ExecContext(ctx, `ALTER DATABASE `+pq.QuoteIdentifier(nom)+` RESET default_transaction_read_only`); err != nil {
		fermer()
		return err
	}
	if _, err := c.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND usesysid IS NOT NULL AND pid NOT IN ($1, $2)`, pidVerrou, pidDegel); err != nil {
		fermer()
		return fmt.Errorf("dégel : fin des sessions : %w", err)
	}
	if err := verrou.Commit(); err != nil {
		return err
	}
	return nil
}

// Degeler : commande publique (retour arrière).
func Degeler(ctx context.Context, admin *sql.DB, nom string) error { return degeler(ctx, admin, nom) }

// exporterVers écrit l'archive. Un échec supprime le fichier partiel (créé par cet outil, 0600).
func exporterVers(ctx context.Context, d Deplacement) error {
	f, err := OuvrirArchive(d.Archive)
	if err != nil {
		return err
	}
	_, err = Exporter(ctx, d.Dediee, d.Ws, SourceDediee, f)
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(d.Archive)
		return fmt.Errorf("export : %w", err)
	}
	return nil
}

// verifierPasDEnvoi : pas de campagne en cours, pas de file. Lu APRÈS le gel : la file ne peut plus se réserver une
// ligne, donc ce décompte est celui de la fin.
func verifierPasDEnvoi(ctx context.Context, dediee *sql.DB) error {
	var campagnes, file int64
	if err := dediee.QueryRowContext(ctx, `SELECT COUNT(*) FROM broadcasts WHERE status IN ('processing', 'testing', 'winner_selected')`).Scan(&campagnes); err != nil {
		return fmt.Errorf("contrôle des campagnes : %w", err)
	}
	if err := dediee.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_queue WHERE status IN ('pending', 'processing')`).Scan(&file); err != nil {
		return fmt.Errorf("contrôle de la file : %w", err)
	}
	if campagnes+file > 0 {
		return fmt.Errorf("%w (campagnes %d, file %d)", ErrEnEnvoi, campagnes, file)
	}
	return nil
}

// poserDeclencheurs rebâtit, dans la base partagée, un déclencheur par automation ACTIVE de la base dédiée (même
// générateur). Contrôle : mêmes noms de déclencheurs dédiés, même nombre de lignes partagées.
// poserDeclencheurs : lit les automations dans la base dédiée, pose les déclencheurs dédiés et partagés. db = la transaction
// de l'espace sur la partagée (avecEspace) ; jamais le propriétaire nu.
func poserDeclencheurs(ctx context.Context, dediee *sql.DB, tx Querier, ws string) (int, error) {
	rows, err := dediee.QueryContext(ctx, `SELECT id, trigger_config::text, COALESCE(root_node_id, '') FROM automations
		WHERE status = 'live' AND deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return 0, err
	}
	type auto struct{ id, cfg, root string }
	var autos []auto
	for rows.Next() {
		var a auto
		if err := rows.Scan(&a.id, &a.cfg, &a.root); err != nil {
			_ = rows.Close()
			return 0, err
		}
		autos = append(autos, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	gen := service.NewAutomationTriggerGenerator(service.NewQueryBuilder())
	attendus := map[string]bool{}
	for _, a := range autos {
		var cfg domain.TimelineTriggerConfig
		if err := json.Unmarshal([]byte(a.cfg), &cfg); err != nil {
			return 0, fmt.Errorf("automation %s : configuration illisible", a.id)
		}
		au := &domain.Automation{ID: a.id, WorkspaceID: ws, RootNodeID: a.root, Trigger: &cfg}
		ts, err := gen.Generate(au)
		if err != nil {
			return 0, fmt.Errorf("automation %s : %w", a.id, err)
		}
		kind := cfg.EventKind
		if kind == "custom_event" && cfg.CustomEventName != nil && *cfg.CustomEventName != "" {
			kind += "." + *cfg.CustomEventName
		}
		if err := sharedtriggers.Poser(ctx, tx, sharedtriggers.Declencheur{AutomationID: a.id, EventKind: kind,
			Condition: ts.WHENClause, RootNodeID: a.root, Frequency: string(cfg.Frequency)}); err != nil {
			return 0, fmt.Errorf("automation %s : %w", a.id, err)
		}
		attendus[ts.TriggerName] = true
	}
	var dedies []string
	dr, err := dediee.QueryContext(ctx, `SELECT t.tgname::text FROM pg_trigger t WHERE left(t.tgname, 19) = 'automation_trigger_' AND NOT t.tgisinternal ORDER BY 1`)
	if err != nil {
		return len(autos), err
	}
	for dr.Next() {
		var nom string
		if err := dr.Scan(&nom); err != nil {
			_ = dr.Close()
			return len(autos), err
		}
		dedies = append(dedies, nom)
	}
	if err := errors.Join(dr.Err(), dr.Close()); err != nil {
		return len(autos), err
	}
	if len(dedies) != len(attendus) {
		return len(autos), fmt.Errorf("%d déclencheurs dédiés, %d automations actives reconstruites", len(dedies), len(attendus))
	}
	for _, nom := range dedies {
		if !attendus[nom] {
			return len(autos), fmt.Errorf("déclencheur dédié %s sans automation active reconstruite", nom)
		}
	}
	var partages int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+sharedtriggers.Table+` WHERE workspace_id = $1`, ws).Scan(&partages); err != nil {
		return len(autos), err
	}
	if partages != int64(len(autos)) {
		return len(autos), fmt.Errorf("%d lignes de déclencheur partagé, %d automations actives", partages, len(autos))
	}
	return len(autos), nil
}

// effacerCopiePartielle : à appeler gel et bail tenus. Refuse un espace placé ; sinon efface ce qu'un outil mort a copié.
func effacerCopiePartielle(ctx context.Context, sys *sql.DB, db *sql.DB, ws string) error {
	var placee int
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, ws).Scan(&placee); err != nil {
		return err
	}
	if placee > 0 {
		return ErrNettoyageRefuse
	}
	var residu int
	if err := sys.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_residu WHERE workspace_id = $1`, ws).Scan(&residu); err != nil {
		return err
	}
	if residu > 0 {
		return ErrEspaceBascule
	}
	return avecEspace(ctx, db, ws, nil, func(tx *sql.Tx) error {
		if _, err := sharedschema.Delete(ctx, tx, ws); err != nil {
			return fmt.Errorf("effacement de la copie partielle : %w", err)
		}
		return nil
	})
}
