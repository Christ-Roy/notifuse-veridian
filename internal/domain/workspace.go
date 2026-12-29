package domain

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/pkg/crypto"
	"github.com/asaskevich/govalidator"
)

// generateWebhookSecret returns a fresh random 32-byte (256-bit) hex-encoded
// secret used to authenticate inbound provider webhooks for one integration.
func generateWebhookSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := cryptorand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate webhook secret: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// PermissionResource defines the different resources that can have permissions
type PermissionResource string

const (
	PermissionResourceContacts       PermissionResource = "contacts"
	PermissionResourceLists          PermissionResource = "lists"
	PermissionResourceTemplates      PermissionResource = "templates"
	PermissionResourceBroadcasts     PermissionResource = "broadcasts"
	PermissionResourceTransactional  PermissionResource = "transactional"
	PermissionResourceWorkspace      PermissionResource = "workspace"
	PermissionResourceMessageHistory PermissionResource = "message_history"
	PermissionResourceBlog           PermissionResource = "blog"
	PermissionResourceAutomations    PermissionResource = "automations"
	PermissionResourceLLM            PermissionResource = "llm"
)

// PermissionType defines the types of permissions (read/write)
type PermissionType string

const (
	PermissionTypeRead  PermissionType = "read"
	PermissionTypeWrite PermissionType = "write"
)

var FullPermissions = UserPermissions{
	PermissionResourceContacts:       ResourcePermissions{Read: true, Write: true},
	PermissionResourceLists:          ResourcePermissions{Read: true, Write: true},
	PermissionResourceTemplates:      ResourcePermissions{Read: true, Write: true},
	PermissionResourceBroadcasts:     ResourcePermissions{Read: true, Write: true},
	PermissionResourceTransactional:  ResourcePermissions{Read: true, Write: true},
	PermissionResourceWorkspace:      ResourcePermissions{Read: true, Write: true},
	PermissionResourceMessageHistory: ResourcePermissions{Read: true, Write: true},
	PermissionResourceBlog:           ResourcePermissions{Read: true, Write: true},
	PermissionResourceAutomations:    ResourcePermissions{Read: true, Write: true},
	PermissionResourceLLM:            ResourcePermissions{Read: true, Write: true},
}

// ResourcePermissions defines read/write permissions for a specific resource
type ResourcePermissions struct {
	Read  bool `json:"read"`
	Write bool `json:"write"`
}

// UserPermissions maps resources to their permission settings
type UserPermissions map[PermissionResource]ResourcePermissions

// Value implements the driver.Valuer interface for database serialization
func (up UserPermissions) Value() (driver.Value, error) {
	if len(up) == 0 {
		return nil, nil
	}
	return json.Marshal(up)
}

// Scan implements the sql.Scanner interface for database deserialization
func (up *UserPermissions) Scan(value interface{}) error {
	if value == nil {
		*up = make(UserPermissions)
		return nil
	}

	v, ok := value.([]byte)
	if !ok {
		return fmt.Errorf("type assertion to []byte failed")
	}

	cloned := bytes.Clone(v)
	return json.Unmarshal(cloned, up)
}

//go:generate mockgen -destination mocks/mock_workspace_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain WorkspaceRepository
//go:generate mockgen -destination mocks/mock_workspace_service.go -package mocks github.com/Notifuse/notifuse/internal/domain WorkspaceServiceInterface

// IntegrationType defines the type of integration
type IntegrationType string

const (
	IntegrationTypeEmail     IntegrationType = "email"
	IntegrationTypeSupabase  IntegrationType = "supabase"
	IntegrationTypeLLM       IntegrationType = "llm"
	IntegrationTypeFirecrawl IntegrationType = "firecrawl"
)

// Integrations is a slice of Integration with database serialization methods
type Integrations []Integration

// Value implements the driver.Valuer interface for database serialization
func (i Integrations) Value() (driver.Value, error) {
	if len(i) == 0 {
		return nil, nil
	}
	return json.Marshal(i)
}

// Scan implements the sql.Scanner interface for database deserialization
func (i *Integrations) Scan(value interface{}) error {
	if value == nil {
		*i = []Integration{}
		return nil
	}

	v, ok := value.([]byte)
	if !ok {
		return fmt.Errorf("type assertion to []byte failed")
	}

	cloned := bytes.Clone(v)
	return json.Unmarshal(cloned, i)
}

// Integration represents a third-party service integration that's embedded in workspace settings
type Integration struct {
	ID                string                       `json:"id"`
	Name              string                       `json:"name"`
	Type              IntegrationType              `json:"type"`
	EmailProvider     EmailProvider                `json:"email_provider,omitempty"`
	SupabaseSettings  *SupabaseIntegrationSettings `json:"supabase_settings,omitempty"`
	LLMProvider       *LLMProvider                 `json:"llm_provider,omitempty"`
	FirecrawlSettings *FirecrawlSettings           `json:"firecrawl_settings,omitempty"`
	// Veridian fork — config d'une boîte IMAP pollée (réception bounces /
	// réponses cold outbound, Lot 1 2026-06-15). Présent ssi Type == "imap".
	// Cf. internal/domain/veridian_imap_integration.go.
	IMAPSettings *IMAPSettings `json:"imap_settings,omitempty"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`

	// Veridian fork — secret d'authentification des webhooks ENTRANTS
	// (/webhooks/email?...&secret=...), un par intégration email. Jamais
	// stocké en clair : EncryptedWebhookSecret est le ciphertext persisté,
	// WebhookSecret le clair runtime (généré à la volée si absent, chiffré
	// par BeforeSave, déchiffré par AfterLoad). Comparé en temps constant par
	// le handler HTTP avant tout traitement (durcissement 2026-10-04, audit
	// webhook forgeable : POST ?provider=smtp&workspace_id=...&integration_id=...
	// sans aucune vérification faisait basculer des contacts en bounced).
	EncryptedWebhookSecret string `json:"encrypted_webhook_secret,omitempty"`
	WebhookSecret          string `json:"webhook_secret,omitempty"`
}

// MarshalJSON masque le secret webhook EN CLAIR à toute sérialisation JSON
// sortante (symétrie avec SMTPSettings.MarshalJSON / IMAPSettings.MarshalJSON) :
// le ciphertext EncryptedWebhookSecret reste (c'est lui le round-trip DB), le
// clair WebhookSecret ne doit jamais fuiter par une réponse API.
func (i Integration) MarshalJSON() ([]byte, error) {
	type Alias Integration
	clone := Alias(i)
	clone.WebhookSecret = ""
	return json.Marshal(clone)
}

// Validate validates the integration
func (i *Integration) Validate(passphrase string) error {
	if i.ID == "" {
		return fmt.Errorf("integration id is required")
	}

	if i.Name == "" {
		return fmt.Errorf("integration name is required")
	}

	if i.Type == "" {
		return fmt.Errorf("integration type is required")
	}

	// Validate based on integration type
	switch i.Type {
	case IntegrationTypeEmail:
		// Validate email provider config
		if err := i.EmailProvider.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid provider configuration: %w", err)
		}
	case IntegrationTypeSupabase:
		// Validate Supabase settings
		if i.SupabaseSettings == nil {
			return fmt.Errorf("supabase settings are required for supabase integration")
		}
		if err := i.SupabaseSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid supabase settings: %w", err)
		}
	case IntegrationTypeLLM:
		// Validate LLM provider settings
		if i.LLMProvider == nil {
			return fmt.Errorf("llm provider settings are required for llm integration")
		}
		if err := i.LLMProvider.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid llm provider settings: %w", err)
		}
	case IntegrationTypeFirecrawl:
		// Validate Firecrawl settings
		if i.FirecrawlSettings == nil {
			return fmt.Errorf("firecrawl settings are required for firecrawl integration")
		}
		if err := i.FirecrawlSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid firecrawl settings: %w", err)
		}
	case IntegrationTypeIMAP:
		// Veridian fork — validate IMAP settings (chiffre le password en place).
		if i.IMAPSettings == nil {
			return fmt.Errorf("imap settings are required for imap integration")
		}
		if err := i.IMAPSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid imap settings: %w", err)
		}
	default:
		return fmt.Errorf("unsupported integration type: %s", i.Type)
	}

	return nil
}

// BeforeSave prepares an Integration for saving by encrypting secrets
func (i *Integration) BeforeSave(secretkey string) error {
	// Veridian fork — garantit un secret webhook ENTRANT pour toute
	// intégration email avant persistance (généré une seule fois, stable
	// ensuite), puis le chiffre. Fail-closed par construction : un secret
	// absent est traité comme une auth refusée par le handler HTTP, jamais
	// comme un bypass.
	if i.Type == IntegrationTypeEmail {
		if err := i.EnsureWebhookSecret(); err != nil {
			return fmt.Errorf("failed to generate webhook secret: %w", err)
		}
		if err := i.EncryptWebhookSecret(secretkey); err != nil {
			return fmt.Errorf("failed to encrypt webhook secret: %w", err)
		}
	}

	// Encrypt based on integration type
	switch i.Type {
	case IntegrationTypeEmail:
		if err := i.EmailProvider.EncryptSecretKeys(secretkey); err != nil {
			return fmt.Errorf("failed to encrypt integration provider secrets: %w", err)
		}
	case IntegrationTypeSupabase:
		if i.SupabaseSettings != nil {
			if err := i.SupabaseSettings.EncryptSignatureKeys(secretkey); err != nil {
				return fmt.Errorf("failed to encrypt supabase signature keys: %w", err)
			}
		}
	case IntegrationTypeLLM:
		if i.LLMProvider != nil {
			if err := i.LLMProvider.EncryptSecretKeys(secretkey); err != nil {
				return fmt.Errorf("failed to encrypt llm provider secrets: %w", err)
			}
		}
	case IntegrationTypeFirecrawl:
		if i.FirecrawlSettings != nil {
			if err := i.FirecrawlSettings.EncryptSecretKeys(secretkey); err != nil {
				return fmt.Errorf("failed to encrypt firecrawl secret keys: %w", err)
			}
		}
	case IntegrationTypeIMAP:
		// Veridian fork — chiffre le password IMAP au repos (si présent en clair).
		if i.IMAPSettings != nil && i.IMAPSettings.Password != "" {
			if err := i.IMAPSettings.EncryptPassword(secretkey); err != nil {
				return fmt.Errorf("failed to encrypt imap password: %w", err)
			}
		}
	}

	return nil
}

// AfterLoad processes an Integration after loading by decrypting secrets
func (i *Integration) AfterLoad(secretkey string) error {
	// Veridian fork — déchiffre le secret webhook entrant pour comparaison
	// runtime (handler HTTP). Intégration créée avant ce durcissement (pas
	// encore de ciphertext) : WebhookSecret reste vide, EnsureWebhookSecret
	// le comblera au prochain save (settings:update, etc.) ; en attendant,
	// le handler refuse (fail-closed) plutôt que d'accepter sans secret.
	if i.Type == IntegrationTypeEmail && i.EncryptedWebhookSecret != "" {
		if err := i.DecryptWebhookSecret(secretkey); err != nil {
			return fmt.Errorf("failed to decrypt webhook secret: %w", err)
		}
	}

	// Decrypt based on integration type
	switch i.Type {
	case IntegrationTypeEmail:
		if err := i.EmailProvider.DecryptSecretKeys(secretkey); err != nil {
			return fmt.Errorf("failed to decrypt integration provider secrets: %w", err)
		}
	case IntegrationTypeSupabase:
		if i.SupabaseSettings != nil {
			if err := i.SupabaseSettings.DecryptSignatureKeys(secretkey); err != nil {
				return fmt.Errorf("failed to decrypt supabase signature keys: %w", err)
			}
		}
	case IntegrationTypeLLM:
		if i.LLMProvider != nil {
			if err := i.LLMProvider.DecryptSecretKeys(secretkey); err != nil {
				return fmt.Errorf("failed to decrypt llm provider secrets: %w", err)
			}
		}
	case IntegrationTypeFirecrawl:
		if i.FirecrawlSettings != nil {
			if err := i.FirecrawlSettings.DecryptSecretKeys(secretkey); err != nil {
				return fmt.Errorf("failed to decrypt firecrawl secret keys: %w", err)
			}
		}
	case IntegrationTypeIMAP:
		// Veridian fork — déchiffre le password IMAP pour usage runtime (poller).
		if i.IMAPSettings != nil && i.IMAPSettings.EncryptedPassword != "" {
			if err := i.IMAPSettings.DecryptPassword(secretkey); err != nil {
				return fmt.Errorf("failed to decrypt imap password: %w", err)
			}
		}
	}

	return nil
}

// EnsureWebhookSecret generates a random webhook secret if none is set yet.
// Idempotent: a secret already present (clear or still only as ciphertext
// pending decryption) is left untouched so the provider-side webhook URL
// never needs to be reconfigured once issued.
func (i *Integration) EnsureWebhookSecret() error {
	if i.WebhookSecret != "" || i.EncryptedWebhookSecret != "" {
		return nil
	}
	secret, err := generateWebhookSecret()
	if err != nil {
		return err
	}
	i.WebhookSecret = secret
	return nil
}

// EncryptWebhookSecret encrypts the clear WebhookSecret into
// EncryptedWebhookSecret for persistence. No-op if there is nothing to do.
func (i *Integration) EncryptWebhookSecret(passphrase string) error {
	if i.WebhookSecret == "" {
		return nil
	}
	encrypted, err := crypto.EncryptString(i.WebhookSecret, passphrase)
	if err != nil {
		return fmt.Errorf("failed to encrypt webhook secret: %w", err)
	}
	i.EncryptedWebhookSecret = encrypted
	return nil
}

// DecryptWebhookSecret decrypts EncryptedWebhookSecret into the clear
// runtime field used for constant-time comparison against inbound requests.
func (i *Integration) DecryptWebhookSecret(passphrase string) error {
	secret, err := crypto.DecryptFromHexString(i.EncryptedWebhookSecret, passphrase)
	if err != nil {
		return fmt.Errorf("failed to decrypt webhook secret: %w", err)
	}
	i.WebhookSecret = secret
	return nil
}

// Value implements the driver.Valuer interface for database serialization
func (b Integration) Value() (driver.Value, error) {
	return json.Marshal(b)
}

// Scan implements the sql.Scanner interface for database deserialization
func (b *Integration) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	v, ok := value.([]byte)
	if !ok {
		return fmt.Errorf("type assertion to []byte failed")
	}

	cloned := bytes.Clone(v)
	return json.Unmarshal(cloned, b)
}

// BlogSettings contains blog title and SEO configuration
type BlogSettings struct {
	Title            string       `json:"title,omitempty"`
	LogoURL          *string      `json:"logo_url,omitempty"`
	IconURL          *string      `json:"icon_url,omitempty"`
	SEO              *SEOSettings `json:"seo,omitempty"`
	HomePageSize     int          `json:"home_page_size,omitempty"`     // Posts per page on home (default: 20)
	CategoryPageSize int          `json:"category_page_size,omitempty"` // Posts per page on category (default: 20)
	FeedSummaryOnly  bool         `json:"feed_summary_only,omitempty"`  // When true, RSS/JSON feeds emit excerpt instead of full HTML
	FeedMaxItems     int          `json:"feed_max_items,omitempty"`     // Items per RSS/JSON feed (default and cap: 20)
}

// GetHomePageSize returns the home page size with validation and default
func (bs *BlogSettings) GetHomePageSize() int {
	if bs == nil || bs.HomePageSize < 1 || bs.HomePageSize > 100 {
		return 20 // default
	}
	return bs.HomePageSize
}

// GetCategoryPageSize returns the category page size with validation and default
func (bs *BlogSettings) GetCategoryPageSize() int {
	if bs == nil || bs.CategoryPageSize < 1 || bs.CategoryPageSize > 100 {
		return 20 // default
	}
	return bs.CategoryPageSize
}

// GetFeedMaxItems returns the feed item cap, clamped to [1, 20].
func (bs *BlogSettings) GetFeedMaxItems() int {
	if bs == nil || bs.FeedMaxItems < 1 || bs.FeedMaxItems > 20 {
		return 20
	}
	return bs.FeedMaxItems
}

// Value implements the driver.Valuer interface for database serialization
func (b BlogSettings) Value() (driver.Value, error) {
	return json.Marshal(b)
}

// Scan implements the sql.Scanner interface for database deserialization
func (b *BlogSettings) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	v, ok := value.([]byte)
	if !ok {
		return fmt.Errorf("type assertion to []byte failed")
	}

	cloned := bytes.Clone(v)
	return json.Unmarshal(cloned, b)
}

// WorkspaceSettings contains configurable workspace settings
type WorkspaceSettings struct {
	WebsiteURL                   string              `json:"website_url,omitempty"`
	LogoURL                      string              `json:"logo_url,omitempty"`
	CoverURL                     string              `json:"cover_url,omitempty"`
	Timezone                     string              `json:"timezone"`
	FileManager                  FileManagerSettings `json:"file_manager,omitempty"`
	TransactionalEmailProviderID string              `json:"transactional_email_provider_id,omitempty"`
	MarketingEmailProviderID     string              `json:"marketing_email_provider_id,omitempty"`
	// Veridian fork — pool ordonne de profils marketing. Chaque ID référence une
	// intégration email complète (SMTP Gmail app-password aujourd'hui, OAuth
	// demain). Vide = fallback strict sur MarketingEmailProviderID.
	VeridianMarketingEmailProviderIDs []string          `json:"veridian_marketing_email_provider_ids,omitempty"`
	EncryptedSecretKey                string            `json:"encrypted_secret_key,omitempty"`
	EmailTrackingEnabled              bool              `json:"email_tracking_enabled"`
	TemplateBlocks                    []TemplateBlock   `json:"template_blocks,omitempty"`
	CustomEndpointURL                 *string           `json:"custom_endpoint_url,omitempty"`
	CustomFieldLabels                 map[string]string `json:"custom_field_labels,omitempty"`
	BlogEnabled                       bool              `json:"blog_enabled"`            // Enable blog feature at workspace level
	BlogSettings                      *BlogSettings     `json:"blog_settings,omitempty"` // Blog styling and SEO settings
	DefaultLanguage                   string            `json:"default_language"`
	Languages                         []string          `json:"languages"`

	// Veridian fork — débits par classe de provider destinataire par défaut
	// pour ce workspace (emails/minute, fractions autorisées). Fallback quand
	// un broadcast ne définit pas veridian_provider_class_rates dans son
	// metadata. Vide = pas de throttle classe. Cf. veridian_provider_class.go.
	VeridianProviderClassRates map[string]float64 `json:"veridian_provider_class_rates,omitempty"`

	// Veridian fork — politique du pixel d'ouverture (email.opened) par classe
	// de provider destinataire. {classe: bool}, override du défaut tunnel
	// (ON freemail_fr/yahoo_aol/corporate, OFF google/microsoft). Fallback quand
	// un broadcast ne définit pas veridian_open_pixel_by_class dans son metadata.
	// Vide/nil = défaut tunnel. Cf. veridian_open_pixel.go. Permet la révision
	// data-driven (ex. réactiver google si les tests délivrabilité passent).
	VeridianOpenPixelByClass map[string]bool `json:"veridian_open_pixel_by_class,omitempty"`

	// Veridian fork — plafond JOURNALIER d'envois par classe de provider
	// destinataire pour ce workspace (emails/jour MAX). Fallback quand un
	// broadcast ne définit pas veridian_provider_class_daily_cap dans son
	// metadata. Vide = pas de plafond journalier classe (le débit minute
	// veridian_provider_class_rates reste appliqué). Source de vérité du
	// compteur : COUNT message_history depuis minuit. Cf. veridian_daily_cap.go.
	VeridianProviderClassDailyCap map[string]int `json:"veridian_provider_class_daily_cap,omitempty"`

	// Veridian fork — plafond JOURNALIER d'envois vers une MÊME adresse
	// (anti-harcèlement). Entier global, non keyé par classe. Fallback quand un
	// broadcast ne définit pas veridian_per_recipient_daily_cap. 0 = illimité.
	VeridianPerRecipientDailyCap int `json:"veridian_per_recipient_daily_cap,omitempty"`

	// Veridian fork — plafond JOURNALIER par ADRESSE ÉMETTRICE (warmup IP). Niveau
	// le plus général de la cascade (broadcast → infra → WORKSPACE). Dimension
	// ÉMETTRICE (≠ les caps destinataire ci-dessus) : max N envois/jour par boîte
	// d'envoi (sender). En warmup, chaque boîte monte son propre volume. Source de
	// vérité : COUNT message_history par veridian_sender_email depuis minuit UTC.
	// 0 = pas de plafond émetteur. Cf. veridian_daily_cap.go (veridianPerSenderCapGate).
	VeridianPerSenderDailyCap int `json:"veridian_per_sender_daily_cap,omitempty"`

	// Veridian fork — FENÊTRE D'ENVOI par défaut du workspace (cold outbound) :
	// horaires/jours ouvrables où les envois cold sont autorisés. Niveau le plus
	// général de la cascade (broadcast → infra → WORKSPACE). nil/invalide = pas
	// de fenêtre = envoi 24/7 (non-régression upstream). Le timezone de la
	// fenêtre, s'il est vide, retombe sur WorkspaceSettings.Timezone.
	// Cf. veridian_sending_window.go.
	VeridianSendingWindow *VeridianSendingWindow `json:"veridian_sending_window,omitempty"`

	// Veridian fork (fiche 62) : NIVEAU du journal des decisions d'envoi :
	// "off" (compteurs seuls), "transitions" (defaut), "all" (chaque examen, pour
	// deboguer un cas). Vide = defaut. Cf. veridian_decision_recorder.go.
	VeridianDecisionLogLevel string `json:"veridian_decision_log_level,omitempty"`

	// Veridian fork — JITTER TEMPOREL par défaut du workspace (cold outbound).
	// Amplitude (±) de dispersion du délai de re-planification du throttle minute,
	// en fraction du pas nominal. Niveau le plus général de la cascade (broadcast
	// → infra → WORKSPACE). Pointeur : nil = non configuré (→ défaut cold 0.30),
	// *0 = jitter explicitement désactivé. Cf. veridian_jitter.go.
	VeridianJitterPct *float64 `json:"veridian_jitter_pct,omitempty"`

	// Veridian fork — ANTI-HASH IDENTIQUE par classe de provider destinataire
	// (cold outbound) au niveau workspace. enabled : pointeur nil = non configuré
	// (→ défaut cold ON), *false = désactivé voulu. window (heures, <=0 = défaut
	// 72h). Niveau le plus général de la cascade (broadcast → infra → WORKSPACE).
	// Cf. veridian_content_hash.go.
	VeridianAntiHashEnabled     *bool `json:"veridian_anti_hash_enabled,omitempty"`
	VeridianAntiHashWindowHours int   `json:"veridian_anti_hash_window_hours,omitempty"`

	// Veridian fork (12/10/2026) — RELANCES DANS LE FIL. Quand vrai, chaque email
	// d'automation qui suit un premier envoi au meme contact dans la meme sequence part
	// avec In-Reply-To (Message-ID du mail precedent), References (chaine complete),
	// l'objet "Re: <objet du premier mail>". Pointeur : nil ou false = comportement
	// upstream (mails independants). Cf. internal/service/queue/veridian_thread_followup.go.
	VeridianThreadFollowups *bool `json:"veridian_thread_followups,omitempty"`

	// Veridian fork — EXCLUSION de classes de provider destinataire par défaut du
	// workspace (cold outbound). Liste de classes à NE PAS contacter, fallback
	// quand ni le broadcast ni l'infra ne posent d'exclusion. Niveau le plus
	// général de la cascade (broadcast → infra → WORKSPACE). Vide = aucune
	// exclusion (non-régression). Cf. veridian_excluded_classes.go.
	VeridianExcludedProviderClasses []string `json:"veridian_excluded_provider_classes,omitempty"`

	// decoded secret key, not stored in the database
	SecretKey string `json:"-"`
}

// Validate validates workspace settings
func (ws *WorkspaceSettings) Validate(passphrase string) error {
	if ws.Timezone == "" {
		return fmt.Errorf("timezone is required")
	}

	if !IsValidTimezone(ws.Timezone) {
		return fmt.Errorf("invalid timezone: %s", ws.Timezone)
	}

	if ws.WebsiteURL != "" && !govalidator.IsURL(ws.WebsiteURL) {
		return fmt.Errorf("invalid website URL: %s", ws.WebsiteURL)
	}

	if ws.LogoURL != "" && !govalidator.IsURL(ws.LogoURL) {
		return fmt.Errorf("invalid logo URL: %s", ws.LogoURL)
	}

	if ws.CoverURL != "" && !govalidator.IsURL(ws.CoverURL) {
		return fmt.Errorf("invalid cover URL: %s", ws.CoverURL)
	}

	// Validate custom endpoint URL if provided
	if ws.CustomEndpointURL != nil && *ws.CustomEndpointURL != "" {
		customURL := *ws.CustomEndpointURL
		if !govalidator.IsURL(customURL) {
			return fmt.Errorf("invalid custom endpoint URL: %s", customURL)
		}
		// Ensure it uses http or https scheme
		if !strings.HasPrefix(customURL, "http://") && !strings.HasPrefix(customURL, "https://") {
			return fmt.Errorf("custom endpoint URL must use http or https scheme: %s", customURL)
		}
	}

	// FileManager is completely optional, but if any fields are set, validate them
	if err := ws.FileManager.Validate(passphrase); err != nil {
		return fmt.Errorf("invalid file manager settings: %w", err)
	}

	// Validate template blocks if any are present
	for i, templateBlock := range ws.TemplateBlocks {
		if templateBlock.Name == "" {
			return fmt.Errorf("template block at index %d: name is required", i)
		}
		if len(templateBlock.Name) > 255 {
			return fmt.Errorf("template block at index %d: name length must be between 1 and 255", i)
		}
		if templateBlock.Block == nil || templateBlock.Block.GetType() == "" {
			return fmt.Errorf("template block at index %d: block kind is required", i)
		}
	}

	// Validate custom field labels if any are present
	if err := ws.ValidateCustomFieldLabels(); err != nil {
		return fmt.Errorf("invalid custom field labels: %w", err)
	}

	// Validate default language is set
	if ws.DefaultLanguage == "" {
		return fmt.Errorf("default language is required")
	}

	// Validate language settings - languages list is mandatory
	if len(ws.Languages) == 0 {
		return fmt.Errorf("languages list is required and must contain at least one language")
	}

	seen := make(map[string]bool)
	for _, lang := range ws.Languages {
		if !IsValidLanguage(lang) {
			return fmt.Errorf("invalid language code: %s", lang)
		}
		if seen[lang] {
			return fmt.Errorf("duplicate language code: %s", lang)
		}
		seen[lang] = true
	}

	if !IsValidLanguage(ws.DefaultLanguage) {
		return fmt.Errorf("invalid default language code: %s", ws.DefaultLanguage)
	}

	found := false
	for _, lang := range ws.Languages {
		if lang == ws.DefaultLanguage {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("default language %s must be in the languages list", ws.DefaultLanguage)
	}

	return nil
}

// Value implements the driver.Valuer interface for database serialization
func (b WorkspaceSettings) Value() (driver.Value, error) {
	return json.Marshal(b)
}

// Scan implements the sql.Scanner interface for database deserialization
func (b *WorkspaceSettings) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	v, ok := value.([]byte)
	if !ok {
		return fmt.Errorf("type assertion to []byte failed")
	}

	cloned := bytes.Clone(v)
	return json.Unmarshal(cloned, b)
}

// ValidateCustomFieldLabels validates custom field label mappings
func (ws *WorkspaceSettings) ValidateCustomFieldLabels() error {
	if len(ws.CustomFieldLabels) == 0 {
		return nil
	}

	// Define valid custom field names
	validFields := make(map[string]bool)
	for i := 1; i <= 5; i++ {
		validFields[fmt.Sprintf("custom_string_%d", i)] = true
		validFields[fmt.Sprintf("custom_number_%d", i)] = true
		validFields[fmt.Sprintf("custom_datetime_%d", i)] = true
		validFields[fmt.Sprintf("custom_json_%d", i)] = true
	}

	// Validate each custom field label
	for fieldKey, label := range ws.CustomFieldLabels {
		// Check if the field key is valid
		if !validFields[fieldKey] {
			return fmt.Errorf("invalid custom field key: %s", fieldKey)
		}

		// Check if the label is empty
		if label == "" {
			return fmt.Errorf("custom field label for '%s' cannot be empty", fieldKey)
		}

		// Check if the label is too long
		if len(label) > 100 {
			return fmt.Errorf("custom field label for '%s' exceeds maximum length of 100 characters", fieldKey)
		}
	}

	return nil
}

type Workspace struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Settings     WorkspaceSettings `json:"settings"`
	Integrations Integrations      `json:"integrations"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// Validate performs validation on the workspace fields
func (w *Workspace) Validate(passphrase string) error {
	// Validate ID
	if w.ID == "" {
		return fmt.Errorf("invalid workspace: id is required")
	}
	if !govalidator.IsAlphanumeric(w.ID) {
		return fmt.Errorf("invalid workspace: id must be alphanumeric")
	}
	if len(w.ID) > 32 {
		return fmt.Errorf("invalid workspace: id length must be between 1 and 32")
	}

	// Validate Name
	if w.Name == "" {
		return fmt.Errorf("invalid workspace: name is required")
	}
	if len(w.Name) > 255 {
		return fmt.Errorf("invalid workspace: name length must be between 1 and 255")
	}

	// Validate Settings
	if err := w.Settings.Validate(passphrase); err != nil {
		return fmt.Errorf("invalid workspace settings: %w", err)
	}

	// initialize integrations if nil
	if w.Integrations == nil {
		w.Integrations = []Integration{}
	}

	// Validate integrations if any are defined
	for _, integration := range w.Integrations {
		if err := integration.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid integration (%s): %w", integration.ID, err)
		}
	}
	if err := w.ValidateVeridianMarketingEmailProfiles(); err != nil {
		return fmt.Errorf("invalid marketing email profile pool: %w", err)
	}
	// Veridian fork (lot 2) : un lien profil vers une boite IMAP ne peut pas
	// pendre dans le vide.
	for i := range w.Integrations {
		if w.Integrations[i].Type != IntegrationTypeEmail {
			continue
		}
		if err := w.ValidateVeridianReturnIMAPLink(&w.Integrations[i].EmailProvider); err != nil {
			return fmt.Errorf("invalid email profile (%s): %w", w.Integrations[i].ID, err)
		}
	}

	return nil
}

func (w *Workspace) BeforeSave(globalSecretKey string) error {
	// Only process FileManager if there's a SecretKey to encrypt
	if w.Settings.FileManager.SecretKey != "" {
		if err := w.Settings.FileManager.EncryptSecretKey(globalSecretKey); err != nil {
			return fmt.Errorf("failed to encrypt secret key: %w", err)
		}
		// clear the secret key from the workspace settings
		w.Settings.FileManager.SecretKey = ""
	}

	if w.Settings.SecretKey == "" {
		return fmt.Errorf("workspace secret key is missing")
	}

	// Encrypt the secret key
	encryptedSecretKey, err := crypto.EncryptString(w.Settings.SecretKey, globalSecretKey)
	if err != nil {
		return fmt.Errorf("failed to encrypt secret key: %w", err)
	}
	w.Settings.EncryptedSecretKey = encryptedSecretKey

	// Process all integrations
	for i := range w.Integrations {
		if err := w.Integrations[i].BeforeSave(globalSecretKey); err != nil {
			return fmt.Errorf("failed to process integration %s: %w", w.Integrations[i].ID, err)
		}
	}

	return nil
}

func (w *Workspace) AfterLoad(globalSecretKey string) error {
	// Only decrypt if there's an EncryptedSecretKey present
	if w.Settings.FileManager.EncryptedSecretKey != "" {
		if err := w.Settings.FileManager.DecryptSecretKey(globalSecretKey); err != nil {
			return fmt.Errorf("failed to decrypt secret key: %w", err)
		}
	}

	// Decrypt the secret key
	decryptedSecretKey, err := crypto.DecryptFromHexString(w.Settings.EncryptedSecretKey, globalSecretKey)
	if err != nil {
		return fmt.Errorf("failed to decrypt secret key: %w", err)
	}
	w.Settings.SecretKey = decryptedSecretKey

	// Process all integrations
	for i := range w.Integrations {
		if err := w.Integrations[i].AfterLoad(globalSecretKey); err != nil {
			return fmt.Errorf("failed to process integration %s: %w", w.Integrations[i].ID, err)
		}
	}

	return nil
}

// GetIntegrationByID finds an integration by ID in the workspace
func (w *Workspace) GetIntegrationByID(id string) *Integration {
	for i, integration := range w.Integrations {
		if integration.ID == id {
			return &w.Integrations[i]
		}
	}
	return nil
}

// GetIntegrationsByType returns all integrations of a specific type
func (w *Workspace) GetIntegrationsByType(integrationType IntegrationType) []*Integration {
	var results []*Integration
	for i, integration := range w.Integrations {
		if integration.Type == integrationType {
			results = append(results, &w.Integrations[i])
		}
	}
	return results
}

// AddIntegration adds a new integration to the workspace
func (w *Workspace) AddIntegration(integration Integration) {
	// Check if an integration with this ID already exists
	for i, existing := range w.Integrations {
		if existing.ID == integration.ID {
			// Replace the existing integration
			w.Integrations[i] = integration
			return
		}
	}
	// Add new integration
	w.Integrations = append(w.Integrations, integration)
}

// RemoveIntegration removes an integration by ID
func (w *Workspace) RemoveIntegration(id string) bool {
	for i, integration := range w.Integrations {
		if integration.ID == id {
			// Remove by slicing it out
			w.Integrations = append(w.Integrations[:i], w.Integrations[i+1:]...)
			return true
		}
	}
	return false
}

// GetEmailProvider returns the email provider based on provider type
func (w *Workspace) GetEmailProvider(isMarketing bool) (*EmailProvider, error) {
	var integrationID string

	// Get integration ID from settings based on provider type
	if isMarketing {
		integrationID = w.Settings.MarketingEmailProviderID
	} else {
		integrationID = w.Settings.TransactionalEmailProviderID
	}

	// If no integration ID is configured, return nil
	if integrationID == "" {
		return nil, nil
	}

	// Find the integration by ID
	integration := w.GetIntegrationByID(integrationID)
	if integration == nil {
		return nil, fmt.Errorf("integration with ID %s not found", integrationID)
	}

	return &integration.EmailProvider, nil
}

// GetEmailProviderWithIntegrationID returns both the email provider and integration ID based on provider type
func (w *Workspace) GetEmailProviderWithIntegrationID(isMarketing bool) (*EmailProvider, string, error) {
	var integrationID string

	// Get integration ID from settings based on provider type
	if isMarketing {
		integrationID = w.Settings.MarketingEmailProviderID
	} else {
		integrationID = w.Settings.TransactionalEmailProviderID
	}

	// If no integration ID is configured, return nil
	if integrationID == "" {
		return nil, "", nil
	}

	// Find the integration by ID
	integration := w.GetIntegrationByID(integrationID)
	if integration == nil {
		return nil, "", fmt.Errorf("integration with ID %s not found", integrationID)
	}

	return &integration.EmailProvider, integrationID, nil
}

func (w *Workspace) MarshalJSON() ([]byte, error) {
	type Alias Workspace
	if w.Integrations == nil {
		w.Integrations = []Integration{}
	}
	return json.Marshal((*Alias)(w))
}

type FileManagerSettings struct {
	Provider           string `json:"provider,omitempty"`
	Endpoint           string `json:"endpoint"`
	Bucket             string `json:"bucket"`
	AccessKey          string `json:"access_key"`
	EncryptedSecretKey string `json:"encrypted_secret_key,omitempty"`
	// HasSecretKey is response-only metadata populated on API redacted clones.
	HasSecretKey   bool    `json:"has_secret_key,omitempty"`
	Region         *string `json:"region,omitempty"`
	CDNEndpoint    *string `json:"cdn_endpoint,omitempty"`
	ForcePathStyle bool    `json:"force_path_style"`

	// decoded secret key, not stored in the database
	SecretKey string `json:"secret_key,omitempty"`
}

func (f *FileManagerSettings) DecryptSecretKey(passphrase string) error {
	secretKey, err := crypto.DecryptFromHexString(f.EncryptedSecretKey, passphrase)
	if err != nil {
		return fmt.Errorf("failed to decrypt secret key: %w", err)
	}
	f.SecretKey = secretKey
	return nil
}

func (f *FileManagerSettings) EncryptSecretKey(passphrase string) error {
	encryptedSecretKey, err := crypto.EncryptString(f.SecretKey, passphrase)
	if err != nil {
		return fmt.Errorf("failed to encrypt secret key: %w", err)
	}
	f.EncryptedSecretKey = encryptedSecretKey
	return nil
}

func (f *FileManagerSettings) Validate(passphrase string) error {
	// Check if any field is set to determine if we should validate
	isConfigured := f.Endpoint != "" || f.Bucket != "" || f.AccessKey != "" ||
		f.EncryptedSecretKey != "" || f.SecretKey != "" ||
		(f.Region != nil) || (f.CDNEndpoint != nil)

	// If no fields are set, consider it valid (optional config)
	if !isConfigured {
		return nil
	}

	// If any field is set, validate required fields are present
	if f.Endpoint == "" {
		return fmt.Errorf("endpoint is required when file manager is configured")
	}

	if !govalidator.IsURL(f.Endpoint) {
		return fmt.Errorf("invalid endpoint: %s", f.Endpoint)
	}

	if f.Bucket == "" {
		return fmt.Errorf("bucket is required when file manager is configured")
	}

	if f.AccessKey == "" {
		return fmt.Errorf("access key is required when file manager is configured")
	}

	// Region is optional, so we don't check if it's empty
	if f.CDNEndpoint != nil && !govalidator.IsURL(*f.CDNEndpoint) {
		return fmt.Errorf("invalid cdn endpoint: %s", *f.CDNEndpoint)
	}

	// only encrypt secret key if it's not empty
	if f.SecretKey != "" {
		if err := f.EncryptSecretKey(passphrase); err != nil {
			return fmt.Errorf("failed to encrypt secret key: %w", err)
		}
	}

	return nil
}

// For database scanning
type dbWorkspace struct {
	ID           string
	Name         string
	Settings     []byte
	Integrations []byte
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// ScanWorkspace scans a workspace from the database
func ScanWorkspace(scanner interface {
	Scan(dest ...interface{}) error
}) (*Workspace, error) {
	var dbw dbWorkspace
	if err := scanner.Scan(
		&dbw.ID,
		&dbw.Name,
		&dbw.Settings,
		&dbw.Integrations,
		&dbw.CreatedAt,
		&dbw.UpdatedAt,
	); err != nil {
		return nil, err
	}

	w := &Workspace{
		ID:        dbw.ID,
		Name:      dbw.Name,
		CreatedAt: dbw.CreatedAt,
		UpdatedAt: dbw.UpdatedAt,
	}

	if err := json.Unmarshal(dbw.Settings, &w.Settings); err != nil {
		return nil, fmt.Errorf("failed to unmarshal settings: %w", err)
	}

	// Unmarshal integrations if present
	if len(dbw.Integrations) > 0 {
		if err := json.Unmarshal(dbw.Integrations, &w.Integrations); err != nil {
			return nil, fmt.Errorf("failed to unmarshal integrations: %w", err)
		}
	}

	return w, nil
}

// UserWorkspace represents the relationship between a user and a workspace
type UserWorkspace struct {
	UserID      string          `json:"user_id" db:"user_id"`
	WorkspaceID string          `json:"workspace_id" db:"workspace_id"`
	Role        string          `json:"role" db:"role"`
	Permissions UserPermissions `json:"permissions,omitempty" db:"permissions"`
	CreatedAt   time.Time       `json:"created_at" db:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at" db:"updated_at"`
}

// UserWorkspaceWithEmail extends UserWorkspace to include user email
type UserWorkspaceWithEmail struct {
	UserWorkspace
	Email               string     `json:"email" db:"email"`
	Type                UserType   `json:"type" db:"type"`
	Language            string     `json:"language" db:"language"`
	InvitationExpiresAt *time.Time `json:"invitation_expires_at" db:"invitation_expires_at"`
	InvitationID        string     `json:"invitation_id,omitempty" db:"invitation_id"`

	// === Veridian patch === True si le user est gere par le Hub Veridian.
	// Permet au service GetWorkspaceMembersWithEmail (UI) de filtrer ces
	// users, tout en preservant l'usage AttachOwner cote VeridianService
	// qui a besoin de voir tous les membres y compris managed.
	VeridianManaged bool `json:"veridian_managed,omitempty" db:"veridian_managed"`
}

// Validate performs validation on the user workspace fields
func (uw *UserWorkspace) Validate() error {
	if uw.UserID == "" {
		return fmt.Errorf("invalid user workspace: user_id is required")
	}
	if uw.WorkspaceID == "" {
		return fmt.Errorf("invalid user workspace: workspace_id is required")
	}
	if uw.Role == "" {
		return fmt.Errorf("invalid user workspace: role is required")
	}
	if uw.Role != "owner" && uw.Role != "member" {
		return fmt.Errorf("invalid user workspace: role must be either 'owner' or 'member'")
	}

	return nil
}

// HasPermission checks if the user has a specific permission for a resource
func (uw *UserWorkspace) HasPermission(resource PermissionResource, permissionType PermissionType) bool {
	if uw.VeridianAdministers() {
		return true // Owners have all permissions
	}

	if uw.Permissions == nil {
		return false
	}

	resourcePerms, exists := uw.Permissions[resource]
	if !exists {
		return false
	}

	switch permissionType {
	case PermissionTypeRead:
		return resourcePerms.Read
	case PermissionTypeWrite:
		return resourcePerms.Write
	default:
		return false
	}
}

// SetPermissions replaces all permissions for the user
func (uw *UserWorkspace) SetPermissions(permissions UserPermissions) {
	uw.Permissions = permissions
}

// WorkspaceInvitation represents an invitation to a workspace
type WorkspaceInvitation struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	InviterID   string          `json:"inviter_id"`
	Email       string          `json:"email"`
	Permissions UserPermissions `json:"permissions,omitempty"`
	ExpiresAt   time.Time       `json:"expires_at"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type WorkspaceRepository interface {
	Create(ctx context.Context, workspace *Workspace) error
	GetByID(ctx context.Context, id string) (*Workspace, error)
	GetWorkspaceByCustomDomain(ctx context.Context, hostname string) (*Workspace, error)
	List(ctx context.Context) ([]*Workspace, error)
	Update(ctx context.Context, workspace *Workspace) error
	Delete(ctx context.Context, id string) error

	// User workspace management
	AddUserToWorkspace(ctx context.Context, userWorkspace *UserWorkspace) error
	RemoveUserFromWorkspace(ctx context.Context, userID string, workspaceID string) error
	GetUserWorkspaces(ctx context.Context, userID string) ([]*UserWorkspace, error)
	GetWorkspaceUsersWithEmail(ctx context.Context, workspaceID string) ([]*UserWorkspaceWithEmail, error)
	GetUserWorkspace(ctx context.Context, userID string, workspaceID string) (*UserWorkspace, error)

	// User permission management
	UpdateUserWorkspacePermissions(ctx context.Context, userWorkspace *UserWorkspace) error

	// Workspace invitation management
	CreateInvitation(ctx context.Context, invitation *WorkspaceInvitation) error
	GetInvitationByID(ctx context.Context, id string) (*WorkspaceInvitation, error)
	GetInvitationByEmail(ctx context.Context, workspaceID, email string) (*WorkspaceInvitation, error)
	GetWorkspaceInvitations(ctx context.Context, workspaceID string) ([]*WorkspaceInvitation, error)
	DeleteInvitation(ctx context.Context, id string) error
	IsUserWorkspaceMember(ctx context.Context, userID, workspaceID string) (bool, error)
	CountWorkspaceMembersAndInvitations(ctx context.Context, workspaceID string) (int, error)
	CountWorkspaces(ctx context.Context) (int, error)

	// Database management
	GetConnection(ctx context.Context, workspaceID string) (*sql.DB, error)
	GetSystemConnection(ctx context.Context) (*sql.DB, error)
	CreateDatabase(ctx context.Context, workspaceID string) error
	DeleteDatabase(ctx context.Context, workspaceID string) error

	// Transaction management
	WithWorkspaceTransaction(ctx context.Context, workspaceID string, fn func(*sql.Tx) error) error
}

// ErrUnauthorized is returned when a user is not authorized to perform an action
type ErrUnauthorized struct {
	Message string
}

func (e *ErrUnauthorized) Error() string {
	return e.Message
}

// ErrWorkspaceNotFound is returned when a workspace is not found
type ErrWorkspaceNotFound struct {
	WorkspaceID string
}

func (e *ErrWorkspaceNotFound) Error() string {
	return fmt.Sprintf("workspace not found: %s", e.WorkspaceID)
}

// ErrUserNotWorkspaceMember is returned when an authenticated user (or
// api_key) is not a member of the workspace it is trying to act on. Distinct
// from a generic repository error so that AuthenticateUserForWorkspace (and
// anything calling GetUserWorkspace directly) can map it to HTTP 403
// without accidentally reclassifying a real DB failure the same way.
//
// === Veridian patch — mesure prod 2026-10-03 (mission "API & agents") ===
// Avant ce type, cette erreur était un fmt.Errorf anonyme : indistinguable
// d'une panne DB réelle, donc toujours remontée en 500 générique côté HTTP
// même quand le vrai cas était "clé API scopée sur un AUTRE workspace".
type ErrUserNotWorkspaceMember struct {
	UserID      string
	WorkspaceID string
}

func (e *ErrUserNotWorkspaceMember) Error() string {
	return "user is not a member of the workspace"
}

// ErrAuthenticationFailed is returned when the caller presents no valid
// identity at all: expired session, or an api_key that no longer resolves
// to a user (revoked/deleted). Distinct from ErrUnauthorized (valid
// identity, insufficient rights) so the HTTP layer can answer 401 instead
// of 403 — material for a scripted client (CLI/agent) deciding whether to
// mint a new key (401) or stop retrying (403).
//
// === Veridian patch — mesure prod 2026-10-03 (mission "API & agents") ===
type ErrAuthenticationFailed struct {
	Message string
}

func (e *ErrAuthenticationFailed) Error() string {
	return e.Message
}

// ErrTeamMemberLimitReached is returned when a workspace has reached its team member limit
type ErrTeamMemberLimitReached struct {
	Limit   int
	Current int
}

func (e *ErrTeamMemberLimitReached) Error() string {
	return fmt.Sprintf("team member limit reached: workspace has %d members and invitations (limit: %d)", e.Current, e.Limit)
}

// ErrWorkspaceLimitReached is returned when the system has reached its workspace limit
type ErrWorkspaceLimitReached struct {
	Limit   int
	Current int
}

func (e *ErrWorkspaceLimitReached) Error() string {
	return fmt.Sprintf("workspace limit reached: %d workspaces exist (limit: %d)", e.Current, e.Limit)
}

// WorkspaceServiceInterface defines the interface for workspace operations
type WorkspaceServiceInterface interface {
	CreateWorkspace(ctx context.Context, id, name, websiteURL, logoURL, coverURL, timezone string, fileManager FileManagerSettings, defaultLanguage string, languages []string) (*Workspace, error)
	GetWorkspace(ctx context.Context, id string) (*Workspace, error)
	ListWorkspaces(ctx context.Context) ([]*Workspace, error)
	UpdateWorkspace(ctx context.Context, id, name string, settings WorkspaceSettings) (*Workspace, error)
	DeleteWorkspace(ctx context.Context, id string) error
	GetWorkspaceMembersWithEmail(ctx context.Context, id string) ([]*UserWorkspaceWithEmail, error)
	InviteMember(ctx context.Context, workspaceID, email string, permissions UserPermissions) (*WorkspaceInvitation, string, error)
	AddUserToWorkspace(ctx context.Context, workspaceID string, userID string, role string, permissions UserPermissions) error
	RemoveUserFromWorkspace(ctx context.Context, workspaceID string, userID string) error
	TransferOwnership(ctx context.Context, workspaceID string, newOwnerID string, currentOwnerID string) error
	CreateAPIKey(ctx context.Context, workspaceID string, emailPrefix string) (string, string, error)
	RemoveMember(ctx context.Context, workspaceID string, userIDToRemove string) error
	// RevokeAPIKey revokes (deletes) an API key user. Unlike RemoveMember it is
	// restricted to users of type api_key (returns an error on a human member)
	// and is callable by the workspace owner OR any member with write access
	// on the "workspace" resource (the closest equivalent to an "admin" role
	// in this permission model — the app has no literal admin role, see
	// console/src/pages/settings/AgentApiKeysPage.tsx for the UI gate).
	RevokeAPIKey(ctx context.Context, workspaceID string, apiKeyUserID string) error
	// ListAPIKeys returns the API-key-type members of a workspace, with
	// masked email/prefix, suitable for display in the "API & agents" page.
	ListAPIKeys(ctx context.Context, workspaceID string) ([]*APIKeySummary, error)
	// CreateAgentInstallToken mints a fresh api_key + a one-time, short-lived
	// install token exchanged by /agent/install.sh (the raw key never
	// appears in the install command / shell history).
	CreateAgentInstallToken(ctx context.Context, workspaceID string) (string, *AgentInstallToken, error)
	// ExchangeAgentInstallToken consumes a one-time install token and
	// returns the api_key it unlocks. Public route: the token IS the secret.
	ExchangeAgentInstallToken(ctx context.Context, rawToken string) (*AgentInstallCredentials, error)

	// Invitation management
	GetInvitationByID(ctx context.Context, invitationID string) (*WorkspaceInvitation, error)
	AcceptInvitation(ctx context.Context, invitationID, workspaceID, email string) (*AuthResponse, error)
	DeleteInvitation(ctx context.Context, invitationID string) error

	// Integration management
	CreateIntegration(ctx context.Context, req CreateIntegrationRequest) (string, error)
	UpdateIntegration(ctx context.Context, req UpdateIntegrationRequest) error
	DeleteIntegration(ctx context.Context, workspaceID, integrationID string) error

	// Permission management
	SetUserPermissions(ctx context.Context, workspaceID, userID string, permissions UserPermissions) error
}

// Request/Response types

// CreateAPIKeyRequest defines the request structure for creating an API key
type CreateAPIKeyRequest struct {
	WorkspaceID string `json:"workspace_id"`
	EmailPrefix string `json:"email_prefix"`
	// Veridian : durée en jours, 0 ou absent = 10 ans (veridian_api_key_expiry.go).
	ExpiresInDays int `json:"expires_in_days,omitempty"`
}

// Validate validates the create API key request
func (r *CreateAPIKeyRequest) Validate() error {
	if r.WorkspaceID == "" {
		return errors.New("workspace ID is required")
	}
	if r.EmailPrefix == "" {
		return errors.New("email prefix is required")
	}
	return nil
}

// RevokeAPIKeyRequest defines the request structure for revoking an API key
type RevokeAPIKeyRequest struct {
	WorkspaceID string `json:"workspace_id"`
	UserID      string `json:"user_id"`
}

// Validate validates the revoke API key request
func (r *RevokeAPIKeyRequest) Validate() error {
	if r.WorkspaceID == "" {
		return errors.New("workspace ID is required")
	}
	if r.UserID == "" {
		return errors.New("user ID is required")
	}
	return nil
}

// APIKeySummary is the display-safe projection of an api_key-type workspace
// member: no token, no raw email — a masked prefix only.
type APIKeySummary struct {
	UserID        string     `json:"user_id"`
	Name          string     `json:"name"`
	MaskedEmail   string     `json:"masked_email"`
	CreatedAt     time.Time  `json:"created_at"`
	LastUsedAt    *time.Time `json:"last_used_at,omitempty"`
	VeridianOwned bool       `json:"veridian_owned"`
}

// CreateIntegrationRequest defines the request structure for creating an integration
type CreateIntegrationRequest struct {
	WorkspaceID       string                       `json:"workspace_id"`
	Name              string                       `json:"name"`
	Type              IntegrationType              `json:"type"`
	Provider          EmailProvider                `json:"provider,omitempty"`           // For email integrations
	SupabaseSettings  *SupabaseIntegrationSettings `json:"supabase_settings,omitempty"`  // For Supabase integrations
	LLMProvider       *LLMProvider                 `json:"llm_provider,omitempty"`       // For LLM integrations
	FirecrawlSettings *FirecrawlSettings           `json:"firecrawl_settings,omitempty"` // For Firecrawl integrations
	// Veridian fork — config IMAP self-service (Lot 8 cold outbound). Présent ssi
	// Type == "imap". Sans ce champ, l'UI ne peut pas configurer la boîte IMAP de
	// retour qui alimente bounce-loop (Lot 2) + stop-on-reply (Lot 3).
	IMAPSettings *IMAPSettings `json:"imap_settings,omitempty"` // For IMAP integrations
}

func (r *CreateIntegrationRequest) Validate(passphrase string) error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace ID is required")
	}

	if r.Name == "" {
		return fmt.Errorf("integration name is required")
	}

	if r.Type == "" {
		return fmt.Errorf("integration type is required")
	}

	// Validate based on integration type
	switch r.Type {
	case IntegrationTypeEmail:
		if err := r.Provider.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid provider configuration: %w", err)
		}
	case IntegrationTypeSupabase:
		if r.SupabaseSettings == nil {
			return fmt.Errorf("supabase settings are required for supabase integration")
		}
		if err := r.SupabaseSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid supabase settings: %w", err)
		}
	case IntegrationTypeLLM:
		if r.LLMProvider == nil {
			return fmt.Errorf("llm provider settings are required for llm integration")
		}
		if err := r.LLMProvider.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid llm provider configuration: %w", err)
		}
	case IntegrationTypeFirecrawl:
		if r.FirecrawlSettings == nil {
			return fmt.Errorf("firecrawl settings are required for firecrawl integration")
		}
		if err := r.FirecrawlSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid firecrawl settings: %w", err)
		}
	case IntegrationTypeIMAP:
		// Veridian fork — config IMAP self-service (Lot 8). Le password est
		// chiffré en place par IMAPSettings.Validate (même pattern que SMTP).
		if r.IMAPSettings == nil {
			return fmt.Errorf("imap settings are required for imap integration")
		}
		if err := r.IMAPSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid imap settings: %w", err)
		}
	default:
		return fmt.Errorf("unsupported integration type: %s", r.Type)
	}

	return nil
}

// UpdateIntegrationRequest defines the request structure for updating an integration
type UpdateIntegrationRequest struct {
	WorkspaceID       string                       `json:"workspace_id"`
	IntegrationID     string                       `json:"integration_id"`
	Name              string                       `json:"name"`
	Provider          EmailProvider                `json:"provider,omitempty"`           // For email integrations
	SupabaseSettings  *SupabaseIntegrationSettings `json:"supabase_settings,omitempty"`  // For Supabase integrations
	LLMProvider       *LLMProvider                 `json:"llm_provider,omitempty"`       // For LLM integrations
	FirecrawlSettings *FirecrawlSettings           `json:"firecrawl_settings,omitempty"` // For Firecrawl integrations
	// Veridian fork — config IMAP self-service (Lot 8 cold outbound). Présent ssi
	// l'intégration éditée est de type "imap".
	IMAPSettings *IMAPSettings `json:"imap_settings,omitempty"` // For IMAP integrations
}

func (r *UpdateIntegrationRequest) Validate(passphrase string) error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace ID is required")
	}

	if r.IntegrationID == "" {
		return fmt.Errorf("integration ID is required")
	}

	if r.Name == "" {
		return fmt.Errorf("integration name is required")
	}

	// Validate provider/settings configuration based on what's provided
	// Note: We don't validate the type here since it cannot be changed in updates
	if r.Provider.Kind != "" {
		if err := r.Provider.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid provider configuration: %w", err)
		}
	} else if r.SupabaseSettings != nil {
		if err := r.SupabaseSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid supabase settings: %w", err)
		}
	} else if r.LLMProvider != nil {
		if err := r.LLMProvider.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid llm provider configuration: %w", err)
		}
	} else if r.FirecrawlSettings != nil {
		if err := r.FirecrawlSettings.Validate(passphrase); err != nil {
			return fmt.Errorf("invalid firecrawl settings: %w", err)
		}
	} else if r.IMAPSettings != nil {
		// Veridian fork — IMAP (Lot 8) : on NE valide PAS le password ici à
		// l'édition. À l'update, le payload n'embarque pas l'EncryptedPassword
		// existant (il vit en DB) : l'admin peut re-sauver sans retaper le mot de
		// passe, donc Password="" est légitime. IMAPSettings.Validate exigerait
		// pourtant un password → faux négatif. Le service UpdateIntegration
		// recopie l'EncryptedPassword existant PUIS appelle integration.Validate()
		// qui valide l'ensemble correctement. On se limite ici aux champs
		// structurels (host/port/username), comme pour la cohérence d'un payload.
		if strings.TrimSpace(r.IMAPSettings.Host) == "" {
			return fmt.Errorf("invalid imap settings: host is required")
		}
		if r.IMAPSettings.Port <= 0 || r.IMAPSettings.Port > 65535 {
			return fmt.Errorf("invalid imap settings: invalid port number: %d", r.IMAPSettings.Port)
		}
		if strings.TrimSpace(r.IMAPSettings.Username) == "" {
			return fmt.Errorf("invalid imap settings: username is required")
		}
	}

	return nil
}

// DeleteIntegrationRequest defines the request structure for deleting an integration
type DeleteIntegrationRequest struct {
	WorkspaceID   string `json:"workspace_id"`
	IntegrationID string `json:"integration_id"`
}

func (r *DeleteIntegrationRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace ID is required")
	}

	if r.IntegrationID == "" {
		return fmt.Errorf("integration ID is required")
	}

	return nil
}

type CreateWorkspaceRequest struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Settings WorkspaceSettings `json:"settings"`
}

func (r *CreateWorkspaceRequest) Validate(passphrase string) error {
	// Validate ID
	if r.ID == "" {
		return fmt.Errorf("invalid create workspace request: id is required")
	}
	if !govalidator.IsAlphanumeric(r.ID) {
		return fmt.Errorf("invalid create workspace request: id must be alphanumeric")
	}
	if len(r.ID) > 32 {
		return fmt.Errorf("invalid create workspace request: id length must be between 1 and 32")
	}

	// Validate Name
	if r.Name == "" {
		return fmt.Errorf("invalid create workspace request: name is required")
	}
	if len(r.Name) > 32 {
		return fmt.Errorf("invalid create workspace request: name length must be between 1 and 32")
	}

	// Validate Settings
	if err := r.Settings.Validate(passphrase); err != nil {
		return fmt.Errorf("invalid create workspace request: %w", err)
	}

	return nil
}

type GetWorkspaceRequest struct {
	ID string `json:"id"`
}

type UpdateWorkspaceRequest struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Settings WorkspaceSettings `json:"settings"`
}

func (r *UpdateWorkspaceRequest) Validate(passphrase string) error {
	// Validate ID
	if r.ID == "" {
		return fmt.Errorf("invalid update workspace request: id is required")
	}
	if !govalidator.IsAlphanumeric(r.ID) {
		return fmt.Errorf("invalid update workspace request: id must be alphanumeric")
	}
	if len(r.ID) > 32 {
		return fmt.Errorf("invalid update workspace request: id length must be between 1 and 32")
	}

	// Validate Name
	if r.Name == "" {
		return fmt.Errorf("invalid update workspace request: name is required")
	}
	if len(r.Name) > 32 {
		return fmt.Errorf("invalid update workspace request: name length must be between 1 and 32")
	}

	// Validate Settings
	if err := r.Settings.Validate(passphrase); err != nil {
		return fmt.Errorf("invalid update workspace request: %w", err)
	}

	return nil
}

type DeleteWorkspaceRequest struct {
	ID string `json:"id"`
}

func (r *DeleteWorkspaceRequest) Validate() error {
	if r.ID == "" {
		return fmt.Errorf("invalid delete workspace request: id is required")
	}
	if !govalidator.IsAlphanumeric(r.ID) {
		return fmt.Errorf("invalid delete workspace request: id must be alphanumeric")
	}
	if len(r.ID) > 32 {
		return fmt.Errorf("invalid delete workspace request: id length must be between 1 and 32")
	}

	return nil
}

type InviteMemberRequest struct {
	WorkspaceID string          `json:"workspace_id"`
	Email       string          `json:"email"`
	Permissions UserPermissions `json:"permissions,omitempty"`
}

// SetUserPermissionsRequest defines the request structure for setting user permissions
type SetUserPermissionsRequest struct {
	WorkspaceID string          `json:"workspace_id"`
	UserID      string          `json:"user_id"`
	Permissions UserPermissions `json:"permissions"`
}

// Validate validates the set user permissions request
func (r *SetUserPermissionsRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if !govalidator.IsAlphanumeric(r.WorkspaceID) {
		return fmt.Errorf("workspace_id must be alphanumeric")
	}
	if len(r.WorkspaceID) > 32 {
		return fmt.Errorf("workspace_id length must be between 1 and 32")
	}
	if r.UserID == "" {
		return fmt.Errorf("user_id is required")
	}
	if r.Permissions == nil {
		return fmt.Errorf("permissions is required")
	}
	return nil
}

func (r *InviteMemberRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("invalid invite member request: workspace_id is required")
	}
	if !govalidator.IsAlphanumeric(r.WorkspaceID) {
		return fmt.Errorf("invalid invite member request: workspace_id must be alphanumeric")
	}
	if len(r.WorkspaceID) > 32 {
		return fmt.Errorf("invalid invite member request: workspace_id length must be between 1 and 32")
	}

	if r.Email == "" {
		return fmt.Errorf("invalid invite member request: email is required")
	}
	if !govalidator.IsEmail(r.Email) {
		return fmt.Errorf("invalid invite member request: email is not valid")
	}

	return nil
}

// TestEmailProviderRequest is the request for testing an email provider
// It includes the provider config, a recipient email, and the workspace ID
type TestEmailProviderRequest struct {
	Provider      EmailProvider `json:"provider"`
	IntegrationID string        `json:"integration_id,omitempty"`
	To            string        `json:"to"`
	WorkspaceID   string        `json:"workspace_id"`
}

// TestEmailProviderResponse is the response for testing an email provider
// It can be extended to include more details if needed
type TestEmailProviderResponse struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}
