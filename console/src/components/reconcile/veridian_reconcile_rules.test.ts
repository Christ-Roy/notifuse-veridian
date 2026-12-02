import { describe, expect, it } from 'vitest'

import { autoApplied, canApply, countBySeverity, evidenceLines, isAutoApplied, notReached, sortFindings } from './veridian_reconcile_rules'
import { finding } from './veridian_reconcile_fixtures'

describe('veridian_reconcile_rules', () => {
  it('trie les plus graves d’abord, puis les plus récents', () => {
    const sorted = sortFindings([
      finding({ id: 'info', severity: 'info', last_seen_at: '2026-10-29T13:00:00Z' }),
      finding({ id: 'warn-old', severity: 'warning', last_seen_at: '2026-10-29T09:00:00Z' }),
      finding({ id: 'crit', severity: 'critical', last_seen_at: '2026-10-29T08:00:00Z' }),
      finding({ id: 'warn-new', severity: 'warning', last_seen_at: '2026-10-29T11:00:00Z' })
    ])
    expect(sorted.map((f) => f.id)).toEqual(['crit', 'warn-new', 'warn-old', 'info'])
  })

  it('compte par gravité sans les écarts résolus', () => {
    const counts = countBySeverity([
      finding({ severity: 'critical' }),
      finding({ severity: 'warning' }),
      finding({ severity: 'warning', resolved_at: '2026-10-29T13:00:00Z' })
    ])
    expect(counts).toEqual({ critical: 1, warning: 1, info: 0 })
  })

  it('un contrôle non abouti est isolé, jamais compté comme ok', () => {
    const checks = [
      { check: 'a', number: 1, title: 'A', status: 'ok' as const, count: 0, duration_ms: 1 },
      { check: 'b', number: 2, title: 'B', status: 'non_abouti' as const, count: 0, duration_ms: 1, error: 'table absente' }
    ]
    expect(notReached(checks).map((c) => c.check)).toEqual(['b'])
  })

  it('lit la preuve : tableaux joints, vides ignorés', () => {
    expect(evidenceLines({ count: 3, sample: ['a', 'b'], empty: [], none: null, text: '' })).toEqual([
      { key: 'count', value: '3' },
      { key: 'sample', value: 'a, b' }
    ])
  })

  it('n’applique qu’un écart ouvert qui a une action', () => {
    expect(canApply(finding())).toBe(true)
    expect(canApply(finding({ proposed_action: null }))).toBe(false)
    expect(canApply(finding({ resolved_at: '2026-10-29T13:00:00Z' }))).toBe(false)
  })

  it('reconnaît un écart réparé par le passage automatique, et lui seul', () => {
    const at = '2026-11-29T01:00:00Z'
    expect(isAutoApplied(finding({ resolved_at: at, resolved_by: 'auto', resolution: { how: 'applied_auto' } }))).toBe(true)
    expect(isAutoApplied(finding({ resolved_at: at, resolved_by: 'auto', resolution: { how: 'disappeared' } }))).toBe(false)
    expect(isAutoApplied(finding({ resolved_at: at, resolved_by: 'alice@x.fr', resolution: { how: 'applied_auto' } }))).toBe(false)
    expect(isAutoApplied(finding())).toBe(false)
  })

  it('liste les réparations automatiques, la plus récente d’abord', () => {
    const old = finding({ id: 'old', resolved_at: '2026-11-28T01:00:00Z', resolved_by: 'auto', resolution: { how: 'applied_auto' } })
    const recent = finding({ id: 'recent', resolved_at: '2026-11-29T01:00:00Z', resolved_by: 'auto', resolution: { how: 'applied_auto' } })
    const manual = finding({ id: 'manual', resolved_at: '2026-11-29T02:00:00Z', resolved_by: 'alice@x.fr', resolution: { how: 'applied' } })
    const now = new Date('2026-11-29T12:00:00Z')
    const older = finding({ id: 'older', resolved_at: '2026-11-28T13:00:00Z', resolved_by: 'auto', resolution: { how: 'applied_auto' } })
    expect(autoApplied([older, manual, recent], now).map((f) => f.id)).toEqual(['recent', 'older'])
    expect(autoApplied([old, manual, recent], now).map((f) => f.id)).toEqual(['recent'])
  })

  it('ne montre plus une réparation de plus de 24 h', () => {
    const now = new Date('2026-12-02T23:00:00Z')
    const hier = finding({ id: 'hier', resolved_at: '2026-12-01T21:07:00Z', resolved_by: 'auto', resolution: { how: 'applied_auto' } })
    const juste = finding({ id: 'juste', resolved_at: '2026-12-01T23:00:00Z', resolved_by: 'auto', resolution: { how: 'applied_auto' } })
    expect(autoApplied([hier, juste], now).map((f) => f.id)).toEqual(['juste'])
    expect(autoApplied([finding({ resolved_at: 'pas une date', resolved_by: 'auto', resolution: { how: 'applied_auto' } })], now)).toEqual([])
  })
})
