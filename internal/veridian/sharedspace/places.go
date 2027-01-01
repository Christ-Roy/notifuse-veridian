// Package sharedspace dit où vit un espace (base dédiée ou base partagée) et fait sa vie dans la base partagée : naissance,
// effacement (fiche 119, étape 4). La vérité est la table système veridian_espace_partage ; un espace absent a sa base à lui.
package sharedspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// State : où vit un espace.
type State int

const (
	Dedicated State = iota // sa propre base
	Shared                 // la base partagée
	Erasing                // supprimé, ses lignes s'effacent : plus aucune connexion ne lui est donnée
)

const (
	etatActif  = "actif"
	etatEfface = "efface"

	// Refresh : âge maximal du cache. Un autre exemplaire voit donc une naissance ou un effacement au plus tard après ce délai.
	Refresh = 5 * time.Second
	// stale : au-delà, un cache qu'on ne sait plus rafraîchir ne vaut plus rien, on rend l'erreur.
	stale = time.Minute
)

// Statements : table système (migration Veridian).
var Statements = []string{`CREATE TABLE IF NOT EXISTS veridian_espace_partage (
	workspace_id TEXT PRIMARY KEY,
	etat         TEXT NOT NULL DEFAULT 'actif' CHECK (etat IN ('actif', 'efface')),
	depuis       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	efface_le    TIMESTAMPTZ NULL,
	vide_le      TIMESTAMPTZ NULL
)`}

// Places lit le placement des espaces, avec un cache court : la porte le demande à chaque requête.
type Places struct {
	db  *sql.DB
	now func() time.Time

	mu   sync.Mutex
	at   time.Time
	byID map[string]State
}

// NewPlaces lit la base système db.
func NewPlaces(db *sql.DB) *Places { return &Places{db: db, now: time.Now} }

// State rend le placement d'un espace. certain : relire la base système si le cache ne le connaît pas (avant d'ouvrir, donc
// peut-être de créer, une base dédiée).
func (p *Places) State(ctx context.Context, workspaceID string, certain bool) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	age := p.now().Sub(p.at)
	s, known := p.byID[workspaceID]
	if p.byID != nil && age < Refresh && (known || !certain) {
		return s, nil
	}
	if err := p.load(ctx); err != nil {
		if p.byID != nil && age < stale && (known || !certain) {
			return s, nil
		}
		return Dedicated, err
	}
	return p.byID[workspaceID], nil
}

func (p *Places) load(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := p.db.QueryContext(ctx, `SELECT workspace_id, etat FROM veridian_espace_partage`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]State{}
	for rows.Next() {
		var id, etat string
		if err := rows.Scan(&id, &etat); err != nil {
			return err
		}
		m[id] = Shared
		if etat != etatActif {
			m[id] = Erasing
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	p.byID, p.at = m, p.now()
	return nil
}

// Living rend les espaces actifs de la base partagée.
func Living(ctx context.Context, system *sql.DB) ([]string, error) {
	rows, err := system.QueryContext(ctx, `SELECT workspace_id FROM veridian_espace_partage WHERE etat = $1 ORDER BY workspace_id`, etatActif)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ErrExists : l'identifiant vit déjà dans la base partagée, ou ses lignes s'effacent encore. Le reprendre donnerait à un
// nouveau client les données de l'ancien.
var ErrExists = errors.New("cet identifiant d'espace existe encore dans la base partagée")

// Born place un nouvel espace dans la base partagée. Rien d'autre à créer : les tables y sont déjà.
func Born(ctx context.Context, system *sql.DB, workspaceID string) error {
	res, err := system.ExecContext(ctx, `INSERT INTO veridian_espace_partage (workspace_id) VALUES ($1) ON CONFLICT (workspace_id) DO NOTHING`, workspaceID)
	if err != nil {
		return fmt.Errorf("placement de l'espace : %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %s", ErrExists, workspaceID)
	}
	return nil
}

// Erase marque un espace supprimé : plus aucune connexion ne lui est donnée (Refresh au plus tard), et Sweep efface ses lignes.
// Un espace absent de la table n'est pas une erreur. known = false : il a sa base à lui.
func Erase(ctx context.Context, system *sql.DB, workspaceID string) (known bool, err error) {
	res, err := system.ExecContext(ctx, `UPDATE veridian_espace_partage SET etat = 'efface', efface_le = COALESCE(efface_le, NOW()) WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		return false, fmt.Errorf("effacement de l'espace : %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil || n > 0 {
		return n > 0, err
	}
	// Espace ramené : sa ligne de placement a été retirée au retour, mais ses anciennes lignes restent dans la partagée
	// tant qu'un résidu le dit. La marque d'effacement est reposée ici, pour que le balayage les efface aussi.
	res, err = system.ExecContext(ctx, `INSERT INTO veridian_espace_partage (workspace_id, etat, efface_le)
		SELECT workspace_id, 'efface', NOW() FROM veridian_espace_residu WHERE workspace_id = $1
		ON CONFLICT (workspace_id) DO UPDATE SET etat = 'efface', efface_le = COALESCE(veridian_espace_partage.efface_le, NOW())`, workspaceID)
	if err != nil {
		return false, fmt.Errorf("marque d'effacement d'un espace ramené : %w", err)
	}
	n, err = res.RowsAffected()
	return n > 0, err
}

// Grace : délai entre la marque et l'effacement, puis entre deux passes. Il laisse finir ce qui était en vol sur l'autre
// exemplaire (cache de Refresh, puis une transaction coupée par le serveur après une minute d'inaction).
const Grace = 90 * time.Second

// Sweep efface les espaces marqués. Deux passes espacées de Grace : la seconde ne doit plus rien trouver, alors seulement
// l'identifiant est libéré. Rejouable à tout moment. erase rend le nombre de lignes effacées pour un espace.
func Sweep(ctx context.Context, system *sql.DB, erase func(ctx context.Context, workspaceID string) (int64, error)) (freed []string, err error) {
	rows, err := system.QueryContext(ctx, `SELECT workspace_id FROM veridian_espace_partage WHERE etat = $1
		AND COALESCE(vide_le, efface_le) < NOW() - make_interval(secs => $2) ORDER BY efface_le`, etatEfface, Grace.Seconds())
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var errs []error
	for _, id := range ids {
		n, err := erase(ctx, id)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s : %w", id, err))
			continue
		}
		var seen bool
		if err := system.QueryRowContext(ctx, `SELECT vide_le IS NOT NULL FROM veridian_espace_partage WHERE workspace_id = $1`, id).Scan(&seen); err != nil {
			errs = append(errs, err)
			continue
		}
		q := `UPDATE veridian_espace_partage SET vide_le = NOW() WHERE workspace_id = $1 AND etat = 'efface'`
		if seen && n == 0 {
			q = `DELETE FROM veridian_espace_partage WHERE workspace_id = $1 AND etat = 'efface'`
		}
		if _, err := system.ExecContext(ctx, q, id); err != nil {
			errs = append(errs, err)
			continue
		}
		if seen && n == 0 {
			freed = append(freed, id)
		}
	}
	return freed, errors.Join(errs...)
}
