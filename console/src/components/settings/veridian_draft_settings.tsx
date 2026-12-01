import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Alert, App, Button, Checkbox, Form, Input, Popconfirm, Radio, Select, Skeleton, Space, Tag, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'

import { mailErrorKind, mailService, type DraftCase, type DraftSettings, type DraftSettingsView } from '../../services/api/veridian_mail'
import { useMailboxes } from '../mail/veridian_mail_queries'
import { draftKeys } from '../mail/veridian_draft_queries'
import { DRAFT_PRESETS, normalizeCases, type DraftPresetKey } from '../mail/veridian_draft_rules'
import { useMailLabels } from '../mail/veridian_mail_labels'

const { Paragraph, Text, Title } = Typography

// Portée « espace » : clé vide. Une boîte a sa clé (son profil d'envoi).
const SPACE = ''

function copySettings(s: DraftSettings): DraftSettings {
  return { ...s, phrases_interdites: [...s.phrases_interdites], cas: [...s.cas] }
}

interface Props {
  workspaceId: string
}

// Réglages > Boîte : les consignes de rédaction des brouillons IA. Une boîte a les siennes ; sans réglage propre,
// elle reprend celui de l'espace ; sans réglage de l'espace, les valeurs par défaut de Veridian. Les trois modèles
// remplissent le formulaire sans rien enregistrer. Le serveur rend la source et refuse ce qui n'est pas permis.
export function VeridianDraftSettings({ workspaceId }: Props) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const queryClient = useQueryClient()
  const { errorText } = useMailLabels()
  const mailboxesQuery = useMailboxes(workspaceId)
  const boites = (mailboxesQuery.data ?? []).filter((m) => m.profile_id)

  const [scope, setScope] = useState<string>(SPACE)
  const profileId = scope === SPACE ? undefined : scope
  const scopeKey = draftKeys.settings(workspaceId, scope)

  const viewQuery = useQuery({
    queryKey: scopeKey,
    queryFn: () => mailService.drafts.settingsGet(workspaceId, profileId),
    retry: false,
    staleTime: Infinity,
    refetchOnWindowFocus: false
  })
  const view = viewQuery.data

  // Le formulaire montre ce que le serveur a rendu tant qu'on n'a rien touché ; l'édition reste locale jusqu'à l'enregistrement.
  const [edits, setEdits] = useState<DraftSettings | null>(null)
  const draft: DraftSettings | null = edits ?? (view ? copySettings(view.settings) : null)

  const onSaved = (v: DraftSettingsView) => {
    queryClient.setQueryData(scopeKey, v)
    setEdits(null)
    message.success(t`Settings saved`)
  }
  const save = useMutation({
    mutationFn: (s: DraftSettings) => mailService.drafts.settingsSet({ workspace_id: workspaceId, profile_id: profileId, settings: s }),
    onSuccess: onSaved,
    onError: (err) => message.error(errorText(mailErrorKind(err)).title)
  })
  const reset = useMutation({
    mutationFn: () => mailService.drafts.settingsSet({ workspace_id: workspaceId, profile_id: profileId as string, reset: true }),
    onSuccess: onSaved,
    onError: (err) => message.error(errorText(mailErrorKind(err)).title)
  })

  const applyPreset = (key: DraftPresetKey) => {
    setEdits(copySettings(DRAFT_PRESETS[key]))
    message.info(t`The form is filled in. Nothing is saved until you save.`)
  }

  const cases = view ? Object.entries(view.cases_disponibles).map(([value, label]) => ({ value, label })) : []

  const sourceLine = (v: DraftSettingsView): string => {
    if (v.source === 'boite') return t`These settings belong to this mailbox.`
    if (v.source === 'espace') {
      return scope !== SPACE ? t`This mailbox uses the workspace settings.` : t`Workspace settings, used by every mailbox without its own.`
    }
    return t`Nothing saved yet: Veridian default values.`
  }

  return (
    <section aria-label={t`Draft settings`} data-testid="draft-settings" style={{ marginTop: 32 }}>
      <Title level={4} style={{ marginBottom: 4 }}>
        {t`Draft settings`}
      </Title>
      <Paragraph type="secondary" style={{ marginBottom: 16 }}>
        {t`The assistant writes drafts in the reply composer. A draft is never sent without your reading. These settings are its writing instructions.`}
      </Paragraph>

      <Form layout="vertical" style={{ maxWidth: 640 }} onFinish={() => draft && save.mutate(draft)}>
        <Form.Item label={t`Scope of these settings`}>
          <Select
            value={scope}
            onChange={(v: string) => {
              setScope(v)
              setEdits(null)
            }}
            aria-label={t`Scope of these settings`}
            data-testid="draft-scope"
            options={[
              { value: SPACE, label: t`Whole workspace (used by default)` },
              ...boites.map((m) => ({
                value: m.profile_id as string,
                label: `${m.profile_name || m.profile_id}${m.address ? ` (${m.address})` : ''}`
              }))
            ]}
          />
        </Form.Item>

        {viewQuery.isLoading && <Skeleton active paragraph={{ rows: 6 }} />}
        {viewQuery.isError && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 16 }}
            message={errorText(mailErrorKind(viewQuery.error)).title}
            action={
              <Button size="small" onClick={() => void viewQuery.refetch()}>
                {t`Retry`}
              </Button>
            }
          />
        )}

        {view && draft && (
          <>
            <div style={{ marginBottom: 16 }} data-testid="draft-source">
              <Tag color={view.source === 'boite' ? 'blue' : view.source === 'espace' ? 'green' : 'default'}>
                {view.source === 'boite' ? t`Mailbox` : view.source === 'espace' ? t`Workspace` : t`Default`}
              </Tag>
              <Text type="secondary">{sourceLine(view)}</Text>
            </div>

            <Form.Item label={t`Start from a model (fills the form, nothing is saved)`} style={{ marginBottom: 16 }}>
              <Space wrap>
                <Button onClick={() => applyPreset('agence')} data-testid="draft-preset-agence">
                  {t`Agency / B2B services`}
                </Button>
                <Button onClick={() => applyPreset('grossiste')} data-testid="draft-preset-grossiste">
                  {t`Wholesaler / e-commerce`}
                </Button>
                <Button onClick={() => applyPreset('neutre')} data-testid="draft-preset-neutre">
                  {t`Neutral`}
                </Button>
              </Space>
            </Form.Item>

            <Form.Item label={t`Tone`}>
              <Radio.Group
                value={draft.ton}
                onChange={(e) => setEdits({ ...draft, ton: e.target.value })}
                options={[
                  { value: 'vous', label: t`Formal (vous)` },
                  { value: 'tu', label: t`Informal (tu)` }
                ]}
              />
            </Form.Item>

            <Form.Item label={t`Length`}>
              <Radio.Group
                value={draft.longueur}
                onChange={(e) => setEdits({ ...draft, longueur: e.target.value })}
                options={[
                  { value: 'court', label: t`Short` },
                  { value: 'moyen', label: t`Medium` },
                  { value: 'long', label: t`Long` }
                ]}
              />
            </Form.Item>

            <Form.Item label={t`Offer to highlight`}>
              <Input
                value={draft.offre}
                placeholder={t`Leave empty if there is none`}
                onChange={(e) => setEdits({ ...draft, offre: e.target.value })}
                aria-label={t`Offer to highlight`}
                data-testid="draft-offre"
              />
            </Form.Item>

            <Form.Item label={t`Signature`}>
              <Input.TextArea
                value={draft.signature}
                autoSize={{ minRows: 2, maxRows: 6 }}
                onChange={(e) => setEdits({ ...draft, signature: e.target.value })}
                aria-label={t`Signature`}
                data-testid="draft-signature"
              />
            </Form.Item>

            <Form.Item style={{ marginBottom: 16 }}>
              <Checkbox
                checked={draft.tiret_cadratin_interdit}
                onChange={(e) => setEdits({ ...draft, tiret_cadratin_interdit: e.target.checked })}
                data-testid="draft-tiret"
              >
                {t`Forbid the long dash in drafts`}
              </Checkbox>
            </Form.Item>

            <Form.Item label={t`Forbidden phrases`}>
              <Select
                mode="tags"
                value={draft.phrases_interdites}
                placeholder={t`Type a phrase, then Enter`}
                aria-label={t`Forbidden phrases`}
                data-testid="draft-phrases"
                onChange={(values: string[]) =>
                  setEdits({ ...draft, phrases_interdites: [...new Set(values.map((v) => v.trim()).filter(Boolean))] })
                }
                options={[]}
              />
            </Form.Item>

            <Form.Item label={t`When to prepare a draft`} help={t`"All" excludes the other cases.`}>
              {/* Cases un à un, contrôlés chacun par la liste du formulaire (le groupe antd ne suivait pas les modèles). */}
              <Space wrap data-testid="draft-cas" role="group" aria-label={t`When to prepare a draft`}>
                {cases.map((c) => (
                  <Checkbox
                    key={c.value}
                    checked={draft.cas.includes(c.value as DraftCase)}
                    onChange={(e) => {
                      const next = e.target.checked
                        ? [...draft.cas, c.value as DraftCase]
                        : draft.cas.filter((x) => x !== c.value)
                      setEdits({ ...draft, cas: normalizeCases(draft.cas, next) })
                    }}
                  >
                    {c.label}
                  </Checkbox>
                ))}
              </Space>
            </Form.Item>

            <Form.Item label={t`Free instructions`}>
              <Input.TextArea
                value={draft.consignes}
                autoSize={{ minRows: 3, maxRows: 10 }}
                onChange={(e) => setEdits({ ...draft, consignes: e.target.value })}
                aria-label={t`Free instructions`}
                data-testid="draft-consignes"
              />
            </Form.Item>

            <Space wrap>
              <Button type="primary" htmlType="submit" loading={save.isPending} data-testid="draft-save">
                {t`Save`}
              </Button>
              {scope !== SPACE && view.source === 'boite' && (
                <Popconfirm
                  title={t`Put this mailbox back on the workspace settings?`}
                  description={t`Its own settings are deleted.`}
                  okText={t`Back to the workspace settings`}
                  cancelText={t`Cancel`}
                  onConfirm={() => reset.mutate()}
                >
                  <Button loading={reset.isPending} data-testid="draft-reset">
                    {t`Back to the workspace settings`}
                  </Button>
                </Popconfirm>
              )}
            </Space>
          </>
        )}
      </Form>
    </section>
  )
}
