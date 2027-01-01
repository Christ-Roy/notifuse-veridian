import { describe, it, expect, vi, afterEach } from 'vitest'

import { ApiError, api } from './client'
import { recontactRefus, recontactService } from './veridian_recontact'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('recontactRefus : le code du serveur, jamais un texte brut', () => {
  it('lit le code stable des routes de recontact', () => {
    expect(recontactRefus(new ApiError('x', 409, { code: 'opposition_active', error: 'y' }))).toBe('opposition_active')
    expect(recontactRefus(new ApiError('x', 409, { code: 'pas_de_reponse', error: 'y' }))).toBe('pas_de_reponse')
    expect(recontactRefus(new ApiError('x', 403, { code: 'droit', error: 'y' }))).toBe('droit')
  })
  it('un 403 sans code (routes d’opposition) est un accès refusé', () => {
    expect(recontactRefus(new ApiError('Forbidden', 403, { error: 'Forbidden' }))).toBe('acces')
  })
  it('un code inconnu ou une erreur sans réponse ne devient jamais « liste vide »', () => {
    expect(recontactRefus(new ApiError('x', 500, { code: 'nouveau_code' }))).toBe('inconnu')
    expect(recontactRefus(new TypeError('Failed to fetch'))).toBe('reseau')
    expect(recontactRefus(new Error('?'))).toBe('inconnu')
  })
})

describe('recontactService : routes et corps du contrat (fiche 132)', () => {
  it('liste et compte : GET avec workspace_id seul (le serveur pose le jour)', async () => {
    const get = vi.spyOn(api, 'get').mockResolvedValue({})
    await recontactService.liste('ws-1')
    await recontactService.compte('ws-1')
    expect(get).toHaveBeenNthCalledWith(1, '/api/veridian/contacts.aRecontacter?workspace_id=ws-1')
    expect(get).toHaveBeenNthCalledWith(2, '/api/veridian/contacts.aRecontacter.compte?workspace_id=ws-1')
  })

  it('poser envoie la date, retirer envoie retirer:true, sans autre champ', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({ date_posee: null })
    await recontactService.poser('ws-1', 'a@exemple.example', '2027-01-15')
    await recontactService.retirer('ws-1', 'a@exemple.example')
    expect(post).toHaveBeenNthCalledWith(1, '/api/veridian/contacts.recontacter', {
      workspace_id: 'ws-1',
      email: 'a@exemple.example',
      date: '2027-01-15'
    })
    expect(post).toHaveBeenNthCalledWith(2, '/api/veridian/contacts.recontacter', {
      workspace_id: 'ws-1',
      email: 'a@exemple.example',
      retirer: true
    })
  })

  it('lever ne touche qu’une personne, et annuler exige confirme:true', async () => {
    const post = vi.spyOn(api, 'post').mockResolvedValue({})
    await recontactService.lever('ws-1', 'a@exemple.example')
    await recontactService.annulerOpposition('ws-1', 'a@exemple.example')
    expect(post).toHaveBeenNthCalledWith(1, '/api/veridian/contacts.lever', { workspace_id: 'ws-1', email: 'a@exemple.example' })
    expect(post).toHaveBeenNthCalledWith(2, '/api/veridian/contacts.annulerOpposition', {
      workspace_id: 'ws-1',
      email: 'a@exemple.example',
      confirme: true
    })
  })

  it('opposition : null renvoyé par le serveur devient null, jamais une opposition vide', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({ opposition: null })
    expect(await recontactService.opposition('ws-1', 'a@exemple.example')).toBeNull()
  })
})
