// À recontacter et opposition (fiches 131 et 132). Miroir du contrat serveur :
//   internal/veridian/recontact/liste.go, api.go, api_liste.go (routes /api/veridian/contacts.*)
//   internal/veridian/opposition/api.go (contacts.opposition, contacts.annulerOpposition)
// Aucune route ici n'envoie de mail. Aucun contenu de mail ni adresse n'entre dans un journal.

import { ApiError, api } from './client'

const BASE = '/api/veridian'

/** Une personne qui a répondu et attend un nouveau contact. `reponse` absent = texte illisible (la ligne reste utilisable). */
export interface RecontactItem {
  email: string
  reponse_le: string
  date_posee: string | null
  pose_par?: string
  pose_par_genre?: 'personne' | 'cle'
  interet: string
  suggestion?: string
  reponse?: string
  reponse_message_id?: string
}

export interface RecontactCompte {
  dues: number
  sans_date: number
}

export interface RecontactListe {
  jour: string
  dues: RecontactItem[]
  sans_date: RecontactItem[]
  compte: RecontactCompte
}

export interface RecontactCompteReponse extends RecontactCompte {
  jour: string
}

export interface PoseDate {
  date_posee: string | null
}

export interface LeveeReponse {
  levee: boolean
  par: string
  par_genre: string
}

export interface Opposition {
  email: string
  active: boolean
  opposed_at: string
  motif: string
  message_id?: string
  phrase?: string
  annulee_at?: string
  annulee_par?: string
}

/** Refus stables du serveur (champ `code`). Les routes d'opposition n'ont pas de code : repli sur le statut HTTP. */
export type RecontactRefus =
  | 'droit'
  | 'acces'
  | 'opposition_active'
  | 'pas_de_reponse'
  | 'parametres'
  | 'corps_invalide'
  | 'date'
  | 'espace'
  | 'lecture'
  | 'ecriture'
  | 'reseau'
  | 'inconnu'

const CODES: readonly RecontactRefus[] = [
  'droit',
  'acces',
  'opposition_active',
  'pas_de_reponse',
  'parametres',
  'corps_invalide',
  'date',
  'espace',
  'lecture',
  'ecriture'
]

export function recontactRefus(err: unknown): RecontactRefus {
  if (err instanceof TypeError) return 'reseau'
  if (!(err instanceof ApiError)) return 'inconnu'
  const code = (err.data as { code?: string } | undefined)?.code
  if (code && (CODES as readonly string[]).includes(code)) return code as RecontactRefus
  if (err.status === 403) return 'acces'
  return 'inconnu'
}

/** Résultat d'inscription par personne : `enrolled`, `already_active`, `blocked` ou `error`. Un 200 ne suffit pas : il faut lire ce statut. */
export interface InscriptionResultat {
  email: string
  /** already_done : séquence « une seule fois » déjà suivie. already_active : déjà dans la séquence, ou mail en file. blocked : a répondu ou s'oppose (reason). */
  status: 'enrolled' | 'already_active' | 'already_done' | 'blocked' | 'error'
  reason?: 'replied' | 'opposed'
  error?: string
}

export interface InscriptionReponse {
  enrolled: number
  skipped: number
  failed: number
  results: InscriptionResultat[]
}

/** Statut de la personne dans la réponse, ou `error` si la réponse ne la mentionne pas. */
export function resultatInscription(res: InscriptionReponse, email: string): InscriptionResultat {
  const cible = email.trim().toLowerCase()
  return res.results?.find((r) => r.email.toLowerCase() === cible) ?? { email: cible, status: 'error', error: 'réponse incomplète' }
}

/** Raison donnée par le serveur dans un refus (champ `error`), ou null. */
export function raisonServeur(err: unknown): string | null {
  if (!(err instanceof ApiError)) return null
  const e = (err.data as { error?: unknown } | undefined)?.error
  return typeof e === 'string' && e.trim() !== '' ? e : null
}

const query = (params: Record<string, string>) => new URLSearchParams(params).toString()

export const recontactService = {
  /** Liste « À recontacter » : dates arrivées (`dues`) et « plus tard » sans date (`sans_date`), bornées à 200. */
  liste: (workspaceId: string): Promise<RecontactListe> =>
    api.get<RecontactListe>(`${BASE}/contacts.aRecontacter?${query({ workspace_id: workspaceId })}`),

  /** État d'une seule personne : sa date posée, même future, et la date que sa réponse suggère. null si elle n'a ni réponse, ni date. */
  personne: async (workspaceId: string, email: string): Promise<RecontactItem | null> => {
    const res = await api.get<{ personne: RecontactItem | null }>(`${BASE}/contacts.aRecontacter?${query({ workspace_id: workspaceId, email })}`)
    return res.personne ?? null
  },

  /** Envois automatiques arrêtés parce que la personne a écrit (fiche 136) : la date, ou null si rien ne l'arrête. */
  arret: async (workspaceId: string, email: string): Promise<string | null> => {
    const res = await api.get<{ arret?: { le: string } | null }>(`${BASE}/contacts.aRecontacter?${query({ workspace_id: workspaceId, email })}`)
    return res.arret?.le ?? null
  },

  /** Totaux exacts, même filtre que la liste. */
  compte: (workspaceId: string): Promise<RecontactCompteReponse> =>
    api.get<RecontactCompteReponse>(`${BASE}/contacts.aRecontacter.compte?${query({ workspace_id: workspaceId })}`),

  /** Pose une date « Recontacter à partir du… » (AAAA-MM-JJ). La date ne fait que ranger la personne : rien ne part. */
  poser: (workspaceId: string, email: string, date: string): Promise<PoseDate> =>
    api.post<PoseDate>(`${BASE}/contacts.recontacter`, { workspace_id: workspaceId, email, date }),

  /** Retire la date posée. */
  retirer: (workspaceId: string, email: string): Promise<PoseDate> =>
    api.post<PoseDate>(`${BASE}/contacts.recontacter`, { workspace_id: workspaceId, email, retirer: true }),

  /** Lève le blocage de la dernière réponse, pour cette seule personne. Aucun envoi. */
  lever: (workspaceId: string, email: string): Promise<LeveeReponse> =>
    api.post<LeveeReponse>(`${BASE}/contacts.lever`, { workspace_id: workspaceId, email }),

  /** Statut d'opposition : null si la personne n'en a jamais eu une. */
  opposition: async (workspaceId: string, email: string): Promise<Opposition | null> => {
    const res = await api.get<{ opposition: Opposition | null }>(`${BASE}/contacts.opposition?${query({ workspace_id: workspaceId, email })}`)
    return res.opposition ?? null
  },

  /** Inscrit une personne au nœud d'entrée d'une séquence live (route générale, pas /api/veridian). Lire `results[].status`. */
  inscrire: (workspaceId: string, automationId: string, email: string): Promise<InscriptionReponse> =>
    api.post<InscriptionReponse>('/api/automations.enroll', { workspace_id: workspaceId, automation_id: automationId, contact_emails: [email] }),

  /** Reprend une séquence depuis son début pour cette personne (automations:write). Refus : la raison est dans `error`. */
  reprendre: (workspaceId: string, automationId: string, email: string): Promise<unknown> =>
    api.post<unknown>('/api/automations.resetContact', { workspace_id: workspaceId, automation_id: automationId, email }),

  /** Lève une opposition active. Administrateur seulement (le serveur refuse les autres) ; `confirme` est exigé. */
  annulerOpposition: (workspaceId: string, email: string): Promise<unknown> =>
    api.post<unknown>(`${BASE}/contacts.annulerOpposition`, { workspace_id: workspaceId, email, confirme: true })
}
