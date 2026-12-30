import { api } from './client'
export interface EmailProfileUsage {
  integration_id: string
  // `used` is quota capacity consumed. It may be greater than accepted_used
  // when SMTP returned an ambiguous result after DATA.
  used: number
  accepted_used: number
  cap: number
  remaining: number
  // Keep unknown future backend classes visible instead of silently folding
  // them into a misleading canonical bucket.
  accepted_by_provider_class: Record<string, number>
}

export interface EmailProfilesUsageResponse {
  date: string
  total_used: number
  total_accepted: number
  profiles: EmailProfileUsage[]
}

export const emailProfilesUsageService = {
  get: (workspaceId: string) => {
    const searchParams = new URLSearchParams({ workspace_id: workspaceId })
    return api.get<EmailProfilesUsageResponse>(
      `/api/veridian/emailProfiles.usage?${searchParams.toString()}`
    )
  }
}

// ── Lot 3 : page « Profils d'envoi » ─────────────────────────────────────────
// Miroir de internal/domain/veridian_email_profile_overview.go et
// veridian_effective_plan.go. Aucun secret ne transite par ces types.

export type EmailProfileType = 'smtp' | 'gmail_app_password' | 'gmail_oauth' | 'gmail_hub' | string
// unassigned : créé, ni dans la rotation ni transactionnel (traité comme commercial hors rotation).
export type EmailProfileUsageKind = 'commercial' | 'transactional' | 'unassigned'

// Portes de plafond journalier (VeridianPlanGate*).
export type EmailProfilePlanGate =
  | 'warmup'
  | 'profile_cap'
  | 'per_sender'
  | 'class_cap'
  | 'none'
  | string

// Raisons de blocage d'un envoi maintenant (VeridianPlanBlock*).
export type EmailProfilePlanBlock =
  | 'paused'
  | 'not_in_rotation'
  | 'unverified'
  | 'window_closed'
  | 'excluded_class'
  | 'reputation_stopped'
  | 'warmup'
  | 'profile_cap'
  | 'per_sender'
  | 'class_cap'
  | string

export interface EmailProfilePlanGateRow {
  name: EmailProfilePlanGate
  cap: number
  used: number
  remaining: number
  detail?: string
}

export interface EmailProfilePlanClass {
  class: string
  excluded: boolean
  rate_per_min: number
  rate_configured: number
  daily_cap: number | null
  daily_cap_configured: number | null
  sent_today: number
  remaining: number | null
  slowdown_factor: number
  // hard_bounce_rate | policy_refusal_rate | complaint | bulk_policy_refusal
  slowdown_reason?: string
  // Taux (0 à 1) qui a déclenché le ralentissement (rejets durs ou refus 5.7.x).
  slowdown_rate?: number
  sent_7d?: number
  stopped: boolean
  sendable_now: boolean
  blocked_by?: EmailProfilePlanBlock
  // Lot 6 : capacité du jour de la classe (envois du jour, envoyés compris). null = sans limite.
  capacity_remaining?: number | null
  capacity_configured?: number | null
  capacity_useful?: number | null
  // Part du stock dû aujourd'hui attribuée à ce profil, null = stock non mesuré.
  stock?: number | null
  // class_cap | rate | excluded | reputation_stopped | window_closed | none
  capacity_limiter?: string
}

// Lot 6 : capacité du jour d'un profil commercial = somme des classes, bornée par les portes de profil.
export interface EmailProfilePlanCapacity {
  applicable: boolean
  sent: number
  configured: number | null
  remaining_configured: number | null
  useful: number | null
  remaining_useful: number | null
  unusable: number | null
  stock_known: boolean
  // warmup | profile_cap | per_sender | class_caps | class_rates | window_closed | classes_blocked | none
  limiting: string
  limiting_class?: string
  stock_limiting_class?: string
  profile_bound: number | null
  profile_bound_gate: string
  sum_remaining: number | null
  flat_cap: number
  window_minutes_left: number
  window_minutes_full: number
  full_day_configured: number | null
  full_day_limiting: string
}

export interface EmailProfilePlanWindow {
  configured: boolean
  open_now: boolean
  next_open_at?: string
  days?: number[]
  start_hour?: number
  end_hour?: number
  timezone?: string
  source: string
}

export interface EmailProfilePlanWarmup {
  active: boolean
  day?: number
  of?: number
  cap_today?: number
  started_at?: string
}

export interface EmailProfilePlan {
  date: string
  applicable: boolean
  mode: EmailProfileUsageKind
  paused: boolean
  daily_cap_today: number | null
  limiting_gate: EmailProfilePlanGate
  limiting_detail?: string
  sent_today: number
  reserved_today: number
  remaining_today: number | null
  remaining_gate: EmailProfilePlanGate
  gates: EmailProfilePlanGateRow[]
  per_recipient_daily_cap: number
  per_sender_daily_cap: number
  profile_daily_cap: number
  native_rate_per_min: number
  class_caps_source: string
  class_rates_source: string
  warmup: EmailProfilePlanWarmup
  window: EmailProfilePlanWindow
  excluded_classes: string[]
  sender_domains: string[]
  domain_slowdown_factor: number
  complaints_7d: number
  reputation_alert: boolean
  classes: EmailProfilePlanClass[]
  // Absent d'un serveur plus ancien.
  capacity?: EmailProfilePlanCapacity
  sendable_now: boolean
  blocked_by: EmailProfilePlanBlock[]
}

export interface EmailProfileSender {
  email: string
  name: string
  is_default: boolean
}

// Miroir de internal/domain/veridian_inbox_reading.go : la boîte de retour est-elle lue ? Jamais un secret, seulement « différent ou non ».
export interface InboxReading {
  state: 'ok' | 'refused' | 'failing' | 'checking' | 'unknown'
  last_ok_at: string | null
  // Profil d'envoi du même compte, dont le mot de passe peut servir à lire.
  sending_profile_id?: string
  password_differs: boolean
  // Mail lit depuis cette date avec le mot de passe d'envoi, l'ancien étant refusé.
  repaired_at?: string
}

export interface EmailProfileInbox {
  integration_id: string
  name: string
  host: string
  address: string
  folder?: string
  linked_profiles: string[]
  // Absent d'un serveur plus ancien.
  reading?: InboxReading | null
}

export interface EmailProfileOverview {
  integration_id: string
  name: string
  kind: string
  type: EmailProfileType
  usage: EmailProfileUsageKind
  in_rotation: boolean
  paused: boolean
  verified: boolean
  verified_at: string | null
  credentials_configured: boolean
  senders: EmailProfileSender[]
  return_inbox: EmailProfileInbox | null
  plan: EmailProfilePlan
}

// Lot 5 : surveillance du profil transactionnel (volume et réputation), mesurée et jamais
// bloquante. Miroir de internal/domain/veridian_transactional_watch.go.
export type TransactionalWatchLevel = 'ok' | 'watch' | 'alert' | 'unknown'

export interface TransactionalWatchAlert {
  // volume_spike | hard_bounce_rate | complaint_rate | policy_refusal_rate
  code: string
  level: 'watch' | 'alert'
  value: number
  watch_threshold: number
  alert_threshold: number
  message: string
}

export interface TransactionalWatch {
  profile_id: string
  profile_name: string
  level: TransactionalWatchLevel
  blocking: false
  sent_today: number
  baseline_per_day: number
  sent_7d: number
  hard_bounce_rate_7d: number
  complaint_rate_7d: number
  policy_refusal_rate_7d: number
  alerts: TransactionalWatchAlert[]
  error?: string
}

export interface EmailProfilesOverview {
  date: string
  generated_at: string
  timezone: string
  profiles: EmailProfileOverview[]
  global_inboxes: EmailProfileInbox[]
  usage_conflicts: string[]
  totals: {
    commercial_sent_today: number
    transactional_sent_today: number
    commercial_capacity_today: number | null
    // Lot 6 : capacité utile (limitée par le stock dû), null si le stock n'est pas mesuré.
    commercial_useful_capacity_today?: number | null
    active_commercial_profiles: number
    paused_profiles: number
  }
  // Absent d'un serveur plus ancien ; null sans profil transactionnel.
  transactional_watch?: TransactionalWatch | null
}

export interface CreateEmailProfileRequest {
  workspace_id: string
  // gmail_hub : le Gmail relié au Hub par « Connecter Gmail », lu par le serveur (fiche 112)
  type: 'smtp_imap' | 'gmail_app_password' | 'gmail_hub'
  name?: string
  sender_email?: string
  sender_name?: string
  smtp?: { host: string; port: number; use_tls: boolean; username: string; password: string }
  imap?: {
    host: string
    port: number
    use_tls: boolean
    username: string
    password: string
    folder?: string
  }
  // Gmail seulement : saisi une fois, jamais relu ni renvoyé.
  app_password?: string
  gmail_account_type?: 'personal' | 'workspace'
  profile_daily_cap?: number
}

export interface CreateEmailProfileResponse {
  integration_id: string
  imap_integration_id?: string
}

export const emailProfilesOverviewService = {
  get: (workspaceId: string) => {
    const searchParams = new URLSearchParams({ workspace_id: workspaceId })
    return api.get<EmailProfilesOverview>(
      `/api/veridian/emailProfiles.overview?${searchParams.toString()}`
    )
  }
}

export const emailProfilesCreateService = {
  create: (request: CreateEmailProfileRequest) =>
    api.post<CreateEmailProfileResponse>('/api/veridian/emailProfiles.create', request),
  // Fiche 112 : Gmail reliés au Hub (limite du plan, à reconnecter) et révocation du jeton Google d'un profil.
  gmailAccounts: (workspaceId: string) =>
    api.get<GmailAccounts>(
      `/api/veridian/emailProfiles.gmailAccounts?${new URLSearchParams({ workspace_id: workspaceId }).toString()}`
    ),
  // Fiche 123 : lit la boîte avec le mot de passe d'envoi du même compte. Le serveur l'essaie une fois et ne l'enregistre que s'il est accepté.
  useSendingPassword: (workspaceId: string, inboxId: string) =>
    api.post<{ applied: boolean }>('/api/veridian/emailProfiles.useSendingPassword', {
      workspace_id: workspaceId,
      integration_id: inboxId
    }),
  // Fiche 112 : lit aussi les réponses dans le Gmail relié (mot de passe d'application essayé une fois, même profil). Vide : rattache la
  // boîte que l'espace lit déjà à cette adresse.
  readGmail: (workspaceId: string, integrationId: string, appPassword: string) =>
    api.post<{ applied: boolean; imap_integration_id: string }>('/api/veridian/emailProfiles.readGmail', {
      workspace_id: workspaceId,
      integration_id: integrationId,
      app_password: appPassword
    }),
  disconnectGmail: (workspaceId: string, integrationId: string) =>
    api.post<{ disconnected: boolean }>('/api/veridian/emailProfiles.disconnectGmail', {
      workspace_id: workspaceId,
      integration_id: integrationId
    })
}

export interface GmailAccount {
  email: string
  type: 'gratuit' | 'workspace' | string
  account_id: string
  needs_reauth: boolean
  plafond_jour: number
  integration_id?: string
}

export interface GmailAccounts {
  comptes: GmailAccount[]
  limite: number | null
}

// Lot 4 : usage et pause passent par une API dediee. Le serveur valide l exclusivite
// (un profil est commercial OU transactionnel) et applique tout en une ecriture ; un
// refus est un 400 {"error": "message lisible"} que ApiError porte tel quel.
export interface SetEmailProfileUsageRequest {
  workspace_id: string
  integration_id: string
  usage: EmailProfileUsageKind
}

export interface SetEmailProfileUsageResponse {
  integration_id: string
  usage: EmailProfileUsageKind
  in_rotation: boolean
  paused: boolean
  // Identifiants du pool commercial apres l ecriture
  rotation: string[]
  // Profil transactionnel apres l ecriture ; vide s il n y en a pas
  transactional_integration_id: string
}

export interface EmailProfilePauseRequest {
  workspace_id: string
  integration_id: string
}

export interface EmailProfilePauseResponse {
  integration_id: string
  paused: boolean
}

export const emailProfilesStateService = {
  setUsage: (request: SetEmailProfileUsageRequest) =>
    api.post<SetEmailProfileUsageResponse>('/api/veridian/emailProfiles.setUsage', request),
  pause: (request: EmailProfilePauseRequest) =>
    api.post<EmailProfilePauseResponse>('/api/veridian/emailProfiles.pause', request),
  resume: (request: EmailProfilePauseRequest) =>
    api.post<EmailProfilePauseResponse>('/api/veridian/emailProfiles.resume', request)
}
