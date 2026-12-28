import { veridianApi } from '../services/api/veridian'

/**
 * Veridian (28/12/2026, fiche 109) : fermer aussi la session du Hub après celle de Mail.
 *
 * Un vrai formulaire, pas un fetch : c'est le navigateur qui part au Hub, et l'id_token (cookie HttpOnly) ne passe jamais par ce code.
 * `session` est le jeton que la console vient de fermer : le serveur vérifie que l'id_token gardé est bien le sien.
 * Rend false quand il n'y a rien à fermer au Hub : la page de connexion s'affiche alors comme avant.
 */
export async function fermerCompteVeridian(session: string | null): Promise<boolean> {
  if (!session) return false
  const mode = await veridianApi.getMode().catch(() => null)
  if (mode?.mode !== 'veridian-managed') return false
  const form = document.createElement('form')
  form.method = 'post'
  form.action = '/veridian/oidc/logout'
  form.hidden = true
  const champ = document.createElement('input')
  champ.type = 'hidden'
  champ.name = 'session'
  champ.value = session
  form.append(champ)
  document.body.append(form)
  form.submit()
  return true
}
