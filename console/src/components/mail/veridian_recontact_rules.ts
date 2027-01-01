// À recontacter : règles pures (sans React, sans réseau). Fiches 131 et 132.

import type { Opposition, RecontactItem, RecontactListe } from '../../services/api/veridian_recontact'

const ISO_DAY = /^(\d{4})-(\d{2})-(\d{2})$/

/** Vrai pour un jour réel au format AAAA-MM-JJ (le 31 février est refusé). */
export function estJour(s: string | undefined | null): boolean {
  if (!s) return false
  const m = ISO_DAY.exec(s)
  if (!m) return false
  const y = Number(m[1])
  const mo = Number(m[2])
  const d = Number(m[3])
  const date = new Date(Date.UTC(y, mo - 1, d))
  return date.getUTCFullYear() === y && date.getUTCMonth() === mo - 1 && date.getUTCDate() === d
}

/** Jour calendaire local d'une date, au format AAAA-MM-JJ (pour le sélecteur). */
export function jourVersIso(d: Date): string {
  const mm = String(d.getMonth() + 1).padStart(2, '0')
  const dd = String(d.getDate()).padStart(2, '0')
  return `${d.getFullYear()}-${mm}-${dd}`
}

/** Date proposée à l'ouverture du choix : la suggestion de la réponse, si elle est un jour valide. */
export function dateInitiale(suggestion: string | undefined | null): string | undefined {
  return estJour(suggestion) ? (suggestion as string) : undefined
}

/** Une date posée est-elle à retirer ou à changer ? Une date identique ne se repose pas. */
export function dateChangee(posee: string | null | undefined, choisie: string | undefined): boolean {
  return !!choisie && choisie !== (posee ?? '')
}

/** « JJ/MM/AAAA » dans le fuseau de l'espace. Date illisible : chaîne vide (jamais « Invalid Date »). */
export function dateComplete(iso: string | undefined | null, tz = 'Europe/Paris'): string {
  const d = dateDe(iso)
  if (!d) return ''
  return new Intl.DateTimeFormat('fr-FR', { day: '2-digit', month: '2-digit', year: 'numeric', timeZone: tz }).format(d)
}

/** « JJ/MM » : la forme demandée pour l'avertissement d'opposition. */
export function jourMois(iso: string | undefined | null, tz = 'Europe/Paris'): string {
  const d = dateDe(iso)
  if (!d) return ''
  return new Intl.DateTimeFormat('fr-FR', { day: '2-digit', month: '2-digit', timeZone: tz }).format(d)
}

function dateDe(iso: string | undefined | null): Date | null {
  if (!iso) return null
  if (estJour(iso)) {
    const [y, m, d] = iso.split('-').map(Number)
    return new Date(Date.UTC(y, m - 1, d, 12))
  }
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? null : d
}

/** Retrouve une personne dans la liste, sans tenir compte de la casse (l'adresse est rangée en minuscules). */
export function trouverPersonne(liste: RecontactListe | undefined, email: string): RecontactItem | undefined {
  if (!liste) return undefined
  const cible = email.trim().toLowerCase()
  return [...liste.dues, ...liste.sans_date].find((p) => p.email.toLowerCase() === cible)
}

/** Une personne opposée ne reçoit jamais « Remettre dans une séquence » (le serveur refuse aussi). */
export function peutRemettre(opposee: boolean, droitAutomations: boolean): boolean {
  return droitAutomations && !opposee
}

/** La liste affiche au plus 200 personnes : vrai quand il en existe davantage. */
export function listeTronquee(affichees: number, total: number): boolean {
  return total > affichees
}

export function estOpposee(opp: Opposition | null | undefined): boolean {
  return !!opp && opp.active
}
