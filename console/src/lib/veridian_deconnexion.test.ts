import { beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const getMode = vi.fn()
vi.mock('../services/api/veridian', () => ({ veridianApi: { getMode: () => getMode() } }))
import { fermerCompteVeridian } from './veridian_deconnexion'

describe('fermerCompteVeridian', () => {
  const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => {})
  beforeEach(() => submit.mockClear())

  it('part au Hub pour une session Veridian', async () => {
    getMode.mockResolvedValue({ mode: 'veridian-managed' })
    expect(await fermerCompteVeridian('jeton')).toBe(true)
    expect(submit).toHaveBeenCalledTimes(1)
  })

  it.each([
    ['sans session', null, () => Promise.resolve({ mode: 'veridian-managed' })],
    ['installation sans Hub', 'jeton', () => Promise.resolve({ mode: 'self-hosted' })],
    ['serveur muet', 'jeton', () => Promise.reject(new Error('réseau'))]
  ])('%s : la page de connexion s’affiche comme avant', async (_nom, session, mode) => {
    getMode.mockImplementation(mode)
    expect(await fermerCompteVeridian(session)).toBe(false)
    expect(submit).not.toHaveBeenCalled()
  })

  // Le menu appelait signout() en direct : sans repère de déconnexion, Mail se reconnectait seul par la session du Hub.
  it('le menu passe par la page de déconnexion, jamais par signout() en direct', () => {
    const src = readFileSync(resolve(__dirname, '../layouts/WorkspaceLayout.tsx'), 'utf8')
    expect(src).toContain("navigate({ to: '/console/logout' })")
    expect(src).not.toMatch(/\bsignout\b/)
  })
})
