package domain

import (
	"context"
	"strings"
	"time"
)

// Veridian fork — lot 2 « vérité d'un profil » (08/10/2026).
//
// Contrat de GET /api/veridian/emailProfiles.overview : une seule lecture pour
// l'écran « Profils d'envoi » et pour le CLI (`notifuse profiles:overview`).
// Couvre TOUS les profils email du workspace, commerciaux comme transactionnels
// (emailProfiles.usage ne couvrait que le pool commercial). Aucun secret : ni
// mot de passe, ni jeton, ni chiffré.

// Types de profil d'envoi.
const (
	VeridianProfileTypeSMTP             = "smtp"
	VeridianProfileTypeGmailAppPassword = "gmail_app_password"
	VeridianProfileTypeGmailOAuth       = "gmail_oauth"
	VeridianProfileTypeGmailHub         = "gmail_hub" // relié au Hub par « Connecter Gmail » (fiche 112)
)

// VeridianProfileType classe un profil : SMTP générique, Gmail par mot de passe
// d'application, Gmail OAuth, ou le nom du fournisseur API (ses, sendgrid...).
func (e *EmailProvider) VeridianProfileType() string {
	if e == nil {
		return ""
	}
	if e.Kind != EmailProviderKindSMTP {
		return string(e.Kind)
	}
	if e.VeridianIsHubGmailProfile() {
		return VeridianProfileTypeGmailHub
	}
	if e.VeridianIsGmailProfile() {
		if e.SMTP != nil && e.SMTP.AuthType == "oauth2" {
			return VeridianProfileTypeGmailOAuth
		}
		return VeridianProfileTypeGmailAppPassword
	}
	return VeridianProfileTypeSMTP
}

type VeridianOverviewSender struct {
	Email     string `json:"email"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
}

// VeridianOverviewInbox est une boîte IMAP de retour (réponses et rejets).
type VeridianOverviewInbox struct {
	IntegrationID string `json:"integration_id"`
	Name          string `json:"name"`
	Host          string `json:"host"`
	Address       string `json:"address"`
	Folder        string `json:"folder,omitempty"`
	// LinkedProfiles : profils rattachés à cette boîte. Vide = boîte de retour
	// GLOBALE du workspace (la détection reste de toute façon globale).
	LinkedProfiles []string `json:"linked_profiles"`
	// Reading : la boîte est-elle lue ? (veridian_inbox_reading.go). Nil = non mesuré (planificateur interne, relève illisible).
	Reading *VeridianInboxReading `json:"reading"`
}

type VeridianEmailProfileOverview struct {
	IntegrationID         string                   `json:"integration_id"`
	Name                  string                   `json:"name"`
	Kind                  string                   `json:"kind"`
	Type                  string                   `json:"type"`
	Usage                 string                   `json:"usage"`
	InRotation            bool                     `json:"in_rotation"`
	Paused                bool                     `json:"paused"`
	Verified              bool                     `json:"verified"`
	VerifiedAt            *time.Time               `json:"verified_at"`
	CredentialsConfigured bool                     `json:"credentials_configured"`
	Senders               []VeridianOverviewSender `json:"senders"`
	// ReplyForwardTo : adresses qui recoivent une copie des reponses humaines des prospects
	// (fiche 78). Vide = aucune redirection.
	ReplyForwardTo []string `json:"reply_forward_to"`
	// ReplyForward : copies envoyees, en attente et en echec (fiche 78). Nil = pas de redirection ni d historique.
	ReplyForward *VeridianReplyForwardOverview `json:"reply_forward"`
	// ReturnInbox : boîte IMAP liée au profil (nil = aucun lien).
	ReturnInbox *VeridianOverviewInbox `json:"return_inbox"`
	// Replies : les réponses à ce profil sont-elles lues ? read, checking, failing, none (veridian_profile_replies.go). Absent = non mesuré.
	Replies          string                `json:"replies,omitempty"`
	RepliesCheckedAt *time.Time            `json:"replies_checked_at"`
	Plan             VeridianEffectivePlan `json:"plan"`
}

type VeridianEmailProfilesOverviewTotals struct {
	CommercialSentToday    int `json:"commercial_sent_today"`
	TransactionalSentToday int `json:"transactional_sent_today"`
	// CommercialCapacityToday : somme des plafonds du jour des profils commerciaux
	// actifs ; nil dès qu'un profil actif n'a aucun plafond.
	CommercialCapacityToday *int `json:"commercial_capacity_today"`
	// CommercialUsefulCapacityToday : somme des capacités UTILES (limitées par le stock dû
	// aujourd'hui) ; nil si le stock n'a pas pu être mesuré.
	CommercialUsefulCapacityToday *int `json:"commercial_useful_capacity_today"`
	ActiveCommercialProfiles      int  `json:"active_commercial_profiles"`
	PausedProfiles                int  `json:"paused_profiles"`
}

type VeridianEmailProfilesOverview struct {
	Date        string                         `json:"date"`
	GeneratedAt time.Time                      `json:"generated_at"`
	Timezone    string                         `json:"timezone"`
	Profiles    []VeridianEmailProfileOverview `json:"profiles"`
	// GlobalInboxes : boîtes IMAP liées à aucun profil (retours globaux).
	GlobalInboxes []VeridianOverviewInbox `json:"global_inboxes"`
	// UsageConflicts : profils déclarés à la fois dans le pool commercial et
	// transactionnels (règle d'exclusivité violée). Vide en régime normal.
	UsageConflicts []string                            `json:"usage_conflicts"`
	Totals         VeridianEmailProfilesOverviewTotals `json:"totals"`
	// TransactionalWatch : surveillance (lot 5) du profil transactionnel, volume et
	// réputation. Mesurée et jamais bloquante. Nil sans profil transactionnel.
	TransactionalWatch *VeridianTransactionalWatch `json:"transactional_watch"`
}

// VeridianPlanObservationRow : envois acceptés du jour, groupés.
type VeridianPlanObservationRow struct {
	ProfileID     string
	SenderEmail   string
	ProviderClass string
	// MessageType : "transactional" pour un mail transactionnel (lot 4), vide pour le
	// commercial. Un transactionnel compte sur son profil, jamais dans les compteurs
	// d'adresse, de domaine ou de classe de la chauffe et des plafonds.
	MessageType string
	Accepted    int
}

// VeridianPlanCounterRow : une ligne de veridian_daily_quota_counters du jour.
type VeridianPlanCounterRow struct {
	Kind          string
	Scope         string // identifiant du profil (kind profile) ou domaine émetteur
	ProviderClass string
	Used          int
}

// VeridianStockRow : contacts dus, groupés par étiquette de classe (contacts.custom_string_5
// ou payload de la file) et domaine du destinataire.
type VeridianStockRow struct {
	Tag    string
	Domain string
	Count  int
}

// VeridianStockByClass range le stock par classe de destinataire : l'étiquette quand elle
// est canonique (posée par l'export en amont, MX résolu), sinon la classification par
// suffixe du domaine (le worker ferait une recherche MX).
func VeridianStockByClass(rows []VeridianStockRow) map[string]int {
	out := map[string]int{}
	for _, r := range rows {
		class := strings.ToLower(strings.TrimSpace(r.Tag))
		if !IsValidProviderClass(class) {
			class = ClassifyProviderClass("x@" + r.Domain)
		} else {
			// Tag historique freemail_fr : rangé chez son FAI comme à l'envoi (fiche 69, 22/10).
			class = VeridianRefineLegacyFreemailDomain(class, r.Domain)
		}
		out[class] += r.Count
	}
	return out
}

type VeridianEmailProfileOverviewRepository interface {
	// GetPlanObservations lit les compteurs du JOUR DE COMPTE `day` (lot 4 : le jour
	// civil du fuseau de la fenêtre d'envoi du profil, plus minuit UTC) : envois
	// acceptés (message_history, de day.Start inclus à day.End exclu) et
	// réservations atomiques (compteurs de la date civile day.Label).
	GetPlanObservations(ctx context.Context, workspaceID string, day VeridianDay) ([]VeridianPlanObservationRow, []VeridianPlanCounterRow, error)
	// GetTransactionalWatchInput lit, pour la surveillance du profil transactionnel
	// (lot 5), les envois et les rejets des mails transactionnels de CE profil :
	// aujourd'hui (day), les 7 jours de compte précédents (previousStart inclus,
	// day.Start exclu) et les 7 jours glissants jusqu'à `now` (rollingStart inclus).
	// GetDueStock (lot 6) mesure le stock réellement dû avant `until` : entrées de file
	// (en attente, à rejouer, en cours, échéance passée ou nulle) et contacts actifs en
	// séquence dont la prochaine étape (envoi ou attente) échoit avant `until`. Une ligne
	// par (étiquette de classe, domaine du destinataire).
	GetDueStock(ctx context.Context, workspaceID string, until time.Time) ([]VeridianStockRow, error)
	GetTransactionalWatchInput(ctx context.Context, workspaceID, profileID string, day VeridianDay, previousStart, rollingStart time.Time) (VeridianTransactionalWatchInput, error)
}

type VeridianEmailProfileOverviewService interface {
	GetEmailProfilesOverview(ctx context.Context, workspaceID string) (*VeridianEmailProfilesOverview, error)
}

// VeridianBuildPlanObserved agrège les lignes brutes en compteurs pour un profil.
// Les domaines et adresses sont comptés tous profils confondus : la chauffe et
// les plafonds de classe sont keyés par domaine émetteur, pas par profil.
func VeridianBuildPlanObserved(profileID string, rows []VeridianPlanObservationRow, counters []VeridianPlanCounterRow) VeridianPlanObserved {
	obs := VeridianPlanObserved{
		DomainSent:          map[string]int{},
		SenderSent:          map[string]int{},
		DomainClassSent:     map[string]map[string]int{},
		DomainReserved:      map[string]int{},
		DomainClassReserved: map[string]map[string]int{},
	}
	for _, r := range rows {
		if r.ProfileID == profileID && profileID != "" {
			obs.ProfileAccepted += r.Accepted
		}
		if r.MessageType == VeridianMessageTypeTransactional {
			continue // le transactionnel ne compte dans aucun compteur d'adresse, de domaine ou de classe
		}
		email := strings.ToLower(strings.TrimSpace(r.SenderEmail))
		if email == "" {
			continue
		}
		obs.SenderSent[email] += r.Accepted
		d := veridianDomainFromEmail(email)
		if d == "" {
			continue
		}
		obs.DomainSent[d] += r.Accepted
		if r.ProviderClass != "" {
			if obs.DomainClassSent[d] == nil {
				obs.DomainClassSent[d] = map[string]int{}
			}
			obs.DomainClassSent[d][r.ProviderClass] += r.Accepted
		}
	}
	for _, c := range counters {
		switch c.Kind {
		case VeridianDailyQuotaKindProfile:
			if c.Scope == profileID {
				obs.ProfileReserved = c.Used
			}
		case VeridianDailyQuotaKindWarmup:
			obs.DomainReserved[c.Scope] = c.Used
		case VeridianDailyQuotaKindProviderClass:
			if obs.DomainClassReserved[c.Scope] == nil {
				obs.DomainClassReserved[c.Scope] = map[string]int{}
			}
			obs.DomainClassReserved[c.Scope][c.ProviderClass] = c.Used
		}
	}
	return obs
}
