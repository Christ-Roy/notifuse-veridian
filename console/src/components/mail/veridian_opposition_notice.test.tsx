import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { ApiError } from '../../services/api/client'
import type { Opposition } from '../../services/api/veridian_recontact'
import { VeridianOppositionNotice } from './veridian_opposition_notice'
import { renderMail } from './veridian_mail_test_utils'

const svc = vi.hoisted(() => ({
  liste: vi.fn(),
  compte: vi.fn(),
  poser: vi.fn(),
  retirer: vi.fn(),
  lever: vi.fn(),
  opposition: vi.fn(),
  annulerOpposition: vi.fn()
}))
const droit = vi.hoisted(() => ({ admin: false }))

vi.mock('../../services/api/veridian_recontact', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/veridian_recontact')>()),
  recontactService: svc
}))

vi.mock('./veridian_recontact_queries', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./veridian_recontact_queries')>()),
  useEstAdministrateur: () => droit.admin
}))

const user = userEvent.setup({ delay: null })
const WS = 'ws-1'
const EMAIL = 'claire.martin@clinique.example'
const active: Opposition = { email: EMAIL, active: true, opposed_at: '2027-01-05T10:00:00Z', motif: 'stop' }

const rendre = (variant: 'fil' | 'redaction') => renderMail(<VeridianOppositionNotice workspaceId={WS} email={EMAIL} variant={variant} />)

beforeEach(() => {
  Object.values(svc).forEach((f) => f.mockReset())
  droit.admin = false
  svc.opposition.mockResolvedValue(null)
})

describe('VeridianOppositionNotice : sans opposition', () => {
  it('rien ne s’affiche quand la personne n’est pas opposée', async () => {
    const { container } = rendre('fil')
    await waitFor(() => expect(svc.opposition).toHaveBeenCalledWith(WS, EMAIL))
    expect(container.querySelector('[data-testid="opposition-fil"]')).toBeNull()
    expect(container.querySelector('[data-testid="opposition-redaction"]')).toBeNull()
  })
  it('une opposition levée ne s’affiche pas', async () => {
    svc.opposition.mockResolvedValue({ ...active, active: false, annulee_at: '2027-01-06T08:00:00Z' })
    rendre('fil')
    await waitFor(() => expect(svc.opposition).toHaveBeenCalled())
    expect(screen.queryByTestId('opposition-fil')).toBeNull()
  })
})

describe('VeridianOppositionNotice : forme « fil »', () => {
  it('dit la date de l’opposition, en JJ/MM', async () => {
    svc.opposition.mockResolvedValue(active)
    rendre('fil')
    expect(await screen.findByTestId('opposition-fil')).toHaveTextContent('A asked not to be contacted anymore, on 05/01.')
  })

  it('l’administrateur voit la levée, avec confirmation avant l’appel', async () => {
    droit.admin = true
    svc.opposition.mockResolvedValue(active)
    svc.annulerOpposition.mockResolvedValue({})
    rendre('fil')
    await user.click(await screen.findByRole('button', { name: 'Lift the opposition' }))
    const popup = await screen.findByRole('tooltip')
    expect(svc.annulerOpposition).not.toHaveBeenCalled()
    await user.click(within(popup).getByRole('button', { name: 'Lift the opposition' }))
    await waitFor(() => expect(svc.annulerOpposition).toHaveBeenCalledWith(WS, EMAIL))
  })

  it('sans droit d’administrateur, pas de levée', async () => {
    droit.admin = false
    svc.opposition.mockResolvedValue(active)
    rendre('fil')
    await screen.findByTestId('opposition-fil')
    expect(screen.queryByRole('button', { name: 'Lift the opposition' })).toBeNull()
  })
})

describe('VeridianOppositionNotice : forme « rédaction »', () => {
  it('avertit sans bloquer : l’écriture reste possible, à la main', async () => {
    svc.opposition.mockResolvedValue(active)
    rendre('redaction')
    const avis = await screen.findByTestId('opposition-redaction')
    expect(avis).toHaveTextContent('You can still write to them: the mail is sent by hand and is not blocked.')
  })

  it('même un administrateur n’y voit pas la levée', async () => {
    droit.admin = true
    svc.opposition.mockResolvedValue(active)
    rendre('redaction')
    await screen.findByTestId('opposition-redaction')
    expect(screen.queryByRole('button', { name: 'Lift the opposition' })).toBeNull()
  })
})

describe('VeridianOppositionNotice : statut illisible', () => {
  it('une lecture en échec se dit, avec « Réessayer » : jamais « aucune opposition »', async () => {
    svc.opposition.mockRejectedValueOnce(new ApiError('boom', 500, {})).mockResolvedValue(active)
    rendre('fil')
    expect(await screen.findByTestId('opposition-error')).toHaveTextContent('The opt-out status could not be read. Check it before you write.')
    expect(screen.queryByTestId('opposition-fil')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Retry the opt-out status' }))
    expect(await screen.findByTestId('opposition-fil')).toBeInTheDocument()
  })
})
