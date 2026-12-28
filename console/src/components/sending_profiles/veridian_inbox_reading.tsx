import { Alert, Button, Popconfirm, Space, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { i18n } from '@lingui/core'

import type { InboxReading } from '../../services/api/veridian_email_profiles'

const { Text } = Typography

// Une boîte qui ne se lit plus se tait : ses réponses manquent et personne ne le voit (un client, du 14/11 au 28/12/2026, fiche 123).
// Ici elle le dit, avec le geste à faire. Le serveur décide de l'état ; ce fichier ne fait que le dire.

export const isUnread = (reading?: InboxReading | null) => reading?.state === 'refused' || reading?.state === 'failing'

// Le mot de passe d'envoi peut servir : même compte, mot de passe différent, et la boîte est refusée.
export const canUseSendingPassword = (reading?: InboxReading | null) =>
  reading?.state === 'refused' && !!reading.sending_profile_id && reading.password_differs

function formatDay(iso: string): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  return new Intl.DateTimeFormat(i18n.locale || 'en', { day: 'numeric', month: 'long', year: 'numeric' }).format(date)
}

export function useUnreadTitle() {
  const { t } = useLingui()
  return (address: string, reading: InboxReading) => {
    const since = reading.last_ok_at ? formatDay(reading.last_ok_at) : ''
    return since ? t`${address} has not been read since ${since}` : t`${address} has never been read`
  }
}

interface Props {
  address: string
  reading?: InboxReading | null
  isOwner: boolean
  busy?: boolean
  onUseSendingPassword?: () => void
  onEdit?: () => void
}

export function VeridianInboxReading({ address, reading, isOwner, busy, onUseSendingPassword, onEdit }: Props) {
  const { t } = useLingui()
  const title = useUnreadTitle()
  if (!reading) return null
  if (reading.state === 'checking') {
    return <Alert type="info" showIcon style={{ marginTop: 8 }} data-testid="inbox-reading" message={t`Settings saved. The inbox will be read again within a few minutes.`} />
  }
  if (reading.state === 'ok' && reading.repaired_at) {
    const since = formatDay(reading.repaired_at)
    return (
      <div data-testid="inbox-reading">
        <Text type="secondary">{t`Read with the sending password since ${since}: the server refused the previous reading password.`}</Text>
      </div>
    )
  }
  if (!isUnread(reading)) {
    // Deux mots de passe valides sur un même compte marchent : on le signale, sans alarmer.
    return reading.password_differs ? (
      <div data-testid="inbox-reading">
        <Text type="secondary">{t`Sending and reading use two different passwords for this account. If you revoke one, update it here too.`}</Text>
      </div>
    ) : null
  }
  const repair = canUseSendingPassword(reading) && onUseSendingPassword
  return (
    <Alert
      type="error"
      showIcon
      style={{ marginTop: 8 }}
      data-testid="inbox-reading"
      message={title(address, reading)}
      description={
        <>
          <div>{t`Replies and bounces are no longer seen: someone who answered you may still receive a follow-up.`}</div>
          <div>
            {reading.state === 'refused'
              ? canUseSendingPassword(reading)
                ? t`The mail server refuses the reading password. Sending uses another password for the same account.`
                : t`The mail server refuses the reading password. Enter a new one.`
              : t`The mail server does not answer. Check its name and port.`}
          </div>
          {isOwner && (
            <Space wrap style={{ marginTop: 8 }}>
              {repair && (
                <Popconfirm
                  title={t`Read this inbox with the sending password?`}
                  description={t`It is tried once and saved only if the server accepts it. Sending does not change.`}
                  okText={t`Use it`}
                  cancelText={t`Cancel`}
                  onConfirm={onUseSendingPassword}
                >
                  <Button size="small" type="primary" loading={busy}>
                    {t`Use the sending password`}
                  </Button>
                </Popconfirm>
              )}
              {onEdit && (
                <Button size="small" disabled={busy} onClick={onEdit}>
                  {t`Edit this inbox`}
                </Button>
              )}
            </Space>
          )}
        </>
      }
    />
  )
}
