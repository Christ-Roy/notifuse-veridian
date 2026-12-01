import { Alert, Button, Empty, Skeleton, Tag, theme, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'

import type { MailDraft } from '../../services/api/veridian_mail'
import { mailErrorKind } from '../../services/api/veridian_mail'
import { exactDate, MAIL_TIMEZONE, useMailLabels } from './veridian_mail_labels'
import { draftExcerpt, draftRecipient, isAiDraft } from './veridian_draft_rules'

const { Text } = Typography

interface Props {
  drafts: readonly MailDraft[]
  selectedId?: string
  loading?: boolean
  error?: unknown
  timezone?: string
  onSelect: (id: string) => void
  onRetry?: () => void
}

// Dossier « Brouillons » de la boîte : une ligne par brouillon, avec le destinataire, le sujet, le début du
// texte et, quand un brouillon vient de l'IA, le badge « Préparé par l'IA » (origin = ia).
export function VeridianDraftList({ drafts, selectedId, loading, error, timezone = MAIL_TIMEZONE, onSelect, onRetry }: Props) {
  const { t } = useLingui()
  const { token } = theme.useToken()
  const { errorText } = useMailLabels()

  if (loading) return <Skeleton active paragraph={{ rows: 4 }} style={{ padding: 16 }} />
  if (error) {
    const text = errorText(mailErrorKind(error))
    return (
      <Alert
        type="warning"
        showIcon
        style={{ margin: 12 }}
        message={text.title}
        action={
          onRetry && (
            <Button size="small" onClick={onRetry}>
              {t`Retry`}
            </Button>
          )
        }
      />
    )
  }
  if (drafts.length === 0) {
    return (
      <div style={{ padding: 32 }}>
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t`No draft waiting for a reply.`} />
      </div>
    )
  }

  return (
    <ul aria-label={t`Drafts`} data-testid="draft-list" style={{ listStyle: 'none', margin: 0, padding: 0 }}>
      {drafts.map((d) => {
        const selected = d.id === selectedId
        return (
          <li key={d.id}>
            <button
              type="button"
              data-testid="draft-item"
              aria-current={selected ? 'true' : undefined}
              onClick={() => onSelect(d.id)}
              style={{
                display: 'block',
                width: '100%',
                textAlign: 'left',
                padding: '10px 14px',
                border: 'none',
                borderBottom: `1px solid ${token.colorBorderSecondary}`,
                background: selected ? token.colorPrimaryBg : 'transparent',
                cursor: 'pointer',
                color: token.colorText,
                font: 'inherit'
              }}
            >
              <span style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'baseline' }}>
                <Text strong ellipsis style={{ minWidth: 0 }}>
                  {draftRecipient(d)}
                </Text>
                <Text type="secondary" style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
                  {exactDate(d.created_at, timezone)}
                </Text>
              </span>
              <span style={{ display: 'block', marginTop: 2 }}>
                <Text ellipsis style={{ display: 'block' }}>
                  {d.subject || t`(no subject)`}
                </Text>
              </span>
              <span style={{ display: 'block', marginTop: 2 }}>
                <Text type="secondary" ellipsis style={{ display: 'block', fontSize: 13 }}>
                  {draftExcerpt(d.body_text)}
                </Text>
              </span>
              {isAiDraft(d) && (
                <Tag color="purple" data-testid="draft-ai-badge" style={{ marginTop: 6 }}>
                  {t`Prepared by AI`}
                </Tag>
              )}
            </button>
          </li>
        )
      })}
    </ul>
  )
}
