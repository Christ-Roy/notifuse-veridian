package domain

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// Veridian fork (fiche 62, lot 1 « pourquoi ça n'envoie pas », 10/10/2026).
//
// Vocabulaire PARTAGÉ par le worker, l'API, le CLI et la console : codes de raison,
// issues, niveaux du journal, trace d'une décision (gate par gate avec valeur, limite
// et verdict) et contrat de l'explorateur de file. Aucun I/O ici.

// Codes de raison d'attente (stables : une valeur ne change jamais de sens).
const (
	VeridianReasonNotExamined      = "not_examined"       // jamais lue par le worker
	VeridianReasonWindowClosed     = "window_closed"      // fenêtre d'envoi fermée
	VeridianReasonCapacity         = "capacity"           // plafond du jour (détail = porte)
	VeridianReasonClassRate        = "class_rate"         // débit du fournisseur destinataire
	VeridianReasonReputationStop   = "reputation_stopped" // fusible de réputation : couple arrêté
	VeridianReasonExcludedClass    = "excluded_class"     // classe exclue sur tous les candidats
	VeridianReasonProfilePaused    = "profile_paused"     // tous les candidats sont en pause
	VeridianReasonNoProfile        = "no_profile_in_pool" // aucun candidat joignable
	VeridianReasonCircuitOpen      = "circuit_open"       // transport en cooldown
	VeridianReasonAnchorWait       = "anchor_wait"        // la relance attend son expéditeur d'origine
	VeridianReasonQuotaDenied      = "quota_denied"       // réservation atomique refusée
	VeridianReasonRenderFailed     = "render_failed"      // rendu au dépilage en échec transitoire
	VeridianReasonGuardRetry       = "guard_retry"        // garde finale d'automation en échec transitoire
	VeridianReasonAutomationPaused = "automation_paused"  // automation en pause
	VeridianReasonSendError        = "send_error"         // échec d'envoi, nouvelle tentative planifiée
	VeridianReasonDeferredLegacy   = "deferred_legacy"    // report ancien, raison non enregistrée
	VeridianReasonInFlight         = "in_flight"          // en cours de traitement
	VeridianReasonOrphanParked     = "orphan_parked"      // contact parqué en envoi sans entrée en file
	// VER-225 : IP du relais du profil en liste noire Spamhaus ZEN (profil suspendu), ou vérification
	// impossible (rien ne part tant que la mesure n'a pas abouti).
	VeridianReasonRelayBlocklisted = "relay_blocklisted"
	VeridianReasonRelayUnverified  = "relay_unverified"
	// 27/11/2026 (Robert) : le profil a envoyé trop récemment ; ses envois commerciaux du jour sont étalés sur ce
	// qui reste de sa fenêtre (minutes restantes / envois utiles restants). Cf. queue/veridian_pacing.go.
	VeridianReasonPacing = "pacing"
	// 24/12/2026 (fiche 116) : l'hébergeur du destinataire (suffixe de ses MX) est en pause dans l'espace.
	VeridianReasonMXPaused = "mx_paused"
	// 24/12/2026 (fiche 117) : premier contact commercial sans verdict de vérification admis (ODH). L'entrée reste en
	// file : aucun verdict, verdict périmé, verdict refusé (inexistante, non confirmé), ou source illisible.
	VeridianReasonVerificationMissing     = "verification_missing"
	VeridianReasonVerificationStale       = "verification_stale"
	VeridianReasonVerificationRefused     = "verification_refused"
	VeridianReasonVerificationUnavailable = "verification_unavailable"
	// 28/12/2026 (fiche 123) : le serveur de la boîte d'envoi refuse sa connexion (535). La boîte est retenue, aucun essai
	// n'est usé ; le propriétaire doit remettre un mot de passe.
	VeridianReasonMailboxAuthRefused = "mailbox_auth_refused"
	// 01/01/2027 (fiche 134) : la relance attend que la boîte où arrivent les réponses au J0 soit relue (refus depuis plus d'une
	// heure, puis rattrapage des réponses). Aucun essai usé, aucun changement d'expéditeur. Éteint par défaut.
	VeridianReasonReplyBoxUnreadable = "reply_box_unreadable"
	// 02/01/2027 (fiche 138) : espace suspendu, tout envoi attend la reprise. Aucun essai usé.
	VeridianReasonWorkspaceSuspended = "workspace_suspended"
)

// VeridianIsVerificationReason : le code appartient-il à la porte de vérification (fiche 117) ?
func VeridianIsVerificationReason(r string) bool {
	switch r {
	case VeridianReasonVerificationMissing, VeridianReasonVerificationStale,
		VeridianReasonVerificationRefused, VeridianReasonVerificationUnavailable:
		return true
	}
	return false
}

// Raisons de SORTIE d'une relance dont le premier mail (J0) n'a pas été livré
// (décision « exited » du journal, relance supprimée de la file, contact sorti de la
// séquence). Cf. queue/veridian_first_mail_gate.go. Pas des raisons d'attente : absentes
// de VeridianQueueReasons.
const (
	VeridianReasonFirstMailFailed  = "first_mail_failed"         // J0 : échec d'envoi définitif (failed_at)
	VeridianReasonFirstMailBounced = "first_mail_bounced"        // J0 : rebond dur (bounced_at, 5.1.x, 5.4.1 Exchange...)
	VeridianReasonFirstMailRefused = "first_mail_policy_refused" // J0 : refus de politique du serveur (5.7.x)
	VeridianReasonFirstMailNotSent = "first_mail_not_sent"       // J0 : jamais parti (aucun envoi accepté)
	VeridianReasonFirstMailMissing = "first_mail_missing"        // aucun J0 trouvé pour ce contact dans cette automation
)

// VeridianQueueReasons liste les codes d'attente (ordre d'affichage).
var VeridianQueueReasons = []string{
	VeridianReasonNotExamined, VeridianReasonWindowClosed, VeridianReasonCapacity,
	VeridianReasonClassRate, VeridianReasonReputationStop, VeridianReasonExcludedClass,
	VeridianReasonProfilePaused, VeridianReasonNoProfile, VeridianReasonCircuitOpen,
	VeridianReasonAnchorWait, VeridianReasonQuotaDenied, VeridianReasonRenderFailed,
	VeridianReasonGuardRetry, VeridianReasonAutomationPaused, VeridianReasonSendError,
	VeridianReasonDeferredLegacy, VeridianReasonInFlight,
	VeridianReasonRelayBlocklisted, VeridianReasonRelayUnverified, VeridianReasonPacing, VeridianReasonMXPaused,
	VeridianReasonVerificationMissing, VeridianReasonVerificationStale, VeridianReasonVerificationRefused,
	VeridianReasonVerificationUnavailable, VeridianReasonMailboxAuthRefused, VeridianReasonWorkspaceSuspended,
}

// Issues d'une décision.
const (
	VeridianOutcomeSent       = "sent"
	VeridianOutcomeDeferred   = "deferred"
	VeridianOutcomeFailed     = "failed"
	VeridianOutcomeDiscarded  = "discarded"
	VeridianOutcomeExited     = "exited"
	VeridianOutcomeRecomputed = "recomputed"
)

// VeridianValidOutcome indique si l'issue est connue.
func VeridianValidOutcome(o string) bool {
	switch o {
	case VeridianOutcomeSent, VeridianOutcomeDeferred, VeridianOutcomeFailed,
		VeridianOutcomeDiscarded, VeridianOutcomeExited, VeridianOutcomeRecomputed, VeridianOutcomeCancelled:
		return true
	}
	return false
}

// Niveaux du journal des décisions (réglage de workspace).
const (
	VeridianDecisionLogOff         = "off"         // compteurs seuls, aucune ligne
	VeridianDecisionLogTransitions = "transitions" // défaut
	VeridianDecisionLogAll         = "all"         // chaque examen (borné par la rétention)
)

// VeridianNormalizeDecisionLogLevel rend un niveau connu ; tout le reste retombe sur
// le défaut « transitions ».
func VeridianNormalizeDecisionLogLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case VeridianDecisionLogOff:
		return VeridianDecisionLogOff
	case VeridianDecisionLogAll:
		return VeridianDecisionLogAll
	}
	return VeridianDecisionLogTransitions
}

// Portes évaluées pour une décision (ordre canonique de la cascade).
const (
	VeridianGateExcluded   = "excluded"
	VeridianGateReputation = "reputation"
	VeridianGateClassRate  = "class_rate"
	VeridianGateDailyCap   = "daily_cap"
	VeridianGateSenderCap  = "sender_cap"
	VeridianGateWindow     = "window"
	VeridianGateRelay      = "relay_blocklist" // VER-225 : IP du relais hors liste noire
	VeridianGatePacing     = "pacing"          // 27/11 : étalement des envois commerciaux sur la fenêtre
)

// Verdicts d'une porte.
const (
	VeridianVerdictPass    = "pass"
	VeridianVerdictBlock   = "block"
	VeridianVerdictSlowed  = "slowed" // passe, mais le fusible a ralenti le couple
	VeridianVerdictSkipped = "skipped"
)

// VeridianGateRecord est ce qu'une porte a RÉELLEMENT utilisé : valeur observée,
// limite appliquée, verdict.
type VeridianGateRecord struct {
	Gate    string      `json:"gate"`
	Verdict string      `json:"verdict"`
	Value   interface{} `json:"value,omitempty"`
	Limit   interface{} `json:"limit,omitempty"`
	Name    string      `json:"name,omitempty"`
	DelayS  int         `json:"delay_s,omitempty"`
	Detail  string      `json:"detail,omitempty"`
}

// VeridianCandidateTrace est l'examen d'un profil candidat.
type VeridianCandidateTrace struct {
	Profile     string               `json:"profile"`
	ProfileName string               `json:"profile_name,omitempty"`
	From        string               `json:"from,omitempty"`
	Outcome     string               `json:"outcome"` // selected|blocked|excluded|paused|circuit_open|mailbox_auth_refused|skipped
	Gates       []VeridianGateRecord `json:"gates"`
}

// VeridianTraceAnchor est l'expéditeur d'origine d'une séquence (continuité 48 h).
type VeridianTraceAnchor struct {
	Profile   string `json:"profile"`
	Available bool   `json:"available"`
}

// VeridianTraceDecision est la conclusion d'une décision.
type VeridianTraceDecision struct {
	Outcome string     `json:"outcome"`
	Reason  string     `json:"reason,omitempty"`
	Detail  string     `json:"detail,omitempty"`
	Until   *time.Time `json:"until,omitempty"`
	DelayS  int        `json:"delay_s,omitempty"`
}

// VeridianSendTrace est la trace complète d'une décision (colonne jsonb).
type VeridianSendTrace struct {
	Class      string                   `json:"class,omitempty"`
	// Editor : éditeur de la passerelle du destinataire (classe security_gateway), lu au dépilage (11/12/2026). Mesure de
	// l'alternance (`notifuse logs:alternance`) sans relire le MX côté client.
	Editor     string                   `json:"editor,omitempty"`
	Level      string                   `json:"level"` // full | reduced
	Anchor     *VeridianTraceAnchor     `json:"anchor,omitempty"`
	Candidates []VeridianCandidateTrace `json:"candidates"`
	Decision   VeridianTraceDecision    `json:"decision"`
	// Content : ce qui est parti (envois seulement). Deux envois au même hash portent le même message.
	Content *VeridianTraceContent `json:"content,omitempty"`
}

// VeridianTraceContent dit ce que l'envoi portait, sans le contenu lui-même.
type VeridianTraceContent struct {
	Hash      string `json:"hash"`       // VeridianContentHash du sujet et du corps émis, adresses de liens et pixel mis à part
	OpenPixel bool   `json:"open_pixel"` // le HTML émis porte un pixel d'ouverture
}

// veridianOpenPixelRe reconnaît le pixel posé par pkg/notifuse_mjml (GenerateHTMLOpenTrackingPixel) : jeton chiffré, ou ancien lien /opens.
var veridianOpenPixelRe = regexp.MustCompile(`<img src="[^"]*/(?:t/[^"/?]+|opens\?mid=[^"]*)"[^>]*>`)

var veridianAddressRe = regexp.MustCompile(`(href|src)="[^"]*"`)

// VeridianDescribeContent : pixel et adresses de liens sortent de l'empreinte, leurs jetons changent à chaque message et rendraient
// tout contenu unique, même un texte identique.
func VeridianDescribeContent(subject, html string) *VeridianTraceContent {
	return &VeridianTraceContent{
		Hash:      VeridianContentHash(subject, veridianAddressRe.ReplaceAllString(veridianOpenPixelRe.ReplaceAllString(html, ""), "")),
		OpenPixel: veridianOpenPixelRe.MatchString(html),
	}
}

// VeridianSendDecision est une ligne du journal des décisions d'envoi.
type VeridianSendDecision struct {
	ID           string             `json:"id"`
	At           time.Time          `json:"at"`
	EntryID      string             `json:"entry_id"`
	MessageID    string             `json:"message_id,omitempty"`
	ContactEmail string             `json:"contact_email"`
	AutomationID string             `json:"automation_id,omitempty"`
	NodeID       string             `json:"node_id,omitempty"`
	Outcome      string             `json:"outcome"`
	Reason       string             `json:"reason,omitempty"`
	Detail       string             `json:"detail,omitempty"`
	Until        *time.Time         `json:"until,omitempty"`
	ProfileID    string             `json:"profile_id,omitempty"`
	ProfileName  string             `json:"profile_name,omitempty"`
	Sampled      bool               `json:"sampled"`
	Trace        *VeridianSendTrace `json:"trace,omitempty"`
}

// VeridianSendDecisionFilter filtre la lecture du journal.
type VeridianSendDecisionFilter struct {
	AutomationID string
	NodeID       string
	Email        string
	EntryID      string
	Reason       string
	Outcome      string
	Since        *time.Time
	Limit        int
	Cursor       string
	WithTrace    bool
}

// VeridianSendDecisionRepository persiste le journal des décisions (table
// veridian_send_decisions de la base du workspace).
type VeridianSendDecisionRepository interface {
	// Insert écrit une ligne (best-effort côté appelant) et applique la rétention
	// opportuniste (aucune tâche planifiée).
	Insert(ctx context.Context, workspaceID string, d *VeridianSendDecision) error
	// List rend les décisions les plus récentes d'abord ; next_cursor vide = fin.
	List(ctx context.Context, workspaceID string, f VeridianSendDecisionFilter) ([]*VeridianSendDecision, string, error)
}

// --- Explorateur de file (GET /api/veridian/queue.explain) ---

// VeridianQueueGroupBy : dimensions de regroupement acceptées.
var VeridianQueueGroupBy = []string{"automation", "node", "reason", "profile", "class"}

// VeridianQueueExplainFilter filtre et regroupe l'explorateur.
type VeridianQueueExplainFilter struct {
	GroupBy      []string
	AutomationID string
	NodeID       string
	Reason       string
	ProfileID    string
	Class        string
	Status       string
	EntryID      string
}

// VeridianQueueGroup est un groupe d'entrées qui attendent pour la même raison.
type VeridianQueueGroup struct {
	AutomationID    string     `json:"automation_id"`
	AutomationName  string     `json:"automation_name"`
	NodeID          string     `json:"node_id"`
	Reason          string     `json:"reason"`
	ReasonDetail    string     `json:"reason_detail"`
	ProfileID       string     `json:"profile_id"`
	ProfileName     string     `json:"profile_name"`
	Class           string     `json:"class"`
	Count           int64      `json:"count"`
	NeverExamined   int64      `json:"never_examined"`
	OldestCreatedAt *time.Time `json:"oldest_created_at"`
	NextAttemptMin  *time.Time `json:"next_attempt_min"`
	NextAttemptMax  *time.Time `json:"next_attempt_max"`
	SampleEntryIDs  []string   `json:"sample_entry_ids"`
}

// VeridianQueueOrphanNode : contacts parqués en envoi sans entrée en file, par nœud.
type VeridianQueueOrphanNode struct {
	AutomationID   string `json:"automation_id"`
	AutomationName string `json:"automation_name"`
	NodeID         string `json:"node_id"`
	Count          int64  `json:"count"`
}

// VeridianQueueOrphans agrège les orphelins.
type VeridianQueueOrphans struct {
	Count  int64                     `json:"count"`
	ByNode []VeridianQueueOrphanNode `json:"by_node"`
}

// VeridianQueueEntryDetail est le détail d'une entrée de file.
type VeridianQueueEntryDetail struct {
	ID             string    `json:"id"`
	Status         string    `json:"status"`
	AutomationID   string    `json:"automation_id"`
	AutomationName string    `json:"automation_name"`
	NodeID         string    `json:"node_id"`
	ContactEmail   string    `json:"contact_email"`
	IntegrationID  string    `json:"integration_id"`
	ProfileName    string    `json:"profile_name"`
	Class          string    `json:"class"`
	CreatedAt      time.Time `json:"created_at"`
	// Priority : priorité de dépilage (1 transactionnel de séquence, 2 à 9 marketing, défaut 5). Plus petit = plus tôt.
	Priority        int                   `json:"priority"`
	Attempts        int                   `json:"attempts"`
	MaxAttempts     int                   `json:"max_attempts"`
	NextRetryAt     *time.Time            `json:"next_retry_at"`
	Reason          string                `json:"reason"`
	ReasonDetail    string                `json:"reason_detail"`
	DeferredAt      *time.Time            `json:"deferred_at"`
	DeferUntil      *time.Time            `json:"defer_until"`
	DeferCount      int                   `json:"defer_count"`
	FirstExaminedAt *time.Time            `json:"first_examined_at"`
	LastExaminedAt  *time.Time            `json:"last_examined_at"`
	LastError       string                `json:"last_error,omitempty"`
	LastDecision    *VeridianSendDecision `json:"last_decision"`
}

// VeridianQueueExplain est la réponse de queue.explain.
type VeridianQueueExplain struct {
	WorkspaceID string                    `json:"workspace_id"`
	GeneratedAt time.Time                 `json:"generated_at"`
	Total       int64                     `json:"total"`
	Groups      []VeridianQueueGroup      `json:"groups"`
	Orphans     VeridianQueueOrphans      `json:"orphans"`
	Entry       *VeridianQueueEntryDetail `json:"entry"`
}

// VeridianQueueRecomputeRequest : remise à zéro de la prochaine tentative d'un
// ensemble borné d'entrées. Jamais « tout le workspace ».
type VeridianQueueRecomputeRequest struct {
	WorkspaceID  string   `json:"workspace_id"`
	AutomationID string   `json:"automation_id,omitempty"`
	NodeID       string   `json:"node_id,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	ProfileID    string   `json:"profile_id,omitempty"`
	EntryIDs     []string `json:"entry_ids,omitempty"`
	Limit        int      `json:"limit"`
}

// VeridianQueueRecomputeMaxLimit borne une action de recalcul.
const VeridianQueueRecomputeMaxLimit = 5000

// Validate vérifie le garde-fou « au moins un filtre, borné ».
func (r *VeridianQueueRecomputeRequest) Validate() error {
	if strings.TrimSpace(r.WorkspaceID) == "" {
		return ErrVeridianQueueRecompute("workspace_id is required")
	}
	if strings.TrimSpace(r.AutomationID) == "" && len(r.EntryIDs) == 0 {
		return ErrVeridianQueueRecompute("automation_id or entry_ids is required (never the whole workspace)")
	}
	if r.Limit < 1 || r.Limit > VeridianQueueRecomputeMaxLimit {
		return ErrVeridianQueueRecompute("limit must be between 1 and 5000")
	}
	return nil
}

// ErrVeridianQueueRecompute est une erreur de validation (400).
type ErrVeridianQueueRecompute string

func (e ErrVeridianQueueRecompute) Error() string { return string(e) }

// VeridianQueueExplainRepository lit la file et rend ses raisons d'attente.
type VeridianQueueExplainRepository interface {
	Explain(ctx context.Context, workspaceID string, f VeridianQueueExplainFilter) (*VeridianQueueExplain, error)
	EntryDetail(ctx context.Context, workspaceID, entryID string) (*VeridianQueueEntryDetail, error)
	// Recompute remet next_retry_at à NULL et efface la raison des entrées
	// pending/failed du filtre ; rend les identifiants touchés (borné par Limit).
	Recompute(ctx context.Context, workspaceID string, req VeridianQueueRecomputeRequest) ([]string, error)
}

// VeridianQueueExplainService : auth + permissions + résolution des noms.
type VeridianQueueExplainService interface {
	Explain(ctx context.Context, workspaceID string, f VeridianQueueExplainFilter) (*VeridianQueueExplain, error)
	Decisions(ctx context.Context, workspaceID string, f VeridianSendDecisionFilter) ([]*VeridianSendDecision, string, string, error)
	Recompute(ctx context.Context, req VeridianQueueRecomputeRequest) (int, error)
}
