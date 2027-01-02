import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { App } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { DeleteWorkspaceSection } from './DeleteWorkspace'
import { workspaceService } from '../../services/api/workspace'
import type { Workspace } from '../../services/api/types'

vi.mock('../../services/api/workspace', () => ({ workspaceService: { delete: vi.fn() } }))

const workspace = { id: 'ws1', name: 'Atelier' } as Workspace

describe('DeleteWorkspaceSection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    i18n.loadAndActivate({ locale: 'en', messages: {} })
  })

  it('says what stops, what is kept, and never that the deletion is permanent', async () => {
    const onDeleteSuccess = vi.fn()
    vi.mocked(workspaceService.delete).mockResolvedValue({ status: 'success' } as never)
    const { container } = render(
      <I18nProvider i18n={i18n}>
        <App>
          <DeleteWorkspaceSection workspace={workspace} onDeleteSuccess={onDeleteSuccess} />
        </App>
      </I18nProvider>
    )
    expect(container.textContent).toContain('can be restored on request')
    expect(container.textContent).toContain('at least 30 days')
    expect(container.textContent).not.toMatch(/permanently|cannot be undone/i)

    const button = screen.getByRole('button')
    expect(button).toBeDisabled()
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'ws1' } })
    fireEvent.click(button)
    await waitFor(() => expect(onDeleteSuccess).toHaveBeenCalled())
    expect(workspaceService.delete).toHaveBeenCalledWith({ id: 'ws1' })
  })
})
