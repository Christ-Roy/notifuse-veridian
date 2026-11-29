import { describe, it, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'

import { AutomationFlowViewer } from './AutomationFlowViewer'
import { spreadRows, stackRows } from './veridian_flow_labels'

// 29/11/2026 : « Voir les statistiques du flux » plantait sur toutes les automations (props is not defined),
// et rien ne rendait le visualiseur : ce test le rend, avec et sans espace, comme le tiroir de la carte.
i18n.loadAndActivate({ locale: 'en', messages: {} })

// jsdom n'a pas ResizeObserver, dont React Flow a besoin pour mesurer le panneau.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver

vi.mock('../../services/api/veridian_prospection', () => ({
  prospectionStatsService: { get: vi.fn().mockResolvedValue({ sequences: [] }) }
}))

const automation = {
  id: 'a1',
  name: 'Séquence test',
  status: 'live',
  root_node_id: 'n1',
  nodes: [
    { id: 'n1', type: 'trigger', config: {}, next_node_id: 'n2', position: { x: 0, y: 0 } },
    { id: 'n2', type: 'delay', config: { duration: 2, unit: 'days' }, position: { x: 0, y: 100 } }
  ]
} as never

const renderViewer = (props: Partial<React.ComponentProps<typeof AutomationFlowViewer>> = {}) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <I18nProvider i18n={i18n}>
        <AutomationFlowViewer automation={automation} nodeStats={null} {...props} />
      </I18nProvider>
    </QueryClientProvider>
  )
}

describe('AutomationFlowViewer (statistiques du flux)', () => {
  it('se rend sans espace ni modèles', () => {
    expect(() => renderViewer()).not.toThrow()
    expect(screen.queryByText('Something went wrong!')).toBeNull()
  })

  it('se rend avec un espace et des modèles, comme depuis la carte', () => {
    const workspace = { id: 'ws1', name: 'animalsd', settings: { timezone: 'Europe/Paris' } } as never
    expect(() => renderViewer({ workspace, templates: [], canEditTemplates: true })).not.toThrow()
  })
})

describe('spreadRows (rangées du visualiseur)', () => {
  it('espace chaque rangée distincte de l\'écart demandé, ordre et x gardés', () => {
    const nodes = [
      { id: 'a', position: { x: 10, y: 50 } },
      { id: 'b', position: { x: 10, y: 136 } },
      { id: 'c', position: { x: 90, y: 136 } },
      { id: 'd', position: { x: 10, y: 222 } }
    ]
    const out = spreadRows(nodes, 300)
    expect(out.map((n) => n.position.y)).toEqual([50, 350, 350, 650])
    expect(out.map((n) => n.position.x)).toEqual([10, 10, 90, 10])
  })
})

describe('stackRows (rangées selon la hauteur mesurée)', () => {
  it('chaque rangée commence sous la plus haute de la précédente, plus la marge ; x gardés', () => {
    // Capture prod 29/11, 23:49 : un mail avec ses réponses (~300) touchait le délai suivant avec un écart uniforme.
    const nodes = [
      { id: 'mail', position: { x: 10, y: 0 } },
      { id: 'delai', position: { x: 10, y: 300 } },
      { id: 'mail2', position: { x: 10, y: 600 } },
      { id: 'branche', position: { x: 90, y: 600 } }
    ]
    const h: Record<string, number> = { mail: 310, delai: 170, mail2: 250, branche: 120 }
    const out = stackRows(nodes, (id) => h[id], 50, 200)
    expect(out.map((n) => n.position.y)).toEqual([0, 360, 580, 580])
    expect(out.map((n) => n.position.x)).toEqual([10, 10, 10, 90])
  })

  it('hauteur inconnue : la valeur de repli', () => {
    const out = stackRows([{ id: 'a', position: { x: 0, y: 5 } }, { id: 'b', position: { x: 0, y: 9 } }], () => undefined, 10, 100)
    expect(out.map((n) => n.position.y)).toEqual([5, 115])
  })
})
