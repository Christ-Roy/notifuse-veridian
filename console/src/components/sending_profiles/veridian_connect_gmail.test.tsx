import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { App as AntApp } from 'antd'

i18n.loadAndActivate({ locale: 'en', messages: {} })

vi.mock('../../services/api/veridian_email_profiles', () => ({
  emailProfilesCreateService: { create: vi.fn(), gmailAccounts: vi.fn() }
}))
vi.mock('../../services/api/veridian', () => ({ veridianApi: { getMode: vi.fn() } }))

import { emailProfilesCreateService } from '../../services/api/veridian_email_profiles'
import { veridianApi } from '../../services/api/veridian'
import {
  comptesSurs,
  MESSAGE_GMAIL,
  statutRetour,
  urlConnexionGmail,
  urlRetour,
  VERIDIAN_HUB_DEFAUT,
  VeridianConnectGmail,
  VeridianConnectGmailButton
} from './veridian_connect_gmail'

describe('Connecter Gmail (fiche 112)', () => {
  it('ouvre le consentement du Hub avec la page de retour encodée', () => {
    const retour = 'https://notifuse.app.veridian.site/console/workspace/ws1/sending-profiles'
    expect(urlConnexionGmail('https://app.veridian.site/', retour, 'fr')).toBe(
      'https://app.veridian.site/api/gmail/connect?return=' + encodeURIComponent(retour) + '&hl=fr'
    )
  })

  it('prend le Hub de prod quand le serveur ne le donne pas', () => {
    expect(urlConnexionGmail(undefined, 'https://x/y', 'en')).toMatch(new RegExp('^' + VERIDIAN_HUB_DEFAUT + '/api/gmail/connect'))
  })

  it('le retour est la page sans ses paramètres', () => {
    expect(urlRetour({ origin: 'https://n.veridian.site', pathname: '/console/workspace/w/sending-profiles' })).toBe(
      'https://n.veridian.site/console/workspace/w/sending-profiles'
    )
  })

  it('ne retient que les statuts du contrat', () => {
    expect(statutRetour('?mail_status=connected')).toBe('connected')
    expect(statutRetour('?mail_status=limit_reached&x=1')).toBe('limit_reached')
    expect(statutRetour('?mail_status=expired')).toBe('expired')
    expect(statutRetour('?mail_status=<script>')).toBeNull()
    expect(statutRetour('')).toBeNull()
  })

  it('une réponse incomplète du serveur ne casse jamais la page (E2E du 19/12 : {} faisait planter le rendu)', () => {
    expect(comptesSurs({})).toBeNull()
    expect(comptesSurs(null)).toBeNull()
    expect(comptesSurs({ comptes: 'x' })).toBeNull()
    expect(comptesSurs({ comptes: [] })).toEqual({ comptes: [], limite: null })
    expect(comptesSurs({ comptes: [], limite: 5 })).toEqual({ comptes: [], limite: 5 })
  })
})

describe('la carte « Connecter Gmail »', () => {
  const rendre = (ui: React.ReactNode) =>
    render(
      <I18nProvider i18n={i18n}>
        <AntApp>{ui}</AntApp>
      </I18nProvider>
    )
  const retourGoogle = (status: string) =>
    act(() => {
      window.dispatchEvent(new MessageEvent('message', { origin: window.location.origin, data: { type: MESSAGE_GMAIL, status } }))
    })

  beforeEach(() => {
    vi.mocked(veridianApi.getMode).mockResolvedValue({ hub_url: 'https://hub.exemple' } as never)
    vi.mocked(emailProfilesCreateService.gmailAccounts).mockResolvedValue({ comptes: [], limite: 5 })
    vi.mocked(emailProfilesCreateService.create).mockResolvedValue({ integration_id: 'p1' })
  })
  afterEach(() => {
    vi.clearAllMocks()
    vi.unstubAllGlobals()
  })

  it('dit avant Google ce que Veridian fait de la boîte et où arrivent les réponses', async () => {
    rendre(<VeridianConnectGmail workspaceId="ws" onConnected={vi.fn()} />)
    expect(screen.getByText('Veridian sends in your name and does not read your mailbox.')).toBeInTheDocument()
    expect(screen.getByText(/Replies arrive in Veridian, not in your Gmail/)).toBeInTheDocument()
    expect(await screen.findByText('0 / 5 Gmail connected')).toBeInTheDocument()
  })

  it('le bouton suit la charte de Google : libellé, fond blanc, logo en quatre couleurs', () => {
    rendre(<VeridianConnectGmail workspaceId="ws" onConnected={vi.fn()} />)
    const bouton = screen.getByRole('button', { name: 'Continue with Google' })
    const style = bouton.getAttribute('style') ?? ''
    expect(style).toMatch(/background: (#FFFFFF|rgb\(255, 255, 255\))/i)
    expect(style).toMatch(/[; ]color: (#1F1F1F|rgb\(31, 31, 31\))/i)
    const couleurs = Array.from(bouton.querySelectorAll('svg path')).map((p) => p.getAttribute('fill'))
    expect(couleurs).toEqual(['#4285F4', '#34A853', '#FBBC05', '#EA4335'])
  })

  it('le clic ouvre la fenêtre aussitôt, sans attendre le réseau (Safari la bloquerait)', async () => {
    const open = vi.fn().mockReturnValue({})
    vi.stubGlobal('open', open)
    rendre(<VeridianConnectGmail workspaceId="ws" onConnected={vi.fn()} />)
    await screen.findByText('0 / 5 Gmail connected')
    vi.mocked(veridianApi.getMode).mockReturnValue(new Promise(() => {}) as never)
    act(() => screen.getByRole('button', { name: 'Continue with Google' }).click())
    expect(open).toHaveBeenCalledTimes(1)
    expect(open.mock.calls[0][0]).toMatch(/^https:\/\/hub\.exemple\/api\/gmail\/connect\?return=/)
  })

  it('l écran Google s ouvre dans la langue de la console', async () => {
    const open = vi.fn().mockReturnValue({})
    vi.stubGlobal('open', open)
    try {
      for (const langue of ['fr', 'en']) {
        act(() => i18n.loadAndActivate({ locale: langue, messages: {} }))
        const { unmount } = rendre(<VeridianConnectGmail workspaceId="ws" onConnected={vi.fn()} />)
        act(() => screen.getByRole('button', { name: 'Continue with Google' }).click())
        expect(new URL(open.mock.lastCall?.[0]).searchParams.get('hl')).toBe(langue)
        unmount()
      }
    } finally {
      act(() => i18n.loadAndActivate({ locale: 'en', messages: {} }))
    }
  })

  it('sur la page, « Connecter Gmail » explique d abord et n ouvre pas Google', async () => {
    const open = vi.fn()
    vi.stubGlobal('open', open)
    rendre(<VeridianConnectGmailButton workspaceId="ws" onConnected={vi.fn()} />)
    await userEvent.click(screen.getByRole('button', { name: /Connect Gmail/ }))
    expect(await screen.findByText('Veridian sends in your name and does not read your mailbox.')).toBeInTheDocument()
    expect(open).not.toHaveBeenCalled()
  })

  it('deux écrans à l écoute : un seul profil demandé, un seul message', async () => {
    const page = vi.fn()
    const accueil = vi.fn()
    rendre(
      <>
        <VeridianConnectGmailButton workspaceId="ws" onConnected={page} />
        <VeridianConnectGmail workspaceId="ws" onConnected={accueil} />
      </>
    )
    retourGoogle('connected')
    await waitFor(() => expect(accueil).toHaveBeenCalledTimes(1))
    expect(page).toHaveBeenCalledTimes(1)
    expect(emailProfilesCreateService.create).toHaveBeenCalledTimes(1)
    expect(await screen.findAllByText(/^Gmail connected\. No campaign/)).toHaveLength(1)
  })

  it('un refus chez Google ne crée rien et le dit', async () => {
    rendre(<VeridianConnectGmail workspaceId="ws" onConnected={vi.fn()} />)
    retourGoogle('denied')
    expect(await screen.findByText('Google access was not granted: nothing was connected.')).toBeInTheDocument()
    expect(emailProfilesCreateService.create).not.toHaveBeenCalled()
  })
})
