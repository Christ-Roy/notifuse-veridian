import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'

const s = vi.hoisted(() => ({ get: vi.fn(), navigate: vi.fn() }))
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => s.navigate }))
vi.mock('../services/api/workspace', () => ({ workspaceService: { get: s.get } }))

import { ApiError } from '../services/api/client'
import { useVeridianSpaceAccess, VeridianSpaceDenied } from './veridian_space_denied'

i18n.loadAndActivate({ locale: 'en', messages: {} })

function Page({ ws }: { ws: string }) {
  const access = useVeridianSpaceAccess(ws, [{ id: 'mine' }], 'u1')
  return access === 'ok' ? <p>contenu</p> : <VeridianSpaceDenied access={access} email="a@x.test" />
}
const page = (ws: string) => (
  <I18nProvider i18n={i18n}>
    <Page ws={ws} />
  </I18nProvider>
)

describe('espace sans accès', () => {
  beforeEach(() => {
    s.get.mockReset()
    s.navigate.mockReset()
  })

  it('un espace de la liste s’ouvre sans rien demander', () => {
    render(page('mine'))
    expect(screen.getByText('contenu')).toBeInTheDocument()
    expect(s.get).not.toHaveBeenCalled()
  })

  it.each([403, 404])('refus %i du serveur : l’écran le dit, avec le compte et une sortie', async (status) => {
    s.get.mockRejectedValue(new ApiError('not authorized for this workspace', status))
    render(page('coldtunnel'))
    expect(await screen.findByText("You don't have access to this workspace")).toBeInTheDocument()
    expect(screen.getByText('You are signed in as a@x.test.')).toBeInTheDocument()
    expect(screen.queryByText('contenu')).not.toBeInTheDocument()
    fireEvent.click(screen.getByText('Go to my workspaces'))
    expect(s.navigate).toHaveBeenCalledWith({ to: '/console' })
    fireEvent.click(screen.getByText('Use another account'))
    expect(s.navigate).toHaveBeenCalledWith({ to: '/console/logout' })
  })

  it('une panne (500, réseau) n’est jamais présentée comme un refus', async () => {
    s.get.mockRejectedValueOnce(new ApiError('x', 500))
    const { unmount } = render(page('autre'))
    expect(await screen.findByText('contenu')).toBeInTheDocument()
    unmount()
    s.get.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    render(page('autre'))
    expect(await screen.findByText('contenu')).toBeInTheDocument()
  })

  it('espace supprimé encore lisible, puis passage à un espace interdit', async () => {
    s.get.mockResolvedValueOnce({ workspace: { id: 'gele' } })
    const { rerender } = render(page('gele'))
    expect(await screen.findByText('contenu')).toBeInTheDocument()
    s.get.mockRejectedValueOnce(new ApiError('x', 403))
    rerender(page('coldtunnel'))
    await waitFor(() => expect(screen.getByTestId('space-denied')).toBeInTheDocument())
  })
})
