package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	veridianmig "github.com/Notifuse/notifuse/internal/migrations/veridian"
	"github.com/Notifuse/notifuse/internal/veridian/platform"
	"github.com/Notifuse/notifuse/internal/veridian/sharedmove"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace"
	"github.com/Notifuse/notifuse/internal/veridian/sharedspace/boot"
	pkgDatabase "github.com/Notifuse/notifuse/pkg/database"
)

// Base partagée (fiche 119, étape 4) : préparation au démarrage, puis entretien par le chef. Éteinte sans VERIDIAN_SHARED_DB.

func init() {
	platform.Register(platform.Capability{Name: "base-partagee", Wire: veridianSharedConfigured, Start: veridianSharedUpkeep})
}

// veridianSharedConfigured : si des espaces vivent dans la base partagée et que le réglage manque, l'application ne démarre pas. L'exemplaire
// en place continue donc de servir, au lieu d'être remplacé par un autre qui montrerait des espaces vides.
func veridianSharedConfigured(h platform.Host) error {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	err := pkgDatabase.VeridianRequireDedicated(ctx, h.DB(), "")
	if err != nil && !errors.Is(err, pkgDatabase.ErrSharedNotConfigured) {
		// Lecture ratée : on ne sait pas. Le démarrage continue, chaque connexion refait ce contrôle et, elle, refuse si elle ne sait pas lire.
		h.Logger().WithField("error", err.Error()).Warn("base partagée : placement des espaces illisible au démarrage")
		return nil
	}
	return err
}

// veridianIsShared : l'espace vit-il dans la base partagée ? Un dépôt qui ne sait pas répondre (mocks) n'a que des bases dédiées.
func veridianIsShared(ctx context.Context, repo domain.WorkspaceRepository, id string) (bool, error) {
	p, ok := repo.(interface {
		VeridianIsShared(ctx context.Context, workspaceID string) (bool, error)
	})
	if !ok {
		return false, nil
	}
	return p.VeridianIsShared(ctx, id)
}

// veridianPrepareShared met la base partagée à jour. Un échec est journalisé, le démarrage continue : les espaces qui ont leur
// base ne doivent rien à celle-ci. Une naissance y vérifie elle-même que les tables répondent.
func (a *App) veridianPrepareShared(migs *veridianmig.Registry) {
	if !pkgDatabase.VeridianSharedEnabled() {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	res, err := func() (boot.Result, error) {
		ids, err := sharedspace.Living(ctx, a.db)
		if err != nil {
			return boot.Result{}, err
		}
		owner, err := pkgDatabase.VeridianSharedOwner(&a.config.Database)
		if err != nil {
			return boot.Result{}, err
		}
		defer func() { _ = owner.Close() }()
		return boot.Prepare(ctx, owner, pkgDatabase.VeridianSharedAppRole(), migs, ids)
	}()
	if err != nil {
		a.logger.WithField("error", err.Error()).Error("base partagée : préparation échouée, les espaces qui y vivent sont touchés")
		return
	}
	a.logger.Info(fmt.Sprintf("base partagée prête (créée : %t, migrations jouées : %v)", res.Created, res.Played))
}

// veridianSharedUpkeep : chaque minute, le chef efface les espaces supprimés ; toutes les six heures, il entretient les partitions.
func veridianSharedUpkeep(ctx context.Context, h platform.Host) error {
	if !pkgDatabase.VeridianSharedEnabled() || h.DB() == nil || h.Config() == nil {
		return nil
	}
	cm, err := pkgDatabase.GetConnectionManager()
	if err != nil {
		return err
	}
	eraser, ok := cm.(interface {
		VeridianSharedEraseRows(ctx context.Context, workspaceID string) (int64, error)
	})
	if !ok {
		return nil
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	var maintained time.Time
	var attente sharedspace.Waits
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		// Chaque exemplaire a ses connexions : la mesure se fait partout, pas seulement chez le chef.
		if p, ok := cm.(interface{ VeridianSharedStats() (sql.DBStats, bool) }); ok {
			if st, ouvert := p.VeridianSharedStats(); ouvert {
				attente.Report(st, h.Logger())
			}
		}
		if !h.IsLeader() {
			continue
		}
		freed, err := veridianSharedSweep(ctx, h, eraser.VeridianSharedEraseRows)
		if err != nil {
			h.Logger().WithField("error", err.Error()).Error("base partagée : effacement d'un espace supprimé à reprendre")
		}
		if len(freed) > 0 {
			h.Logger().WithField("workspaces", fmt.Sprint(freed)).Info("base partagée : espaces supprimés, plus aucune ligne")
		}
		if time.Since(maintained) < 6*time.Hour {
			continue
		}
		if err := veridianSharedMaintain(ctx, h); err != nil {
			h.Logger().WithField("error", err.Error()).Error("base partagée : entretien des partitions échoué, nouvel essai dans une minute")
			continue
		}
		maintained = time.Now()
	}
}

// veridianSharedSweep : levées des gels orphelins (bail échu, gel partagé d'un espace ramené et resté là), puis effacement
// des espaces marqués supprimés (gel d'effacement levé, lignes effacées, résidu retiré). Chaque levée écrit une ligne de
// journal en warn : un gel levé sans trace serait invisible.
func veridianSharedSweep(ctx context.Context, h platform.Host, effacerLignes func(context.Context, string) (int64, error)) ([]string, error) {
	cfg := &h.Config().Database
	log := h.Logger()
	owner, err := pkgDatabase.VeridianSharedOwner(cfg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = owner.Close() }()
	var ouverts []*sql.DB
	defer func() {
		for _, d := range ouverts {
			_ = d.Close()
		}
	}()
	adm := func(base string) (*sql.DB, error) {
		d, err := sql.Open("postgres", database.DSNBase(cfg, base))
		if err != nil {
			return nil, err
		}
		ouverts = append(ouverts, d)
		return d, nil
	}
	exp, err := sharedmove.LeverGelsExpires(ctx, h.DB(), adm)
	for _, b := range exp {
		log.WithField("base", b).Warn("base partagée : gel d'un déplacement au bail échu levé, la base dédiée reprend ses écritures")
	}
	if err != nil {
		log.WithField("error", err.Error()).Error("base partagée : levée des gels de déplacement échus à reprendre")
	}
	partages, err := sharedmove.LeverGelsPartagesEchusLeves(ctx, h.DB(), owner)
	for _, w := range partages {
		log.WithField("workspace", w).Warn("base partagée : gel partagé d'un espace ramené levé (bail échu, espace de retour dans sa base dédiée)")
	}
	if err != nil {
		log.WithField("error", err.Error()).Error("base partagée : levée des gels partagés échus à reprendre")
	}
	return sharedspace.Sweep(ctx, h.DB(), func(ctx context.Context, ws string) (int64, error) {
		n, err := sharedmove.EffacerEspaceSupprime(ctx, owner, h.DB(), ws, effacerLignes)
		if err != nil {
			log.WithFields(map[string]interface{}{"workspace": ws, "error": err.Error()}).Error("base partagée : effacement d'un espace supprimé à reprendre")
			return n, err
		}
		log.WithFields(map[string]interface{}{"workspace": ws, "lignes_effacees": n}).Warn("base partagée : gel d'effacement levé pour un espace supprimé, lignes effacées, résidu retiré")
		return n, nil
	})
}

func veridianSharedMaintain(ctx context.Context, h platform.Host) error {
	owner, err := pkgDatabase.VeridianSharedOwner(&h.Config().Database)
	if err != nil {
		return err
	}
	defer func(db *sql.DB) { _ = db.Close() }(owner)
	_, err = boot.Maintain(ctx, owner, pkgDatabase.VeridianSharedAppRole(), time.Now())
	return err
}
