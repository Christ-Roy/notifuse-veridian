import { describe, expect, it } from 'vitest'
import { DEFAULT_VUE, NATURE_KINDS, REFUS_LABEL, interestListParams, normalizeInboxSearch, vueListParams } from './veridian_mail_rules'

// Fiche 105 (02/12) : trois vues par défaut (Chauds, Réponses, Tout), tri par date par défaut (03/12), refus poli écarté de « Réponses ».
describe('vues de la boîte', () => {
  it('la vue par défaut est Réponses, et Réponses écarte les refus polis', () => {
    expect(DEFAULT_VUE).toBe('reponses')
    const r = vueListParams('reponses', undefined, false)
    expect(r.kind).toEqual(NATURE_KINDS.reponses)
    expect(r.excludeRefus).toBe(true)
    expect(r.chauds).toBe(false)
  })

  it('Réponses avec Refus affiche aussi les refus polis', () => {
    expect(vueListParams('reponses', undefined, true).excludeRefus).toBe(false)
  })

  it('Chauds ne retient que les réponses chaudes, sans exclure de refus', () => {
    const r = vueListParams('chauds', undefined, false)
    expect(r.chauds).toBe(true)
    expect(r.kind).toBeUndefined()
    expect(r.excludeRefus).toBe(false)
  })

  it('Tout : tous les mails du périmètre, sans exclusion', () => {
    const r = vueListParams('tout', undefined, false)
    expect(r.kind).toBeUndefined()
    expect(r.chauds).toBe(false)
    expect(r.excludeRefus).toBe(false)
  })

  it('une nature choisie dans Plus de filtres remplace celle de la vue', () => {
    expect(vueListParams('reponses', 'rebonds', false).kind).toEqual(NATURE_KINDS.rebonds)
  })

  it('le tri par date (le plus récent en haut) est le défaut, « intérêt » seulement sur demande', () => {
    expect(interestListParams({ tri: undefined }).sort).toBeUndefined()
    expect(interestListParams({ tri: 'date' }).sort).toBeUndefined()
    expect(interestListParams({ tri: 'interet' })).toMatchObject({ sort: 'interest' })
  })

  it('l\'exclusion envoie pas_interesse à l\'API', () => {
    expect(interestListParams({ excludeRefus: true }).exclude_label).toBe(REFUS_LABEL)
    expect(interestListParams({ excludeRefus: false }).exclude_label).toBeUndefined()
  })

  it('l\'URL garde la vue, le refus et le tri ; une valeur inconnue disparaît', () => {
    expect(normalizeInboxSearch({ vue: 'tout', refus: 'oui', tri: 'date' })).toMatchObject({ vue: 'tout', refus: true, tri: 'date' })
    expect(normalizeInboxSearch({ vue: 'n-importe-quoi', tri: 'zzz' })).toMatchObject({ vue: undefined, tri: undefined })
  })
})
