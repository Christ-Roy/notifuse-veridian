import { describe, expect, it } from 'vitest'
import { AUTO_LABEL, DEFAULT_VUE, NATURE_KINDS, REFUS_LABEL, interestListParams, normalizeInboxSearch, vueListParams } from './veridian_mail_rules'

// Fiche 105 (02/12) : trois vues par défaut (Chauds, Réponses, Tout), tri par date par défaut (03/12), refus poli écarté de « Réponses ».
describe('vues de la boîte', () => {
  it('la vue par défaut est Réponses, et Réponses écarte les refus polis', () => {
    expect(DEFAULT_VUE).toBe('reponses')
    const r = vueListParams('reponses', undefined, false)
    expect(r.kind).toEqual(NATURE_KINDS.reponses)
    expect(r.excludeLabels).toEqual([REFUS_LABEL, AUTO_LABEL])
    expect(r.chauds).toBe(false)
  })

  it('Réponses avec Refus affiche aussi les refus polis', () => {
    expect(vueListParams('reponses', undefined, true).excludeLabels).toEqual([AUTO_LABEL])
    expect(vueListParams('reponses', undefined, false, true).excludeLabels).toEqual([REFUS_LABEL])
    expect(vueListParams('reponses', undefined, true, true).excludeLabels).toEqual([])
  })

  it('Chauds ne retient que les réponses chaudes, sans exclure de refus', () => {
    const r = vueListParams('chauds', undefined, false)
    expect(r.chauds).toBe(true)
    expect(r.kind).toBeUndefined()
    expect(r.excludeLabels).toEqual([])
  })

  it('Tout : tous les mails du périmètre, sans exclusion', () => {
    const r = vueListParams('tout', undefined, false)
    expect(r.kind).toBeUndefined()
    expect(r.chauds).toBe(false)
    expect(r.excludeLabels).toEqual([])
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
    expect(interestListParams({ excludeLabels: [REFUS_LABEL, AUTO_LABEL] }).exclude_label).toBe('pas_interesse,auto_reponse')
    expect(interestListParams({ excludeLabels: [] }).exclude_label).toBeUndefined()
  })

  it('un seuil d\'intérêt part en interest_min ; 0 ou absent = tous', () => {
    expect(interestListParams({ min: 50 }).interest_min).toBe(50)
    expect(interestListParams({ min: 0 }).interest_min).toBeUndefined()
    expect(interestListParams({}).interest_min).toBeUndefined()
  })

  it('l\'URL ne garde qu\'un seuil proposé (25, 50, 75) et le choix « auto »', () => {
    expect(normalizeInboxSearch({ min: '50', auto: 'oui' })).toMatchObject({ min: 50, auto: true })
    expect(normalizeInboxSearch({ min: 50 })).toMatchObject({ min: 50 })
    expect(normalizeInboxSearch({ min: '42', auto: 'non' })).toMatchObject({ min: undefined, auto: undefined })
  })

  it('l\'URL garde la vue, le refus et le tri ; une valeur inconnue disparaît', () => {
    expect(normalizeInboxSearch({ vue: 'tout', refus: 'oui', tri: 'date' })).toMatchObject({ vue: 'tout', refus: true, tri: 'date' })
    expect(normalizeInboxSearch({ vue: 'n-importe-quoi', tri: 'zzz' })).toMatchObject({ vue: undefined, tri: undefined })
  })
})
