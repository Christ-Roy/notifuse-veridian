import { describe, expect, it } from 'vitest'
import {
  accueilFerme,
  boiteReliee,
  cleAccueilFerme,
  marquerAccueilFerme
} from './veridian_sending_setup_rules'

describe('Reliez la boîte qui enverra vos mails : règle de la boîte reliée', () => {
  it('aucune intégration : pas de boîte', () => {
    expect(boiteReliee([])).toBe(false)
    expect(boiteReliee(undefined)).toBe(false)
    expect(boiteReliee(null)).toBe(false)
  })

  it('une intégration d envoi réglée suffit, même sans pointeur de rotation (Gmail par le Hub)', () => {
    expect(boiteReliee([{ type: 'email', email_provider: { kind: 'smtp' } }])).toBe(true)
  })

  it('une intégration email sans fournisseur réglé ne compte pas', () => {
    expect(boiteReliee([{ type: 'email', email_provider: { kind: '' } }])).toBe(false)
    expect(boiteReliee([{ type: 'email' }])).toBe(false)
  })

  it('une boîte en pause n envoie rien : elle ne compte pas', () => {
    expect(boiteReliee([{ type: 'email', email_provider: { kind: 'smtp', veridian_paused: true } }])).toBe(false)
  })

  it("l'IMAP de retour n'est pas une boîte d'envoi", () => {
    expect(boiteReliee([{ type: 'imap' }])).toBe(false)
  })

  it('une boîte en pause et une boîte active : active, donc reliée', () => {
    expect(
      boiteReliee([
        { type: 'email', email_provider: { kind: 'smtp', veridian_paused: true } },
        { type: 'email', email_provider: { kind: 'gmail' } }
      ])
    ).toBe(true)
  })
})

describe("Reliez la boîte : l'accueil ne s'ouvre qu'une fois par espace", () => {
  const memoire = () => {
    const m = new Map<string, string>()
    return {
      getItem: (k: string) => (m.has(k) ? m.get(k)! : null),
      setItem: (k: string, v: string) => void m.set(k, v)
    }
  }

  it('clé propre à chaque espace', () => {
    expect(cleAccueilFerme('ws-1')).not.toBe(cleAccueilFerme('ws-2'))
  })

  it('non fermé par défaut, fermé après « Plus tard », par espace seulement', () => {
    const s = memoire()
    expect(accueilFerme('ws-1', s)).toBe(false)
    marquerAccueilFerme('ws-1', s)
    expect(accueilFerme('ws-1', s)).toBe(true)
    expect(accueilFerme('ws-2', s)).toBe(false)
  })

  it('un stockage qui lève une erreur ne casse rien : accueil affiché', () => {
    const casse = {
      getItem: () => {
        throw new Error('denied')
      },
      setItem: () => {
        throw new Error('denied')
      }
    }
    expect(accueilFerme('ws-1', casse)).toBe(false)
    expect(() => marquerAccueilFerme('ws-1', casse)).not.toThrow()
  })
})
