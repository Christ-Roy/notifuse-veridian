// Package sharedtriggers remplace, dans la base partagée, les déclencheurs PostgreSQL créés un par automation (fiche 119, lot C).
//
// Base dédiée : activer une automation crée une fonction et un déclencheur sur contact_timeline. Dans la base partagée, c'est
// impossible et dangereux : le rôle applicatif n'est pas propriétaire, chaque événement de chaque client évaluerait les
// déclencheurs de tous les autres, et la table serait verrouillée à chaque activation. Ici, l'automation active est une LIGNE de
// veridian_automation_declencheur, isolée par espace comme toute autre, et un seul déclencheur commun lit celles de l'espace.
package sharedtriggers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Table : les automations actives de la base partagée. workspace_id est ajouté par sharedschema.Transform.
const Table = "veridian_automation_declencheur"

// Statements : à jouer par le propriétaire AVANT sharedschema.Transform. Rejouables.
//
// condition est le texte que le générateur met dans le WHEN d'un déclencheur ordinaire ; il y nomme la ligne « NEW ». La
// sous-requête nommée new lui donne exactement la même ligne, sans réécrire une lettre de la condition.
var Statements = []string{
	`CREATE TABLE IF NOT EXISTS ` + Table + ` (
		automation_id VARCHAR(36) NOT NULL,
		event_kind    TEXT NOT NULL,
		condition     TEXT NOT NULL,
		root_node_id  VARCHAR(36) NOT NULL,
		frequency     VARCHAR(20) NOT NULL,
		updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		CONSTRAINT ` + Table + `_pkey PRIMARY KEY (automation_id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_` + Table + `_kind ON ` + Table + ` (event_kind)`,
	`CREATE OR REPLACE FUNCTION veridian_automation_declenche() RETURNS TRIGGER LANGUAGE plpgsql AS $f$
DECLARE r RECORD; ok BOOLEAN;
BEGIN
	FOR r IN SELECT automation_id, condition, root_node_id, frequency FROM ` + Table + `
		WHERE workspace_id = NEW.workspace_id AND event_kind = NEW.kind ORDER BY automation_id
	LOOP
		EXECUTE 'SELECT (' || r.condition || ') FROM (SELECT ($1).*) AS new' INTO ok USING NEW;
		IF ok THEN
			PERFORM automation_enroll_contact(r.automation_id, NEW.email, r.root_node_id, r.frequency);
		END IF;
	END LOOP;
	RETURN NEW;
END $f$`,
	// Le nom garde l'ordre des déclencheurs par automation (automation_trigger_… passe avant contact_timeline_queue_trigger).
	`CREATE OR REPLACE TRIGGER automation_trigger_commun AFTER INSERT ON contact_timeline
		FOR EACH ROW EXECUTE FUNCTION veridian_automation_declenche()`,
}

// Execer : la base d'un espace, ou une transaction.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Declencheur : ce qu'une automation active surveille.
type Declencheur struct {
	AutomationID string
	EventKind    string // valeur exacte de contact_timeline.kind
	Condition    string // texte du WHEN, produit par AutomationTriggerGenerator, jamais par l'utilisateur
	RootNodeID   string
	Frequency    string
}

// Poser active ou remplace le déclencheur d'une automation. La condition est éprouvée tout de suite : une condition que PostgreSQL
// refuse doit faire échouer l'activation, comme un CREATE TRIGGER, et jamais le prochain événement d'un contact.
func Poser(ctx context.Context, db Execer, d Declencheur) error {
	if d.AutomationID == "" || d.EventKind == "" || d.Condition == "" || d.RootNodeID == "" {
		return errors.New("déclencheur partagé : automation, événement, condition et premier nœud sont requis")
	}
	if d.Frequency == "" {
		d.Frequency = "every_time"
	}
	if _, err := db.ExecContext(ctx, `SELECT (`+d.Condition+`) FROM (SELECT (NULL::contact_timeline).*) AS new`); err != nil {
		return fmt.Errorf("déclencheur partagé : condition refusée : %w", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO `+Table+` (automation_id, event_kind, condition, root_node_id, frequency)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT `+Table+`_pkey DO UPDATE SET event_kind = EXCLUDED.event_kind, condition = EXCLUDED.condition,
			root_node_id = EXCLUDED.root_node_id, frequency = EXCLUDED.frequency, updated_at = NOW()`,
		d.AutomationID, d.EventKind, d.Condition, d.RootNodeID, d.Frequency); err != nil {
		return fmt.Errorf("déclencheur partagé : %w", err)
	}
	return nil
}

// Retirer désactive le déclencheur d'une automation. Absent : rien à faire, comme DROP TRIGGER IF EXISTS.
func Retirer(ctx context.Context, db Execer, automationID string) error {
	if _, err := db.ExecContext(ctx, `DELETE FROM `+Table+` WHERE automation_id = $1`, automationID); err != nil {
		return fmt.Errorf("déclencheur partagé : %w", err)
	}
	return nil
}
