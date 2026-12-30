import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { App as AntApp } from 'antd'

i18n.loadAndActivate({ locale: 'en', messages: {} })
vi.setConfig({ testTimeout: 30000 })

vi.mock('../../services/api/veridian_email_profiles', () => ({ emailProfilesCreateService: { readGmail: vi.fn() } }))

import { ApiError } from '../../services/api/client'
import { emailProfilesCreateService } from '../../services/api/veridian_email_profiles'
import { VeridianReadGmail } from './veridian_read_gmail'

const user = userEvent.setup({ delay: null })
const SECRET = 'abcd efgh ijkl mnop'

function rendre(alreadyRead = false) {
  const onDone = vi.fn()
  render(
    <I18nProvider i18n={i18n}>
      <AntApp>
        <VeridianReadGmail workspaceId="ws" profile={{ id: 'p1', address: 'r@gmail.com' }} alreadyRead={alreadyRead} onClose={vi.fn()} onDone={onDone} />
      </AntApp>
    </I18nProvider>
  )
  return onDone
}
const valider = () => user.click(screen.getByRole('button', { name: 'Read this mailbox' }))

describe('Lire aussi les réponses dans ce Gmail', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(emailProfilesCreateService.readGmail).mockResolvedValue({ applied: true, imap_integration_id: 'b1' })
  })

  it('dit ce qu ouvre le mot de passe et ce que Veridian garde', () => {
    rendre()
    expect(screen.getByText(/An app password opens the whole mailbox\. Veridian only keeps/)).toBeInTheDocument()
    expect(screen.getByText(/both in r@gmail\.com and in Veridian, without duplicates/)).toBeInTheDocument()
  })

  it('envoie le mot de passe sans ses espaces, sur le même profil', async () => {
    const onDone = rendre()
    await user.type(screen.getByLabelText('App password (16 characters)'), SECRET)
    await valider()
    await waitFor(() => expect(onDone).toHaveBeenCalled())
    expect(emailProfilesCreateService.readGmail).toHaveBeenCalledWith('ws', 'p1', 'abcdefghijklmnop')
  })

  it('le mot de passe habituel est arrêté avant de partir', async () => {
    rendre()
    await user.type(screen.getByLabelText('App password (16 characters)'), 'monchien12')
    await valider()
    expect(await screen.findByText('The app password has exactly 16 characters')).toBeInTheDocument()
    expect(emailProfilesCreateService.readGmail).not.toHaveBeenCalled()
  })

  it('un refus de Google se dit en clair et laisse corriger', async () => {
    vi.mocked(emailProfilesCreateService.readGmail).mockRejectedValue(new ApiError('refused', 422, { code: 'refused' }))
    const onDone = rendre()
    await user.type(screen.getByLabelText('App password (16 characters)'), SECRET)
    await valider()
    expect(await screen.findByText(/Google refuses this app password/)).toBeInTheDocument()
    expect(onDone).not.toHaveBeenCalled()
  })

  it('adresse déjà lue dans l espace : un clic, sans mot de passe', async () => {
    const onDone = rendre(true)
    expect(screen.queryByLabelText('App password (16 characters)')).toBeNull()
    await valider()
    await waitFor(() => expect(onDone).toHaveBeenCalled())
    expect(emailProfilesCreateService.readGmail).toHaveBeenCalledWith('ws', 'p1', '')
  })
})
