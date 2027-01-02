// « Vous a écrit le … » (fiche 136) : les envois automatiques vers cette personne sont arrêtés, et un bouton les reprend. Une
// opposition a son propre avis, plus fort : celui-ci se tait alors. Une lecture en échec est dite, jamais prise pour « rien ».

import React from 'react'
import { Alert, App, Button, Popconfirm } from 'antd'
import { useLingui } from '@lingui/react/macro'

import { recontactRefus } from '../../services/api/veridian_recontact'
import { estOpposee, jourMois } from './veridian_recontact_rules'
import { useArret, useOpposition, useRecontactActions } from './veridian_recontact_queries'
import { useRecontactLabels } from './veridian_recontact_labels'

interface Props {
  workspaceId: string
  email: string
  timezone?: string
}

export const VeridianArretNotice: React.FC<Props> = ({ workspaceId, email, timezone }) => {
  const { t } = useLingui()
  const { message } = App.useApp()
  const { refus } = useRecontactLabels()
  const q = useArret(workspaceId, email)
  const opp = useOpposition(workspaceId, email)
  const { lever } = useRecontactActions(workspaceId)

  if (q.isError) {
    return (
      <Alert
        type="warning"
        showIcon
        data-testid="arret-error"
        message={t`Could not check whether automatic sending to this person is stopped.`}
        action={
          <Button size="small" aria-label={t`Retry the automatic sending check`} onClick={() => void q.refetch()}>
            {t`Retry`}
          </Button>
        }
      />
    )
  }
  if (!q.data || opp.isLoading || estOpposee(opp.data)) return null
  const date = jourMois(q.data, timezone)

  const reprendre = async () => {
    try {
      await lever.mutateAsync({ email })
      message.success(t`Automatic sending to this person can resume. No mail was sent.`)
    } catch (err) {
      message.error(refus(recontactRefus(err)))
    }
  }

  return (
    <Alert
      type="info"
      showIcon
      data-testid="arret-notice"
      message={t`This person wrote to you on ${date}. Automatic sending to them is stopped.`}
      action={
        <Popconfirm
          title={t`Resume automatic sending to this person? No mail is sent now.`}
          okText={t`Resume sending`}
          cancelText={t`Cancel`}
          okButtonProps={{ loading: lever.isPending }}
          onConfirm={() => void reprendre()}
        >
          <Button size="small">{t`Resume sending`}</Button>
        </Popconfirm>
      }
    />
  )
}
