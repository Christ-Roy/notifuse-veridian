import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { ApiError } from '../../services/api/client'
import { resultatInscription } from '../../services/api/veridian_recontact'
import { VeridianRemettre } from './veridian_remettre'
import { renderMail } from './veridian_mail_test_utils'

const svc = vi.hoisted(() => ({ lever: vi.fn(), inscrire: vi.fn(), reprendre: vi.fn() }))
const automationListe = vi.hoisted(() => vi.fn())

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
  return { Link: ({ children }: { children?: unknown }) => React.createElement('a', { href: '#' }, children as never) }
})

const user = userEvent.setup({ delay: null })
const WS = 'ws-1'
const EMAIL = 'claire.martin@clinique.example'
const SEQ = { id: 'auto-1', name: 'Relance printemps', status: 'live', nodes: [{}, {}, {}] }

const rendre = () => renderMail(<VeridianRemettre workspaceId={WS} email={EMAIL} />)
const ouvrir = async () => user.click(await screen.findByRole('button', { name: `Put ${EMAIL} back in a sequence` }))
const choisir = async () => user.click(await screen.findByRole('button', { name: 'Enrol in Relance printemps' }))

beforeEach(() => {
  svc.lever.mockReset()
  svc.inscrire.mockReset()
  svc.reprendre.mockReset()
  automationListe.mockReset()
  automationListe.mockResolvedValue({ automations: [SEQ], total: 1 })
})

describe('VeridianRemettre : ordre des appels', () => {
  it('lève d’abord, puis inscrit : jamais l’inverse', async () => {
    svc.lever.mockResolvedValue({ levee: true, par: 'r', par_genre: 'personne' })
    svc.inscrire.mockResolvedValue({ enrolled: 1, skipped: 0, failed: 0, results: [{ email: EMAIL, status: 'enrolled' }] })
    rendre()
    await ouvrir()
    await choisir()
    await screen.findByTestId('remettre-ok')
    expect(svc.lever).toHaveBeenCalledWith(WS, EMAIL)
    expect(svc.inscrire).toHaveBeenCalledWith(WS, 'auto-1', EMAIL)
    expect(svc.lever.mock.invocationCallOrder[0]).toBeLessThan(svc.inscrire.mock.invocationCallOrder[0])
  })

  it('le choix de séquence est chargé seulement à l’ouverture, sur les séquences actives', async () => {
    rendre()
    expect(automationListe).not.toHaveBeenCalled()
    await ouvrir()
    await screen.findByTestId('remettre-choix')
    expect(automationListe).toHaveBeenCalledWith({ workspace_id: WS, status: ['live'], limit: 100 })
    expect(screen.getByText('3 steps')).toBeInTheDocument()
  })
})

describe('VeridianRemettre : les trois statuts d’inscription', () => {
  it('enrolled : phrase de succès avec le nom de la séquence', async () => {
    svc.lever.mockResolvedValue({ levee: true, par: 'r', par_genre: 'personne' })
    svc.inscrire.mockResolvedValue({ enrolled: 1, skipped: 0, failed: 0, results: [{ email: EMAIL, status: 'enrolled' }] })
    rendre()
    await ouvrir()
    await choisir()
    expect(await screen.findByTestId('remettre-ok')).toHaveTextContent('Enrolled in « Relance printemps »')
  })

  it('already_active : pas un succès de plus, « rien n’a changé »', async () => {
    svc.lever.mockResolvedValue({ levee: true, par: 'r', par_genre: 'personne' })
    svc.inscrire.mockResolvedValue({ enrolled: 0, skipped: 1, failed: 0, results: [{ email: EMAIL, status: 'already_active' }] })
    rendre()
    await ouvrir()
    await choisir()
    expect(await screen.findByTestId('remettre-ok')).toHaveTextContent('Already in « Relance printemps »: nothing changed.')
  })

  it('error dans une réponse 200 : pas un succès, le blocage est levé et le dit', async () => {
    svc.lever.mockResolvedValue({ levee: true, par: 'r', par_genre: 'personne' })
    svc.inscrire.mockResolvedValue({
      enrolled: 0,
      skipped: 0,
      failed: 1,
      results: [{ email: EMAIL, status: 'error', error: 'automation is not live' }]
    })
    rendre()
    await ouvrir()
    await choisir()
    expect(await screen.findByTestId('remettre-echec')).toHaveTextContent(
      'The block is lifted, but the enrolment in « Relance printemps » failed.'
    )
    expect(screen.queryByTestId('remettre-ok')).toBeNull()
  })
})

describe('VeridianRemettre : séquence déjà suivie (already_done)', () => {
  const dejaSuivie = () => {
    svc.lever.mockResolvedValue({ levee: true, par: 'r', par_genre: 'personne' })
    svc.inscrire.mockResolvedValue({ enrolled: 0, skipped: 0, failed: 0, results: [{ email: EMAIL, status: 'already_done' }] })
  }

  it('phrase dédiée, deux suites sans confirmation, et rien n’est créé par l’inscription', async () => {
    dejaSuivie()
    rendre()
    await ouvrir()
    await choisir()
    expect(await screen.findByTestId('remettre-deja')).toHaveTextContent('This person has already followed this sequence. Nothing was created.')
    expect(screen.getByRole('button', { name: 'Start « Relance printemps » again from the beginning' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Choose another sequence' })).toBeEnabled()
    expect(svc.reprendre).not.toHaveBeenCalled()
    expect(screen.queryByTestId('remettre-ok')).toBeNull()
  })

  it('« Choisir une autre séquence » ouvre la liste, sans rien reprendre', async () => {
    dejaSuivie()
    rendre()
    await ouvrir()
    await choisir()
    await user.click(await screen.findByRole('button', { name: 'Choose another sequence' }))
    expect(await screen.findByTestId('remettre-choix')).toBeInTheDocument()
    expect(svc.reprendre).not.toHaveBeenCalled()
  })

  it('« La reprendre depuis le début » appelle la reprise pour cette personne et cette séquence', async () => {
    dejaSuivie()
    svc.reprendre.mockResolvedValue({ contact_automation: { status: 'active' } })
    rendre()
    await ouvrir()
    await choisir()
    await user.click(await screen.findByRole('button', { name: 'Start « Relance printemps » again from the beginning' }))
    expect(await screen.findByTestId('remettre-ok')).toHaveTextContent('Started again from the beginning of « Relance printemps ».')
    expect(svc.reprendre).toHaveBeenCalledWith(WS, 'auto-1', EMAIL)
    expect(svc.reprendre).toHaveBeenCalledTimes(1)
  })

  it('une reprise refusée montre la raison du serveur', async () => {
    dejaSuivie()
    svc.reprendre.mockRejectedValue(new ApiError('Forbidden', 403, { error: 'Forbidden: write access to automations required' }))
    rendre()
    await ouvrir()
    await choisir()
    await user.click(await screen.findByRole('button', { name: 'Start « Relance printemps » again from the beginning' }))
    expect(await screen.findByTestId('remettre-reprise-refusee')).toHaveTextContent(
      'The restart was refused: Forbidden: write access to automations required'
    )
  })

  it('une reprise refusée sans texte serveur retombe sur la phrase de refus connue', async () => {
    dejaSuivie()
    svc.reprendre.mockRejectedValue(new ApiError('x', 409, {}))
    rendre()
    await ouvrir()
    await choisir()
    await user.click(await screen.findByRole('button', { name: 'Start « Relance printemps » again from the beginning' }))
    expect(await screen.findByTestId('remettre-reprise-refusee')).toHaveTextContent('Something went wrong. Nothing was changed.')
  })
})

describe('VeridianRemettre : échecs', () => {
  it('échec après levée : propose de réessayer l’inscription seule, sans relever', async () => {
    svc.lever.mockResolvedValue({ levee: true, par: 'r', par_genre: 'personne' })
    svc.inscrire
      .mockRejectedValueOnce(new ApiError('boom', 500, {}))
      .mockResolvedValueOnce({ enrolled: 1, skipped: 0, failed: 0, results: [{ email: EMAIL, status: 'enrolled' }] })
    rendre()
    await ouvrir()
    await choisir()
    await user.click(await screen.findByRole('button', { name: 'Try the enrolment again' }))
    expect(await screen.findByTestId('remettre-ok')).toBeInTheDocument()
    expect(svc.lever).toHaveBeenCalledTimes(1)
    expect(svc.inscrire).toHaveBeenCalledTimes(2)
  })

  it('levée refusée : rien n’est inscrit, phrase de refus', async () => {
    svc.lever.mockRejectedValue(new ApiError('x', 409, { code: 'opposition_active', error: 'y' }))
    rendre()
    await ouvrir()
    await choisir()
    expect(await screen.findByTestId('remettre-erreur')).toHaveTextContent('This person asked not to be contacted anymore. Nothing was changed.')
    expect(svc.inscrire).not.toHaveBeenCalled()
  })

  it('liste des séquences en échec : dit l’échec avec « Réessayer », rien n’est levé', async () => {
    automationListe.mockRejectedValueOnce(new ApiError('boom', 500, {})).mockResolvedValue({ automations: [SEQ], total: 1 })
    rendre()
    await ouvrir()
    expect(await screen.findByText('The sequences could not be loaded. Nothing was changed.')).toBeInTheDocument()
    expect(svc.lever).not.toHaveBeenCalled()
  })
})

describe('VeridianRemettre : aucune séquence active', () => {
  it('le lien vers les séquences apparaît, et on ne lève rien', async () => {
    automationListe.mockResolvedValue({ automations: [], total: 0 })
    rendre()
    await ouvrir()
    expect(await screen.findByTestId('remettre-aucune')).toHaveTextContent('There is no active sequence in this space. Nothing was changed.')
    expect(svc.lever).not.toHaveBeenCalled()
  })
})

describe('resultatInscription : already_done', () => {
  it('le statut already_done est lu tel quel', () => {
    const res = { enrolled: 0, skipped: 0, failed: 0, results: [{ email: 'a@exemple.example', status: 'already_done' as const }] }
    expect(resultatInscription(res, 'a@exemple.example').status).toBe('already_done')
  })
})

describe('resultatInscription : la ligne de la personne, jamais un défaut silencieux', () => {
  it('retrouve la personne sans tenir compte de la casse, et signale une réponse incomplète', () => {
    const res = { enrolled: 1, skipped: 0, failed: 0, results: [{ email: 'a@exemple.example', status: 'enrolled' as const }] }
    expect(resultatInscription(res, 'A@Exemple.example').status).toBe('enrolled')
    expect(resultatInscription(res, 'autre@exemple.example').status).toBe('error')
  })
})
