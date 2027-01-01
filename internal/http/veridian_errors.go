package http

import (
	"encoding/json"
	"net/http"
)

// Codes d'erreur machine-readable exposes par les endpoints Veridian.
//
// Source de verite : CONTRAT-HUB.md sec. 5.10. La liste est figee : tout nouveau
// code doit etre ajoute ici ET dans le contrat Hub avant utilisation.
const (
	ErrCodeInvalidPayload    = "invalid_payload"
	ErrCodeUnauthorized      = "unauthorized"
	ErrCodeForbidden         = "forbidden"
	ErrCodeMethodNotAllowed  = "method_not_allowed"
	ErrCodeTenantNotFound    = "tenant_not_found"
	ErrCodeTenantSoftDeleted = "tenant_soft_deleted"
	ErrCodeOwnerMismatch     = "owner_mismatch"
	ErrCodeQuotaExceeded     = "quota_exceeded"
	ErrCodePlanNotFound      = "plan_not_found"
	ErrCodePlanLocked        = "plan_locked"
	// ErrCodeInvalidPlan : `plan` hors enum canonique
	// {free, pro, business, enterprise}. Cf CONTRAT-BILLING §3.4.2 + §3.6.
	ErrCodeInvalidPlan            = "invalid_plan"
	ErrCodeUserNotFound           = "user_not_found"
	ErrCodeApiKeyMultiWorkspace   = "api_key_multi_workspace"
	ErrCodeApiKeyNoWorkspace      = "api_key_no_workspace"
	ErrCodeIdempotencyKeyMismatch = "idempotency_key_mismatch"
	ErrCodePurgeNotEligible       = "purge_not_eligible"
	ErrCodePaywallUnavailable     = "paywall_unavailable"
	// ErrCodeStagingOnly : route de recette appelée hors recette, refus volontaire (403, 25/12/2026). Un 503 laissait
	// croire à une panne dans la mesure de fiabilité.
	ErrCodeStagingOnly   = "staging_only"
	ErrCodeInternalError = "internal_error"
	// === attach-member (2026-05-21) ===
	ErrCodeTenantSuspended  = "tenant_suspended"
	ErrCodeInvalidRole      = "invalid_role"
	ErrCodeUserRoleConflict = "user_role_conflict"
	// === v1.3 multi-membre (2026-05-19) ===
	// CONTRAT-HUB §5.19.1 : remove-member refuse de retirer l'owner.
	// L'appelant doit utiliser transfer-owner (§5.16) au prealable.
	ErrCodeCannotRemoveOwner = "cannot_remove_owner"
	// === résilience billing Hub (V39, 2026-05-21) ===
	// ErrCodeHubSyncDead est retourné par le middleware paywall quand
	// last_hub_sync_at > 72h (Hub considéré mort). Distinct de ErrCodePaywallUnavailable
	// (erreur DB) et de ErrCodeTenantSoftDeleted (décision business Hub) :
	// ici c'est un incident infra Hub (pas une décision business).
	// Le Hub peut lever cette dégradation en envoyant n'importe quelle mutation
	// (Touch, UpdatePlan, etc.) qui appellera TouchHubSync et rafraîchira le timestamp.
	ErrCodeHubSyncDead = "hub_sync_dead"
	// === Couche 4 Bounce OAuth Hub (CONTRAT-HUB §6bis.8.3) ===
	// ErrCodeUserNotInApp est retourné par POST /api/sso/issue-magic-link
	// quand l'user authentifié par le Hub n'a aucun workspace local. Le Hub
	// redirige alors vers /dashboard?app=notifuse&hint=signup (flow §6bis.8.2).
	// Pas d'auto-création de workspace cote app (anti-pattern §6bis.2).
	ErrCodeUserNotInApp      = "user_not_in_app"
	ErrCodeHubUserIDMismatch = "hub_user_id_mismatch"
	// === Freeze member per-user (CONTRAT-HUB §5.21, 2026-05-25) ===
	// ErrCodeCannotFreezeOwner : refus de freeze l'owner du workspace
	// (la chaine d'admin du tenant serait cassee). Le caller doit
	// transfer-owner avant de freeze.
	ErrCodeCannotFreezeOwner = "cannot_freeze_owner"
	// ErrCodeUserNotMember : freeze/unfreeze sur un user qui n'est pas
	// membre du workspace. Distinct de tenant_not_found (workspace existe
	// mais user pas dedans).
	ErrCodeUserNotMember = "user_not_member"
	// ErrCodeMemberAlreadyFrozen : freeze appele sur un user deja frozen
	// (idempotent côté repo, le handler renvoie 409 pour signaler au Hub
	// qu'il ne devrait pas re-emettre le webhook).
	ErrCodeMemberAlreadyFrozen = "member_already_frozen"
	// ErrCodeUserFrozen : retourne par le middleware paywall per-user
	// quand un user frozen tente une ecriture. 402 avec unfreeze_url pour
	// que le client puisse rediriger l'utilisateur vers le Hub.
	ErrCodeUserFrozen = "user_frozen"
)

// VeridianErrorResponse est le format d'erreur additif des endpoints Veridian.
//
// Champ `error` (message humain) est conserve pour retro-compat client Hub
// (cf. veridian-hub/lib/notifuse/client.ts:243 qui lit `errorBody.error` comme
// message lisible). Le champ `code` (machine-readable) est ajoute en parallele
// pour permettre aux clients de brancher du switch logique sans parser la
// chaine humaine. Une fois le Hub aligne (lecture de `code`), on pourra
// basculer `error` en code machine et `message` en humain, conformement strict
// au sec. 5.10. Pour l'instant, additif.
type VeridianErrorResponse struct {
	Error   string                 `json:"error"`
	Code    string                 `json:"code"`
	Message string                 `json:"message,omitempty"`
	Details map[string]interface{} `json:"details,omitempty"`
}

// missingFields construit une liste des champs manquants pour les details
// d'erreur invalid_payload. Appel : missingFields(cond1, "field1", cond2, "field2", ...).
// Pratique pour les handlers qui valident plusieurs champs requis.
func missingFields(conds ...interface{}) []string {
	out := make([]string, 0, len(conds)/2)
	for i := 0; i+1 < len(conds); i += 2 {
		missing, okBool := conds[i].(bool)
		name, okStr := conds[i+1].(string)
		if okBool && okStr && missing {
			out = append(out, name)
		}
	}
	return out
}

// WriteJSONErrorCode emet une reponse d'erreur enrichie avec un code machine.
//
// Le champ `error` est duplique avec `message` pour retro-compat (cf.
// VeridianErrorResponse). `details` est facultatif : passer un nil ou map vide
// est equivalent.
func WriteJSONErrorCode(w http.ResponseWriter, code, message string, statusCode int, details map[string]interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(VeridianErrorResponse{
		Error:   message,
		Code:    code,
		Message: message,
		Details: details,
	})
}

// WriteAuthAwareErrorCode est l'equivalent WriteJSONErrorCode de
// WriteAuthAwareError (internal/http/utils.go) : meme classification
// partagee (classifyAuthError), mais forme de reponse machine-readable
// {code, error, message, details} utilisee par les routes veridian/admin.
//
// === Veridian patch — mesure prod 2026-10-03 (mission "401/403 partout") ===
// Les handlers veridian_*.go appelaient WriteJSONErrorCode(w,
// ErrCodeInternalError, ..., http.StatusInternalServerError, nil) sans
// jamais distinguer une cle revoquee (401) ou sans droit (403) d'une
// vraie panne — ce correctif branche ces call sites sur la MEME
// classification que les routes app, sans dupliquer la logique.
func WriteAuthAwareErrorCode(w http.ResponseWriter, err error, fallbackCode, fallbackMessage string, fallbackStatus int, details map[string]interface{}) {
	if veridianWriteSharedLimit(w, err) {
		return
	}
	if veridianWriteConflict(w, err) {
		return
	}
	if message, status, ok := classifyAuthError(err); ok {
		code := ErrCodeForbidden
		if status == http.StatusUnauthorized {
			code = ErrCodeUnauthorized
		}
		WriteJSONErrorCode(w, code, message, status, nil)
		return
	}
	WriteJSONErrorCode(w, fallbackCode, fallbackMessage, fallbackStatus, details)
}
