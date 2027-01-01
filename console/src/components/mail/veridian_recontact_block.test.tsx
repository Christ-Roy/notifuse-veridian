import type { ReactNode } from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { ApiError } from '../../services/api/client'
import type { Opposition, RecontactItem } from '../../services/api/veridian_recontact'
import { VeridianRecontactBlock } from './veridian_recontact_block'
import { renderMail } from './veridian_mail_test_utils'

const svc = vi.hoisted(() => ({
  personne: vi.fn(),
  compte: vi.fn(),
  poser: vi.fn(),
  retirer: vi.fn(),
  lever: vi.fn(),
  inscrire: vi.fn(),
  opposition: vi.fn(),
  annulerOpposition: vi.fn()
}))

vi.mock('../../services/api/veridian_recontact', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/veridian_recontact')>()),
  recontactService: svc
}))

const automationListe = vi.hoisted(() => vi.fn())
vi.mock('../../services/api/automation', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/automation')>()),
  automationApi: { list: (...args: unknown[]) => automationListe(...args) }
}))

vi.mock('@tanstack/react-router', async () => {
  const React = await import('react')
  return { Link: ({ children }: { children?: ReactNode }) => React.createElement('a', { href: '#' }, children) }
})

const user = userEvent.setup({ delay: null })
const WS = 'ws-1'
const EMAIL = 'claire.martin@clinique.example'

const personne = (over: Partial<RecontactItem> = {}): RecontactItem => ({
  email: EMAIL,
  reponse_le: '2027-01-04T09:00:00Z',
  date_posee: null,
  interet: 'plus_tard',
  reponse: 'Écrivez-moi après le salon.',
  ...over
})
const active: Opposition = { email: EMAIL, active: true, opposed_at: '2027-01-05T10:00:00Z', motif: 'stop' }

function rendre(props: Partial<{ droitEcrire: boolean; droitAutomations: boolean }> = {}) {
  return renderMail(
    <VeridianRecontactBlock workspaceId={WS} email={EMAIL} droitEcrire={props.droitEcrire ?? true} droitAutomations={props.droitAutomations ?? true} />
  )
}

// Le test-id du sélecteur peut tomber sur le conteneur ou sur le champ : on lit le champ dans les deux cas.
const champDate = () => {
  const zone = document.querySelector('[data-testid="recontact-date"]') as HTMLElement | null
  return (zone?.matches('input') ? zone : zone?.querySelector('input')) as HTMLInputElement | null | undefined
}

beforeEach(() => {
  Object.values(svc).forEach((f) => f.mockReset())
  svc.personne.mockResolvedValue(personne())
  svc.opposition.mockResolvedValue(null)
  automationListe.mockReset()
})

describe('VeridianRecontactBlock : droits', () => {
  it('sans droit d’écrire sur les messages : rien ne s’affiche, rien n’est lu', () => {
    const { container } = rendre({ droitEcrire: false })
    expect(container.querySelector('[data-testid="recontact-block"]')).toBeNull()
    expect(svc.opposition).not.toHaveBeenCalled()
    expect(svc.personne).not.toHaveBeenCalled()
  })
})

describe('VeridianRecontactBlock : date', () => {
  it('la suggestion de la réponse préremplit la date, mais rien ne se pose sans validation', async () => {
    svc.personne.mockResolvedValue(personne({ suggestion: '2027-01-15' }))
    rendre()
    await waitFor(() => expect(champDate()?.value).toBe('15/01/2027'))
    expect(svc.poser).not.toHaveBeenCalled()
    await user.click(screen.getByTestId('recontact-valider'))
    expect(svc.poser).toHaveBeenCalledWith(WS, EMAIL, '2027-01-15')
    expect(svc.poser).toHaveBeenCalledTimes(1)
  })

  it('une date déjà posée égale au choix : « Recontacter » est désactivé', async () => {
    svc.personne.mockResolvedValue(personne({ date_posee: '2027-01-15' }))
    rendre()
    await waitFor(() => expect(champDate()?.value).toBe('15/01/2027'))
    expect(screen.getByTestId('recontact-valider')).toBeDisabled()
    expect(screen.getByTestId('recontact-retirer')).toBeEnabled()
  })

  it('une date déjà posée passe avant la suggestion : le choix de la personne reste affiché', async () => {
    svc.personne.mockResolvedValue(personne({ date_posee: '2027-02-20', suggestion: '2027-01-15' }))
    rendre()
    await waitFor(() => expect(champDate()?.value).toBe('20/02/2027'))
    expect(screen.getByText(/^Date set:/)).toHaveTextContent('20')
    expect(screen.getByTestId('recontact-valider')).toBeDisabled()
  })

  it('une date posée pour plus tard reste affichée après la validation', async () => {
    svc.personne.mockResolvedValueOnce(personne({ suggestion: '2027-01-15' }))
    svc.personne.mockResolvedValue(personne({ suggestion: '2027-01-15', date_posee: '2027-01-15' }))
    svc.poser.mockResolvedValue({ date_posee: '2027-01-15' })
    rendre()
    await waitFor(() => expect(champDate()?.value).toBe('15/01/2027'))
    await user.click(screen.getByTestId('recontact-valider'))
    expect(await screen.findByText(/^Date set:/)).toBeInTheDocument()
    expect(screen.getByTestId('recontact-retirer')).toBeEnabled()
  })

  it('état illisible : c’est dit, jamais « aucune date »', async () => {
    svc.personne.mockRejectedValue(new ApiError('x', 500, { code: 'lecture' }))
    rendre()
    expect(await screen.findByText('The recontact date cannot be read right now.')).toBeInTheDocument()
    expect(screen.queryByText('No date set.')).toBeNull()
  })

  it('un refus de pose s’affiche en phrase claire', async () => {
    svc.personne.mockResolvedValue(personne({ suggestion: '2027-01-15' }))
    svc.poser.mockRejectedValue(new ApiError('x', 409, { code: 'opposition_active', error: 'y' }))
    rendre()
    await waitFor(() => expect(champDate()?.value).toBe('15/01/2027'))
    await user.click(screen.getByTestId('recontact-valider'))
    expect(await screen.findByTestId('recontact-erreur-fil')).toHaveTextContent(
      'This person asked not to be contacted anymore. Nothing was changed.'
    )
  })
})

describe('VeridianRecontactBlock : personne opposée', () => {
  it('pas de date, pas de « Remettre dans une séquence », même avec le droit', async () => {
    svc.opposition.mockResolvedValue(active)
    rendre({ droitAutomations: true })
    expect(await screen.findByTestId('recontact-opposee')).toHaveTextContent(
      'No date can be set: this person asked not to be contacted anymore.'
    )
    expect(screen.queryByTestId('recontact-date')).toBeNull()
    expect(screen.queryByRole('button', { name: /back in a sequence/ })).toBeNull()
  })

  it('une opposition levée ne bloque plus : la date et « Remettre » reviennent', async () => {
    svc.opposition.mockResolvedValue({ ...active, active: false, annulee_at: '2027-01-06T08:00:00Z', annulee_par: 'admin' })
    rendre({ droitAutomations: true })
    expect(await screen.findByTestId('recontact-date')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /back in a sequence/ })).toBeEnabled()
  })
})

describe('VeridianRecontactBlock : remise dans une séquence', () => {
  it('visible pour une personne de la liste, avec le droit d’automations', async () => {
    rendre({ droitAutomations: true })
    expect(await screen.findByRole('button', { name: `Put ${EMAIL} back in a sequence` })).toBeInTheDocument()
  })

  it('absent pour une réponse qui ne demande pas d’attendre, tant qu’aucune date n’est posée', async () => {
    svc.personne.mockResolvedValue(personne({ interet: 'interesse' }))
    rendre({ droitAutomations: true })
    expect(await screen.findByTestId('recontact-date')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /back in a sequence/ })).toBeNull()
  })

  it('absent sans le droit d’automations', async () => {
    rendre({ droitAutomations: false })
    await waitFor(() => expect(svc.personne).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: /back in a sequence/ })).toBeNull()
  })

  it('la remise passe par le choix de séquence : levée puis inscription, jamais de date posée', async () => {
    automationListe.mockResolvedValue({ automations: [{ id: 'auto-1', name: 'Relance printemps', status: 'live', nodes: [] }], total: 1 })
    svc.lever.mockResolvedValue({ levee: true, par: 'r.brunon', par_genre: 'personne' })
    svc.inscrire.mockResolvedValue({ enrolled: 1, skipped: 0, failed: 0, results: [{ email: EMAIL, status: 'enrolled' }] })
    rendre()
    await user.click(await screen.findByRole('button', { name: `Put ${EMAIL} back in a sequence` }))
    await user.click(await screen.findByRole('button', { name: 'Enrol in Relance printemps' }))
    expect(await screen.findByTestId('remettre-ok')).toHaveTextContent('Enrolled in « Relance printemps ».')
    expect(svc.poser).not.toHaveBeenCalled()
  })
})
