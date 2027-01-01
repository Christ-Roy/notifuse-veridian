package sharedschema

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lib/pq"
)

// Gel d'un espace dans la base partagée : un déclencheur PAR INSTRUCTION sur chaque table d'espace refuse toute écriture
// de l'espace gelé (SQLSTATE 25006). Posé par Transform, donc présent sur toute table que la transformation traite.
// La fonction et la table sont définies ici (et non dans sharedmove) pour que Transform puisse les poser sans cycle.

// GelTable : la table des espaces gelés, dans la base partagée. Le rôle applicatif la lit, ne l'écrit jamais.
const GelTable = "veridian_espace_gel"

// GelFunction : la fonction du déclencheur.
const GelFunction = "veridian_gel_controle"

// gelPrefixe : préfixe des noms de déclencheurs de gel (un par table d'espace).
const gelPrefixe = "veridian_gel_"

var gelStatements = []string{
	`CREATE TABLE IF NOT EXISTS ` + GelTable + ` (
		workspace_id TEXT PRIMARY KEY,
		depuis       TIMESTAMPTZ NOT NULL DEFAULT now(),
		outil        TEXT NOT NULL
	)`,
	// Deux phases (expand) : « vidange » refuse seulement la prise en charge d'un envoi ; « gel » refuse toute écriture.
	// Les lignes existantes valent « gel » : le comportement d'avant est conservé.
	`ALTER TABLE ` + GelTable + ` ADD COLUMN IF NOT EXISTS phase TEXT NOT NULL DEFAULT 'gel'`,
	// Lecture seule pour le rôle applicatif, et seulement la ligne de son espace. Aucune écriture : la table n'a pas de
	// déclencheur de gel (exclue du catalogue), et le propriétaire, seul, la modifie. Le propriétaire contourne la politique.
	`ALTER TABLE ` + GelTable + ` ENABLE ROW LEVEL SECURITY`,
	// Créée une seule fois : la recréer à chaque passage toucherait un objet hors de la table neuve (suite de la transformation).
	`DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_policies WHERE schemaname = 'public' AND tablename = 'veridian_espace_gel' AND policyname = 'veridian_gel_lecture') THEN
			CREATE POLICY veridian_gel_lecture ON veridian_espace_gel FOR SELECT USING (workspace_id = NULLIF(current_setting('app.workspace_id', true), ''));
		END IF;
	END $$`,
	`REVOKE ALL ON ` + GelTable + ` FROM PUBLIC`,
	`CREATE OR REPLACE FUNCTION ` + GelFunction + `() RETURNS trigger LANGUAGE plpgsql AS $f$
DECLARE ws TEXT := NULLIF(current_setting('app.workspace_id', true), '');
BEGIN
	IF ws IS NULL THEN
		RETURN NULL; -- pas d'espace dans la session : le propriétaire, la maintenance
	END IF;
	-- Sans verrou consultatif : une lecture de la ligne de gel par sa clé. Le gel attend les écritures déjà ouvertes
	-- (voir sharedmove.attendreTransactions). La phase « vidange » ne refuse rien ici : voir veridian_gel_prise.
	IF EXISTS (SELECT 1 FROM ` + GelTable + ` WHERE workspace_id = ws AND phase = 'gel') THEN
		RAISE EXCEPTION 'espace gelé : réessayer après le déplacement' USING ERRCODE = '25006';
	END IF;
	RETURN NULL;
END $f$`,
	// Phase « vidange » : une PRISE EN CHARGE d'envoi (passage à « processing », ou reprise qui incrémente attempts) est
	// refusée dès qu'une ligne de gel existe, quelle que soit la phase. Le reste s'écrit : le marquage après envoi, l'historique
	// et l'automation. Ligne à ligne, et seulement sur email_queue.
	`CREATE OR REPLACE FUNCTION veridian_gel_prise() RETURNS trigger LANGUAGE plpgsql AS $f$
DECLARE ws TEXT := NULLIF(current_setting('app.workspace_id', true), ''); prise BOOLEAN;
BEGIN
	IF ws IS NULL THEN
		RETURN NEW;
	END IF;
	IF TG_OP = 'INSERT' THEN
		prise := TRUE;
	ELSE
		prise := OLD.status IS DISTINCT FROM 'processing' OR NEW.attempts IS DISTINCT FROM OLD.attempts;
	END IF;
	IF prise AND EXISTS (SELECT 1 FROM ` + GelTable + ` WHERE workspace_id = ws) THEN
		RAISE EXCEPTION 'espace en déplacement : prise en charge d un envoi refusée' USING ERRCODE = '25006';
	END IF;
	RETURN NEW;
END $f$`,
	// Créé une fois, seulement s'il manque : un CREATE TRIGGER prend un verrou sur email_queue.
	`DO $$ BEGIN
		IF to_regclass('public.email_queue') IS NOT NULL AND NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'public.email_queue'::regclass AND tgname = 'veridian_gel_prise' AND NOT tgisinternal) THEN
			CREATE TRIGGER veridian_gel_prise BEFORE INSERT OR UPDATE ON public.email_queue FOR EACH ROW WHEN (NEW.status = 'processing') EXECUTE FUNCTION veridian_gel_prise();
		END IF;
	END $$`,
}

// GelTriggerName : le nom du déclencheur de gel d'une table. Erreur si le nom dépasse la limite PostgreSQL (63).
func GelTriggerName(table string) (string, error) {
	nom := gelPrefixe + table
	if len(nom) > 63 {
		return "", fmt.Errorf("gel : nom de déclencheur trop long pour %s", table)
	}
	return nom, nil
}

// ensureGel ne pose QUE ce que SansGel signale : la table et la fonction si une table manque, puis le déclencheur des
// seules tables qui n'en ont pas. Un CREATE TRIGGER prend un verrou sur la table : le faire à chaque démarrage, sur
// toutes les tables, ferait attendre les écritures de tous les espaces. lock_timeout court : un verrou qui ne vient pas
// rend une erreur visible plutôt qu'une attente.
func ensureGel(ctx context.Context, q querier, rels []relation) error {
	sans, err := SansGel(ctx, q)
	if err != nil {
		return err
	}
	// Les instructions de gelStatements sont idempotentes (sans verrou de table) : on les rejoue à chaque passage, pour qu'une
	// installation déjà faite reçoive une fonction ou une colonne nouvelles. Les déclencheurs par table, eux, ne se posent
	// que s'ils manquent.
	if _, err := q.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		return fmt.Errorf("gel : délai de verrou : %w", err)
	}
	for _, s := range gelStatements {
		if _, err := q.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("gel : %w", err)
		}
	}
	if len(sans) == 0 {
		return nil
	}
	manque := map[string]bool{}
	for _, nom := range sans {
		manque[nom] = true
	}
	for _, r := range rels {
		if !manque[r.name] {
			continue
		}
		nom, err := GelTriggerName(r.name)
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `CREATE OR REPLACE TRIGGER `+pq.QuoteIdentifier(nom)+
			` BEFORE INSERT OR UPDATE OR DELETE ON `+qualified(r.name)+
			` FOR EACH STATEMENT EXECUTE FUNCTION `+GelFunction+`()`); err != nil {
			return fmt.Errorf("gel de %s : %w", r.name, err)
		}
	}
	return nil
}

// SansGel rend les tables d'espace (qui portent workspace_id) qui n'ont PAS leur déclencheur de gel. Vide = conforme.
func SansGel(ctx context.Context, q querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT c.relname::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND c.relname NOT IN ('`+LedgerTable+`', '`+GelTable+`')
		AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'workspace_id' AND NOT a.attisdropped)
		AND NOT EXISTS (SELECT 1 FROM pg_trigger t WHERE t.tgrelid = c.oid AND t.tgname = '`+gelPrefixe+`' || c.relname
			AND NOT t.tgisinternal AND t.tgenabled <> 'D' AND (t.tgtype & 1) = 0 AND (t.tgtype & 2) = 2
			AND t.tgfoid::regproc::text = '`+GelFunction+`')
		ORDER BY c.relname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var nom string
		if err := rows.Scan(&nom); err != nil {
			return nil, err
		}
		out = append(out, nom)
	}
	return out, rows.Err()
}

// InstallGel pose le gel sur les tables d'espace de la base (celles qui portent workspace_id) et donne au rôle applicatif
// la lecture de la table de gel. À rejouer après une migration qui crée une table d'espace (Transform le fait déjà).
func InstallGel(ctx context.Context, db *sql.DB, appRole string) error {
	rels, err := listRelations(ctx, db)
	if err != nil {
		return err
	}
	var space []relation
	for _, r := range rels {
		col, err := workspaceColumn(ctx, db, r.oid)
		if err != nil {
			return err
		}
		if col.exists {
			space = append(space, r)
		}
	}
	if err := ensureGel(ctx, db, space); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `GRANT SELECT ON `+GelTable+` TO `+pq.QuoteIdentifier(appRole))
	return err
}
