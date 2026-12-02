import { describe, expect, it } from 'vitest'

import { DEFAULT_PERIMETRE, NATURE_KINDS, normalizeInboxSearch, scopeParam } from './veridian_mail_rules'

// Périmètre de la boîte (fiche 105) : la réception montre les entrants de prospect, le reste reste lisible à part.
describe('périmètre de la boîte', () => {
  it('le défaut est « prospects », traduit en scope prospect', () => {
    expect(DEFAULT_PERIMETRE).toBe('prospects')
    expect(scopeParam(DEFAULT_PERIMETRE)).toBe('prospect')
  })

  it('chaque choix correspond au scope de l’API', () => {
    expect(scopeParam('hors')).toBe('hors_prospection')
    expect(scopeParam('tous')).toBe('all')
  })

  it('lit le paramètre d’URL, une valeur inconnue disparaît sans erreur', () => {
    expect(normalizeInboxSearch({ perimetre: 'hors' }).perimetre).toBe('hors')
    expect(normalizeInboxSearch({ perimetre: 'n-importe-quoi' }).perimetre).toBeUndefined()
    expect(normalizeInboxSearch({}).perimetre).toBeUndefined()
  })

  it('une réponse de prospect classée « other » reste dans la liste des réponses', () => {
    expect(NATURE_KINDS.reponses).toContain('reply_human')
    expect(NATURE_KINDS.reponses).toContain('other')
    expect(NATURE_KINDS.reponses).not.toContain('reply_auto')
  })
})
