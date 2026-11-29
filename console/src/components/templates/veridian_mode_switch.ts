// Passage d'un modele d'un mode d'edition a l'autre (Texte, Visuel, Code MJML).
// Fonctions pures : aucune ecriture ici, le changement ne prend effet qu'a l'enregistrement.
import type { EmailBlock } from '../email_builder/types'

// Une balise Liquid (variable ou logique) se garde telle quelle : le texte qui l'entoure seul s'echappe.
const LIQUID_TAG = /(\{\{[\s\S]*?\}\}|\{%[\s\S]*?%\})/

/** Echappe & < > hors balises Liquid, pour un texte mis dans un mj-text. */
export function escapeTextKeepingLiquid(text: string): string {
  return text
    .split(LIQUID_TAG)
    .map((part, index) =>
      index % 2 === 1 ? part : part.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    )
    .join('')
}

/** Texte brut -> HTML d'un mj-text : un paragraphe par bloc separe d'une ligne vide, <br> pour un saut. */
export function textToHtml(text: string): string {
  const trimmed = text.trim()
  if (!trimmed) return ''
  return trimmed
    .split(/\n\s*\n/)
    .map((paragraph) =>
      `<p>${escapeTextKeepingLiquid(paragraph.trim()).split('\n').map((line) => line.trim()).join('<br>')}</p>`
    )
    .join('')
}

/** Texte brut -> MJML complet, le texte dans un seul mj-text (section, colonne). */
export function textToMjml(text: string): string {
  return [
    '<mjml>',
    '  <mj-body>',
    '    <mj-section>',
    '      <mj-column>',
    `        <mj-text>${textToHtml(text)}</mj-text>`,
    '      </mj-column>',
    '    </mj-section>',
    '  </mj-body>',
    '</mjml>',
    ''
  ].join('\n')
}

let blockCounter = 0
const newId = (): string => {
  blockCounter += 1
  return `${Date.now().toString(36)}-${blockCounter}-${Math.random().toString(36).slice(2, 7)}`
}

const withFreshIds = (block: EmailBlock): EmailBlock => {
  const children = (block as { children?: EmailBlock[] }).children
  const copy = { ...block, id: newId() }
  return (
    children ? { ...copy, children: children.map(withFreshIds) } : copy
  ) as unknown as EmailBlock
}

/**
 * Texte brut -> arbre visuel : l'en-tete de `base` gardé, le corps remplacé par une section
 * qui porte le texte dans un seul mj-text. `base` n'est pas modifie.
 */
export function textToTree(text: string, base: EmailBlock): EmailBlock {
  const cloned = withFreshIds(JSON.parse(JSON.stringify(base)) as EmailBlock)
  const children = [...((cloned as { children?: EmailBlock[] }).children ?? [])] as EmailBlock[]
  const section = {
    id: newId(),
    type: 'mj-section',
    children: [
      {
        id: newId(),
        type: 'mj-column',
        children: [{ id: newId(), type: 'mj-text', content: textToHtml(text) }]
      }
    ]
  } as unknown as EmailBlock
  const body = { id: newId(), type: 'mj-body', children: [section] } as unknown as EmailBlock
  const bodyIndex = children.findIndex((c) => c.type === 'mj-body')
  if (bodyIndex >= 0) {
    children[bodyIndex] = body
  } else {
    children.push(body)
  }
  return { ...cloned, children } as unknown as EmailBlock
}

/** Les passages Liquid d'un arbre (blocs mj-liquid), dans l'ordre : ce qu'un import garde en code. */
export function liquidPassagesOf(tree: EmailBlock): string[] {
  const found: string[] = []
  const walk = (block: EmailBlock) => {
    if (block.type === 'mj-liquid') {
      found.push(((block as { content?: string }).content ?? '').trim())
    }
    ;((block as { children?: EmailBlock[] }).children ?? []).forEach(walk)
  }
  walk(tree)
  return found
}

/** Vrai si le corps de l'arbre contient au moins une section avec un bloc : un modele riche. */
export function isRichTree(tree: EmailBlock): boolean {
  const body = (tree.children ?? []).find((c) => c.type === 'mj-body') as
    | (EmailBlock & { children?: EmailBlock[] })
    | undefined
  return (body?.children ?? []).some((section) => (section.children ?? []).length > 0)
}
