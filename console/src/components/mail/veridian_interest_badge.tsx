import React from 'react'
import { theme } from 'antd'
import { useLingui } from '@lingui/react/macro'

import type { MailSummary } from '../../services/api/veridian_mail'
import { HOT_LABELS } from './veridian_mail_rules'

type Item = Pick<MailSummary, 'kind' | 'direction' | 'interest_label' | 'interest_score' | 'interest_auto' | 'interest_model'>

// Pastille d'intérêt d'une réponse reçue (fiche 104) : label en clair et score 0 à 100. Une auto-réponse est grise et sans
// score ; une réponse pas encore classée le dit ; un refus du service le dit avec son motif. Rien pour un mail envoyé.
export const VeridianInterestBadge: React.FC<{ item: Item }> = ({ item }) => {
  const { t } = useLingui()
  const { token } = theme.useToken()
  if (item.direction !== 'in' || !['reply_human', 'reply_auto', 'other'].includes(item.kind)) return null

  const names: Record<string, string> = {
    achat: t`Order`,
    rdv: t`Meeting`,
    devis: t`Quote`,
    info: t`Information request`,
    redirection: t`Redirection`,
    plus_tard: t`Later`,
    neutre: t`Neutral`,
    pas_interesse: t`Not interested`,
    auto_reponse: t`Auto-reply`
  }

  const base: React.CSSProperties = {
    display: 'inline-block',
    padding: '1px 8px',
    borderRadius: 999,
    fontSize: 12,
    fontWeight: 600,
    lineHeight: '18px',
    whiteSpace: 'nowrap',
    border: `1px solid ${token.colorBorder}`
  }

  const label = item.interest_label
  if (!label) {
    const refused = (item.interest_model ?? '').startsWith('refus:')
    return (
      <span data-testid="interest-badge" style={{ ...base, color: token.colorTextSecondary }} title={refused ? t`Refused by the classifier` : undefined}>
        {refused ? t`Not classified` : t`Classifying…`}
      </span>
    )
  }
  if (label === 'auto_reponse' || item.interest_auto) {
    return (
      <span data-testid="interest-badge" style={{ ...base, color: token.colorTextSecondary }}>
        {names.auto_reponse}
      </span>
    )
  }
  const hot = (HOT_LABELS as readonly string[]).includes(label)
  const color = hot ? token.colorPrimary : label === 'pas_interesse' ? token.colorError : token.colorTextSecondary
  const score = item.interest_score == null ? '' : ` · ${Math.round(item.interest_score)}`
  return (
    <span
      data-testid="interest-badge"
      data-label={label}
      aria-label={`${names[label] ?? label}${score ? `, ${t`interest score`}${score.replace(' · ', ' ')}` : ''}`}
      style={{ ...base, color, borderColor: color }}
    >
      {(names[label] ?? label) + score}
    </span>
  )
}
