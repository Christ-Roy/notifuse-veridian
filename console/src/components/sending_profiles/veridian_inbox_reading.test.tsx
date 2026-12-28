import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { App as AntApp } from 'antd'

import type { InboxReading } from '../../services/api/veridian_email_profiles'
import { VeridianInboxReading } from './veridian_inbox_reading'

i18n.loadAndActivate({ locale: 'en', messages: {} })
vi.setConfig({ testTimeout: 30000 })

const refused: InboxReading = {
  state: 'refused',
  last_ok_at: '2026-11-14T18:48:03Z',
  sending_profile_id: 'p',
  password_differs: true
}

function show(reading: InboxReading | null | undefined, isOwner = true) {
  const onUse = vi.fn()
  const onEdit = vi.fn()
  render(
    <I18nProvider i18n={i18n}>
      <AntApp>
        <VeridianInboxReading address="a@x.fr" reading={reading} isOwner={isOwner} onUseSendingPassword={onUse} onEdit={onEdit} />
      </AntApp>
    </I18nProvider>
  )
  return { onUse, onEdit }
}

describe('lecture de la boîte de retour', () => {
  it('refusée, avec un autre mot de passe d’envoi : depuis quand, la conséquence, et la réparation après confirmation', async () => {
    const { onUse } = show(refused)
    expect(screen.getByText('a@x.fr has not been read since November 14, 2026')).toBeInTheDocument()
    expect(screen.getByText(/may still receive a follow-up/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Use the sending password' }))
    expect(onUse).not.toHaveBeenCalled()
    await userEvent.click(await screen.findByRole('button', { name: 'Use it' }))
    expect(onUse).toHaveBeenCalledTimes(1)
  })

  it('refusée des deux côtés, ou sans profil du même compte : seulement un nouveau mot de passe', async () => {
    const { onEdit } = show({ ...refused, password_differs: false })
    expect(screen.queryByRole('button', { name: 'Use the sending password' })).toBeNull()
    expect(screen.getByText(/Enter a new one/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Edit this inbox' }))
    expect(onEdit).toHaveBeenCalledTimes(1)
  })

  it('un membre voit la panne, pas les boutons', () => {
    show(refused, false)
    expect(screen.getByTestId('inbox-reading')).toBeInTheDocument()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('injoignable : ce n’est pas une affaire de mot de passe', () => {
    show({ ...refused, state: 'failing', last_ok_at: null })
    expect(screen.getByText('a@x.fr has never been read')).toBeInTheDocument()
    expect(screen.getByText(/does not answer/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Use the sending password' })).toBeNull()
  })

  it('lue, deux mots de passe : signalé sans alarme ; réglage tout juste changé : on attend la relève', () => {
    show({ ...refused, state: 'ok' })
    expect(screen.getByText(/two different passwords/)).toBeInTheDocument()
    expect(screen.queryByRole('alert')).toBeNull()
    show({ ...refused, state: 'checking', password_differs: false })
    expect(screen.getByText(/will be read again/)).toBeInTheDocument()
  })

  it('réparée toute seule : dit depuis quand et pourquoi, sans bouton ni alarme', () => {
    show({ ...refused, state: 'ok', password_differs: false, repaired_at: '2026-12-28T19:14:22Z' })
    expect(screen.getByText(/Read with the sending password since December 28, 2026/)).toBeInTheDocument()
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('lue avec le même mot de passe, état inconnu ou serveur plus ancien : rien', () => {
    for (const r of [{ ...refused, state: 'ok' as const, password_differs: false }, { ...refused, state: 'unknown' as const, password_differs: false }, null, undefined]) show(r)
    expect(screen.queryByTestId('inbox-reading')).toBeNull()
  })
})
