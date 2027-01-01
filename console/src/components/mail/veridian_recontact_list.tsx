// Dossier « À recontacter » de la boîte (fiche 132). Deux groupes : les dates arrivées, puis les « plus tard » sans date.
// Aucun envoi ici sans un choix de séquence. « Lui écrire » ouvre la rédaction existante.

import React from 'react'
import { Alert, Button, Empty, Skeleton, Tag, theme, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'

import type { RecontactItem, RecontactListe } from '../../services/api/veridian_recontact'
import { recontactRefus } from '../../services/api/veridian_recontact'
import { dateComplete, listeTronquee, peutRemettre } from './veridian_recontact_rules'
import { useRecontactCompte, useRecontactListe } from './veridian_recontact_queries'
import { useRecontactLabels } from './veridian_recontact_labels'
import { VeridianRemettre } from './veridian_remettre'

const { Text, Paragraph } = Typography

export interface RecontactListProps {
  workspaceId: string
  timezone?: string
  /** Droit d'écrire sur les automations : sans lui, « Remettre dans une séquence » ne s'affiche pas. */
  droitAutomations: boolean
  /** Ouvre la rédaction de cette personne (mail à la main). */
  onEcrire: (email: string) => void
}

interface RowProps {
  item: RecontactItem
  timezone: string
  droitAutomations: boolean
  /** Opposée : jamais « Remettre dans une séquence ». La liste ne les porte pas, le serveur les écarte aussi. */
  opposee?: boolean
  onEcrire: (email: string) => void
  workspaceId: string
}

const Row: React.FC<RowProps> = ({ item, timezone, droitAutomations, opposee = false, onEcrire, workspaceId }) => {
  const { t } = useLingui()
  const { token } = theme.useToken()
  const posee = item.date_posee ? dateComplete(item.date_posee, timezone) : ''
  return (
    <li
      data-testid="recontact-item"
      style={{ padding: '12px 14px', borderBottom: `1px solid ${token.colorBorderSecondary}`, display: 'flex', flexDirection: 'column', gap: 6 }}
    >
      <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap', alignItems: 'baseline' }}>
        <Text strong style={{ overflowWrap: 'anywhere', minWidth: 0 }}>
          {item.email}
        </Text>
        <Text type="secondary" style={{ fontSize: 12, whiteSpace: 'nowrap' }}>
          {t`Reply of ${dateComplete(item.reponse_le, timezone)}`}
        </Text>
      </div>
      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center', fontSize: 13 }}>
        {posee ? <Tag color="blue">{t`Recontact on ${posee}`}</Tag> : <Tag>{t`No date, « later »`}</Tag>}
        {/* La suggestion ne s'affiche que si elle apporte quelque chose : pas de date posée, ou une autre date. */}
        {item.suggestion && item.suggestion !== item.date_posee && <Text type="secondary">{t`Suggested date: ${dateComplete(item.suggestion, timezone)}`}</Text>}
      </div>
      {item.reponse ? (
        <Paragraph
          data-testid="recontact-reponse"
          ellipsis={{ rows: 3 }}
          style={{ margin: 0, padding: '6px 10px', borderLeft: `3px solid ${token.colorBorder}`, color: token.colorText, whiteSpace: 'pre-line' }}
        >
          {item.reponse}
        </Paragraph>
      ) : (
        <Text type="secondary" style={{ fontSize: 13 }}>
          {t`The text of this reply cannot be read.`}
        </Text>
      )}
      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginTop: 2 }}>
        <Button size="small" onClick={() => onEcrire(item.email)} aria-label={t`Write to ${item.email}`}>
          {t`Write to them`}
        </Button>
        {peutRemettre(opposee, droitAutomations) && <VeridianRemettre workspaceId={workspaceId} email={item.email} />}
      </div>
    </li>
  )
}

interface GroupeProps {
  titre: string
  items: RecontactItem[]
  total: number
  testid: string
  rowProps: Omit<RowProps, 'item'>
}

const Groupe: React.FC<GroupeProps> = ({ titre, items, total, testid, rowProps }) => {
  const { t } = useLingui()
  if (items.length === 0) return null
  return (
    <section aria-label={titre} data-testid={testid}>
      <Text strong style={{ display: 'block', padding: '10px 14px 4px' }}>
        {titre} ({total})
      </Text>
      <ul style={{ listStyle: 'none', margin: 0, padding: 0 }}>
        {items.map((it) => (
          <Row key={it.email} item={it} {...rowProps} />
        ))}
      </ul>
      {listeTronquee(items.length, total) && (
        <Text type="secondary" style={{ display: 'block', padding: '8px 14px', fontSize: 12 }}>
          {t`Only the first ${items.length} people are shown, out of ${total}.`}
        </Text>
      )}
    </section>
  )
}

export const VeridianRecontactList: React.FC<RecontactListProps> = ({ workspaceId, timezone = 'Europe/Paris', droitAutomations, onEcrire }) => {
  const { t } = useLingui()
  const { token } = theme.useToken()
  const { refus } = useRecontactLabels()
  const liste = useRecontactListe(workspaceId)
  const compte = useRecontactCompte(workspaceId)

  if (liste.isLoading) return <Skeleton active paragraph={{ rows: 4 }} style={{ padding: 16 }} />
  if (liste.isError) {
    return (
      <Alert
        type="warning"
        showIcon
        style={{ margin: 12 }}
        message={t`The list cannot be loaded right now.`}
        description={refus(recontactRefus(liste.error))}
        action={
          <Button size="small" onClick={() => void liste.refetch()}>
            {t`Retry`}
          </Button>
        }
      />
    )
  }

  const data: RecontactListe | undefined = liste.data
  const dues = data?.dues ?? []
  const sansDate = data?.sans_date ?? []
  const nbDues = compte.data?.dues ?? data?.compte.dues ?? dues.length
  const nbSansDate = compte.data?.sans_date ?? data?.compte.sans_date ?? sansDate.length
  const rowProps = { timezone, droitAutomations, onEcrire, workspaceId }

  return (
    <div data-testid="recontact-list">
      <div style={{ padding: '12px 14px', borderBottom: `1px solid ${token.colorBorderSecondary}` }}>
        <Text style={{ display: 'block', fontSize: 13 }}>{t`No automatic send. On the day, the person appears here.`}</Text>
      </div>
      {nbDues + nbSansDate === 0 ? (
        <div style={{ padding: 32 }}>
          <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t`Nobody is waiting to be contacted again.`} />
        </div>
      ) : (
        <>
          <Groupe titre={t`Dates reached`} items={dues} total={nbDues} testid="recontact-dues" rowProps={rowProps} />
          <Groupe titre={t`« Later », no date`} items={sansDate} total={nbSansDate} testid="recontact-sans-date" rowProps={rowProps} />
        </>
      )}
    </div>
  )
}
