// « Remettre dans une séquence » (fiche 132). Un clic ouvre les séquences actives ; choisir une séquence agit, sans
// seconde confirmation : on lève le blocage de cette personne, puis on l'inscrit à cette séquence.
// Le statut d'inscription est lu, pas le seul code 200. Aucune séquence active : on ne lève rien.

import React, { useState } from 'react'
import { Alert, Button, Skeleton, Space, Typography } from 'antd'
import { useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useLingui } from '@lingui/react/macro'

import type { Automation } from '../../services/api/automation'
import { raisonServeur, recontactRefus, recontactService, resultatInscription } from '../../services/api/veridian_recontact'
import { recontactKeys, useSequencesActives } from './veridian_recontact_queries'
import { useRecontactLabels } from './veridian_recontact_labels'

const { Text } = Typography

type Etat =
  | { kind: 'repos' }
  | { kind: 'choix' }
  | { kind: 'travail'; etape: 'levee' | 'inscription' }
  | { kind: 'ok'; texte: string }
  | { kind: 'echec'; texte: string; sequence: Automation }
  | { kind: 'deja'; sequence: Automation }
  | { kind: 'reprise-refusee'; sequence: Automation; raison: string }
  | { kind: 'erreur'; texte: string }

/** Le droit d'automations et la non-opposition sont vérifiés par l'appelant : ce composant ne s'affiche que si elles sont acquises. */
export interface RemettreProps {
  workspaceId: string
  email: string
}

export const VeridianRemettre: React.FC<RemettreProps> = ({ workspaceId, email }) => {
  const { t } = useLingui()
  const { refus } = useRecontactLabels()
  const queryClient = useQueryClient()
  const [etat, setEtat] = useState<Etat>({ kind: 'repos' })
  const sequences = useSequencesActives(workspaceId, etat.kind === 'choix')

  // La levée ne rafraîchit pas la liste tout de suite : la ligne reste affichée avec son résultat, jusqu'à « Fermer ».
  const fermer = () => {
    setEtat({ kind: 'repos' })
    void queryClient.invalidateQueries({ queryKey: recontactKeys.all(workspaceId) })
  }

  const inscrire = async (sequence: Automation) => {
    setEtat({ kind: 'travail', etape: 'inscription' })
    try {
      const res = await recontactService.inscrire(workspaceId, sequence.id, email)
      const r = resultatInscription(res, email)
      if (r.status === 'enrolled') setEtat({ kind: 'ok', texte: t`Enrolled in « ${sequence.name} ». The sequence now decides when the next mail goes out.` })
      else if (r.status === 'already_active') setEtat({ kind: 'ok', texte: t`Already in « ${sequence.name} »: nothing changed.` })
      else if (r.status === 'already_done') setEtat({ kind: 'deja', sequence })
      else setEtat({ kind: 'echec', texte: t`The block is lifted, but the enrolment in « ${sequence.name} » failed. Nothing more was changed.`, sequence })
    } catch (err) {
      setEtat({ kind: 'echec', texte: t`The block is lifted, but the enrolment in « ${sequence.name} » failed. ${refus(recontactRefus(err))}`, sequence })
    }
  }

  // Reprise depuis le début : une seule action, sans seconde confirmation. Le refus du serveur est affiché avec sa raison.
  const reprendre = async (sequence: Automation) => {
    setEtat({ kind: 'travail', etape: 'inscription' })
    try {
      await recontactService.reprendre(workspaceId, sequence.id, email)
      setEtat({ kind: 'ok', texte: t`Started again from the beginning of « ${sequence.name} ». The sequence now decides when the next mail goes out.` })
    } catch (err) {
      setEtat({ kind: 'reprise-refusee', sequence, raison: raisonServeur(err) ?? refus(recontactRefus(err)) })
    }
  }

  const choisir = async (sequence: Automation) => {
    setEtat({ kind: 'travail', etape: 'levee' })
    try {
      await recontactService.lever(workspaceId, email)
    } catch (err) {
      setEtat({ kind: 'erreur', texte: refus(recontactRefus(err)) })
      return
    }
    await inscrire(sequence)
  }

  if (etat.kind === 'repos') {
    return (
      <Button size="small" type="primary" onClick={() => setEtat({ kind: 'choix' })} aria-label={t`Put ${email} back in a sequence`}>
        {t`Put back in a sequence`}
      </Button>
    )
  }

  if (etat.kind === 'choix') {
    if (sequences.isLoading) return <Skeleton active paragraph={{ rows: 2 }} />
    if (sequences.isError) {
      return (
        <Alert
          type="warning"
          showIcon
          message={t`The sequences could not be loaded. Nothing was changed.`}
          action={
            <Button size="small" onClick={() => void sequences.refetch()}>
              {t`Retry`}
            </Button>
          }
        />
      )
    }
    const liste = sequences.data ?? []
    if (liste.length === 0) {
      return (
        <Alert
          type="info"
          showIcon
          data-testid="remettre-aucune"
          message={
            <>
              {t`There is no active sequence in this space. Nothing was changed.`}{' '}
              <Link to="/console/workspace/$workspaceId/automations" params={{ workspaceId }}>
                {t`Open the sequences`}
              </Link>
            </>
          }
          action={
            <Button size="small" onClick={() => setEtat({ kind: 'repos' })}>
              {t`Cancel`}
            </Button>
          }
        />
      )
    }
    return (
      <div data-testid="remettre-choix" style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <Text type="secondary" style={{ fontSize: 13 }}>
          {t`Choose a sequence. Choosing it lifts the block, then enrols the person.`}
        </Text>
        <Space direction="vertical" size={6} style={{ width: '100%' }}>
          {liste.map((s) => (
            <Button key={s.id} block style={{ textAlign: 'left', height: 'auto', whiteSpace: 'normal' }} onClick={() => void choisir(s)} aria-label={t`Enrol in ${s.name}`}>
              <span style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, width: '100%' }}>
                <span style={{ textAlign: 'left' }}>{s.name}</span>
                {Array.isArray(s.nodes) && <span style={{ fontSize: 12, opacity: 0.75, whiteSpace: 'nowrap' }}>{t`${s.nodes.length} steps`}</span>}
              </span>
            </Button>
          ))}
        </Space>
        <div>
          <Button size="small" onClick={() => setEtat({ kind: 'repos' })}>
            {t`Cancel`}
          </Button>
        </div>
      </div>
    )
  }

  if (etat.kind === 'travail') {
    return (
      <Text role="status" data-testid="remettre-travail" style={{ fontSize: 13 }}>
        {etat.etape === 'levee' ? t`Lifting the block…` : t`Enrolling…`}
      </Text>
    )
  }

  if (etat.kind === 'ok') {
    return (
      <Alert
        type="success"
        showIcon
        data-testid="remettre-ok"
        message={etat.texte}
        action={
          <Button size="small" onClick={fermer}>
            {t`Close`}
          </Button>
        }
      />
    )
  }

  if (etat.kind === 'echec') {
    const seq = etat.sequence
    return (
      <Alert
        type="warning"
        showIcon
        data-testid="remettre-echec"
        message={etat.texte}
        action={
          <Space direction="vertical" size={4}>
            <Button size="small" onClick={() => void inscrire(seq)}>
              {t`Try the enrolment again`}
            </Button>
            <Button size="small" onClick={fermer}>
              {t`Close`}
            </Button>
          </Space>
        }
      />
    )
  }

  if (etat.kind === 'deja') {
    const seq = etat.sequence
    return (
      <Alert
        type="info"
        showIcon
        data-testid="remettre-deja"
        message={t`This person has already followed this sequence. Nothing was created.`}
        action={
          <Space direction="vertical" size={4}>
            <Button size="small" onClick={() => void reprendre(seq)} aria-label={t`Start « ${seq.name} » again from the beginning`}>
              {t`Start again from the beginning`}
            </Button>
            <Button size="small" onClick={() => setEtat({ kind: 'choix' })}>
              {t`Choose another sequence`}
            </Button>
          </Space>
        }
      />
    )
  }

  if (etat.kind === 'reprise-refusee') {
    return (
      <Alert
        type="warning"
        showIcon
        data-testid="remettre-reprise-refusee"
        message={t`The restart was refused: ${etat.raison}`}
        action={
          <Space direction="vertical" size={4}>
            <Button size="small" onClick={() => void reprendre(etat.sequence)}>
              {t`Try again`}
            </Button>
            <Button size="small" onClick={() => setEtat({ kind: 'repos' })}>
              {t`Close`}
            </Button>
          </Space>
        }
      />
    )
  }

  return (
    <Alert
      type="warning"
      showIcon
      data-testid="remettre-erreur"
      message={etat.texte}
      action={
        <Button size="small" onClick={() => setEtat({ kind: 'repos' })}>
          {t`Close`}
        </Button>
      }
    />
  )
}
