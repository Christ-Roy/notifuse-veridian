package domain

// Veridian fork — Signal durable "a répondu" (Lot 3 sprint cold outbound,
// 2026-06-15) : "stop-on-reply".
//
// SOURCE DE VÉRITÉ du fait qu'un contact a répondu à un de nos envois. Posé par le
// reply-consumer (qui consomme l'IMAP du Lot 1), consommé par :
//   - le gate d'exit de séquence du Lot 9 (ColdReplyChecker.HasReplied) à chaque tick
//     de l'automation executor → sort le contact de la cadence dès qu'il a répondu,
//     y compris au beau milieu d'un délai de relance ;
//   - l'exit ACTIF immédiat des automations en cours (au moment de la détection).
//
// POURQUOI une table dédiée (et pas un custom field / un statut contact_lists) :
//   - custom_string_5 est DÉJÀ occupé (tag classe provider du tunnel cold) — collision.
//   - contact_lists.status ('active'/'unsubscribed'/'bounced'/'complained') porte la
//     sémantique d'ABONNEMENT à une liste, pas l'engagement d'un prospect ; y ajouter
//     'replied' polluerait le sens upstream et casserait IsTerminalContactListStatus.
//   - Un signal binaire durable, requêtable en O(1) par (workspace, email), idempotent
//     (ON CONFLICT DO NOTHING), survivant aux redémarrages worker, mérite sa table —
//     exactement comme veridian_imap_uid_seen (Lot 1) sert l'idempotence du poller, et
//     comme message_history sert le plafond journalier (V49) plutôt qu'un compteur RAM.
//
// Table WORKSPACE (pas système) : la donnée est métier-contact, elle vit dans la DB du
// workspace au même titre que contacts / contact_lists / message_history. Migration V51
// la crée via UpdateWorkspace (+ init.go pour les nouveaux workspaces).
//
// Idempotence métier (CRUCIALE) : le poller IMAP re-dispatche un UID si un consumer
// échoue ou si MarkSeen échoue. Donc MarkReplied DOIT être idempotent :
// re-poser le même signal ne fait rien (ON CONFLICT DO NOTHING), et l'exit de séquence
// associé est lui aussi idempotent (un contact déjà 'exited' ne re-déclenche rien).

import (
	"context"
	"time"
)

//go:generate mockgen -destination mocks/mock_veridian_contact_reply_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain VeridianContactReplyRepository

// VeridianContactReply matérialise le signal "ce contact a répondu" (1 ligne par
// contact ayant répondu au moins une fois). On garde le PREMIER signal (le plus ancien),
// ON CONFLICT DO NOTHING : la première réponse est celle qui sort le prospect de la
// cadence ; les réponses suivantes ne changent rien.
type VeridianContactReply struct {
	// ContactEmail : clé (normalisée lowercase). PK de la table (1 contact = 1 signal).
	ContactEmail string `json:"contact_email"`
	// RepliedAt : quand on a détecté la première réponse (Date du mail entrant, ou
	// now() si la Date est absente/aberrante — voir le consumer).
	RepliedAt time.Time `json:"replied_at"`
	// MatchType : par quel signal la réponse a été détectée (audit).
	MatchType VeridianReplyMatchType `json:"match_type"`
	// MatchedMessageID : l'id message_history de l'envoi cité (vide en fallback).
	MatchedMessageID string `json:"matched_message_id,omitempty"`
	// ReplyType : human / auto / challenge (migration V60). Vide = human (lignes
	// anterieures et appelants historiques).
	ReplyType VeridianReplyType `json:"reply_type,omitempty"`
}

// VeridianContactReplyRepository persiste et interroge le signal 'replied' (table
// WORKSPACE veridian_contact_reply, migration V51). Toutes les méthodes sont
// workspace-scoped (résolution de connexion via WorkspaceRepository.GetConnection).
type VeridianContactReplyRepository interface {
	// MarkReplied pose (idempotemment) le signal 'replied' pour un contact. ON
	// CONFLICT (contact_email) DO NOTHING : le premier signal gagne, re-poser ne
	// fait rien. Une erreur remonte au poller : l'UID reste non acquitté et sera
	// rejoué, ce qui rend le signal résilient aux pannes DB transitoires.
	//
	// Veridian fork (2026-10-06) : une ligne auto/challenge ne bloque pas une reponse
	// humaine ulterieure. Le conflit est resolu par promotion : si la ligne existante
	// n'est pas humaine et que la nouvelle l'est, elle la remplace ; sinon le premier
	// signal gagne.
	MarkReplied(ctx context.Context, workspaceID string, reply *VeridianContactReply) error

	// HasReplied retourne true si le contact `email` a déjà répondu EN HUMAIN
	// (reply_type = 'human'). Un auto-repondeur ou un defi anti-spam ne compte pas :
	// c'est ce qui evite de sortir de sequence un prospect qui n'a rien repondu.
	// (Ancien libelle : « déjà été marqué 'replied' ».)
	// Consommé par le ColdReplyChecker du Lot 9 (gate d'exit) ET par le consumer pour
	// court-circuiter un re-dispatch (fast-path idempotent). `email` est normalisé
	// lowercase par le caller.
	HasReplied(ctx context.Context, workspaceID, email string) (bool, error)

	// Bloque dit si les envois commerciaux vers `email` doivent être arrêtés. C'est le SEUL prédicat que les gardes
	// d'envoi lisent (séquence, campagne, porte d'exécution des automations, sonde de relance). Bloqué = une réponse
	// humaine existe (réponse rangée ou reçue) ET qu'aucune levée ne couvre la réponse la plus récente, ET qu'il n'y a
	// pas d'opposition active. Une levée ne vaut que pour la réponse qu'elle a vue : une réponse plus récente bloque.
	// En cas d'erreur de lecture, le résultat est true avec l'erreur : l'appelant ne part pas (réessai).
	// HasReplied reste « a répondu » : stats et idempotence, qui n'arrêtent rien.
	Bloque(ctx context.Context, workspaceID, email string) (bool, error)

	// CountRepliedSince compte les contacts ayant répondu dans la fenêtre
	// [since, until[ (replied_at >= since AND replied_at < until). Sert le KPI
	// reply rate du dashboard (ticket 2026-06-16). Bornes optionnelles :
	// since.IsZero() = pas de borne basse, until.IsZero() = pas de borne haute
	// → tout l'historique. 1 ligne = 1 contact ayant répondu ≥1 fois, donc ce
	// compte est un nombre de contacts uniques ayant répondu sur la période.
	//
	// PK = contact_email seul (pas d'index sur replied_at) → seq-scan sur le
	// volume cold quotidien d'un workspace, négligeable. Si ça devient chaud,
	// ajouter un index (replied_at) en migration additive — pas avant mesure
	// (même posture que le daily cap V49).
	CountRepliedSince(ctx context.Context, workspaceID string, since, until time.Time) (int, error)

	// CountHumanRepliedSince : comme CountRepliedSince, restreint aux reponses
	// humaines (reply_type = 'human'). Numerateur du taux de reponse affiche.
	CountHumanRepliedSince(ctx context.Context, workspaceID string, since, until time.Time) (int, error)
}
