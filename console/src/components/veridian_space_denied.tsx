import { useEffect, useState } from 'react'
import { Button, Result, Spin } from 'antd'
import { useNavigate } from '@tanstack/react-router'
import { useLingui } from '@lingui/react/macro'
import { ApiError } from '../services/api/client'
import { workspaceService } from '../services/api/workspace'

export type SpaceAccess = 'ok' | 'checking' | 'denied'

/**
 * L'espace de l'adresse est-il ouvert à cette personne ? (28/12/2026)
 * Absent de sa liste, il est demandé au serveur, qui tranche : 403 ou 404 = pas d'accès. Un espace supprimé mais encore
 * lisible (mode dégradé, fiche 114) reste donc ouvert, et une panne n'est jamais présentée comme un refus.
 */
// eslint-disable-next-line react-refresh/only-export-components -- le crochet et son écran vont ensemble
export function useVeridianSpaceAccess(
  workspaceId: string,
  workspaces: { id: string }[],
  userId: string | undefined
): SpaceAccess {
  const listed = workspaces.some((w) => w.id === workspaceId)
  const [verdict, setVerdict] = useState<{ id: string; access: SpaceAccess } | null>(null)

  useEffect(() => {
    if (listed || !userId || !workspaceId) return
    let cancelled = false
    void (async () => {
      let access: SpaceAccess = 'ok'
      try {
        await workspaceService.get(workspaceId)
      } catch (error) {
        if (error instanceof ApiError && (error.status === 403 || error.status === 404)) access = 'denied'
      }
      if (!cancelled) setVerdict({ id: workspaceId, access })
    })()
    return () => {
      cancelled = true
    }
  }, [listed, userId, workspaceId])

  if (listed || !userId || !workspaceId) return 'ok'
  return verdict?.id === workspaceId ? verdict.access : 'checking'
}

export function VeridianSpaceDenied({ access, email }: { access: SpaceAccess; email?: string }) {
  const { t } = useLingui()
  const navigate = useNavigate()
  if (access === 'checking') return <Spin size="large" fullscreen />
  const account = email ?? ''
  return (
    <div
      data-testid="space-denied"
      style={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center' }}
    >
      <Result
        status="403"
        title={t`You don't have access to this workspace`}
        subTitle={
          <>
            <div>{t`It may have been deleted, or your account is not one of its members.`}</div>
            {account && <div>{t`You are signed in as ${account}.`}</div>}
          </>
        }
        extra={[
          <Button key="mine" type="primary" onClick={() => navigate({ to: '/console' })}>
            {t`Go to my workspaces`}
          </Button>,
          <Button key="out" onClick={() => navigate({ to: '/console/logout' })}>
            {t`Use another account`}
          </Button>
        ]}
      />
    </div>
  )
}
