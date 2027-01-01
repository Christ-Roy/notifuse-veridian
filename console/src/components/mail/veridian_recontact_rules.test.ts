import { describe, it, expect } from 'vitest'

import type { Opposition, RecontactItem, RecontactListe } from '../../services/api/veridian_recontact'
import {
  dateChangee,
  dateComplete,
  dateInitiale,
  estJour,
  estOpposee,
  jourMois,
  jourVersIso,
  listeTronquee,
  peutRemettre,
  trouverPersonne
} from './veridian_recontact_rules'

const personne = (over: Partial<RecontactItem> = {}): RecontactItem => ({
  email: 'claire.martin@clinique.example',
  reponse_le: '2027-01-04T09:00:00Z',
  date_posee: null,
  interet: 'rappel',
  ...over
})

describe('estJour : jour réel au format AAAA-MM-JJ', () => {
  it('accepte un jour du calendrier', () => {
    expect(estJour('2027-01-15')).toBe(true)
    expect(estJour('2028-02-29')).toBe(true)
  })
  it('refuse un jour inexistant, un autre format, et le vide', () => {
    expect(estJour('2027-02-31')).toBe(false)
    expect(estJour('2027-13-01')).toBe(false)
    expect(estJour('15/01/2027')).toBe(false)
    expect(estJour('')).toBe(false)
    expect(estJour(undefined)).toBe(false)
  })
})

describe('dateInitiale : la suggestion de la réponse préremplit le choix', () => {
  it('reprend la suggestion quand elle est un jour valide', () => {
    expect(dateInitiale('2027-01-15')).toBe('2027-01-15')
  })
  it('ne préremplit rien si la suggestion est absente ou illisible', () => {
    expect(dateInitiale(undefined)).toBeUndefined()
    expect(dateInitiale('bientôt')).toBeUndefined()
  })
})

describe('dateChangee : une date identique ne se repose pas', () => {
  it('faux quand le choix égale la date déjà posée', () => {
    expect(dateChangee('2027-01-15', '2027-01-15')).toBe(false)
  })
  it('vrai pour une date nouvelle, ou pour un choix sans date posée', () => {
    expect(dateChangee('2027-01-15', '2027-01-20')).toBe(true)
    expect(dateChangee(null, '2027-01-20')).toBe(true)
  })
  it('faux sans choix', () => {
    expect(dateChangee(null, undefined)).toBe(false)
  })
})

describe('affichage des dates dans le fuseau de l’espace', () => {
  it('une réponse reçue à 23 h 30 UTC tombe le lendemain à Paris (JJ/MM)', () => {
    expect(jourMois('2027-01-05T23:30:00Z', 'Europe/Paris')).toBe('06/01')
  })
  it('l’avertissement d’opposition donne le JJ/MM de la date', () => {
    expect(jourMois('2027-01-05T10:00:00Z', 'Europe/Paris')).toBe('05/01')
  })
  it('une date illisible donne une chaîne vide, jamais « Invalid Date »', () => {
    expect(dateComplete('pas une date')).toBe('')
    expect(jourMois(undefined)).toBe('')
  })
  it('dateComplete donne JJ/MM/AAAA', () => {
    expect(dateComplete('2027-01-15', 'Europe/Paris')).toBe('15/01/2027')
  })
})

describe('jourVersIso : jour calendaire local', () => {
  it('rend AAAA-MM-JJ avec zéros de tête', () => {
    expect(jourVersIso(new Date(2027, 0, 5, 12))).toBe('2027-01-05')
  })
})

describe('peutRemettre : jamais pour une personne opposée, jamais sans droit', () => {
  it('vrai pour une personne non opposée avec le droit d’automations', () => {
    expect(peutRemettre(false, true)).toBe(true)
  })
  it('faux pour une personne opposée, même avec le droit', () => {
    expect(peutRemettre(true, true)).toBe(false)
  })
  it('faux sans le droit d’automations', () => {
    expect(peutRemettre(false, false)).toBe(false)
  })
})

describe('trouverPersonne et listeTronquee', () => {
  const liste: RecontactListe = {
    jour: '2027-01-06',
    dues: [personne({ email: 'a@exemple.example', date_posee: '2027-01-05' })],
    sans_date: [personne({ email: 'b@exemple.example' })],
    compte: { dues: 1, sans_date: 1 }
  }
  it('retrouve une personne sans tenir compte de la casse, dans les deux groupes', () => {
    expect(trouverPersonne(liste, 'A@Exemple.example')?.date_posee).toBe('2027-01-05')
    expect(trouverPersonne(liste, 'b@exemple.example')?.email).toBe('b@exemple.example')
  })
  it('ne trouve rien hors de la liste, ni sans liste', () => {
    expect(trouverPersonne(liste, 'inconnue@exemple.example')).toBeUndefined()
    expect(trouverPersonne(undefined, 'a@exemple.example')).toBeUndefined()
  })
  it('signale une liste tronquée seulement quand il en existe davantage', () => {
    expect(listeTronquee(200, 201)).toBe(true)
    expect(listeTronquee(2, 2)).toBe(false)
  })
})

describe('estOpposee : seule une opposition active compte', () => {
  const base: Opposition = { email: 'a@exemple.example', active: true, opposed_at: '2027-01-05T10:00:00Z', motif: 'stop' }
  it('vrai pour une opposition active', () => {
    expect(estOpposee(base)).toBe(true)
  })
  it('faux quand elle a été levée, ou absente', () => {
    expect(estOpposee({ ...base, active: false })).toBe(false)
    expect(estOpposee(null)).toBe(false)
    expect(estOpposee(undefined)).toBe(false)
  })
})
