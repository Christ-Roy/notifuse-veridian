import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { App as AntApp } from 'antd'

import type { Integration, Workspace } from '../../services/api/types'
import { VeridianInboxDrawer } from './veridian_inbox_drawer'
import { VeridianProfileEditDrawer } from './veridian_profile_edit_drawer'
import { profile } from './veridian_profile_test_fixtures'
import { readingTwins, sendingTwins } from './veridian_shared_password'

i18n.loadAndActivate({ locale: 'en', messages: {} })
const user = userEvent.setup({ delay: null })
vi.setConfig({ testTimeout: 30000 })

vi.mock('./veridian_profile_ops', () => ({
  updateProfile: vi.fn().mockResolvedValue(undefined),
  setUsage: vi.fn(),
  saveInbox: vi.fn().mockResolvedValue('lecture'),
  testProfile: vi.fn().mockResolvedValue({ success: true })
}))
import { saveInbox, testProfile, updateProfile } from './veridian_profile_ops'

const envoi = (id: string, username: string, host = 'smtp.gmail.com') =>
  ({
    id,
    name: id,
    type: 'email',
    email_provider: {
      kind: 'smtp',
      smtp: { host, port: 587, username, use_tls: true, has_password: true },
      senders: [{ id: 's', email: username, name: 'A', is_default: true }]
    }
  }) as unknown as Integration
const lecture = (id: string, username: string, host = 'imap.gmail.com') =>
  ({ id, name: id, type: 'imap', imap_settings: { host, port: 993, username, use_tls: true, folder: 'INBOX' } }) as unknown as Integration

const espace = {
  id: 'ws-1',
  name: 'A',
  settings: {},
  integrations: [
    envoi('a', 'Client@gmail.com'),
    envoi('autre', 'autre@gmail.com'),
    envoi('homonyme', 'client@gmail.com', 'smtp.autre-hebergeur.fr'),
    lecture('lecture', 'client@gmail.com'),
    lecture('lecture-autre', 'autre@exemple.fr', 'imap.exemple.fr')
  ]
} as unknown as Workspace
const boite = espace.integrations![3]

function ouvrirBoite() {
  const onSaved = vi.fn()
  render(
    <I18nProvider i18n={i18n}>
      <AntApp>
        <VeridianInboxDrawer open workspaceId="ws-1" workspace={espace} ownerEmail="moi@exemple.fr" inbox={boite} onClose={vi.fn()} onSaved={onSaved} />
      </AntApp>
    </I18nProvider>
  )
  return onSaved
}

describe('un mot de passe pour lire et pour envoyer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(testProfile).mockResolvedValue({ success: true })
  })

  it('ne rapproche que le même identifiant chez le même fournisseur', () => {
    expect(sendingTwins(espace, boite).map((i) => i.id)).toEqual(['a'])
    expect(readingTwins(espace, espace.integrations![0].email_provider!.smtp).map((i) => i.id)).toEqual(['lecture'])
    expect(readingTwins(espace, { host: '', port: 0, username: '', use_tls: true })).toEqual([])
    expect(sendingTwins(espace, null)).toEqual([])
  })

  it('boîte de lecture, case cochée : le mot de passe va aussi à l\'envoi, qui est testé, avant la lecture', async () => {
    const onSaved = ouvrirBoite()
    expect(screen.queryByText(/for sending/)).toBeNull()
    await user.type(await screen.findByLabelText('Password'), 'nouveau')
    expect(await screen.findByText('The sending password does not change.')).toBeInTheDocument()
    await user.click(screen.getByText('Also use this password for sending (same address)'))
    expect(await screen.findByText(/will be replaced too/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith('lecture'))
    expect(vi.mocked(updateProfile).mock.calls[0].slice(0, 2)).toEqual(['ws-1', 'a'])
    const ecrit = vi.mocked(updateProfile).mock.calls[0][2].provider!(espace.integrations![0].email_provider!)
    expect(ecrit.smtp).toMatchObject({ username: 'Client@gmail.com', password: 'nouveau' })
    expect(testProfile).toHaveBeenCalledWith('ws-1', 'a', 'moi@exemple.fr')
    expect(vi.mocked(saveInbox).mock.calls[0][1].settings.password).toBe('nouveau')
  })

  it('refusé à l\'envoi : la lecture garde l\'ancien et l\'écran le dit', async () => {
    vi.mocked(testProfile).mockResolvedValue({ success: false, error: '535' })
    const onSaved = ouvrirBoite()
    await user.type(await screen.findByLabelText('Password'), 'faux')
    await user.click(await screen.findByText('Also use this password for sending (same address)'))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/refused for sending/)).toBeInTheDocument()
    expect(saveInbox).not.toHaveBeenCalled()
    expect(onSaved).not.toHaveBeenCalled()
  })

  it('mot de passe laissé vide : l\'envoi n\'est pas touché', async () => {
    const onSaved = ouvrirBoite()
    await user.click(await screen.findByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(updateProfile).not.toHaveBeenCalled()
  })

  it('sans rien cocher : seule la lecture change, l\'envoi garde son mot de passe', async () => {
    const onSaved = ouvrirBoite()
    await user.type(await screen.findByLabelText('Password'), 'nouveau')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(updateProfile).not.toHaveBeenCalled()
    expect(vi.mocked(saveInbox).mock.calls[0][1].settings.password).toBe('nouveau')
  })

  it('profil d\'envoi : le nouveau mot de passe va aussi à la lecture', async () => {
    const onSaved = vi.fn()
    render(
      <I18nProvider i18n={i18n}>
        <AntApp>
          <VeridianProfileEditDrawer open workspace={espace} profile={profile('a')} onClose={vi.fn()} onSaved={onSaved} />
        </AntApp>
      </I18nProvider>
    )
    await user.type(await screen.findByLabelText('smtp-password'), 'nouveau')
    expect(await screen.findByText('Also use this password to read replies (same address)')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(vi.mocked(saveInbox).mock.calls).toEqual([
      ['ws-1', { id: 'lecture', name: 'lecture', settings: { ...boite.imap_settings, password: 'nouveau' } }]
    ])
  })
})
