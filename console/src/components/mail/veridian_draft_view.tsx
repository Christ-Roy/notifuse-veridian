import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, App, Button, Popconfirm, Skeleton, Space, Tag, theme, Typography } from 'antd'
import { ArrowLeftOutlined, DeleteOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'

import { mailErrorKind, mailService, type Mailbox, type MailDraft } from '../../services/api/veridian_mail'
import { VeridianMailReply } from './veridian_mail_reply'
import { mailKeys } from './veridian_mail_queries'
import { exactDate, MAIL_TIMEZONE, useMailLabels } from './veridian_mail_labels'
import { draftRecipient, isAiDraft } from './veridian_draft_rules'
import { draftKeys } from './veridian_draft_queries'

const { Title } = Typography

interface Props {
  workspaceId: string
  draft: MailDraft
  mailboxes: readonly Mailbox[]
  timezone?: string
  onBack?: () => void
  /** Le brouillon a été supprimé à la demande (pas après un envoi) : le parent désélectionne. */
  onDeleted: () => void
}

// Un brouillon ouvert : le texte tel qu'il a été préparé, puis le composeur de réponse prérempli et ouvert
// (« Relire et envoyer » : même confirmation que pour une réponse). Le brouillon ne disparaît qu'après un
// envoi réussi ; si la suppression échoue après l'envoi, on le dit, le mail est bien parti.
export function VeridianDraftView({ workspaceId, draft, mailboxes, timezone = MAIL_TIMEZONE, onBack, onDeleted }: Props) {
  const { t } = useLingui()
  const { token } = theme.useToken()
  const { message } = App.useApp()
  const queryClient = useQueryClient()
  const { errorText } = useMailLabels()
  const [sentAndRemoved, setSentAndRemoved] = useState(false)
  const [removeAfterSendFailed, setRemoveAfterSendFailed] = useState(false)
  const [deleting, setDeleting] = useState(false)

  const sourceId = draft.source_message_id
  const sourceQuery = useQuery({
    queryKey: mailKeys.message(workspaceId, sourceId ?? ''),
    queryFn: () => mailService.get(workspaceId, sourceId as string),
    enabled: !!sourceId,
    retry: false
  })
  const source = sourceQuery.data
  const gone = sentAndRemoved

  const refreshDrafts = () => void queryClient.invalidateQueries({ queryKey: draftKeys.list(workspaceId) })

  // Après un envoi réussi : le brouillon est retiré. Un échec ici n'annule pas l'envoi, on le signale.
  const onSent = async () => {
    try {
      await mailService.drafts.delete(workspaceId, draft.id)
      setSentAndRemoved(true)
    } catch {
      setRemoveAfterSendFailed(true)
    } finally {
      refreshDrafts()
    }
  }

  const remove = async () => {
    setDeleting(true)
    try {
      await mailService.drafts.delete(workspaceId, draft.id)
      refreshDrafts()
      onDeleted()
    } catch (err) {
      message.error(errorText(mailErrorKind(err)).title)
    } finally {
      setDeleting(false)
    }
  }

  const removeButton = (
    <Popconfirm
      title={t`Delete this draft?`}
      description={t`The draft is lost. Nothing is sent.`}
      okText={t`Delete the draft`}
      cancelText={t`Cancel`}
      okButtonProps={{ danger: true }}
      onConfirm={() => void remove()}
    >
      <Button danger icon={<DeleteOutlined />} loading={deleting} disabled={gone} data-testid="draft-delete">
        {t`Delete the draft`}
      </Button>
    </Popconfirm>
  )

  return (
    <section aria-label={t`Draft`} data-testid="draft-view" style={{ padding: 20 }}>
      {onBack && (
        <Button type="text" icon={<ArrowLeftOutlined />} onClick={onBack} style={{ marginBottom: 8, paddingLeft: 0 }}>
          {t`Back to the list`}
        </Button>
      )}
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', marginBottom: 8 }}>
        <Title level={4} style={{ margin: 0 }}>
          {draft.subject || t`(no subject)`}
        </Title>
        {isAiDraft(draft) && (
          <Tag color="purple" data-testid="draft-ai-badge">
            {t`Prepared by AI`}
          </Tag>
        )}
      </div>
      <div style={{ fontSize: 13, color: token.colorTextSecondary, marginBottom: 12 }}>
        <div>
          {t`To`} <strong data-testid="draft-to">{draftRecipient(draft)}</strong>
        </div>
        <div>{exactDate(draft.created_at, timezone)}</div>
      </div>

      {sentAndRemoved && (
        <Alert type="success" showIcon style={{ marginBottom: 12 }} message={t`The mail has been sent. The draft is removed.`} data-testid="draft-sent" />
      )}
      {removeAfterSendFailed && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 12 }}
          message={t`The mail has been sent, but the draft could not be removed. Delete it by hand.`}
          data-testid="draft-remove-failed"
        />
      )}

      <pre
        data-testid="draft-body"
        style={{
          whiteSpace: 'pre-wrap',
          wordBreak: 'break-word',
          fontFamily: 'inherit',
          fontSize: 14,
          margin: '0 0 16px',
          padding: 12,
          borderRadius: 8,
          background: token.colorFillQuaternary
        }}
      >
        {draft.body_text}
      </pre>

      {!sourceId && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          message={t`This draft is not attached to a received mail, so it cannot be sent as a reply. You can delete it.`}
        />
      )}
      {sourceId && sourceQuery.isLoading && <Skeleton active paragraph={{ rows: 4 }} />}
      {sourceId && sourceQuery.isError && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message={errorText(mailErrorKind(sourceQuery.error)).title}
          action={
            <Button size="small" onClick={() => void sourceQuery.refetch()}>
              {t`Retry`}
            </Button>
          }
        />
      )}
      {source && !gone && (
        <VeridianMailReply
          workspaceId={workspaceId}
          message={source}
          mailboxes={mailboxes}
          resetKey={draft.id}
          startOpen
          prefill={{ text: draft.body_text, subject: draft.subject, profile: draft.profile_id }}
          onSent={() => void onSent()}
        />
      )}

      <Space wrap style={{ marginTop: 16 }}>
        {removeButton}
      </Space>
    </section>
  )
}
