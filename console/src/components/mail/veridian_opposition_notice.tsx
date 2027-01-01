// Opposition « ne m'écrivez plus » (fiche 131). Un seul composant, deux formes :
//  - « fil » : le fil d'une personne et sa fiche contact, avec la levée pour un administrateur ;
//  - « redaction » : au-dessus de la rédaction. Le mail reste possible, à la main, sans blocage.
// Un statut qui ne se lit pas est dit, jamais pris pour « aucune opposition ».

import React from 'react'
import { Alert, App, Button, Popconfirm } from 'antd'
import { useLingui } from '@lingui/react/macro'

import { recontactRefus } from '../../services/api/veridian_recontact'
import { estOpposee, jourMois } from './veridian_recontact_rules'
import { useEstAdministrateur, useOpposition, useRecontactActions } from './veridian_recontact_queries'
import { useRecontactLabels } from './veridian_recontact_labels'

interface Props {
  workspaceId: string
  email: string | undefined
  variant: 'fil' | 'redaction'
  timezone?: string
}

export const VeridianOppositionNotice: React.FC<Props> = ({ workspaceId, email, variant, timezone }) => {
  const { t } = useLingui()
  const { message } = App.useApp()
  const { refus } = useRecontactLabels()
  const q = useOpposition(workspaceId, email)
  const admin = useEstAdministrateur(workspaceId)
  const { annuler } = useRecontactActions(workspaceId)

  if (!email) return null
  if (q.isError) {
    return (
      <Alert
        type="warning"
        showIcon
        data-testid="opposition-error"
        message={t`The opt-out status could not be read. Check it before you write.`}
        action={
          <Button size="small" onClick={() => void q.refetch()} aria-label={t`Retry the opt-out status`}>
            {t`Retry`}
          </Button>
        }
      />
    )
  }
  if (!estOpposee(q.data)) return null
  const opp = q.data as NonNullable<typeof q.data>
  const date = jourMois(opp.opposed_at, timezone)

  const lever = async () => {
    try {
      await annuler.mutateAsync({ email })
      message.success(t`The opposition is lifted. No mail was sent.`)
    } catch (err) {
      message.error(refus(recontactRefus(err)))
    }
  }

  const texte =
    variant === 'fil' ? (
      <>{t`A asked not to be contacted anymore, on ${date}.`}</>
    ) : (
      <>{t`This person asked not to be contacted anymore, on ${date}. You can still write to them: the mail is sent by hand and is not blocked.`}</>
    )

  return (
    <Alert
      type="warning"
      showIcon
      data-testid={variant === 'fil' ? 'opposition-fil' : 'opposition-redaction'}
      message={texte}
      action={
        variant === 'fil' && admin ? (
          <Popconfirm
            title={t`Lift this opposition? No mail is sent: the person can be contacted again.`}
            okText={t`Lift the opposition`}
            cancelText={t`Cancel`}
            okButtonProps={{ danger: true, loading: annuler.isPending }}
            onConfirm={() => void lever()}
          >
            <Button size="small" danger>
              {t`Lift the opposition`}
            </Button>
          </Popconfirm>
        ) : undefined
      }
    />
  )
}
