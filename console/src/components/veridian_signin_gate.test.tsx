import { describe, it, expect, vi, beforeEach } from 'vitest'
import { renderHook, waitFor, act } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'

import { useVeridianSignin, useSilentSignin, HUB_SIGNIN_ERROR } from './veridian_signin_gate'
import { AUTO_BOUNCE_COOKIE } from '../lib/veridian_auto_bounce'
import { veridianApi } from '../services/api/veridian'

// §6bis.8.0.1 (29/11/2026) : en mode géré, le code par mail n'est plus l'entrée affichée ; il reste derrière un lien pour les
// comptes sans Veridian. En instance autonome, rien ne change.
vi.mock('../services/api/veridian', () => ({ veridianApi: { getMode: vi.fn() } }))

const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    {children}
  </QueryClientProvider>
)

describe('useVeridianSignin', () => {
  beforeEach(() => {
    vi.mocked(veridianApi.getMode).mockReset()
    window.history.replaceState({}, '', '/console/signin')
  })

  it('mode géré : formulaire du code fermé, ouvert sur demande', async () => {
    vi.mocked(veridianApi.getMode).mockResolvedValue({ mode: 'veridian-managed', hub_url: 'https://app.veridian.site' } as never)
    const { result } = renderHook(() => useVeridianSignin(undefined), { wrapper })
    await waitFor(() => expect(result.current.managed).toBe(true))
    expect(result.current.localOpen).toBe(false)
    act(() => result.current.openLocal())
    expect(result.current.localOpen).toBe(true)
  })

  it('mode géré avec une adresse imposée ou ?local=1 : formulaire ouvert', async () => {
    vi.mocked(veridianApi.getMode).mockResolvedValue({ mode: 'veridian-managed' } as never)
    const avecAdresse = renderHook(() => useVeridianSignin('smoke@veridian.site'), { wrapper })
    await waitFor(() => expect(avecAdresse.result.current.managed).toBe(true))
    expect(avecAdresse.result.current.localOpen).toBe(true)

    window.history.replaceState({}, '', '/console/signin?local=1')
    const local = renderHook(() => useVeridianSignin(undefined), { wrapper })
    await waitFor(() => expect(local.result.current.managed).toBe(true))
    expect(local.result.current.localOpen).toBe(true)
  })

  it('instance autonome : le formulaire reste la seule entrée', async () => {
    vi.mocked(veridianApi.getMode).mockResolvedValue({ mode: 'self-hosted' } as never)
    const { result } = renderHook(() => useVeridianSignin(undefined), { wrapper })
    await waitFor(() => expect(vi.mocked(veridianApi.getMode)).toHaveBeenCalled())
    expect(result.current.localOpen).toBe(true)
  })

  it('le code d\'erreur est celui du serveur (internal/veridian/hubsignin)', () => {
    expect(HUB_SIGNIN_ERROR).toBe('connexion_par_le_hub')
  })
})

describe('useSilentSignin', () => {
  beforeEach(() => {
    vi.mocked(veridianApi.getMode).mockReset()
    window.history.replaceState({}, '', '/console/signin')
  })

  it('retour login_required : bouton affiché, repère consommé, et un re-rendu ne relance PAS prompt=none', async () => {
    vi.mocked(veridianApi.getMode).mockResolvedValue({ mode: 'veridian-managed' } as never)
    document.cookie = `${AUTO_BOUNCE_COOKIE}=1; path=/`
    const { result, rerender } = renderHook(() => useSilentSignin(undefined), { wrapper })
    await waitFor(() => expect(result.current).toBe(false))
    await waitFor(() => expect(document.cookie).not.toContain(`${AUTO_BOUNCE_COOKIE}=`))
    rerender()
    rerender()
    expect(result.current).toBe(false)
  })
})
