// Veridian fork — « Connecter Gmail » (19/12/2026, VER-289, fiche 112). Ouvert à tous depuis l'accord de Google (30/12/2026).
//
// Le consentement Google se fait AU HUB (scope gmail.send seul), dans une fenêtre surgissante : Google refuse
// d'être affiché dans un cadre. Le Hub revient sur cette page avec ?mail_status=… ; la fenêtre prévient la page
// mère et se ferme, et la page mère crée le profil « Gmail (Hub) » (emailProfiles.create, type gmail_hub). Le
// serveur lit lui-même au Hub le Gmail relié de la personne : aucune adresse, aucun mot de passe ne transite ici.
// Fenêtre surgissante bloquée : la page part au Hub et revient, le profil est créé au retour, de même.
import { useCallback, useEffect, useRef, useState } from 'react'
import { App, Button, Modal, Space, Typography } from 'antd'
import { InboxOutlined, MailOutlined, SendOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { i18n } from '@lingui/core'
import { emailProfilesCreateService, type GmailAccounts } from '../../services/api/veridian_email_profiles'
import { veridianApi } from '../../services/api/veridian'
import { VeridianGoogleButton } from './veridian_google_button'

export const VERIDIAN_HUB_DEFAUT = 'https://app.veridian.site'
export const MESSAGE_GMAIL = 'veridian-gmail-relie'
export type MailStatus = 'connected' | 'denied' | 'limit_reached' | 'deja_relie' | 'expired' | 'invalid_state' | 'oauth_failed'
const STATUTS: MailStatus[] = ['connected', 'denied', 'limit_reached', 'deja_relie', 'expired', 'invalid_state', 'oauth_failed']

/** L'adresse du consentement au Hub, qui revient sur `retour` (https, hôte autorisé par le Hub). `langue` : celle de l'écran Google. */
export function urlConnexionGmail(hubUrl: string | undefined, retour: string, langue: string): string {
  const base = (hubUrl || VERIDIAN_HUB_DEFAUT).replace(/\/+$/, '')
  return `${base}/api/gmail/connect?return=${encodeURIComponent(retour)}&hl=${encodeURIComponent(langue)}`
}

/** Réponse du serveur ramenée à une forme sûre : une réponse incomplète (serveur ancien, proxy) ne casse jamais la page. */
export function comptesSurs(r: unknown): GmailAccounts | null {
  if (!r || typeof r !== 'object' || !Array.isArray((r as GmailAccounts).comptes)) return null
  const a = r as GmailAccounts
  return { comptes: a.comptes, limite: typeof a.limite === 'number' ? a.limite : null }
}

/** La page de retour : cette page, sans ses paramètres (le Hub y ajoute ?mail_status=…). */
export function urlRetour(location: Pick<Location, 'origin' | 'pathname'>): string {
  return `${location.origin}${location.pathname}`
}

/** Le statut rendu par le Hub, ou null s'il n'y en a pas (ou s'il est inconnu). */
export function statutRetour(search: string): MailStatus | null {
  const s = new URLSearchParams(search).get('mail_status')
  return s && (STATUTS as string[]).includes(s) ? (s as MailStatus) : null
}

interface Props {
  workspaceId: string
  onConnected: () => void
}

// L'accueil, l'assistant et la page peuvent écouter ensemble : un seul profil est demandé par connexion, et un seul message s'affiche.
const creations = new Map<string, Promise<unknown>>()
const CLE_MESSAGE = 'veridian-gmail'

/** La connexion d'un Gmail par le Hub : ouvre Google, conclut au retour, compte les boîtes reliées. */
function useConnexionGmail({ workspaceId, onConnected }: Props) {
  const { message } = App.useApp()
  const { t } = useLingui()

  const messageStatut = (s: MailStatus): string => {
    switch (s) {
      case 'denied':
        return t`Google access was not granted: nothing was connected.`
      case 'limit_reached':
        return t`Your plan's limit of connected Gmail accounts is reached.`
      case 'deja_relie':
        return t`This Gmail account is already connected by someone else.`
      case 'expired':
        return t`The request expired before your approval at Google. Click « Connect Gmail » again.`
      case 'invalid_state':
        return t`The connection took too long or was opened twice: try again.`
      default:
        return t`Google refused the connection: try again in a moment.`
    }
  }
  const [busy, setBusy] = useState(false)
  const [comptes, setComptes] = useState<GmailAccounts | null>(null)
  const traite = useRef(false)
  // Lue d'avance : au clic, la fenêtre s'ouvre tout de suite. Après une attente réseau, Safari la bloque.
  const hub = useRef<string | undefined>(undefined)

  const relire = useCallback(async () => {
    try {
      setComptes(comptesSurs(await emailProfilesCreateService.gmailAccounts(workspaceId)))
    } catch {
      setComptes(null) // serveur sans le Hub, ou personne non reliée : le bouton reste, sans compteur
    }
  }, [workspaceId])

  useEffect(() => {
    void relire()
    veridianApi
      .getMode()
      .then((mode) => {
        hub.current = mode?.hub_url
      })
      .catch(() => {
        hub.current = undefined // le Hub de production sert par défaut
      })
  }, [relire])

  const creer = useCallback(async () => {
    setBusy(true)
    let demande = creations.get(workspaceId)
    if (!demande) {
      demande = emailProfilesCreateService.create({ workspace_id: workspaceId, type: 'gmail_hub' }).finally(() => creations.delete(workspaceId))
      creations.set(workspaceId, demande)
    }
    try {
      await demande
      message.success({ key: CLE_MESSAGE, content: t`Gmail connected. No campaign uses it until you add it to the rotation.` })
      onConnected()
      void relire()
    } catch (err) {
      message.error({ key: CLE_MESSAGE, content: err instanceof Error ? err.message : t`The Gmail profile could not be created` })
    } finally {
      setBusy(false)
    }
  }, [workspaceId, onConnected, message, relire, t])

  const conclure = useCallback(
    (s: MailStatus) => {
      if (s === 'connected') void creer()
      else message.warning({ key: CLE_MESSAGE, content: messageStatut(s) })
    },
    [creer, message, t]
  )

  // Retour du Hub sur cette page : dans la fenêtre surgissante, on prévient la page mère et on ferme ;
  // sans fenêtre surgissante (bloquée), on conclut ici et on retire le paramètre de l'adresse.
  useEffect(() => {
    if (traite.current) return
    const s = statutRetour(window.location.search)
    if (!s) return
    traite.current = true
    if (window.opener && window.opener !== window) {
      window.opener.postMessage({ type: MESSAGE_GMAIL, status: s }, window.location.origin)
      window.close()
      return
    }
    window.history.replaceState(null, '', urlRetour(window.location))
    conclure(s)
  }, [conclure])

  useEffect(() => {
    const ecoute = (e: MessageEvent) => {
      if (e.origin !== window.location.origin || e.data?.type !== MESSAGE_GMAIL) return
      const s = statutRetour(`?mail_status=${e.data.status}`)
      if (s) conclure(s)
    }
    window.addEventListener('message', ecoute)
    return () => window.removeEventListener('message', ecoute)
  }, [conclure])

  const ouvrir = () => {
    const url = urlConnexionGmail(hub.current, urlRetour(window.location), i18n.locale)
    const fenetre = window.open(url, 'veridian-gmail', 'width=520,height=680')
    if (!fenetre) window.location.assign(url) // fenêtre surgissante bloquée : on y va, le retour conclut
  }

  return { busy, comptes, ouvrir }
}

/** Les boîtes reliées face à la limite du plan, et celles à reconnecter. */
function VeridianGmailCount({ comptes }: { comptes: GmailAccounts | null }) {
  const { t } = useLingui()
  const n = comptes?.comptes.length ?? 0
  const limite = comptes?.limite ?? null
  const compteur =
    !comptes || (n === 0 && limite === null)
      ? null
      : limite === null
        ? t`${n} Gmail connected`
        : t`${n} / ${limite} Gmail connected`
  const aReconnecter = (comptes?.comptes ?? []).filter((c) => c.needs_reauth).map((c) => c.email)
  const plein = limite !== null && n >= limite
  return (
    <>
      {compteur && (
        <Typography.Text type={plein ? 'warning' : 'secondary'} style={{ fontSize: 12 }} data-veridian-gmail-count>
          {compteur}
        </Typography.Text>
      )}
      {aReconnecter.length > 0 && (
        <Typography.Text type="danger" style={{ fontSize: 12 }}>
          {t`To reconnect: ${aReconnecter.join(', ')}`}
        </Typography.Text>
      )}
    </>
  )
}

/** Ce que la personne sait AVANT d'aller chez Google : ce que Veridian fait de sa boîte, et où arrivent les réponses. */
export function VeridianGmailTerms() {
  const { t } = useLingui()
  return (
    <Space direction="vertical" size={8} data-veridian-gmail-terms>
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
        <SendOutlined style={{ marginTop: 4 }} />
        <Typography.Text strong>{t`Veridian sends in your name and does not read your mailbox.`}</Typography.Text>
      </div>
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
        <InboxOutlined style={{ marginTop: 4 }} />
        <Typography.Text type="secondary">
          {t`Replies arrive in Veridian, not in your Gmail. To receive them in Gmail too, add an app password later.`}
        </Typography.Text>
      </div>
    </Space>
  )
}

function VeridianConnectGmailPanel({ busy, comptes, ouvrir }: ReturnType<typeof useConnexionGmail>) {
  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <VeridianGmailTerms />
      <Space size={12} wrap>
        <VeridianGoogleButton onClick={ouvrir} loading={busy} />
        <VeridianGmailCount comptes={comptes} />
      </Space>
    </Space>
  )
}

/** Les conditions et le bouton Google, à poser dans une carte (accueil, assistant). */
export function VeridianConnectGmail(props: Props) {
  return <VeridianConnectGmailPanel {...useConnexionGmail(props)} />
}

/** Le bouton de la page « Profils d'envoi » : il dit d'abord ce qui va se passer, puis envoie chez Google. */
export function VeridianConnectGmailButton({ workspaceId, onConnected }: Props) {
  const { t } = useLingui()
  const [ouvert, setOuvert] = useState(false)
  const connecte = useCallback(() => {
    setOuvert(false)
    onConnected()
  }, [onConnected])
  const connexion = useConnexionGmail({ workspaceId, onConnected: connecte })
  return (
    <>
      <Space direction="vertical" size={0} align="end">
        <Button icon={<MailOutlined />} loading={connexion.busy} onClick={() => setOuvert(true)}>
          {t`Connect Gmail`}
        </Button>
        <VeridianGmailCount comptes={connexion.comptes} />
      </Space>
      <Modal open={ouvert} title={t`Connect Gmail`} onCancel={() => setOuvert(false)} footer={null} width={480}>
        <VeridianConnectGmailPanel {...connexion} />
      </Modal>
    </>
  )
}
