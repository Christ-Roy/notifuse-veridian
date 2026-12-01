import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

vi.mock('../../router', () => ({ router: { navigate: vi.fn() } }))
vi.mock('../../services/api/veridian_mail', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api/veridian_mail')>()
  return {
    ...actual,
    mailService: {
      ...actual.mailService,
      mailboxes: vi.fn(),
      drafts: { ...actual.mailService.drafts, settingsGet: vi.fn(), settingsSet: vi.fn() }
    }
  }
})

import { mailService, type DraftSettings, type DraftSettingsView } from '../../services/api/veridian_mail'
import { MAILBOXES, WS } from '../mail/veridian_mail_fixtures'
import { VeridianDraftSettings } from './veridian_draft_settings'
import { renderMail } from '../mail/veridian_mail_test_utils'

const user = userEvent.setup({ delay: null })

const CASES = {
  'rendez-vous': 'Rendez-vous',
  devis: 'Devis',
  info: 'Information',
  plus_tard: 'Plus tard',
  toutes: 'Toutes'
}

const SPACE_SETTINGS: DraftSettings = {
  ton: 'tu',
  longueur: 'long',
  offre: 'Audit gratuit',
  signature: 'Robert',
  tiret_cadratin_interdit: true,
  phrases_interdites: ['je me permets'],
  cas: ['info'],
  consignes: 'Consigne espace'
}

const espaceView: DraftSettingsView = {
  source: 'espace',
  settings: SPACE_SETTINGS,
  instructions: '',
  cases_disponibles: CASES
}

const boiteView: DraftSettingsView = {
  profile_id: 'prof-nord',
  source: 'boite',
  settings: { ...SPACE_SETTINGS, ton: 'vous', cas: ['devis'], consignes: 'Consigne boîte' },
  espace: SPACE_SETTINGS,
  instructions: '',
  cases_disponibles: CASES
}

const renderSettings = () => renderMail(<VeridianDraftSettings workspaceId={WS} />)

describe('Réglages > Brouillons IA', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(mailService.mailboxes).mockResolvedValue(MAILBOXES)
    vi.mocked(mailService.drafts.settingsGet).mockResolvedValue(espaceView)
    vi.mocked(mailService.drafts.settingsSet).mockResolvedValue(espaceView)
  })

  it('affiche la source (espace) et le réglage reçu du serveur', async () => {
    renderSettings()
    expect(await screen.findByTestId('draft-source')).toHaveTextContent('Workspace')
    expect(screen.getByTestId('draft-offre')).toHaveValue('Audit gratuit')
    expect(screen.getByRole('checkbox', { name: 'Forbid the long dash in drafts' })).toBeChecked()
    expect(mailService.drafts.settingsGet).toHaveBeenCalledWith(WS, undefined)
  })

  it('un modèle remplit le formulaire sans rien enregistrer, puis l’enregistrement envoie le réglage de l’espace', async () => {
    renderSettings()
    await user.click(await screen.findByTestId('draft-preset-agence'))
    expect(mailService.drafts.settingsSet).not.toHaveBeenCalled()
    const cas = screen.getByTestId('draft-cas')
    expect(within(cas).getByRole('checkbox', { name: 'Rendez-vous' })).toBeChecked()
    expect(within(cas).getByRole('checkbox', { name: 'Devis' })).toBeChecked()
    expect(within(cas).getByRole('checkbox', { name: 'Information' })).toBeChecked()
    expect(within(cas).getByRole('checkbox', { name: 'Toutes' })).not.toBeChecked()

    await user.click(screen.getByTestId('draft-save'))
    await waitFor(() => expect(mailService.drafts.settingsSet).toHaveBeenCalledTimes(1))
    const body = vi.mocked(mailService.drafts.settingsSet).mock.calls[0][0]
    expect(body.workspace_id).toBe(WS)
    expect(body.profile_id).toBeUndefined()
    expect('reset' in body).toBe(false)
    expect(body).toMatchObject({ settings: { tiret_cadratin_interdit: true, cas: ['rendez-vous', 'devis', 'info'] } })
  })

  it('« Toutes » exclut les autres cas à la coche', async () => {
    renderSettings()
    await user.click(await screen.findByTestId('draft-preset-agence'))
    const cas = screen.getByTestId('draft-cas')
    await user.click(within(cas).getByRole('checkbox', { name: 'Toutes' }))
    expect(within(cas).getByRole('checkbox', { name: 'Toutes' })).toBeChecked()
    expect(within(cas).getByRole('checkbox', { name: 'Devis' })).not.toBeChecked()
    expect(within(cas).getByRole('checkbox', { name: 'Rendez-vous' })).not.toBeChecked()
    expect(within(cas).getByRole('checkbox', { name: 'Information' })).not.toBeChecked()
  })

  it('une boîte sans réglage propre : « revenir aux réglages de l’espace » envoie reset: true', async () => {
    vi.mocked(mailService.drafts.settingsGet).mockImplementation(async (_ws, profile) => (profile ? boiteView : espaceView))
    vi.mocked(mailService.drafts.settingsSet).mockResolvedValue(espaceView)
    renderSettings()
    await screen.findByTestId('draft-source')

    await user.click(within(screen.getByTestId('draft-scope')).getByRole('combobox'))
    await user.click(await screen.findByText('ASD Nord (contact@asd-nord.example)'))
    expect(await screen.findByTestId('draft-reset')).toBeInTheDocument()
    expect(mailService.drafts.settingsGet).toHaveBeenLastCalledWith(WS, 'prof-nord')
    expect(screen.getByTestId('draft-source')).toHaveTextContent('Mailbox')

    await user.click(screen.getByTestId('draft-reset'))
    const pop = await screen.findByRole('tooltip')
    await user.click(within(pop).getByRole('button', { name: 'Back to the workspace settings' }))
    await waitFor(() => expect(mailService.drafts.settingsSet).toHaveBeenCalledTimes(1))
    expect(mailService.drafts.settingsSet).toHaveBeenCalledWith({ workspace_id: WS, profile_id: 'prof-nord', reset: true })
  })
})
