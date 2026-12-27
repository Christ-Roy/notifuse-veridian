package classement

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Workspaces : les espaces et leur base (adaptateur fourni par le module).
type Workspaces interface {
	IDs(ctx context.Context) ([]string, error)
	DB(ctx context.Context, workspaceID string) (*sql.DB, error)
}

// maxEssais : au-delà, un domaine qui échoue sans cesse reste sans classe et ne consomme plus de lookup. Le journal le dit.
const maxEssais = 50

// Worker résout le MX des domaines d'entreprise vus à l'écriture (boucle de l'app, pas une tâche planifiée). Il ne fait
// que poser la classe que le trigger attend : même classifieur que l'envoi (suffixe, puis MX), même repli.
type Worker struct {
	WS         Workspaces
	Classifier *domain.VeridianMXClassifier
	Log        logger.Logger
	Tick       time.Duration // 30 s
	Batch      int           // domaines par espace et par passage (20)
	Leads      func() bool   // cette copie mène-t-elle ? Nil : oui. À deux copies, chaque domaine était cherché deux fois
}

// Run boucle jusqu'à l'arrêt du contexte.
func (w *Worker) Run(ctx context.Context) {
	if w.Tick <= 0 {
		w.Tick = 30 * time.Second
	}
	if w.Batch <= 0 {
		w.Batch = 20
	}
	t := time.NewTicker(w.Tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if w.Leads == nil || w.Leads() {
				w.Pass(ctx)
			}
		}
	}
}

// Pass fait un passage sur tous les espaces. Renvoie le nombre de domaines résolus.
func (w *Worker) Pass(ctx context.Context) int {
	ids, err := w.WS.IDs(ctx)
	if err != nil {
		w.logError(err, "liste des espaces")
		return 0
	}
	total := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			return total
		}
		db, err := w.WS.DB(ctx, id)
		if err != nil || db == nil {
			continue
		}
		n, err := ResolvePending(ctx, db, w.Classifier, w.Batch)
		if err != nil {
			w.logError(err, "classement MX de l'espace "+id)
			continue
		}
		total += n
	}
	return total
}

func (w *Worker) logError(err error, quoi string) {
	if w.Log != nil {
		w.Log.WithField("error", err.Error()).Error("Classement fournisseur : " + quoi)
	}
}

// ResolvePending résout jusqu'à batch domaines en attente d'un espace, puis pose la classe sur les contacts de chacun
// (UPDATE SET email = email : le trigger applique la règle, aucune seconde règle ici). Renvoie les domaines résolus.
func ResolvePending(ctx context.Context, db *sql.DB, c *domain.VeridianMXClassifier, batch int) (int, error) {
	rows, err := db.QueryContext(ctx, `SELECT domaine FROM `+NomTableDomaines+`
		WHERE classe IS NULL AND essais < $2 ORDER BY vu_at LIMIT $1`, batch, maxEssais)
	if err != nil {
		return 0, fmt.Errorf("domaines en attente: %w", err)
	}
	var doms []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return 0, err
		}
		doms = append(doms, d)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	resolved := 0
	for _, d := range doms {
		class, definitive := c.ResolveDomainClass(ctx, d)
		if !definitive {
			if _, err := db.ExecContext(ctx, `UPDATE `+NomTableDomaines+` SET essais = essais + 1 WHERE domaine = $1`, d); err != nil {
				return resolved, err
			}
			continue
		}
		if _, err := db.ExecContext(ctx, `UPDATE `+NomTableDomaines+` SET classe = $2, resolu_at = NOW()
			WHERE domaine = $1 AND classe IS NULL`, d, class); err != nil {
			return resolved, err
		}
		if _, err := db.ExecContext(ctx, `UPDATE contacts SET email = email
			WHERE `+fmt.Sprintf(domaineSQL, "email")+` = $1 AND COALESCE(btrim(custom_string_5), '') = ''`, d); err != nil {
			return resolved, fmt.Errorf("pose de la classe %s sur %s: %w", class, d, err)
		}
		resolved++
	}
	return resolved, nil
}
