import { describe, expect, it, vi } from 'vitest'

const navigate = vi.hoisted(() => vi.fn())
vi.mock('../../router', () => ({ router: { navigate } }))

import { api } from './client'
import { versConnexion } from './veridian_signin_redirect'

const sources = import.meta.glob('./*.ts', { query: '?raw', import: 'default', eager: true }) as Record<string, string>
const ROUTEUR_STATIQUE = /^\s*import\s[^(]*from\s+['"](\.\.\/\.\.|@)\/router['"]/m

describe('retour à la connexion depuis un service', () => {
  it('navigue vers la page de connexion', async () => {
    await versConnexion()
    expect(navigate).toHaveBeenCalledWith({ to: '/console/signin' })
  })

  it('un 401 oublie le jeton et ramène à la connexion', async () => {
    navigate.mockClear()
    const appel = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ error: 'Session expired' }), { status: 401 })
    )
    await expect(api.get('/api/user.me')).rejects.toThrow('Session expired')
    expect(localStorage.removeItem).toHaveBeenCalledWith('auth_token')
    await vi.waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: '/console/signin' }))
    appel.mockRestore()
  })

  // Le garde de la classe : un import statique du routeur ici remet le cycle service → application → service.
  it('aucun service d’API n’importe le routeur en statique', () => {
    expect(ROUTEUR_STATIQUE.test("import { router } from '../../router'\n")).toBe(true)
    expect(Object.keys(sources).length).toBeGreaterThan(20)
    const fautifs = Object.entries(sources)
      .filter(([f, s]) => !f.includes('.test.') && ROUTEUR_STATIQUE.test(s))
      .map(([f]) => f)
    expect(fautifs).toEqual([])
  })
})
