import { describe, it, expect } from 'vitest'
import { emailNodeTitle, MIN_SAMPLE_FOR_RATE, replyRatePercent, stageForNode, readableSubject, delayLabel, formatCount } from './veridian_flow_labels'
import type { ProspectionSequence } from '../../services/api/veridian_prospection'

const sequence = {
  automation_id: 'a1',
  name: 'prospection5mails',
  status: 'live',
  list_id: 'l1',
  enrolled: 1797,
  stages: [
    { stage: 1, label: 'J0', node_ids: ['j0a', 'j0b'], template_ids: ['tplA'] },
    { stage: 2, label: 'J+5', node_ids: ['j5'], template_ids: ['tplB'] }
  ]
} as unknown as ProspectionSequence

describe('libellés du flux d automation', () => {
  it('titre d un nœud email : « J+5 · Relance 1 »', () => {
    expect(emailNodeTitle('J+5', 'Relance 1', 'Email')).toBe('J+5 · Relance 1')
  })

  it('sans étape connue : seul le nom du modèle', () => {
    expect(emailNodeTitle(undefined, 'Relance 1', 'Email')).toBe('Relance 1')
  })

  it('sans modèle ou nom vide : repli sur le libellé générique', () => {
    expect(emailNodeTitle('J+5', undefined, 'Email')).toBe('J+5 · Email')
    expect(emailNodeTitle('J+5', '   ', 'Email')).toBe('J+5 · Email')
  })

  it('retrouve l étape d un nœud par ses node_ids (A/B compris)', () => {
    expect(stageForNode(sequence, 'j0b')?.label).toBe('J0')
    expect(stageForNode(sequence, 'j5')?.label).toBe('J+5')
    expect(stageForNode(sequence, 'inconnu')).toBeUndefined()
    expect(stageForNode(undefined, 'j5')).toBeUndefined()
  })

  it('taux de réponse : pourcentage, null sans envoi', () => {
    expect(replyRatePercent(20, 74)).toBeCloseTo(27.03, 2)
    expect(replyRatePercent(0, 0)).toBeNull()
  })

  it('seuil d effectif pour désigner un meilleur modèle : 100 envois', () => {
    expect(MIN_SAMPLE_FOR_RATE).toBe(100)
  })
})

// 29/11/2026 : capture prod du tiroir des statistiques (animalsd) : Liquid brut dans l'objet, « 3 days », « 3,4601,324 ».
describe('libellés lisibles du flux', () => {
  it('objet sans balises Liquid de logique, variables gardées', () => {
    expect(readableSubject('{% assign n=contact.custom_string_1 | default: "" %}Bonjour {{ n }}')).toBe('Bonjour {{ n }}')
    expect(readableSubject('{%- if x -%}{%- endif -%}')).toBeUndefined()
    expect(readableSubject(undefined)).toBeUndefined()
    expect(readableSubject('Votre site en une semaine')).toBe('Votre site en une semaine')
  })

  it('durée dans la langue de l\'interface', () => {
    // Intl sépare le nombre de l'unité par une espace insécable : on compare espaces normalisées.
    const norm = (v: string | undefined) => v?.replace(/\s/g, ' ')
    expect(norm(delayLabel(3, 'days', 'fr'))).toBe('3 jours')
    expect(norm(delayLabel(1, 'day', 'fr'))).toBe('1 jour')
    expect(norm(delayLabel(2, 'hours', 'en'))).toBe('2 hours')
    expect(delayLabel(0, 'days', 'fr')).toBeUndefined()
    expect(delayLabel(4, 'fortnights', 'fr')).toBe('4 fortnights')
  })

  it('compteurs séparés à la française', () => {
    expect(formatCount(3460, 'fr').replace(/\s/g, ' ')).toBe('3 460')
    expect(formatCount(1324, 'en')).toBe('1,324')
    expect(formatCount('-', 'fr')).toBe('-')
  })
})
