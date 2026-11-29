import { describe, it, expect, afterEach } from 'vitest'
import { render, fireEvent, act, cleanup } from '@testing-library/react'
import { Button, Tooltip } from 'antd'

import { veridianCloseTooltipOnClick } from './veridian_tooltip_click'

// 29/11/2026 : une infobulle restait affichée après le clic sur son bouton (tiroir ouvert par-dessus, aucun
// mouseleave). Le garde simule la sortie du curseur du bouton cliqué : l'infobulle se ferme.

const visibles = () => document.querySelectorAll('.ant-tooltip:not(.ant-tooltip-hidden)').length

const wait = (ms: number) => act(() => new Promise((r) => setTimeout(r, ms)))

describe('veridianCloseTooltipOnClick', () => {
  afterEach(() => {
    document.removeEventListener('click', veridianCloseTooltipOnClick, true)
    cleanup()
  })

  it('sans le garde, l\'infobulle reste ouverte après le clic (le défaut reproduit)', async () => {
    const { getByRole } = render(
      <Tooltip title="Voir les statistiques du flux" mouseEnterDelay={0} mouseLeaveDelay={0}>
        <Button>stats</Button>
      </Tooltip>
    )
    fireEvent.mouseEnter(getByRole('button'))
    await wait(50)
    expect(visibles()).toBe(1)
    fireEvent.click(getByRole('button'))
    await wait(300)
    expect(visibles()).toBe(1)
  })

  it('avec le garde, le clic ferme l\'infobulle', async () => {
    document.addEventListener('click', veridianCloseTooltipOnClick, true)
    const { getByRole } = render(
      <Tooltip title="Voir les statistiques du flux" mouseEnterDelay={0} mouseLeaveDelay={0}>
        <Button>stats</Button>
      </Tooltip>
    )
    fireEvent.mouseEnter(getByRole('button'))
    await wait(50)
    expect(visibles()).toBe(1)
    fireEvent.click(getByRole('button'))
    await wait(300)
    expect(visibles()).toBe(0)
  })

  it('un clic sans infobulle ouverte ne fait rien', () => {
    document.addEventListener('click', veridianCloseTooltipOnClick, true)
    const { getByRole } = render(<Button>seul</Button>)
    expect(() => fireEvent.click(getByRole('button'))).not.toThrow()
  })
})
