// Package evenementshub porte le contenu des événements que l'espace envoie au Hub par l'abonnement webhook (fiche 129) :
//   - message.received : un mail reçu, avec son origine (`origine`: notre envoi rattaché, ou le dernier envoi à ce contact
//     fait avant la réception) et, s'il existe, son intérêt ;
//   - message.classified : l'étiquette d'intérêt posée (ou changée) sur un mail reçu. Éteint par défaut : il ne part que pour
//     un abonnement dont event_types le demande.
//
// Une seule définition du contenu, en SQL : le déclencheur (à chaque mail reçu ou classé) et le rejeu administratif appellent
// les mêmes fonctions veridian_evh_payload_*. Ils ne peuvent pas diverger.
//
// Dépendances : dedupsql (clé Message-ID, nom de l'en-tête Sieve). Ce paquet n'importe ni mailbox ni les migrations.
package evenementshub

import (
	"strings"

	"github.com/Notifuse/notifuse/internal/veridian/mailbox/dedupsql"
	"github.com/Notifuse/notifuse/internal/veridian/mxauth"
)

// Noms des événements (enveloppe `type` et `event_types` de l'abonnement).
const (
	EventReceived   = "message.received"
	EventClassified = "message.classified"
)

// VerifiedSenderCol : colonne (V110) qui dit si l'expéditeur d'un mail reçu sur le port 25 a été vérifié à l'arrivée (même
// garde que le repli faible de la détection de réponses : mxauth.FallbackAllowed). TRUE = vérifié, FALSE = non vérifié,
// NULL = historique : vérifié seulement si la boîte n'est pas celle du port 25 (préfixe « mx: »).
const VerifiedSenderCol = "expediteur_verifie"

// midNewExpr : la clé Message-ID « mid: » sur la ligne NEW du déclencheur, et sur la ligne m de la fonction de charge utile.
// Source unique : dedupsql.MidKeyExpr.
func midExpr(alias string) string {
	return strings.ReplaceAll(dedupsql.MidKeyExpr, "message_id", alias+".message_id")
}

// sieveKey : en-tête posé par la redirection Sieve (copie, jamais notifiée).
var sieveKey = "'" + dedupsql.SieveHeader + "'"

// Statements : la migration V110 (additive, idempotente), dans l'ordre. Lot « EvHub ».
// Ordre : colonne, index, fonctions (lues par les déclencheurs), puis déclencheurs.
var Statements = []string{
	`ALTER TABLE veridian_mail_message ADD COLUMN IF NOT EXISTS ` + VerifiedSenderCol + ` BOOLEAN`,
	`CREATE INDEX IF NOT EXISTS idx_vmm_dernier_envoi ON veridian_mail_message (contact_email, occurred_at DESC)
		WHERE direction = 'out' AND kind = 'sent'`,

	// Origine : lien (notre envoi rattaché par Message-ID ou sent_ref, comme originesOf), à défaut le dernier envoi à ce contact
	// fait AVANT la réception. Le dernier envoi n'est jamais retenu pour un expéditeur non vérifié du port 25.
	`CREATE OR REPLACE FUNCTION veridian_evh_origine(m veridian_mail_message) RETURNS jsonb LANGUAGE sql STABLE AS $$
	SELECT COALESCE(
		(SELECT jsonb_build_object('mode', 'lien', 'message_id', o.id, 'occurred_at', o.occurred_at)
			FROM veridian_mail_message o
			WHERE m.link IS NOT NULL AND o.direction = 'out' AND o.kind = 'sent'
				AND (o.id = m.link->>'sent_message_id' OR o.sent_ref = m.link->>'sent_message_id')
			LIMIT 1),
		(SELECT jsonb_build_object('mode', 'dernier_envoi', 'message_id', o.id, 'occurred_at', o.occurred_at)
			FROM veridian_mail_message o
			WHERE m.direction = 'in'
				AND (m.` + VerifiedSenderCol + ` IS TRUE
					OR (m.` + VerifiedSenderCol + ` IS NULL AND COALESCE(m.mailbox_integration_id, '') NOT LIKE '` + mxauth.SourceID + `:%'))
				AND o.direction = 'out' AND o.kind = 'sent'
				AND o.contact_email = m.contact_email AND o.occurred_at < m.occurred_at
			ORDER BY o.occurred_at DESC
			LIMIT 1))
	$$`,

	// Charge utile de message.received : la forme du V85, plus origine (absente s'il n'y a pas d'envoi), interest_label et
	// interest_at (absents tant que le mail n'est pas classé).
	`CREATE OR REPLACE FUNCTION veridian_evh_payload_received(m veridian_mail_message) RETURNS jsonb LANGUAGE sql STABLE AS $$
	SELECT jsonb_build_object(
		'message_id', m.id,
		'rfc_message_id', btrim(substr(` + midExpr("m") + `, 5), '<>'),
		'kind', m.kind,
		'match_type', m.link->>'match_type',
		'direction', m.direction,
		'profile_id', m.profile_id,
		'email', m.contact_email,
		'thread_id', m.thread_id,
		'subject', m.subject,
		'from', m.from_addr,
		'from_name', m.from_name,
		'attachment_count', jsonb_array_length(m.attachments),
		'sent_message_id', m.link->>'sent_message_id',
		'event_timestamp', m.occurred_at
	) || jsonb_strip_nulls(jsonb_build_object('origine', veridian_evh_origine(m)))
	  || jsonb_strip_nulls(jsonb_build_object('interest_label', m.interest_label, 'interest_at', m.interest_at))
	$$`,

	// Charge utile de message.classified : exactement trois champs (contrat Hub).
	`CREATE OR REPLACE FUNCTION veridian_evh_payload_classified(m veridian_mail_message) RETURNS jsonb LANGUAGE sql STABLE AS $$
	SELECT jsonb_build_object('message_id', m.id, 'interest_label', m.interest_label, 'interest_at', m.interest_at)
	$$`,

	// Déclencheur message.received (remplace le V77/V85). Même filtrage qu'avant : pas de copie Sieve, pas de mail déjà signalé
	// par une autre boîte. La charge utile vient de la fonction partagée ; une panne n'empêche ni le mail ni l'étiquette.
	`CREATE OR REPLACE FUNCTION webhook_mail_message_trigger()
	RETURNS TRIGGER AS $$
	DECLARE
		sub RECORD;
		payload JSONB;
		mid TEXT;
	BEGIN
		IF NEW.direction <> 'in' OR jsonb_exists(NEW.headers, ` + sieveKey + `) THEN
			RETURN NEW;
		END IF;
		BEGIN
			mid := ` + midExpr("NEW") + `;
			IF mid IS NOT NULL AND EXISTS (
				SELECT 1 FROM veridian_mail_message o
				WHERE o.dedup_key = mid AND o.direction = 'in' AND o.id <> NEW.id AND NOT jsonb_exists(o.headers, ` + sieveKey + `)
			) THEN
				RETURN NEW;
			END IF;
			payload := veridian_evh_payload_received(NEW);
			FOR sub IN
				SELECT id FROM webhook_subscriptions
				WHERE enabled = true AND 'message.received' = ANY(ARRAY(SELECT jsonb_array_elements_text(settings->'event_types')))
			LOOP
				INSERT INTO webhook_deliveries (id, subscription_id, event_type, payload, status, attempts, max_attempts, next_attempt_at)
				VALUES (gen_random_uuid()::text, sub.id, 'message.received', payload, 'pending', 0, 10, NOW());
			END LOOP;
		EXCEPTION WHEN OTHERS THEN
			RAISE WARNING 'webhook message.received ignoré: %', SQLERRM;
		END;
		RETURN NEW;
	END;
	$$ LANGUAGE plpgsql`,

	// Déclencheur message.classified : pose d'une étiquette (INSERT ou UPDATE qui la change), jamais pour une copie, jamais
	// sans étiquette. Éteint pour un abonnement qui ne le demande pas dans event_types.
	`CREATE OR REPLACE FUNCTION webhook_mail_message_classified_trigger()
	RETURNS TRIGGER AS $$
	DECLARE
		sub RECORD;
		payload JSONB;
		mid TEXT;
	BEGIN
		IF NEW.direction <> 'in' OR NEW.duplicate_of IS NOT NULL OR NEW.interest_label IS NULL OR jsonb_exists(NEW.headers, ` + sieveKey + `) THEN
			RETURN NEW;
		END IF;
		BEGIN
			-- Même règle que message.received à son arrivée : une copie (même Message-ID, arrivée antérieure, hors Sieve) n'émet
			-- rien, même si duplicate_of n'est pas encore posé (ingestion en deux temps).
			mid := ` + midExpr("NEW") + `;
			IF mid IS NOT NULL AND EXISTS (
				SELECT 1 FROM veridian_mail_message o
				WHERE o.dedup_key = mid AND o.direction = 'in' AND o.seq < NEW.seq AND NOT jsonb_exists(o.headers, ` + sieveKey + `)
			) THEN
				RETURN NEW;
			END IF;
			payload := veridian_evh_payload_classified(NEW);
			FOR sub IN
				SELECT id FROM webhook_subscriptions
				WHERE enabled = true AND 'message.classified' = ANY(ARRAY(SELECT jsonb_array_elements_text(settings->'event_types')))
			LOOP
				INSERT INTO webhook_deliveries (id, subscription_id, event_type, payload, status, attempts, max_attempts, next_attempt_at)
				VALUES (gen_random_uuid()::text, sub.id, 'message.classified', payload, 'pending', 0, 10, NOW());
			END LOOP;
		EXCEPTION WHEN OTHERS THEN
			RAISE WARNING 'webhook message.classified ignoré: %', SQLERRM;
		END;
		RETURN NEW;
	END;
	$$ LANGUAGE plpgsql`,
	`CREATE OR REPLACE TRIGGER webhook_mail_message_classe_ins AFTER INSERT ON veridian_mail_message FOR EACH ROW
		WHEN (NEW.interest_label IS NOT NULL) EXECUTE FUNCTION webhook_mail_message_classified_trigger()`,
	`CREATE OR REPLACE TRIGGER webhook_mail_message_classe_maj AFTER UPDATE OF interest_label ON veridian_mail_message FOR EACH ROW
		WHEN (NEW.interest_label IS NOT NULL AND NEW.interest_label IS DISTINCT FROM OLD.interest_label)
		EXECUTE FUNCTION webhook_mail_message_classified_trigger()`,
}
