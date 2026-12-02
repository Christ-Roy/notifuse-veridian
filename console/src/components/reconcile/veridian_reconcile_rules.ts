import type { ReconcileCheck, ReconcileFinding, ReconcileSeverity } from '../../services/api/veridian_reconcile'

// Règles pures de la page « Écarts » : ordre, regroupement, lecture de la preuve.
// Aucune chaîne traduisible ici (les libellés sont rendus par les composants).

const SEVERITY_RANK: Record<ReconcileSeverity, number> = { critical: 3, warning: 2, info: 1 }

/** Les plus graves d'abord, puis les plus récemment constatés. */
export function sortFindings(findings: ReconcileFinding[]): ReconcileFinding[] {
  return [...findings].sort((a, b) => {
    const bySeverity = (SEVERITY_RANK[b.severity] ?? 0) - (SEVERITY_RANK[a.severity] ?? 0)
    if (bySeverity !== 0) return bySeverity
    return b.last_seen_at.localeCompare(a.last_seen_at)
  })
}

export function countBySeverity(findings: ReconcileFinding[]): Record<ReconcileSeverity, number> {
  const out: Record<ReconcileSeverity, number> = { critical: 0, warning: 0, info: 0 }
  for (const f of findings) {
    if (!f.resolved_at) out[f.severity] = (out[f.severity] ?? 0) + 1
  }
  return out
}

/** Contrôles qui n'ont pas pu conclure : à montrer, jamais à compter comme « ok ». */
export function notReached(checks: ReconcileCheck[]): ReconcileCheck[] {
  return checks.filter((c) => c.status === 'non_abouti')
}

export interface EvidenceLine {
  key: string
  value: string
}

/** Lignes de preuve lisibles : l'échantillon d'adresses et les nombres, sans le bruit. */
export function evidenceLines(evidence: Record<string, unknown>): EvidenceLine[] {
  const lines: EvidenceLine[] = []
  for (const [key, raw] of Object.entries(evidence ?? {})) {
    if (raw === null || raw === undefined || raw === '') continue
    if (Array.isArray(raw)) {
      if (raw.length === 0) continue
      lines.push({ key, value: raw.map((x) => (typeof x === 'object' ? JSON.stringify(x) : String(x))).join(', ') })
    } else if (typeof raw === 'object') {
      lines.push({ key, value: JSON.stringify(raw) })
    } else {
      lines.push({ key, value: String(raw) })
    }
  }
  return lines
}

/** Vrai quand l'action peut s'appliquer sans autre information. */
export function canApply(f: ReconcileFinding): boolean {
  return !f.resolved_at && !!f.proposed_action
}

/** Vrai quand le passage automatique (serveur, horaire) a réparé cet écart et l'a clos. */
export function isAutoApplied(f: ReconcileFinding): boolean {
  return !!f.resolved_at && f.resolved_by === 'auto' && f.resolution?.how === 'applied_auto'
}

/**
 * Fenêtre d'affichage des réparations automatiques. Le passage est horaire : 24 h montrent ce qui vient
 * d'être réparé. Sans borne, une réparation restait affichée pour toujours (Robert, 02/12/2026 : les cartes
 * « contacts classés aucune classe » du 01/12 donnaient l'air d'un problème ouvert après leur correction).
 */
export const AUTO_APPLIED_WINDOW_MS = 24 * 60 * 60 * 1000

/** Les écarts réparés automatiquement dans les dernières 24 h, les plus récemment réparés d'abord. */
export function autoApplied(findings: ReconcileFinding[], now: Date = new Date()): ReconcileFinding[] {
  const since = now.getTime() - AUTO_APPLIED_WINDOW_MS
  return findings
    .filter((f) => isAutoApplied(f) && Date.parse(f.resolved_at ?? '') >= since)
    .sort((a, b) => (b.resolved_at ?? '').localeCompare(a.resolved_at ?? ''))
}
