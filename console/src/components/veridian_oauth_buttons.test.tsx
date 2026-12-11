import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nProvider } from '@lingui/react'
import { i18n } from '@lingui/core'
import { VeridianOAuthButtons, OIDC_START_URL } from './veridian_oauth_buttons'
import { veridianApi } from '../services/api/veridian'

function renderWith(mode: string | null) {
  vi.spyOn(veridianApi, 'getMode').mockResolvedValue(
    mode === null ? (null as never) : ({ mode, hub_url: 'https://app.veridian.site' } as never)
  )
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <I18nProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <VeridianOAuthButtons />
      </QueryClientProvider>
    </I18nProvider>
  )
}

describe('VeridianOAuthButtons (connexion par le Hub seul)', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('rien en instance autonome', async () => {
    const { container } = renderWith('self-hosted')
    await waitFor(() => expect(veridianApi.getMode).toHaveBeenCalled())
    expect(container.firstChild).toBeNull()
  })

  it('rien en cas d’erreur de l’API', async () => {
    vi.spyOn(veridianApi, 'getMode').mockRejectedValue(new Error('down'))
    const { container } = render(
      <I18nProvider i18n={i18n}>
        <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
          <VeridianOAuthButtons />
        </QueryClientProvider>
      </I18nProvider>
    )
    await waitFor(() => expect(veridianApi.getMode).toHaveBeenCalled())
    expect(container.firstChild).toBeNull()
  })

  it('un seul bouton, vers l’entrée OIDC de Mail, sans Google ni Microsoft', async () => {
    renderWith('veridian-managed')
    const link = await screen.findByTestId('veridian-continue')
    expect(link.getAttribute('href')).toBe(OIDC_START_URL)
    expect(screen.queryByText(/Google/i)).toBeNull()
    expect(screen.queryByText(/Microsoft/i)).toBeNull()
    // Ant Design rend un bouton à href en lien : un seul élément cliquable.
    expect(screen.getAllByRole('link')).toHaveLength(1)
  })
})
