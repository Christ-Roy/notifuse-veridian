import { describe, it, expect } from 'vitest'

import { DRAFT_PRESETS, draftExcerpt, isAiDraft, normalizeCases } from './veridian_draft_rules'

describe('normalizeCases : « toutes » exclut les autres cas', () => {
  it('cocher « toutes » efface les autres cas', () => {
    expect(normalizeCases(['info', 'devis'], ['info', 'devis', 'toutes'])).toEqual(['toutes'])
  })

  it('cocher un cas précis retire « toutes »', () => {
    expect(normalizeCases(['toutes'], ['toutes', 'devis'])).toEqual(['devis'])
  })

  it('sans « toutes », les cas s’ajoutent et se retirent normalement', () => {
    expect(normalizeCases([], ['devis', 'info'])).toEqual(['devis', 'info'])
    expect(normalizeCases(['rendez-vous'], [])).toEqual([])
  })
})

describe('modèles recommandés', () => {
  it('trois modèles, tous avec le tiret cadratin interdit par défaut', () => {
    expect(Object.keys(DRAFT_PRESETS).sort()).toEqual(['agence', 'grossiste', 'neutre'])
    for (const preset of Object.values(DRAFT_PRESETS)) expect(preset.tiret_cadratin_interdit).toBe(true)
  })

  it('aucun texte de modèle ne contient de tiret cadratin (la règle vaut pour nos propres consignes)', () => {
    const texts = Object.values(DRAFT_PRESETS).flatMap((p) => [p.offre, p.signature, p.consignes, ...p.phrases_interdites])
    for (const text of texts) expect(text).not.toContain('—')
  })

  it('le modèle neutre ne prépare que sur « toutes »', () => {
    expect(DRAFT_PRESETS.neutre.cas).toEqual(['toutes'])
  })
})

describe('origine et extrait', () => {
  it('seul origin = ia est une préparation IA', () => {
    expect(isAiDraft({ origin: 'ia' })).toBe(true)
    expect(isAiDraft({ origin: 'humain' })).toBe(false)
  })

  it('extrait : première ligne non vide, coupée sans dépasser le maximum', () => {
    expect(draftExcerpt('\n  \nBonjour,\nla suite')).toBe('Bonjour,')
    expect(draftExcerpt('a'.repeat(50), 10)).toHaveLength(10)
  })
})
