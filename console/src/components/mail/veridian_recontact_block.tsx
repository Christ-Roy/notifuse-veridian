// Bloc « Recontacter » sous une réponse humaine (fiche 132). Rien ne se pose tout seul : la date se choisit,
// puis se valide. La suggestion de la réponse sert de proposition. Aucun envoi sans un choix de séquence.

import React, { useEffect, useState } from 'react'
import { Alert, App, Button, DatePicker, Skeleton, Space, Typography } from 'antd'
import dayjs from 'dayjs'
import { useLingui } from '@lingui/react/macro'

import { recontactRefus } from '../../services/api/veridian_recontact'
import { dateChangee, dateComplete, dateInitiale, estJour, estOpposee, peutRemettre } from './veridian_recontact_rules'
import { useOpposition, useRecontactActions, useRecontactPersonne } from './veridian_recontact_queries'
import { useRecontactLabels } from './veridian_recontact_labels'
import { VeridianRemettre } from './veridian_remettre'

const { Text } = Typography

export interface RecontactBlockProps {
  workspaceId: string
  email: string
  timezone?: string
  /** Droit d'écrire sur les messages (message_history:write) : poser ou retirer une date. */
  droitEcrire: boolean
  /** Droit d'écrire sur les automations (automations:write) : remettre dans une séquence. */
  droitAutomations: boolean
}

export const VeridianRecontactBlock: React.FC<RecontactBlockProps> = ({ workspaceId, email, timezone = 'Europe/Paris', droitEcrire, droitAutomations }) => {
  const { t } = useLingui()
  const { message } = App.useApp()
  const { refus } = useRecontactLabels()
  const opp = useOpposition(workspaceId, email, droitEcrire)
  const etat = useRecontactPersonne(workspaceId, email, droitEcrire)
  const { poser, retirer } = useRecontactActions(workspaceId)
  const personne = etat.data
  const posee = personne?.date_posee ?? null
  const opposee = estOpposee(opp.data)

  const [choisie, setChoisie] = useState<string | undefined>(undefined)
  const [touchee, setTouchee] = useState(false)
  const [erreur, setErreur] = useState<string>()

  // Une date déjà posée passe avant la suggestion : sinon l'écran rendrait la date de la machine à la place du choix de la personne.
  useEffect(() => {
    if (!touchee) setChoisie(posee ?? dateInitiale(personne?.suggestion))
  }, [personne?.suggestion, posee, touchee])

  if (!droitEcrire) return null
  if (opp.isLoading || etat.isLoading) return <Skeleton active paragraph={{ rows: 2 }} />
  if (opp.isError || etat.isError) {
    return (
      <Alert
        type="warning"
        showIcon
        message={opp.isError ? t`The opt-out status could not be read. Check it before you write.` : t`The recontact date cannot be read right now.`}
        action={
          <Button size="small" onClick={() => void (opp.isError ? opp.refetch() : etat.refetch())}>
            {t`Retry`}
          </Button>
        }
      />
    )
  }

  const valider = async () => {
    if (!estJour(choisie)) return
    setErreur(undefined)
    try {
      await poser.mutateAsync({ email, date: choisie as string })
      setTouchee(false)
      message.success(t`Date set. No mail was sent.`)
    } catch (err) {
      setErreur(refus(recontactRefus(err)))
    }
  }
  const retirerDate = async () => {
    setErreur(undefined)
    try {
      await retirer.mutateAsync({ email })
      setTouchee(false)
      setChoisie(undefined)
    } catch (err) {
      setErreur(refus(recontactRefus(err)))
    }
  }

  return (
    <section aria-label={t`Recontact`} data-testid="recontact-block" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
      <Text strong>{t`Recontact`}</Text>

      {opposee ? (
        <Text data-testid="recontact-opposee" type="secondary">
          {t`No date can be set: this person asked not to be contacted anymore.`}
        </Text>
      ) : (
        <>
          <Text type="secondary" style={{ fontSize: 13 }}>
            {posee ? t`Date set: ${dateComplete(posee, timezone)}` : t`No date set.`}
          </Text>
          <Space wrap style={{ width: '100%' }}>
            <DatePicker
              aria-label={t`Recontact from`}
              data-testid="recontact-date"
              format="DD/MM/YYYY"
              placeholder={t`Choose a date`}
              value={choisie && estJour(choisie) ? dayjs(choisie) : null}
              onChange={(d) => {
                setTouchee(true)
                setChoisie(d ? d.format('YYYY-MM-DD') : undefined)
              }}
              style={{ minWidth: 200 }}
            />
            <Button
              type="primary"
              data-testid="recontact-valider"
              disabled={!estJour(choisie) || !dateChangee(posee, choisie)}
              loading={poser.isPending}
              onClick={() => void valider()}
            >
              {t`Recontact from this date`}
            </Button>
            {posee && (
              <Button data-testid="recontact-retirer" loading={retirer.isPending} onClick={() => void retirerDate()}>
                {t`Remove the date`}
              </Button>
            )}
          </Space>
        </>
      )}

      {(posee || personne?.interet === 'plus_tard') && peutRemettre(opposee, droitAutomations) && <VeridianRemettre workspaceId={workspaceId} email={email} />}
      {erreur && <Alert type="warning" showIcon message={erreur} data-testid="recontact-erreur-fil" />}
    </section>
  )
}
