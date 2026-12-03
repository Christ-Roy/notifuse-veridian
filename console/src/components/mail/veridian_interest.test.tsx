import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'

import { VeridianInterestBadge } from './veridian_interest_badge'
import { HOT_LABELS, interestListParams, normalizeInboxSearch } from './veridian_mail_rules'
import { renderMail } from './veridian_mail_test_utils'

// Intérêt des réponses (fiche 104) : pastille, filtres d'URL, paramètres de liste.

const reply = { kind: 'reply_human' as const, direction: 'in' as const }

describe('pastille d intérêt', () => {
  it('affiche le label en clair et le score arrondi', () => {
    renderMail(<VeridianInterestBadge item={{ ...reply, interest_label: 'devis', interest_score: 84.6 }} />)
    const badge = screen.getByTestId('interest-badge')
    expect(badge).toHaveTextContent('Quote · 85')
    expect(badge).toHaveAttribute('data-label', 'devis')
  })

  it('une auto-réponse est grise, sans score', () => {
    renderMail(<VeridianInterestBadge item={{ kind: 'reply_auto', direction: 'in', interest_label: 'auto_reponse', interest_score: undefined }} />)
    const badge = screen.getByTestId('interest-badge')
    expect(badge).toHaveTextContent('Auto-reply')
    expect(badge).not.toHaveTextContent('·')
  })

  it('une réponse pas encore classée le dit, un refus du service le dit avec son motif', () => {
    const { unmount } = renderMail(<VeridianInterestBadge item={{ ...reply }} />)
    expect(screen.getByTestId('interest-badge')).toHaveTextContent('Classifying')
    unmount()
    renderMail(<VeridianInterestBadge item={{ ...reply, interest_model: 'refus:400' }} />)
    expect(screen.getByTestId('interest-badge')).toHaveTextContent('Not classified')
  })

  it('rien pour un mail envoyé', () => {
    renderMail(<VeridianInterestBadge item={{ kind: 'sent', direction: 'out', interest_label: 'achat', interest_score: 100 }} />)
    expect(screen.queryByTestId('interest-badge')).toBeNull()
  })
})

describe('filtres d URL et paramètres de liste', () => {
  it('lit tri=interet et chauds=oui, ignore le reste', () => {
    expect(normalizeInboxSearch({ tri: 'interet', chauds: 'oui' })).toMatchObject({ tri: 'interet', chauds: true })
    expect(normalizeInboxSearch({ tri: 'n-importe-quoi', chauds: 'non' })).toMatchObject({ tri: undefined, chauds: undefined })
    expect(normalizeInboxSearch({ chauds: true })).toMatchObject({ chauds: true })
  })

  it('traduit le tri et le filtre chaud en paramètres de mail.messages.list', () => {
    expect(interestListParams({ tri: 'interet', chauds: true })).toMatchObject({ sort: 'interest', label: 'achat,rdv,devis' })
    expect(interestListParams({})).toEqual({ sort: undefined, label: undefined, exclude_label: undefined, interest_min: undefined })
    expect([...HOT_LABELS]).toEqual(['achat', 'rdv', 'devis'])
  })
})
