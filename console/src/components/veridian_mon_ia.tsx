/**
 * Veridian — « Mon IA » dans l'en-tête de la console (VER-203, CONTRAT-HUB §5.24.1, fiche 99).
 *
 * L'état vient du Hub par le serveur (jamais d'une clé ni d'un réglage saisi ici). Règle d'affichage : lib/veridian_mon_ia.
 * Marques communes à toutes les apps Veridian (la batterie système du Hub les lit) :
 *   - `[data-mon-ia="prete"]` : bouton « Mon IA » ; son clic ouvre un dialogue « Mon IA » ; le cadre n'est inséré qu'à ce moment ;
 *   - `[data-mon-ia="sans_moteur"]` : bouton « Connecter Claude » (`data-veridian-ia="connecter-claude"`, CONTRAT-HUB §5.24.2,
 *     Robert 29/11) : lien direct vers le parcours du Hub, retour sur la page ; la clé d'API seulement dans un `<details>` replié ;
 *     aucun parcours local, aucun cadre, aucune action IA sans le clic de l'utilisateur ;
 *   - éteinte, 404, Hub injoignable : aucune marque.
 */

import { useState } from 'react'
import { Button, Modal } from 'antd'
import { RobotOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { useQuery } from '@tanstack/react-query'
import { api } from '../services/api/client'
import {
  affichageMonIA,
  urlCadreMonIA,
  urlCleApiMonIA,
  urlConnecterClaude,
  type ReponseEtatMonIA
} from '../lib/veridian_mon_ia'

/** Dans un cadre (la console ouverte par une autre app), on n'imbrique rien. */
function enCadre(): boolean {
  try {
    return window.self !== window.top
  } catch {
    return true
  }
}

export function VeridianMonIA({ workspaceId }: { workspaceId: string | undefined }) {
  const { t } = useLingui()
  const [open, setOpen] = useState(false)

  const { data } = useQuery<ReponseEtatMonIA | null>({
    queryKey: ['veridian', 'ia-etat', workspaceId],
    queryFn: async () => {
      try {
        return await api.get<ReponseEtatMonIA>(
          `/api/veridian/ia/etat?workspace_id=${encodeURIComponent(workspaceId ?? '')}`
        )
      } catch {
        return null // 4xx, 5xx, réseau : on se tait
      }
    },
    enabled: !!workspaceId,
    staleTime: 60 * 1000, // le serveur garde aussi 60 s : jamais plus de 60 s de retard sur le Hub
    refetchOnWindowFocus: false,
    retry: false
  })

  if (!data || enCadre()) return null
  const affichage = affichageMonIA(data.etat)
  if (affichage === 'rien') return null
  const hub = data.hub_url ?? ''

  if (affichage === 'cadre') {
    const cadre = urlCadreMonIA(hub, data.tenant_id ?? '')
    if (!cadre) return null
    return (
      <span data-mon-ia="prete">
        <Button icon={<RobotOutlined aria-hidden />} onClick={() => setOpen(true)}>
          {t`Mon IA`}
        </Button>
        <Modal
          open={open}
          onCancel={() => setOpen(false)}
          footer={null}
          title={t`Mon IA`}
          width={820}
          destroyOnHidden
        >
          {open && (
            <iframe
              src={cadre}
              title={t`Mon IA`}
              data-testid="veridian-mon-ia-cadre"
              style={{ width: '100%', height: '70vh', border: 0 }}
              referrerPolicy="strict-origin"
            />
          )}
        </Modal>
      </span>
    )
  }

  const retour = window.location.href
  const connecter = urlConnecterClaude(hub, retour)
  const cle = urlCleApiMonIA(hub, retour)
  if (!connecter) return null
  return (
    <span data-mon-ia="sans_moteur" style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
      <Button icon={<RobotOutlined aria-hidden />} href={connecter} data-veridian-ia="connecter-claude">
        {t`Connect Claude`}
      </Button>
      {cle && (
        <details data-testid="veridian-ia-cle" style={{ position: 'relative' }}>
          <summary style={{ cursor: 'pointer', fontSize: 12, color: '#6b7280', whiteSpace: 'nowrap' }}>{t`Other options`}</summary>
          {/* Panneau flottant sous le résumé : ouvert, il ne casse pas la ligne de l'en-tête (capture prod du 30/11). */}
          <div
            style={{
              position: 'absolute',
              top: '100%',
              right: 0,
              marginTop: 6,
              padding: '8px 12px',
              background: '#fff',
              border: '1px solid #e5e7eb',
              borderRadius: 6,
              boxShadow: '0 4px 12px rgba(0,0,0,0.08)',
              whiteSpace: 'nowrap',
              zIndex: 1000
            }}
          >
            <a href={cle} style={{ fontSize: 12 }}>
              {t`Use an API key instead`}
            </a>
          </div>
        </details>
      )}
    </span>
  )
}
