import React, { useEffect, useRef, useState } from 'react'
import { Badge, Checkbox, Input, Segmented, Select, theme } from 'antd'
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

// Une ligne du panneau de filtres : un titre court, une aide éventuelle, puis le contrôle (Robert, 04/12/2026 : « ces
// boutons sont incompréhensibles »). Chaque réglage dit ce qu'il règle.
const Row: React.FC<{ label: string; hint?: string; children: React.ReactNode }> = ({ label, hint, children }) => {
  const { token } = theme.useToken()
  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
      <span style={{ fontSize: 12, fontWeight: 600, color: token.colorTextSecondary }}>{label}</span>
      {children}
      {hint && <span style={{ fontSize: 11, color: token.colorTextTertiary }}>{hint}</span>}
    </div>
  )
}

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
  const activeCount = [!!nature, etat !== 'tous', perimetre !== 'prospects', refus, auto, !!min, tri === 'interet'].filter(Boolean).length
  // Ouvert au chargement si un filtre est déjà posé (on voit ce qui filtre), puis le bouton décide seul : avant le
  // 11/12/2026, `open = plus || foldedSet` empêchait de replier le panneau dès qu'un filtre était actif (Robert).
  // Replié, le badge garde le nombre de filtres actifs.
  const [open, setOpen] = useState(foldedSet)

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
      <Segmented
        block
        value={vue}
        onChange={(v) => onVue(v as VueFilter)}
        options={VUE_FILTERS.map((v) => ({ value: v, label: vueLabel(v) }))}
        aria-label={t`Inbox view`}
        data-testid="mail-vue"
      />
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
        onClick={() => setOpen((v) => !v)}
        style={{ display: 'flex', alignItems: 'center', gap: 6, alignSelf: 'flex-start', background: 'none', border: 'none', padding: '2px 0', cursor: 'pointer', color: token.colorTextSecondary, fontSize: 13 }}
      >
        {open ? <UpOutlined /> : <DownOutlined />} {t`More filters`}
        {activeCount > 0 && <Badge count={activeCount} size="small" color={token.colorPrimary} />}
      </button>
      {open && (
        <div
          id="mail-plus-de-filtres"
          data-testid="mail-plus"
          style={{ display: 'flex', flexDirection: 'column', gap: 12, padding: 12, borderRadius: 8, background: token.colorFillQuaternary, border: `1px solid ${token.colorBorderSecondary}` }}
        >
          <Row label={t`Sort`}>
            <Segmented
              block
              size="small"
              value={tri}
              onChange={(v) => onTri(v as 'interet' | 'date')}
              options={[
                { value: 'date', label: t`By date` },
                { value: 'interet', label: t`By interest` }
              ]}
              aria-label={t`Sort order`}
            />
          </Row>
          <Row label={t`Minimum interest`} hint={t`Score from 0 to 100 given to each reply.`}>
            <Segmented
              block
              size="small"
              value={min ?? 0}
              onChange={(v) => onMin(Number(v) > 0 ? Number(v) : undefined)}
              options={[{ value: 0, label: t`All` }, ...INTEREST_MIN_STEPS.map((m) => ({ value: m, label: `${m}+` }))]}
              aria-label={t`Minimum interest`}
              data-testid="mail-interet-min"
            />
          </Row>
          {vue === 'reponses' && (
            <Row label={t`Also show`}>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12 }}>
                <Checkbox checked={refus} onChange={(e) => onRefus(e.target.checked)}>
                  {t`Polite refusals`}
                </Checkbox>
                <Checkbox checked={auto} onChange={(e) => onAuto(e.target.checked)}>
                  {t`Auto-replies`}
                </Checkbox>
              </div>
            </Row>
          )}
          <Row label={t`Kind of message`}>
            <Select
              size="small"
              style={{ width: '100%' }}
              value={nature ?? ''}
              onChange={(v) => onNature(v ? (v as NatureFilter) : undefined)}
              options={[{ value: '', label: t`As the view shows` }, ...folded.map((n) => ({ value: n, label: natureLabel(n) }))]}
              aria-label={t`Kind of message`}
            />
          </Row>
          <Row label={t`Source`}>
            <Select
              size="small"
              style={{ width: '100%' }}
              value={perimetre}
              onChange={(v) => onPerimetre(v as PerimetreFilter)}
              options={PERIMETRE_FILTERS.map((p) => ({ value: p, label: p === 'hors' ? t`Outside prospecting` : p === 'tous' ? t`All mail` : t`Prospects` }))}
              aria-label={t`Mail scope`}
              data-testid="mail-perimetre"
            />
          </Row>
          <Row label={t`Status`}>
            <Segmented
              block
              size="small"
              value={etat}
              onChange={(v) => onEtat(v as StateFilter)}
              options={STATE_FILTERS.map((s) => ({ value: s, label: stateLabel(s) }))}
              aria-label={t`Handling state`}
            />
          </Row>
        </div>
      )}
    </div>
  )
}
