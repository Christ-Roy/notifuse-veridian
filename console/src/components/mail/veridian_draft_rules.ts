// Brouillons de réponse (fiche 84) : règles pures, sans React. Le serveur décide de tout le métier
// (qui peut écrire, quel réglage s'applique, ce qui est refusé) ; ici on ne fait que l'affichage et
// la cohérence du formulaire.

import type { DraftCase, DraftSettings, MailDraft } from '../../services/api/veridian_mail'

export const DRAFT_CASES: readonly DraftCase[] = ['rendez-vous', 'devis', 'info', 'plus_tard', 'toutes']

/** « toutes » exclut les autres cas : la case cochée en dernier gagne. */
export function normalizeCases(previous: readonly string[], next: readonly string[]): DraftCase[] {
  const added = next.filter((c) => !previous.includes(c))
  if (added.includes('toutes')) return ['toutes']
  const kept = added.length > 0 && previous.includes('toutes') ? next.filter((c) => c !== 'toutes') : [...next]
  return kept.filter((c): c is DraftCase => (DRAFT_CASES as readonly string[]).includes(c))
}

export function isAiDraft(d: Pick<MailDraft, 'origin'>): boolean {
  return d.origin === 'ia'
}

/** Destinataire affiché : le premier de la liste. */
export function draftRecipient(d: Pick<MailDraft, 'to'>): string {
  return d.to[0] ?? ''
}

/** Première ligne non vide du texte, pour la liste. */
export function draftExcerpt(text: string, max = 120): string {
  const line = text.split(/\r?\n/).find((l) => l.trim() !== '') ?? ''
  const clean = line.trim()
  return clean.length > max ? `${clean.slice(0, max - 1)}…` : clean
}

export type DraftPresetKey = 'agence' | 'grossiste' | 'neutre'

/**
 * Trois points de départ proposés dans l'écran. Ils remplissent le formulaire, sans enregistrer :
 * l'utilisateur relit, ajuste, puis enregistre. Aucun n'est une copie de la configuration d'un client.
 */
export const DRAFT_PRESETS: Record<DraftPresetKey, DraftSettings> = {
  agence: {
    ton: 'vous',
    longueur: 'moyen',
    offre: '',
    signature: '',
    tiret_cadratin_interdit: true,
    phrases_interdites: ["n'hésitez pas à revenir vers moi", 'je me permets'],
    cas: ['rendez-vous', 'devis', 'info'],
    consignes:
      'Répondre à la question posée, en premier. Ne jamais annoncer un prix ou un délai sans le dire clairement. Quand un rendez-vous est demandé, proposer deux créneaux.'
  },
  grossiste: {
    ton: 'vous',
    longueur: 'court',
    offre: '',
    signature: '',
    tiret_cadratin_interdit: true,
    phrases_interdites: ["n'hésitez pas à nous contacter", 'je me permets'],
    cas: ['info', 'devis', 'plus_tard'],
    consignes:
      'Réponse directe : prix, disponibilité, délai. Renvoyer vers le catalogue ou le panier quand la réponse s\'y trouve. Pas de formule d\'introduction longue.'
  },
  neutre: {
    ton: 'vous',
    longueur: 'moyen',
    offre: '',
    signature: '',
    tiret_cadratin_interdit: true,
    phrases_interdites: [],
    cas: ['toutes'],
    consignes: ''
  }
}
