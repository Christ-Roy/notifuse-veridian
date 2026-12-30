import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { App as AntApp } from 'antd'

i18n.loadAndActivate({ locale: 'en', messages: {} })

// L'assistant et le bouton Gmail ont leurs propres tests : ici on regarde seulement ce que la pièce affiche et ouvre.
vi.mock('./veridian_profile_wizard', async () => {
  const React = await import('react')
  return {
    VeridianProfileWizard: (p: { open: boolean; initialChoice?: string }) =>
      React.createElement('div', {
        'data-testid': 'assistant',
        'data-open': String(p.open),
        'data-choix': p.initialChoice ?? ''
      })
  }
})

vi.mock('./veridian_connect_gmail', async () => {
  const React = await import('react')
  const actual = await vi.importActual<typeof import('./veridian_connect_gmail')>('./veridian_connect_gmail')
  return {
    ...actual,
    VeridianConnectGmail: () => React.createElement('button', { type: 'button' }, 'Continue with Google')
  }
})

import { VeridianSendingSetup } from './veridian_sending_setup'

const SANS_BOITE: { type: string; email_provider?: { kind: string } }[] = [{ type: 'imap' }]
const AVEC_BOITE = [{ type: 'email', email_provider: { kind: 'gmail' } }]

function rendre(integrations: unknown, onChanged = vi.fn()) {
  return render(
    <I18nProvider i18n={i18n}>
      <AntApp>
        <VeridianSendingSetup
          workspaceId="ws-test"
          integrations={integrations as never}
          onChanged={onChanged}
          ownerEmail="robert@example.test"
        />
      </AntApp>
    </I18nProvider>
  )
}

const TITRE_ACCUEIL = 'Link the mailbox that will send your emails'
const bandeau = () => document.querySelector('[data-veridian-banniere-boite]')
const accueil = () => screen.queryByText(TITRE_ACCUEIL)

describe('Reliez la boîte qui enverra vos mails', () => {
  beforeEach(() => {
    localStorage.clear()
    window.history.replaceState(null, '', '/console/workspace/ws-test')
  })

  it('espace sans boîte : la bannière est visible et le texte est celui du client', async () => {
    rendre(SANS_BOITE)
    await waitFor(() => expect(bandeau()).not.toBeNull())
    expect(screen.getByText(/No sending mailbox connected: your emails will not be sent\./)).toBeInTheDocument()
  })

  it('espace sans boîte, premier arrivé : l étape s ouvre avec ses trois choix, dans cet ordre', async () => {
    rendre(SANS_BOITE)
    await waitFor(() => expect(accueil()).not.toBeNull())
    const cartes = Array.from(document.querySelectorAll('[data-veridian-choix]')).map((c) =>
      c.getAttribute('data-veridian-choix')
    )
    expect(cartes).toEqual(['connecter-gmail', 'gmail-mot-de-passe', 'autre-fournisseur'])
    expect(accueil()).toBeInTheDocument()
    expect(document.querySelector('[data-veridian-choix="connecter-gmail"]')?.textContent).toContain('Recommended, no password')
  })

  it('espace avec une boîte reliée : ni bannière, ni étape', async () => {
    rendre(AVEC_BOITE)
    // laisse passer les effets : le rendu doit rester vide
    await new Promise((r) => setTimeout(r, 50))
    expect(bandeau()).toBeNull()
    expect(accueil()).toBeNull()
  })

  it('espace pas encore chargé : rien ne s affiche (pas de faux « aucune boîte »)', async () => {
    rendre(undefined)
    await new Promise((r) => setTimeout(r, 50))
    expect(bandeau()).toBeNull()
    expect(accueil()).toBeNull()
  })

  it('« Plus tard » ferme l étape mais la bannière reste', async () => {
    const user = userEvent.setup({ delay: null })
    rendre(SANS_BOITE)
    await waitFor(() => expect(accueil()).not.toBeNull())
    await user.click(screen.getByRole('button', { name: 'Later' }))
    await waitFor(() => expect(accueil()).toBeNull(), { timeout: 3000 })
    expect(bandeau()).not.toBeNull()
    expect(localStorage.getItem('veridian.accueil-boite.ferme.ws-test')).toBe('1')
  })

  it('un espace où « Plus tard » a déjà été cliqué ne rouvre pas l étape au chargement suivant', async () => {
    localStorage.setItem('veridian.accueil-boite.ferme.ws-test', '1')
    rendre(SANS_BOITE)
    await new Promise((r) => setTimeout(r, 50))
    expect(accueil()).toBeNull()
    expect(bandeau()).not.toBeNull()
  })

  it('le choix « Autre fournisseur » ouvre l assistant directement sur SMTP', async () => {
    const user = userEvent.setup({ delay: null })
    rendre(SANS_BOITE)
    await waitFor(() => expect(accueil()).not.toBeNull())
    const carte = document.querySelector('[data-veridian-choix="autre-fournisseur"]') as HTMLElement
    await user.click(carte.querySelector('button')!)
    await waitFor(() => expect(screen.getByTestId('assistant')).toHaveAttribute('data-open', 'true'))
    expect(screen.getByTestId('assistant')).toHaveAttribute('data-choix', 'smtp_imap')
  })

  it('le choix « Gmail avec un mot de passe » ouvre l assistant sur ce choix', async () => {
    const user = userEvent.setup({ delay: null })
    rendre(SANS_BOITE)
    await waitFor(() => expect(accueil()).not.toBeNull())
    const carte = document.querySelector('[data-veridian-choix="gmail-mot-de-passe"]') as HTMLElement
    await user.click(carte.querySelector('button')!)
    await waitFor(() => expect(screen.getByTestId('assistant')).toHaveAttribute('data-choix', 'gmail_app_password'))
  })
})
