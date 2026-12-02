// Changement d'usage d'un profil avec confirmation explicite (incident 02/12/2026, espace animalsd).
// Le serveur refuse de déplacer le rôle transactionnel d'un autre profil, ou de lever une pause, sans
// confirmation. Ici : on demande à l'opérateur, puis on rejoue avec la confirmation. Le serveur reste
// l'autorité : si la réponse n'est pas une demande de confirmation, son erreur remonte telle quelle.

import { setUsage, type UsageConfirmation } from './veridian_profile_ops'

type Usage = 'commercial' | 'transactional' | 'unassigned'

const CONFIRMATION_CODES: Record<string, keyof UsageConfirmation> = {
  confirm_transactional: 'replaceTransactional',
  confirm_resume: 'resume'
}

function confirmationNeeded(err: unknown): keyof UsageConfirmation | null {
  if (!err || typeof err !== 'object' || !('code' in err)) return null
  const code = (err as { code?: unknown }).code
  return typeof code === 'string' && code in CONFIRMATION_CODES ? CONFIRMATION_CODES[code] : null
}

// Rend true si le changement a été appliqué, false si l'opérateur a annulé.
export async function setUsageWithConfirmation(
  workspaceId: string,
  integrationId: string,
  usage: Usage,
  ask: (message: string) => Promise<boolean>
): Promise<boolean> {
  const confirm: UsageConfirmation = {}
  // Au plus deux demandes (remplacement du transactionnel, puis reprise de la pause).
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      // Sans confirmation, l'appel reste celui d'avant (trois arguments).
      if (Object.keys(confirm).length === 0) await setUsage(workspaceId, integrationId, usage)
      else await setUsage(workspaceId, integrationId, usage, confirm)
      return true
    } catch (err) {
      const needed = confirmationNeeded(err)
      if (!needed) throw err
      const message = err instanceof Error ? err.message : 'Confirmation requise'
      const accepted = await ask(message)
      if (!accepted) return false
      confirm[needed] = true
    }
  }
  return false
}
