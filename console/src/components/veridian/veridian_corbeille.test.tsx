import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { renderMail } from '../mail/veridian_mail_test_utils'
import { VeridianCorbeille } from './veridian_corbeille'

const svc = vi.hoisted(() => ({ liste: vi.fn(), restaurer: vi.fn(), vider: vi.fn() }))
vi.mock('../../services/api/veridian_corbeille', () => ({ corbeilleService: svc }))

const user = userEvent.setup({ delay: null })
const entree = (n: number) => ({
  id: `e${n}`,
  genre: 'contact',
  cle: `p${n}@exemple.fr`,
  titre: `Personne ${n}`,
  supprime_le: '2027-01-02T10:00:00Z',
  garde_au_moins: '2027-02-01T10:00:00Z'
})
const ouvrir = async (droitEcrire = true) => {
  renderMail(<VeridianCorbeille workspaceId="ws" genre="contact" droitEcrire={droitEcrire} rafraichir={['contacts', 'ws']} />)
  expect(svc.liste).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: /Trash/ }))
  return screen.findByText('p1@exemple.fr')
}

beforeEach(() => {
  Object.values(svc).forEach((f) => f.mockReset())
  svc.liste.mockResolvedValue([entree(1), entree(2)])
  svc.restaurer.mockResolvedValue({})
  svc.vider.mockResolvedValue({})
})

describe('VeridianCorbeille', () => {
  it('restaure une ligne, puis une sélection', async () => {
    await ouvrir()
    const ligne = screen.getByText('p1@exemple.fr').closest('tr') as HTMLElement
    await user.click(within(ligne).getByRole('button', { name: 'Restore' }))
    await waitFor(() => expect(svc.restaurer).toHaveBeenCalledWith('ws', 'e1'))
    await screen.findByText('p2@exemple.fr')
    await waitFor(() => expect(within(screen.getByText('p2@exemple.fr').closest('tr') as HTMLElement).getByRole('button', { name: 'Restore' })).toBeEnabled())
    await user.click(within(screen.getByText('p2@exemple.fr').closest('tr') as HTMLElement).getByRole('checkbox'))
    await user.click(screen.getByRole('button', { name: 'Restore the selection' }))
    await waitFor(() => expect(svc.restaurer).toHaveBeenCalledWith('ws', 'e2'))
    expect(svc.vider).not.toHaveBeenCalled()
  })

  it('n’efface pour de bon qu’après confirmation', async () => {
    await ouvrir()
    await user.click(within(screen.getByText('p1@exemple.fr').closest('tr') as HTMLElement).getByRole('button', { name: 'Erase' }))
    expect(svc.vider).not.toHaveBeenCalled()
    await user.click(await screen.findByRole('button', { name: 'Erase for good' }))
    await waitFor(() => expect(svc.vider).toHaveBeenCalledWith('ws', 'e1'))
  })

  it('sans droit d’écriture, elle se lit seulement', async () => {
    await ouvrir(false)
    expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()
  })

  it('une lecture en échec est dite, pas montrée comme une corbeille vide', async () => {
    svc.liste.mockRejectedValue(new Error('panne'))
    renderMail(<VeridianCorbeille workspaceId="ws" genre="campagne" droitEcrire rafraichir={['broadcasts', 'ws']} />)
    await user.click(screen.getByRole('button', { name: /Trash/ }))
    expect(await screen.findByText('The trash cannot be read right now.')).toBeInTheDocument()
    expect(screen.queryByText('Nothing in the trash.')).toBeNull()
  })
})
