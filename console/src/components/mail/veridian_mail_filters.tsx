import React, { useEffect, useRef, useState } from 'react'
import { Badge, Input, Segmented, Select, theme } from 'antd'
import { DownOutlined, SearchOutlined, UpOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'

import type { Mailbox } from '../../services/api/veridian_mail'
import { useMailLabels } from './veridian_mail_labels'
import { INTEREST_MIN_STEPS, NATURE_FILTERS, PERIMETRE_FILTERS, STATE_FILTERS, VUE_FILTERS, type NatureFilter, type PerimetreFilter, type StateFilter, type VueFilter } from './veridian_mail_rules'

const ALL = '__all__'

interface Props {
  mailboxes: readonly Mailbox[]
  boite?: string
  onBoite: (id: string | undefined) => void
  /** Vue par défaut : chauds, réponses (défaut) ou tout. */
  vue: VueFilter
  onVue: (v: VueFilter) => void
  q: string
  onQuery: (q: string) => void
  /** Plus de filtres (repliés) : nature choisie, traitement, périmètre, refus, tri. */
  nature?: NatureFilter
  onNature: (n: NatureFilter | undefined) => void
  etat: StateFilter
  onEtat: (e: StateFilter) => void
  perimetre: PerimetreFilter
  onPerimetre: (p: PerimetreFilter) => void
  refus: boolean
  onRefus: (refus: boolean) => void
  auto: boolean
  onAuto: (auto: boolean) => void
  min?: number
  onMin: (min: number | undefined) => void
  tri: 'interet' | 'date'
  onTri: (tri: 'interet' | 'date') => void
}

const pillStyle = (active: boolean, token: ReturnType<typeof theme.useToken>['token']): React.CSSProperties => ({
  padding: '3px 12px',
  borderRadius: 999,
  fontSize: 13,
  fontWeight: active ? 700 : 500,
  cursor: 'pointer',
  border: `1px solid ${active ? token.colorPrimary : token.colorBorder}`,
  background: active ? token.colorPrimaryBg : 'transparent',
  color: active ? token.colorPrimaryText : token.colorText
})

// Barre de la boîte : boîte, trois vues (Chauds, Réponses, Tout), recherche. Le reste passe derrière « Plus de filtres ».
export const VeridianMailFilters: React.FC<Props> = ({
  mailboxes, boite, onBoite, vue, onVue, q, onQuery, nature, onNature, etat, onEtat, perimetre, onPerimetre, refus, onRefus, auto, onAuto, min, onMin, tri, onTri
}) => {
  const { t } = useLingui()
  const { token } = theme.useToken()
  const { natureLabel, stateLabel } = useMailLabels()
  const [draft, setDraft] = useState(q)
  const lastSent = useRef(q)
  const foldedSet = !!nature || etat !== 'tous' || perimetre !== 'prospects' || refus || auto || !!min || tri === 'interet'
  const [plus, setPlus] = useState(foldedSet)
  const open = plus || foldedSet

  useEffect(() => {
    if (draft.trim() === lastSent.current) return
    const timer = setTimeout(() => {
      lastSent.current = draft.trim()
      onQuery(draft.trim())
    }, 350)
    return () => clearTimeout(timer)
  }, [draft, onQuery])

  const totalUnhandled = mailboxes.reduce((n, m) => n + m.count_unhandled, 0)
  const options = [
    { value: ALL, label: t`All mailboxes`, address: '', unhandled: totalUnhandled },
    ...mailboxes.map((m) => ({ value: m.id, label: m.profile_name || m.address || m.id, address: m.address, unhandled: m.count_unhandled }))
  ]
  const vueLabel = (v: VueFilter) => (v === 'chauds' ? t`Hot` : v === 'reponses' ? t`Replies` : t`All`)
  const folded: NatureFilter[] = NATURE_FILTERS.filter((n) => n !== 'reponses' && n !== 'toutes')

  return (
    <div data-testid="mail-filters" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
      <Select
        value={boite ?? ALL}
        onChange={(v) => onBoite(v === ALL ? undefined : v)}
        options={options}
        aria-label={t`Mailbox`}
        style={{ width: '100%' }}
        optionRender={(opt) => {
          const o = opt.data as (typeof options)[number]
          return (
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, justifyContent: 'space-between' }}>
              <span style={{ minWidth: 0 }}>
                <span style={{ display: 'block', fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis' }}>{o.label}</span>
                {o.address && <span style={{ display: 'block', fontSize: 12, color: token.colorTextSecondary, overflow: 'hidden', textOverflow: 'ellipsis' }}>{o.address}</span>}
              </span>
              {o.unhandled > 0 && <Badge count={o.unhandled} overflowCount={999} color={token.colorPrimary} title={t`${o.unhandled} to handle`} />}
            </div>
          )
        }}
      />
      <div role="radiogroup" aria-label={t`Inbox view`} data-testid="mail-vue" style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
        {VUE_FILTERS.map((v) => {
          const active = v === vue
          return (
            <button key={v} type="button" role="radio" aria-checked={active} onClick={() => onVue(v)} style={pillStyle(active, token)}>
              {vueLabel(v)}
            </button>
          )
        })}
      </div>
      <Input
        allowClear
        size="small"
        prefix={<SearchOutlined />}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        placeholder={t`Search subject, sender…`}
        aria-label={t`Search messages`}
        maxLength={200}
      />
      <button
        type="button"
        aria-expanded={open}
        aria-controls="mail-plus-de-filtres"
        onClick={() => setPlus((v) => !v)}
        style={{ ...pillStyle(false, token), alignSelf: 'flex-start', border: 'none', padding: '2px 4px', color: token.colorTextSecondary }}
      >
        {open ? <UpOutlined /> : <DownOutlined />} {t`More filters`}
      </button>
      {open && (
        <div id="mail-plus-de-filtres" data-testid="mail-plus" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <div role="radiogroup" aria-label={t`Kind of message`} style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {folded.map((n) => {
              const active = n === nature
              return (
                <button key={n} type="button" role="radio" aria-checked={active} onClick={() => onNature(active ? undefined : n)} style={pillStyle(active, token)}>
                  {natureLabel(n)}
                </button>
              )
            })}
          </div>
          <div role="radiogroup" aria-label={t`Mail scope`} data-testid="mail-perimetre" style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
            {PERIMETRE_FILTERS.map((p) => {
              const active = p === perimetre
              const label = p === 'hors' ? t`Outside prospecting` : p === 'tous' ? t`All mail` : t`Prospects`
              return (
                <button key={p} type="button" role="radio" aria-checked={active} onClick={() => onPerimetre(p)} style={pillStyle(active, token)}>
                  {label}
                </button>
              )
            })}
          </div>
          <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
            <button type="button" aria-pressed={refus} onClick={() => onRefus(!refus)} style={pillStyle(refus, token)}>
              {t`Refusals`}
            </button>
            <button type="button" aria-pressed={auto} onClick={() => onAuto(!auto)} style={pillStyle(auto, token)}>
              {t`Automatic replies`}
            </button>
            <div role="radiogroup" aria-label={t`Sort order`} style={{ display: 'flex', gap: 6 }}>
              {(
                [
                  { value: 'date', label: t`By date` },
                  { value: 'interet', label: t`By interest` }
                ] as const
              ).map((o) => (
                <button key={o.value} type="button" role="radio" aria-checked={tri === o.value} onClick={() => onTri(o.value)} style={pillStyle(tri === o.value, token)}>
                  {o.label}
                </button>
              ))}
            </div>
          </div>
          <div role="radiogroup" aria-label={t`Minimum interest`} data-testid="mail-interet-min" style={{ display: 'flex', gap: 6, flexWrap: 'wrap', alignItems: 'center' }}>
            <span style={{ fontSize: 13, color: token.colorTextSecondary }}>{t`Minimum interest`}</span>
            {([undefined, ...INTEREST_MIN_STEPS] as const).map((m) => {
              const active = (min ?? undefined) === m
              return (
                <button key={m ?? 'tous'} type="button" role="radio" aria-checked={active} onClick={() => onMin(m)} style={pillStyle(active, token)}>
                  {m === undefined ? t`All` : `${m}+`}
                </button>
              )
            })}
          </div>
          <Segmented
            size="small"
            value={etat}
            onChange={(v) => onEtat(v as StateFilter)}
            options={STATE_FILTERS.map((s) => ({ value: s, label: stateLabel(s) }))}
            aria-label={t`Handling state`}
          />
        </div>
      )}
    </div>
  )
}
