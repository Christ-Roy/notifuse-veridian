package sharedmove

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/veridian/sharedschema"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/sharedtriggers"
	"github.com/Notifuse/notifuse/internal/veridian/tenantdb"
	"github.com/lib/pq"
)

// Deplacement : les accès et le chemin de l'archive.
type Deplacement struct {
	Ws        string
	Dediee    *sql.DB        // base dédiée, en lecture (export, comparaison)
	DedieeAdm *sql.DB        // base dédiée, propriétaire : gel et dégel (ALTER DATABASE)
	Partagee  *tenantdb.Pool // base partagée, rôle de déplacement (notifuse_deplace, voir GrantRestore)
	Systeme   *sql.DB        // base système : la table de placement
	Admin     *sql.DB        // base partagée, propriétaire : registre des versions
	Archive   string         // chemin absolu de l'archive, créée en 0600
}

// Resultat : l'issue. Toujours rendu, avec le verdict atteint.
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

// Deplacer : gel réel, export, restauration, contrôles (clés étrangères, comparaison par clé), déclencheurs, bascule
// du placement, contrôle final.
//
// LE GEL est un verrou de base, pas une déclaration : `default_transaction_read_only = on` sur la base DÉDIÉE, puis
// fin de toutes les sessions existantes. Toute écriture de l'espace, par n'importe quel exemplaire de Mail (ils
// partagent la même base dédiée), échoue dès lors avec « read-only transaction » : rien ne s'écrit pendant la copie,
// et un envoi ne peut pas prendre sa ligne de file (la prise est une écriture) donc ne part pas. Le gel attend ensuite
// que plus aucune transaction d'écriture ne soit ouverte (pg_stat_activity.backend_xid), puis se contrôle sur la file.
//
// Toute étape ratée : les lignes copiées sont effacées, le placement retiré, le gel LEVÉ. Après une bascule réussie, la
// base dédiée RESTE en lecture seule : un exemplaire qui aurait encore l'ancien placement ne peut plus y écrire. Le
// dégel (espace degeler) ne sert qu'au retour arrière.
func Deplacer(ctx context.Context, d Deplacement) (res Resultat, err error) {
	res = Resultat{Verdict: NonAbouti, Archive: d.Archive}
	db, err := d.Partagee.Workspace(d.Ws)
	if err != nil {
		return res, err
	}
	var deja int64
	if err := d.Systeme.QueryRowContext(ctx, `SELECT COUNT(*) FROM veridian_espace_partage WHERE workspace_id = $1`, d.Ws).Scan(&deja); err != nil {
		return res, fmt.Errorf("placement : %w", err)
	}
	if deja > 0 {
		return res, errors.New("espace déjà placé dans la base partagée : rien à faire")
	}
	if d.DedieeAdm == nil || d.Admin == nil {
		return res, errors.New("base dédiée propriétaire et base partagée propriétaire requises")
	}
	nom, err := nomBase(ctx, d.DedieeAdm)
	if err != nil {
		return res, err
	}
	res.BaseGardee = nom

	gele := false
	basculee := false
	defer func() {
		if err != nil && gele && !basculee {
			if derr := degeler(context.Background(), d.DedieeAdm, nom); derr != nil {
				err = errors.Join(err, fmt.Errorf("DÉGEL ÉCHOUÉ, à faire à la main : %w", derr))
			}
		}
	}()

	gele = true // posé avant l'appel : un gel à moitié posé doit aussi être levé
	if err = geler(ctx, d.DedieeAdm, nom); err != nil {
		return res, fmt.Errorf("gel : %w", err)
	}
	if err = verifierPasDEnvoi(ctx, d.Dediee); err != nil {
		return res, err
	}
	var version int64
	if err = d.Admin.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0)::bigint FROM veridian_migrations`).Scan(&version); err != nil {
		return res, fmt.Errorf("version de la base partagée : %w", err)
	}

	if err = exporterVers(ctx, d); err != nil {
		return res, err
	}
	in, err := os.Open(d.Archive)
	if err != nil {
		return res, err
	}
	bilan, rerr := Restaurer(ctx, db, d.Ws, in, Options{Version: version})
	_ = in.Close()
	if rerr != nil {
		err = errors.Join(fmt.Errorf("restauration : %w", rerr), annuler(ctx, db, d.Systeme, d.Ws, false))
		return res, err
	}
	res.Lignes = bilan.Lignes

	orph, total, oerr := Orphelins(ctx, db, d.Ws)
	if oerr != nil || total > 0 {
		err = errors.Join(fmt.Errorf("clés étrangères après restauration : %d orphelin(s) %v %v", total, orph, oerr), annuler(ctx, db, d.Systeme, d.Ws, false))
		return res, err
	}

	rep, cerr := Comparer(ctx, d.Dediee, "", db, d.Ws)
	if cerr != nil || rep.Verdict != Identique {
		res.Verdict = rep.Verdict
		err = errors.Join(fmt.Errorf("comparaison %s : %v", rep.Verdict, cerr), annuler(ctx, db, d.Systeme, d.Ws, false))
		return res, err
	}
	res.Verdict = Identique

	n, derr := poserDeclencheurs(ctx, d.Dediee, db, d.Ws)
	res.Declencheurs = n
	if derr != nil {
		err = errors.Join(fmt.Errorf("déclencheurs : %w", derr), annuler(ctx, db, d.Systeme, d.Ws, false))
		return res, err
	}

	if berr := sharedspace.Born(ctx, d.Systeme, d.Ws); berr != nil {
		err = errors.Join(fmt.Errorf("bascule du placement : %w", berr), annuler(ctx, db, d.Systeme, d.Ws, false))
		return res, err
	}
	basculee = true
	controle, kerr := Comparer(ctx, d.Dediee, "", db, d.Ws)
	if kerr != nil || controle.Verdict != Identique {
		err = errors.Join(fmt.Errorf("contrôle après bascule %s : %v", controle.Verdict, kerr), annuler(ctx, db, d.Systeme, d.Ws, true))
		basculee = false
		return res, err
	}
	res.Retour = fmt.Sprintf("retour arrière : DELETE FROM veridian_espace_partage WHERE workspace_id = '%s' ; "+
		"effacer les lignes partagées ; espace degeler --base %s. La base dédiée %q reste en lecture seule et n'est jamais supprimée.",
		d.Ws, nom, nom)
	return res, nil
}

func nomBase(ctx context.Context, db *sql.DB) (string, error) {
	var nom string
	err := db.QueryRowContext(ctx, `SELECT current_database()`).Scan(&nom)
	return nom, err
}

// geler rend la base dédiée en lecture seule pour toutes les nouvelles transactions, coupe les sessions existantes
// (qui reviennent en lecture seule), puis attend qu'aucune transaction d'écriture ne reste ouverte.
// Un contrôle d'écriture est fait à la fin : le gel n'est pas déclaré, il est vérifié.
func geler(ctx context.Context, admin *sql.DB, nom string) error {
	if _, err := admin.ExecContext(ctx, `ALTER DATABASE `+pq.QuoteIdentifier(nom)+` SET default_transaction_read_only = on`); err != nil {
		return err
	}
	if _, err := admin.ExecContext(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`); err != nil {
		return fmt.Errorf("fin des sessions : %w", err)
	}
	for i := 0; i < 240; i++ {
		var ouvertes int
		if err := admin.QueryRowContext(ctx, `SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() AND backend_xid IS NOT NULL`).Scan(&ouvertes); err != nil {
			return err
		}
		if ouvertes == 0 {
			break
		}
		if i == 239 {
			return fmt.Errorf("%d transaction(s) d'écriture encore ouverte(s) après 2 minutes", ouvertes)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	// Contrôle : une écriture de test en transaction ne doit pas passer (lecture seule par défaut).
	var ro string
	if err := admin.QueryRowContext(ctx, `SELECT current_setting('default_transaction_read_only')`).Scan(&ro); err != nil {
		return err
	}
	if ro != "on" {
		return fmt.Errorf("lecture seule non posée (réglage lu : %q)", ro)
	}
	return nil
}

// degeler lève le gel : retour arrière uniquement (après une bascule, la base dédiée reste gelée par choix).
func degeler(ctx context.Context, admin *sql.DB, nom string) error {
	_, err := admin.ExecContext(ctx, `ALTER DATABASE `+pq.QuoteIdentifier(nom)+` RESET default_transaction_read_only`)
	return err
}

// Degeler : commande publique (retour arrière).
func Degeler(ctx context.Context, admin *sql.DB, nom string) error { return degeler(ctx, admin, nom) }

// NomBase : le nom de la base à laquelle la connexion est ouverte.
func NomBase(ctx context.Context, db *sql.DB) (string, error) { return nomBase(ctx, db) }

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

// verifierPasDEnvoi : pas de campagne en cours et pas de file d'envoi. Lu APRÈS le gel : la file ne peut plus se
// réserver une ligne, donc ce décompte est celui de la fin.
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

// poserDeclencheurs rebâtit, dans la base partagée, un déclencheur par automation ACTIVE de la base dédiée, à partir de
// l'automation (même générateur). Contrôle : mêmes noms de déclencheurs dédiés, même nombre de lignes partagées.
func poserDeclencheurs(ctx context.Context, dediee *sql.DB, db *sql.DB, ws string) (int, error) {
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
		if err := sharedtriggers.Poser(ctx, db, sharedtriggers.Declencheur{AutomationID: a.id, EventKind: kind,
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
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+sharedtriggers.Table+` WHERE workspace_id = $1`, ws).Scan(&partages); err != nil {
		return len(autos), err
	}
	if partages != int64(len(autos)) {
		return len(autos), fmt.Errorf("%d lignes de déclencheur partagé, %d automations actives", partages, len(autos))
	}
	return len(autos), nil
}

// annuler ramène la base partagée à l'état d'avant. La base dédiée n'est pas touchée.
func annuler(ctx context.Context, db *sql.DB, systeme *sql.DB, ws string, placed bool) error {
	var errs []error
	if placed {
		if _, err := systeme.ExecContext(ctx, `DELETE FROM veridian_espace_partage WHERE workspace_id = $1`, ws); err != nil {
			errs = append(errs, fmt.Errorf("retrait du placement : %w", err))
		}
	}
	if _, err := sharedschema.Delete(ctx, db, ws); err != nil {
		errs = append(errs, fmt.Errorf("effacement des lignes partagées : %w", err))
	}
	return errors.Join(errs...)
}
