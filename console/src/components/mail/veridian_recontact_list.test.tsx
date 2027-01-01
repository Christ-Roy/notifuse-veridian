import type { ReactNode } from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { ApiError } from '../../services/api/client'
import type { RecontactCompteReponse, RecontactItem, RecontactListe } from '../../services/api/veridian_recontact'
import { VeridianRecontactList } from './veridian_recontact_list'
import { renderMail } from './veridian_mail_test_utils'

const automationListe = vi.hoisted(() => vi.fn())

const svc = vi.hoisted(() => ({
  liste: vi.fn(),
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

const avecReponse: RecontactItem = {
  email: 'claire.martin@clinique.example',
  reponse_le: '2027-01-04T09:00:00Z',
  date_posee: '2027-01-05',
  interet: 'rappel',
  reponse: 'Rappelez-moi demain matin.'
}
const sansDate: RecontactItem = {
  email: 'paul.durand@atelier.example',
  reponse_le: '2027-01-03T08:00:00Z',
  date_posee: null,
  interet: 'plus_tard',
  suggestion: '2027-01-20'
}

function liste(over: Partial<RecontactListe> = {}): RecontactListe {
  return { jour: '2027-01-06', dues: [avecReponse], sans_date: [sansDate], compte: { dues: 1, sans_date: 1 }, ...over }
}
const compte = (over: Partial<RecontactCompteReponse> = {}): RecontactCompteReponse => ({ jour: '2027-01-06', dues: 1, sans_date: 1, ...over })

function rendre(droitAutomations = true, onEcrire = vi.fn()) {
  return renderMail(<VeridianRecontactList workspaceId={WS} droitAutomations={droitAutomations} onEcrire={onEcrire} />)
}

beforeEach(() => {
  Object.values(svc).forEach((f) => f.mockReset())
  automationListe.mockReset()
  svc.liste.mockResolvedValue(liste())
  svc.compte.mockResolvedValue(compte())
})

describe('VeridianRecontactList : états', () => {
  it('une erreur de lecture se dit comme une erreur, avec « Réessayer » : jamais une liste vide', async () => {
    svc.liste.mockRejectedValue(new ApiError('boom', 500, {}))
    rendre()
    expect(await screen.findByText('The list cannot be loaded right now.')).toBeInTheDocument()
    expect(screen.queryByText('Nobody is waiting to be contacted again.')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(svc.liste).toHaveBeenCalledTimes(2))
  })

  it('zéro personne : phrase d’état, pas de groupe', async () => {
    svc.liste.mockResolvedValue(liste({ dues: [], sans_date: [], compte: { dues: 0, sans_date: 0 } }))
    svc.compte.mockResolvedValue(compte({ dues: 0, sans_date: 0 }))
    rendre()
    expect(await screen.findByText('Nobody is waiting to be contacted again.')).toBeInTheDocument()
    expect(screen.queryByTestId('recontact-dues')).toBeNull()
  })

  it('deux groupes : dates arrivées, puis « plus tard » sans date, avec la réponse sous les yeux', async () => {
    rendre()
    const dues = await screen.findByTestId('recontact-dues')
    expect(within(dues).getByText('Dates reached (1)')).toBeInTheDocument()
    expect(within(dues).getByText('Rappelez-moi demain matin.')).toBeInTheDocument()
    const later = screen.getByTestId('recontact-sans-date')
    expect(within(later).getByText('« Later », no date (1)')).toBeInTheDocument()
    expect(within(later).getByText('Suggested date: 20/01/2027')).toBeInTheDocument()
  })

  it('la suggestion n’est répétée que si elle diffère de la date posée', async () => {
    svc.liste.mockResolvedValue(
      liste({
        dues: [{ ...avecReponse, date_posee: '2027-01-15', suggestion: '2027-01-15' }],
        sans_date: [{ ...sansDate, suggestion: '2027-01-20' }]
      })
    )
    rendre()
    await screen.findByTestId('recontact-dues')
    const dues = screen.getByTestId('recontact-dues')
    expect(within(dues).queryByText(/Suggested date/)).toBeNull()
    expect(within(dues).getByText('Recontact on 15/01/2027')).toBeInTheDocument()
    expect(within(screen.getByTestId('recontact-sans-date')).getByText('Suggested date: 20/01/2027')).toBeInTheDocument()
  })

  it('une réponse au texte illisible reste une ligne utilisable', async () => {
    svc.liste.mockResolvedValue(liste({ dues: [{ ...avecReponse, reponse: undefined }], sans_date: [] }))
    svc.compte.mockResolvedValue(compte({ sans_date: 0 }))
    rendre()
    expect(await screen.findByText('The text of this reply cannot be read.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Write to claire.martin@clinique.example' })).toBeEnabled()
  })

  it('liste tronquée : le total exact est dit', async () => {
    svc.compte.mockResolvedValue(compte({ dues: 201, sans_date: 0 }))
    svc.liste.mockResolvedValue(liste({ sans_date: [], compte: { dues: 201, sans_date: 0 } }))
    rendre()
    expect(await screen.findByText('Only the first 1 people are shown, out of 201.')).toBeInTheDocument()
  })
})

describe('VeridianRecontactList : droits et actions', () => {
  it('sans droit d’automations : pas de « Remettre dans une séquence », « Lui écrire » reste', async () => {
    rendre(false)
    await screen.findByTestId('recontact-dues')
    expect(screen.queryByRole('button', { name: /back in a sequence/ })).toBeNull()
    expect(screen.getAllByRole('button', { name: /Write to/ })).toHaveLength(2)
  })

  it('« Lui écrire » ouvre la rédaction de cette personne, sans rien envoyer', async () => {
    const onEcrire = vi.fn()
    rendre(true, onEcrire)
    await user.click(await screen.findByRole('button', { name: 'Write to claire.martin@clinique.example' }))
    expect(onEcrire).toHaveBeenCalledWith('claire.martin@clinique.example')
    expect(svc.lever).not.toHaveBeenCalled()
  })

  it('« Remettre » ouvre les séquences actives, puis levée et inscription dans cet ordre', async () => {
    automationListe.mockResolvedValue({ automations: [{ id: 'auto-1', name: 'Relance printemps', status: 'live', nodes: [] }], total: 1 })
    svc.lever.mockResolvedValue({ levee: true, par: 'r.brunon', par_genre: 'personne' })
    svc.inscrire.mockResolvedValue({ enrolled: 1, skipped: 0, failed: 0, results: [{ email: 'claire.martin@clinique.example', status: 'enrolled' }] })
    rendre(true)
    await user.click(await screen.findByRole('button', { name: 'Put claire.martin@clinique.example back in a sequence' }))
    await user.click(await screen.findByRole('button', { name: 'Enrol in Relance printemps' }))
    expect(await screen.findByTestId('remettre-ok')).toHaveTextContent('Enrolled in « Relance printemps ».')
    expect(svc.lever.mock.invocationCallOrder[0]).toBeLessThan(svc.inscrire.mock.invocationCallOrder[0])
    expect(svc.inscrire).toHaveBeenCalledWith(WS, 'auto-1', 'claire.martin@clinique.example')
  })

  it('aucune séquence active : rien n’est levé', async () => {
    automationListe.mockResolvedValue({ automations: [], total: 0 })
    rendre(true)
    await user.click(await screen.findByRole('button', { name: 'Put claire.martin@clinique.example back in a sequence' }))
    expect(await screen.findByTestId('remettre-aucune')).toHaveTextContent('There is no active sequence in this space. Nothing was changed.')
    expect(svc.lever).not.toHaveBeenCalled()
  })

  it('un refus de levée s’arrête là : pas d’inscription, phrase claire', async () => {
    automationListe.mockResolvedValue({ automations: [{ id: 'auto-1', name: 'Relance printemps', status: 'live', nodes: [] }], total: 1 })
    svc.lever.mockRejectedValue(new ApiError('x', 409, { code: 'pas_de_reponse', error: 'aucune réponse' }))
    rendre(true)
    await user.click(await screen.findByRole('button', { name: 'Put paul.durand@atelier.example back in a sequence' }))
    await user.click(await screen.findByRole('button', { name: 'Enrol in Relance printemps' }))
    expect(await screen.findByTestId('remettre-erreur')).toHaveTextContent('No reply is recorded for this person. Nothing was changed.')
    expect(svc.inscrire).not.toHaveBeenCalled()
  })
})
