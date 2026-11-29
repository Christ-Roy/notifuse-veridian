import type { ProspectionSequence, ProspectionStage } from '../../services/api/veridian_prospection'

// Effectif minimal (envois d'une étape) avant de comparer des taux et de désigner un meilleur
// modèle. Sous ce seuil, le taux s'affiche mais n'est jamais mis en avant.
export const MIN_SAMPLE_FOR_RATE = 100

// Étape d'un nœud : chaque nœud email appartient à une seule étape (A/B compris, les variantes
// se rejoignent à la même étape). Pas d'étape connue : undefined.
export function stageForNode(sequence: ProspectionSequence | undefined, nodeId: string): ProspectionStage | undefined {
  return sequence?.stages.find((stage) => stage.node_ids.includes(nodeId))
}

// « J+5 · Relance 1 ». Sans étape, le nom seul ; sans nom de modèle, le libellé générique.
export function emailNodeTitle(stageLabel: string | undefined, templateName: string | undefined, fallback: string): string {
  const name = templateName?.trim() || fallback
  return stageLabel ? `${stageLabel} · ${name}` : name
}

// Taux de réponse humaine en pourcentage (0 à 100). null sans envoi.
export function replyRatePercent(replies: number, sent: number): number | null {
  return sent > 0 ? (replies / sent) * 100 : null
}

// Objet d'un modèle lisible dans le flux : sans les balises Liquid de logique ({% … %}), qui n'ont rien à montrer
// (29/11/2026 : « {% assign n=contact.custom_str… » s'affichait sur l'étape J0). Les variables {{ … }} restent.
export function readableSubject(subject: string | undefined): string | undefined {
  const s = (subject ?? '').replace(/\{%-?[\s\S]*?-?%\}/g, '').replace(/\s+/g, ' ').trim()
  return s || undefined
}

const DELAY_UNITS: Record<string, 'minute' | 'hour' | 'day' | 'week' | 'month'> = {
  minute: 'minute', minutes: 'minute', hour: 'hour', hours: 'hour', day: 'day', days: 'day',
  week: 'week', weeks: 'week', month: 'month', months: 'month'
}

// Durée d'un délai dans la langue de l'interface (« 3 jours », « 3 days »). Unité inconnue : le nombre et l'unité bruts.
export function delayLabel(duration: number, unit: string | undefined, locale: string): string | undefined {
  if (!(duration > 0)) return undefined
  const u = DELAY_UNITS[(unit ?? '').toLowerCase()]
  if (!u) return `${duration} ${unit ?? ''}`.trim()
  try {
    return new Intl.NumberFormat(locale, { style: 'unit', unit: u, unitDisplay: 'long' }).format(duration)
  } catch {
    return `${duration} ${unit}`
  }
}

// Compteur dans la langue de l'interface (« 3 460 » en français, « 3,460 » en anglais).
export function formatCount(value: number | string | undefined, locale: string): string {
  const n = Number(value)
  if (!Number.isFinite(n)) return String(value ?? '')
  try {
    return new Intl.NumberFormat(locale).format(n)
  } catch {
    return String(n)
  }
}

// Rangées espacées d'au moins `gap` : chaque hauteur distincte devient une rangée, dans le même ordre, x inchangés.
// layoutNodes peut garder les hauteurs d'origine (nœuds hors arbre) : sur un flux réel, les nœuds se recouvraient
// encore avec un espacement de 300 demandé (capture prod, 29/11/2026).
export function spreadRows<T extends { position: { x: number; y: number } }>(nodes: T[], gap: number): T[] {
  const ys = [...new Set(nodes.map((n) => n.position.y))].sort((a, b) => a - b)
  if (ys.length === 0) return nodes
  const row = new Map(ys.map((y, i) => [y, ys[0] + i * gap]))
  return nodes.map((n) => ({ ...n, position: { x: n.position.x, y: row.get(n.position.y) ?? n.position.y } }))
}

// Rangées empilées selon la hauteur RÉELLE de leurs nœuds (mesurée par React Flow) : un nœud de mail avec ses réponses
// est presque deux fois plus haut qu'un délai, un écart uniforme les faisait se toucher (capture prod, 29/11/2026, 23:49).
// Rangée suivante = haut de la rangée + plus grande hauteur mesurée de la rangée + `gap`. Hauteur inconnue : `fallback`.
export function stackRows<T extends { id: string; position: { x: number; y: number } }>(
  nodes: T[],
  heightOf: (id: string) => number | undefined,
  gap: number,
  fallback: number
): T[] {
  const ys = [...new Set(nodes.map((n) => n.position.y))].sort((a, b) => a - b)
  if (ys.length === 0) return nodes
  const row = new Map<number, number>()
  let y = ys[0]
  for (const ry of ys) {
    row.set(ry, y)
    const h = Math.max(...nodes.filter((n) => n.position.y === ry).map((n) => heightOf(n.id) ?? fallback))
    y += h + gap
  }
  return nodes.map((n) => ({ ...n, position: { x: n.position.x, y: row.get(n.position.y) ?? n.position.y } }))
}
