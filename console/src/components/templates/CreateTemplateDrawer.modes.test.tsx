import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from 'antd'

// Les editeurs lourds ne servent pas a ces tests : on teste le choix du mode et les confirmations.
vi.mock('../email_builder/EmailBuilder', () => ({ default: () => null }))
vi.mock('../email_builder/MjmlCodeEditor', () => ({
  default: () => null,
  STARTER_TEMPLATE: '<mjml></mjml>'
}))
vi.mock('../email_builder/EmailAIAssistant', () => ({ EmailAIAssistant: () => null }))
vi.mock('../../contexts/AuthContext', () => ({ useAuth: () => ({ refreshWorkspaces: vi.fn() }) }))
vi.mock('../../services/api/template', async (orig) => ({
  ...(await orig<typeof import('../../services/api/template')>()),
  templatesApi: {
    list: vi.fn().mockResolvedValue({ templates: [] }),
    get: vi.fn().mockRejectedValue(new Error('404')),
    create: vi.fn().mockResolvedValue({}),
    update: vi.fn(),
    delete: vi.fn(),
    compile: vi.fn().mockResolvedValue({ mjml: '<mjml>GENERE</mjml>', html: '' })
  }
}))

import { CreateTemplateDrawer } from './CreateTemplateDrawer'
import { templatesApi } from '../../services/api/template'
import { textToTree } from './veridian_mode_switch'
import type { EmailBlock } from '../email_builder/types'

const workspace = {
  id: 'ws1',
  name: 'WS',
  settings: { languages: [], default_language: 'en' },
  integrations: []
} as never

const head = {
  id: 'mjml-1',
  type: 'mjml',
  children: [
    { id: 'head-1', type: 'mj-head', children: [] },
    { id: 'body-1', type: 'mj-body', children: [] }
  ]
} as unknown as EmailBlock

const richTree = textToTree('Bonjour', head)

const visualTemplate = {
  id: 'rich',
  name: 'Riche',
  category: 'marketing',
  test_data: {},
  email: {
    editor_mode: 'visual',
    subject: 'Objet',
    compiled_preview: '',
    visual_editor_tree: richTree,
    plain_text_only: false
  },
  translations: {}
} as never

const textTemplate = {
  id: 'texte',
  name: 'Texte',
  category: 'marketing',
  test_data: {},
  email: {
    editor_mode: 'visual',
    plain_text_only: true,
    text: 'Bonjour {{ contact.first_name }}',
    subject: 'Objet',
    compiled_preview: '',
    visual_editor_tree: head
  },
  translations: {}
} as never

const codeTemplate = (mjml: string) =>
  ({
    id: 'code',
    name: 'Code',
    category: 'marketing',
    test_data: {},
    email: {
      editor_mode: 'code',
      mjml_source: mjml,
      subject: 'Objet',
      compiled_preview: '',
      visual_editor_tree: head,
      plain_text_only: false
    },
    translations: {}
  }) as never

const SIMPLE_MJML =
  '<mjml><mj-body><mj-section><mj-column><mj-text>Salut</mj-text></mj-column></mj-section></mj-body></mjml>'
const LIQUID_BETWEEN_BLOCKS_MJML =
  '<mjml><mj-body><mj-section><mj-column><mj-text>Salut</mj-text></mj-column></mj-section>' +
  '{% if contact.vip %}<mj-section><mj-column><mj-text>VIP</mj-text></mj-column></mj-section>{% endif %}' +
  '</mj-body></mjml>'

const renderDrawer = (template: unknown) =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <App>
        <CreateTemplateDrawer
          workspace={workspace}
          template={template as never}
          buttonContent="Ouvrir"
        />
      </App>
    </QueryClientProvider>
  )

const openDrawer = async () => {
  fireEvent.click(screen.getByText('Ouvrir'))
  await screen.findByTestId('template-editor-mode')
}

const modeRadio = (label: 'Text' | 'Visual' | 'Code (MJML)') =>
  within(screen.getByTestId('template-editor-mode')).getByLabelText(label) as HTMLInputElement

const checkedMode = () =>
  (['Text', 'Visual', 'Code (MJML)'] as const).find((l) => modeRadio(l).checked)

// La confirmation d'antd (Modal.confirm) : le tiroir, lui aussi, a le role dialog, on ne le prend pas.
const confirmBox = (): HTMLElement | null => document.querySelector<HTMLElement>('.ant-modal-confirm')

const waitForConfirm = async (): Promise<HTMLElement> => {
  await waitFor(() => expect(confirmBox()).not.toBeNull())
  return confirmBox() as HTMLElement
}

describe('CreateTemplateDrawer : le mode reste changeable sur un modele existant', () => {
  beforeEach(() => {
    vi.mocked(templatesApi.compile).mockClear()
  })

  it('ne verrouille pas le selecteur de mode sur un modele enregistre', async () => {
    renderDrawer(visualTemplate)
    await openDrawer()
    for (const label of ['Text', 'Visual', 'Code (MJML)'] as const) {
      expect(modeRadio(label).disabled).toBe(false)
    }
  })

  it('demande confirmation avant de passer un modele riche en Texte, et ne change rien si on annule', async () => {
    renderDrawer(visualTemplate)
    await openDrawer()
    fireEvent.click(modeRadio('Text'))
    const dialog = await waitForConfirm()
    expect(dialog.textContent).toMatch(/duplicat/i)
    fireEvent.click(within(dialog).getByRole('button', { name: /annuler|cancel/i }))
    await waitFor(() => expect(confirmBox()).toBeNull())
    expect(checkedMode()).toBe('Visual')
  })

  it('passe un modele Texte en visuel sans confirmation', async () => {
    renderDrawer(textTemplate)
    await openDrawer()
    expect(checkedMode()).toBe('Text')
    fireEvent.click(modeRadio('Visual'))
    await waitFor(() => expect(checkedMode()).toBe('Visual'))
    expect(confirmBox()).toBeNull()
  })

  it('passe un MJML simple de Code en Visuel sans confirmation', async () => {
    renderDrawer(codeTemplate(SIMPLE_MJML))
    await openDrawer()
    expect(checkedMode()).toBe('Code (MJML)')
    fireEvent.click(modeRadio('Visual'))
    await waitFor(() => expect(checkedMode()).toBe('Visual'))
    expect(confirmBox()).toBeNull()
  })

  it('annonce les passages Liquid gardes en blocs Liquid avant de passer de Code en Visuel', async () => {
    renderDrawer(codeTemplate(LIQUID_BETWEEN_BLOCKS_MJML))
    await openDrawer()
    fireEvent.click(modeRadio('Visual'))
    const dialog = await waitForConfirm()
    expect(dialog.textContent).toMatch(/Liquid/)
    // Annuler : on reste en code, le MJML n'a pas bouge.
    fireEvent.click(within(dialog).getByRole('button', { name: /annuler|cancel/i }))
    await waitFor(() => expect(confirmBox()).toBeNull())
    expect(checkedMode()).toBe('Code (MJML)')
  })

  it('genere le MJML depuis l\'arbre pour un passage de Visuel a Code', async () => {
    renderDrawer(visualTemplate)
    await openDrawer()
    fireEvent.click(modeRadio('Code (MJML)'))
    await waitFor(() => expect(checkedMode()).toBe('Code (MJML)'))
    expect(templatesApi.compile).toHaveBeenCalledWith(
      expect.objectContaining({ visual_editor_tree: expect.anything(), preserve_liquid: true })
    )
  })
})
