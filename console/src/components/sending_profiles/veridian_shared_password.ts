// Une même adresse a deux réglages : le profil qui envoie et la boîte qui lit, chacun avec son mot de passe. Changer l'un en
// oubliant l'autre laisse la boîte muette sans que personne ne le voie (un client, du 14/11 au 28/12/2026 : l'envoi marchait, plus
// aucune réponse n'était lue). Ici, le même geste met les deux à jour.

import type { EmailProvider, Integration, Workspace } from '../../services/api/types'
import { saveInbox, testProfile, updateProfile } from './veridian_profile_ops'

const login = (value?: string) => (value ?? '').trim().toLowerCase()

// smtp.gmail.com et imap.gmail.com : même fournisseur. Même identifiant chez deux hébergeurs = deux comptes, jamais partagés.
const provider = (host?: string) => login(host).split('.').slice(-2).join('.')

const sameAccount = (a?: { host?: string; username?: string }, b?: { host?: string; username?: string }) =>
  !!login(a?.username) && login(a?.username) === login(b?.username) && !!provider(a?.host) && provider(a?.host) === provider(b?.host)

// Les profils SMTP du même compte que cette boîte de lecture.
export function sendingTwins(workspace: Workspace | undefined, inbox: Integration | null): Integration[] {
  return (workspace?.integrations || []).filter(
    (i) => i.type === 'email' && i.email_provider?.kind === 'smtp' && sameAccount(i.email_provider.smtp, inbox?.imap_settings)
  )
}

// Les boîtes de lecture du même compte que ce profil d'envoi.
export function readingTwins(workspace: Workspace | undefined, smtp: EmailProvider['smtp']): Integration[] {
  return (workspace?.integrations || []).filter((i) => i.type === 'imap' && sameAccount(i.imap_settings, smtp))
}

export class SendingPasswordRefused extends Error {}

// Enregistre le mot de passe d'envoi, puis teste aussitôt le profil : un mail part vers la personne connectée. Sans ce test, le profil
// resterait « à vérifier ». Refusé : les envois attendent (fiche 123), personne n'est perdu, et l'écran le dit tout de suite.
export async function applySendingPassword(workspaceId: string, twins: Integration[], password: string, to: string) {
  for (const twin of twins) {
    await updateProfile(workspaceId, twin.id, {
      provider: (current) => ({ ...current, smtp: { ...(current.smtp as NonNullable<EmailProvider['smtp']>), password } })
    })
    const response = await testProfile(workspaceId, twin.id, to)
    if (!response.success) throw new SendingPasswordRefused(response.error || '')
  }
}

export async function applyReadingPassword(workspaceId: string, twins: Integration[], password: string) {
  for (const twin of twins) {
    if (!twin.imap_settings) continue
    await saveInbox(workspaceId, { id: twin.id, name: twin.name, settings: { ...twin.imap_settings, password } })
  }
}
