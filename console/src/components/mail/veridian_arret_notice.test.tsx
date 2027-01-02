import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { ApiError } from '../../services/api/client'
import { VeridianArretNotice } from './veridian_arret_notice'
import { renderMail } from './veridian_mail_test_utils'

const svc = vi.hoisted(() => ({ arret: vi.fn(), lever: vi.fn(), opposition: vi.fn() }))
vi.mock('../../services/api/veridian_recontact', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/veridian_recontact')>()),
  recontactService: svc
}))

const user = userEvent.setup({ delay: null })
const WS = 'ws-1'
const EMAIL = 'claire.martin@clinique.example'
const rendre = () => renderMail(<VeridianArretNotice workspaceId={WS} email={EMAIL} timezone="Europe/Paris" />)

beforeEach(() => {
  Object.values(svc).forEach((f) => f.mockReset())
  svc.opposition.mockResolvedValue(null)
  svc.arret.mockResolvedValue('2027-01-05T10:00:00Z')
  svc.lever.mockResolvedValue({ levee: true })
})

describe('VeridianArretNotice', () => {
  it('dit quand la personne a écrit, et ne reprend les envois qu’après confirmation', async () => {
    rendre()
    expect(await screen.findByTestId('arret-notice')).toHaveTextContent('This person wrote to you on 05/01')
    await user.click(screen.getByRole('button', { name: 'Resume sending' }))
    const popup = await screen.findByRole('tooltip')
    expect(svc.lever).not.toHaveBeenCalled()
    await user.click(within(popup).getByRole('button', { name: 'Resume sending' }))
    await waitFor(() => expect(svc.lever).toHaveBeenCalledWith(WS, EMAIL))
  })

  it('se tait quand rien n’arrête les envois', async () => {
    svc.arret.mockResolvedValue(null)
    rendre()
    await waitFor(() => expect(svc.arret).toHaveBeenCalled())
    expect(screen.queryByTestId('arret-notice')).toBeNull()
  })

  it('laisse la place à l’opposition, plus forte', async () => {
    svc.opposition.mockResolvedValue({ email: EMAIL, active: true, opposed_at: '2027-01-05T10:00:00Z', motif: 'stop' })
    rendre()
    await waitFor(() => expect(svc.opposition).toHaveBeenCalled())
    await waitFor(() => expect(svc.arret).toHaveBeenCalled())
    expect(screen.queryByTestId('arret-notice')).toBeNull()
  })

  it('une lecture en échec est dite', async () => {
    svc.arret.mockRejectedValue(new ApiError('panne', 500))
    rendre()
    expect(await screen.findByTestId('arret-error')).toBeInTheDocument()
    // Son propre libellé : la fiche porte d'autres boutons « Réessayer », un lecteur d'écran doit les distinguer.
    expect(screen.getByRole('button', { name: 'Retry the automatic sending check' })).toBeInTheDocument()
  })
})
