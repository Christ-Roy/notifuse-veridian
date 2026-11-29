import { describe, expect, it } from 'vitest'
import type { EmailBlock } from '../email_builder/types'
import {
  escapeTextKeepingLiquid,
  isRichTree,
  liquidPassagesOf,
  textToHtml,
  textToMjml,
  textToTree
} from './veridian_mode_switch'

// Arbre de depart : un en-tete (mj-head) et un corps vide.
const head = {
  id: 'mjml-1',
  type: 'mjml',
  children: [
    { id: 'head-1', type: 'mj-head', children: [] },
    { id: 'body-1', type: 'mj-body', children: [] }
  ]
} as unknown as EmailBlock

const bodyOf = (tree: EmailBlock) =>
  tree.children?.find((c) => c.type === 'mj-body') as EmailBlock & { children?: EmailBlock[] }

describe('escapeTextKeepingLiquid', () => {
  it('escapes a bare & and < outside Liquid', () => {
    expect(escapeTextKeepingLiquid('Tom & Jerry <3')).toBe('Tom &amp; Jerry &lt;3')
  })

  it('keeps the Liquid tags as written, including a < or && inside them', () => {
    expect(
      escapeTextKeepingLiquid('{% if a < 3 && b %}x{% endif %} {{ contact.first_name }}')
    ).toBe('{% if a < 3 && b %}x{% endif %} {{ contact.first_name }}')
  })
})

describe('textToHtml', () => {
  it('makes one paragraph per blank-line block and <br> for a line break', () => {
    expect(textToHtml('Bonjour {{ contact.first_name }},\nmerci\n\nA bientot')).toBe(
      '<p>Bonjour {{ contact.first_name }},<br>merci</p><p>A bientot</p>'
    )
  })

  it('returns an empty string for an empty body', () => {
    expect(textToHtml('   \n  ')).toBe('')
  })
})

describe('textToMjml', () => {
  it('wraps the text in one mj-text, in a section and a column', () => {
    const mjml = textToMjml('Hello {{ contact.first_name }}')
    expect(mjml).toContain('<mjml>')
    expect(mjml).toContain('<mj-text><p>Hello {{ contact.first_name }}</p></mj-text>')
    expect(mjml.indexOf('<mj-section>')).toBeLessThan(mjml.indexOf('<mj-column>'))
  })

  it('keeps the Liquid of the text as written', () => {
    expect(textToMjml('{% if a < 3 %}few{% endif %}')).toContain('{% if a < 3 %}few{% endif %}')
  })
})

describe('textToTree', () => {
  it('replaces the body by one section holding the text, and keeps the head', () => {
    const tree = textToTree('Hello', head)
    expect(tree.children?.[0].type).toBe('mj-head')
    const sections = bodyOf(tree).children ?? []
    expect(sections).toHaveLength(1)
    const text = sections[0].children?.[0].children?.[0] as EmailBlock & { content?: string }
    expect(text.type).toBe('mj-text')
    expect(text.content).toBe('<p>Hello</p>')
  })

  it('gives every block its own id', () => {
    const tree = textToTree('a\n\nb', head)
    const ids = JSON.stringify(tree).match(/"id":"[^"]+"/g) ?? []
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('does not change the base tree it was given', () => {
    const before = JSON.stringify(head)
    textToTree('Hello', head)
    expect(JSON.stringify(head)).toBe(before)
  })
})

describe('liquidPassagesOf', () => {
  it('lists the mj-liquid blocks of a tree, in order, found at any depth', () => {
    const tree = {
      id: 'm',
      type: 'mjml',
      children: [
        {
          id: 'b',
          type: 'mj-body',
          children: [
            { id: 'l1', type: 'mj-liquid', content: ' {% if vip %}x{% endif ' },
            {
              id: 's',
              type: 'mj-section',
              children: [{ id: 'l2', type: 'mj-liquid', content: '{{ a }}' }]
            }
          ]
        }
      ]
    } as unknown as EmailBlock
    expect(liquidPassagesOf(tree)).toEqual(['{% if vip %}x{% endif', '{{ a }}'])
  })
})

describe('isRichTree', () => {
  it('is false for a body without sections, true once a section holds a block', () => {
    expect(isRichTree(head)).toBe(false)
    expect(isRichTree(textToTree('Hello', head))).toBe(true)
  })
})
