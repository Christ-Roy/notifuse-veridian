// Veridian : « Lire aussi les réponses dans cette boîte » (30/12/2026, fiche 112). Un Gmail relié par Google envoie sans être lu. La personne
// peut y ajouter la lecture avec un mot de passe d'application, sur le MÊME profil. Le serveur l'essaie une fois et n'enregistre rien s'il est
// refusé. Le mot de passe est en écriture seule : il quitte le formulaire dès la réponse et n'est jamais relu.
import { useState } from 'react'
import { Alert, Form, Input, Modal, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'

import { ApiError } from '../../services/api/client'
import { emailProfilesCreateService } from '../../services/api/veridian_email_profiles'
import { GMAIL_APP_PASSWORDS_URL, GMAIL_TWO_STEP_URL } from './veridian_gmail_links'

const { Link, Paragraph, Text } = Typography

interface Props {
  workspaceId: string
  // Le profil Gmail relié au Hub ; null = fermé.
  profile: { id: string; address: string } | null
  // Cette adresse est déjà lue dans l'espace : elle se rattache sans mot de passe.
  alreadyRead?: boolean
  onClose: () => void
  onDone: () => void
}

export function VeridianReadGmail({ workspaceId, profile, alreadyRead, onClose, onDone }: Props) {
  const { t } = useLingui()
  const [form] = Form.useForm<{ app_password?: string }>()
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const address = profile?.address ?? ''

  const close = () => {
    form.resetFields()
    setError(null)
    onClose()
  }

  const explain = (err: unknown): string => {
    const code = err instanceof ApiError ? (err.data as { code?: string } | null)?.code : undefined
    switch (code) {
      case 'refused':
        return t`Google refuses this app password. Check the 16 characters and that it belongs to ${address}. Nothing was changed.`
      case 'too_soon':
        return t`Wait ten seconds, then try again.`
      case 'unreachable':
        return t`Google did not answer. Nothing was changed: try again in a moment.`
      case 'forbidden':
        return t`Only the workspace owner or an admin can change profiles`
      default:
        return err instanceof Error ? err.message : t`The action failed`
    }
  }

  const submit = async (values: { app_password?: string }) => {
    if (!profile) return
    setSaving(true)
    setError(null)
    try {
      await emailProfilesCreateService.readGmail(workspaceId, profile.id, (values.app_password ?? '').replace(/\s/g, ''))
      form.resetFields()
      onDone()
    } catch (err) {
      setError(explain(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      open={!!profile}
      title={t`Read replies in this mailbox too`}
      okText={t`Read this mailbox`}
      cancelText={t`Cancel`}
      confirmLoading={saving}
      onOk={() => form.submit()}
      onCancel={close}
      destroyOnClose
      width={520}
    >
      <Paragraph>
        {t`Replies to your next emails will arrive both in ${address} and in Veridian, without duplicates.`}
      </Paragraph>
      <Form form={form} layout="vertical" onFinish={submit} requiredMark={false} autoComplete="off">
        {alreadyRead ? (
          <Paragraph type="secondary">{t`This workspace already reads this address: no password to type.`}</Paragraph>
        ) : (
          <>
            <Paragraph type="secondary">
              {t`An app password opens the whole mailbox. Veridian only keeps your contacts' replies and undelivered notices, never the rest of your mail.`}
            </Paragraph>
            <ol style={{ paddingLeft: 20, margin: '0 0 16px', listStyle: 'decimal' }}>
              <li>
                {t`Turn on 2-step verification on the Google account.`}{' '}
                <Link href={GMAIL_TWO_STEP_URL} target="_blank" rel="noopener noreferrer">
                  {t`Open 2-step verification`}
                </Link>
              </li>
              <li>
                {t`Create an app password named “Veridian”.`}{' '}
                <Link href={GMAIL_APP_PASSWORDS_URL} target="_blank" rel="noopener noreferrer">
                  {t`Open Google app passwords`}
                </Link>
              </li>
              <li>{t`Paste its 16 characters here. Your usual Gmail password does not work.`}</li>
            </ol>
            <Form.Item
              name="app_password"
              label={t`App password (16 characters)`}
              rules={[
                { required: true, message: t`Paste the app password` },
                {
                  validator: (_, value?: string) =>
                    !value || value.replace(/\s/g, '').length === 16
                      ? Promise.resolve()
                      : Promise.reject(new Error(t`The app password has exactly 16 characters`))
                }
              ]}
            >
              <Input.Password autoComplete="new-password" placeholder="abcd efgh ijkl mnop" />
            </Form.Item>
          </>
        )}
        <Text type="secondary">{t`Sending does not change. You can stop this at any time from the profile.`}</Text>
      </Form>
      {error && <Alert type="error" showIcon message={error} style={{ marginTop: 12 }} />}
    </Modal>
  )
}
