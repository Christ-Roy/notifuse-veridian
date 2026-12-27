// Veridian — « Reliez la boîte qui enverra vos mails » (accueil et bannière, fiche 53 / 112).
//
// Un espace sans boîte d'envoi reliée ne peut rien envoyer : le serveur refuse ses envois. Cette pièce le dit
// partout dans la console (bannière permanente) et, au premier arrivé, propose trois façons de relier une boîte,
// dans cet ordre : Gmail par le Hub (recommandé), Gmail avec un mot de passe d'application, un autre fournisseur
// par ses réglages SMTP (avec un essai d'envoi). Les formulaires sont ceux qui existent : rien de serveur ici.
//
// Le composant reste monté même quand une boîte est reliée : l'assistant peut encore afficher son essai d'envoi.
import { lazy, Suspense, useState } from 'react'
import { Alert, Button, Card, Modal, Space, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { VeridianConnectGmailButton, statutRetour } from './veridian_connect_gmail'
import type { Choice } from './veridian_profile_wizard'
import {
  accueilFerme,
  boiteReliee,
  marquerAccueilFerme,
  type IntegrationBoite
} from './veridian_sending_setup_rules'

// À la demande, comme les pages (router.tsx) : ce composant vit dans le gabarit, l'assistant alourdirait chaque écran.
const VeridianProfileWizard = lazy(async () => ({
  default: (await import('./veridian_profile_wizard')).VeridianProfileWizard
}))

const { Text } = Typography

interface Props {
  workspaceId: string
  // undefined : espace pas encore chargé, rien ne s'affiche (pas de faux « aucune boîte » pendant le chargement).
  integrations: IntegrationBoite[] | undefined
  // Rafraîchit l'espace (la bannière et l'accueil se règlent sur la liste des intégrations).
  onChanged: () => void
  // Adresse du propriétaire : destinataire du mail d'essai de l'assistant.
  ownerEmail: string
}

export function VeridianSendingSetup({ workspaceId, integrations, onChanged, ownerEmail }: Props) {
  const { t } = useLingui()
  const chargee = integrations !== undefined
  const reliee = boiteReliee(integrations)
  // undefined = pas encore décidé : l'accueil s'ouvre seul au premier arrivé (ou au retour du Hub).
  // true/false = décidé par l'utilisateur (la bannière l'ouvre, « Plus tard » ou un choix le ferment).
  const [accueilChoisi, setAccueilChoisi] = useState<boolean | undefined>(undefined)
  const [choix, setChoix] = useState<Choice | null>(null)
  // Chargé au premier choix, puis gardé monté : sa fermeture reste animée et son essai d'envoi va au bout.
  const [assistantCharge, setAssistantCharge] = useState(false)
  // Retour du Hub (?mail_status=…) lu une fois au montage : l'accueil s'ouvre même s'il a été fermé avant,
  // c'est là que la connexion se conclut.
  const [retourHub] = useState(() => statutRetour(window.location.search) !== null)
  const accueilOuvert = accueilChoisi ?? (chargee && !reliee && (retourHub || !accueilFerme(workspaceId)))

  const plusTard = () => {
    marquerAccueilFerme(workspaceId)
    setAccueilChoisi(false)
  }

  const choisir = (next: Choice) => {
    setAccueilChoisi(false)
    setAssistantCharge(true)
    setChoix(next)
  }

  return (
    <>
      {chargee && !reliee && (
        <Alert
          type="warning"
          showIcon
          banner
          data-veridian-banniere-boite
          message={t`No sending mailbox connected: your emails will not be sent.`}
          action={
            <Button size="small" type="primary" onClick={() => setAccueilChoisi(true)}>
              {t`Connect a mailbox`}
            </Button>
          }
        />
      )}

      <Modal
        open={accueilOuvert && !reliee}
        title={t`Link the mailbox that will send your emails`}
        onCancel={plusTard}
        footer={<Button onClick={plusTard}>{t`Later`}</Button>}
        width={560}
        destroyOnClose
      >
        <Space direction="vertical" size={12} style={{ width: '100%' }}>
          <Text>
            {t`Your emails leave from a mailbox you link here. Choose yours, in this order. The first option is the simplest.`}
          </Text>
          <Card size="small" data-veridian-choix="connecter-gmail" title={t`Connect Gmail`}>
            <Text>{t`Recommended. You authorise Google directly: no password to type.`}</Text>
            <div style={{ marginTop: 12 }}>
              <VeridianConnectGmailButton workspaceId={workspaceId} onConnected={onChanged} />
            </div>
          </Card>
          <Card size="small" data-veridian-choix="gmail-mot-de-passe" title={t`Gmail with an app password`}>
            <Text>{t`Your Gmail address and a 16-character code created in your Google account.`}</Text>
            <div style={{ marginTop: 12 }}>
              <Button onClick={() => choisir('gmail_app_password')}>{t`Continue`}</Button>
            </div>
          </Card>
          <Card size="small" data-veridian-choix="autre-fournisseur" title={t`Another provider`}>
            <Text>
              {t`Outlook, OVH, Infomaniak or another provider: you enter its sending server, then we send you a test email.`}
            </Text>
            <div style={{ marginTop: 12 }}>
              <Button onClick={() => choisir('smtp_imap')}>{t`Continue`}</Button>
            </div>
          </Card>
        </Space>
      </Modal>

      {assistantCharge && (
        <Suspense fallback={null}>
          <VeridianProfileWizard
            open={choix !== null}
            initialChoice={choix ?? undefined}
            workspaceId={workspaceId}
            ownerEmail={ownerEmail}
            onClose={() => setChoix(null)}
            onChanged={onChanged}
          />
        </Suspense>
      )}
    </>
  )
}
