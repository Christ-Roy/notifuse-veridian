import { describe, it, expect, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import type { MailDraft } from '../../services/api/veridian_mail'
import { VeridianDraftList } from './veridian_draft_list'
import { renderMail } from './veridian_mail_test_utils'

const user = userEvent.setup({ delay: null })

const base: MailDraft = {
  id: 'prof-nord:1',
  profile_id: 'prof-nord',
  origin: 'humain',
  prepared_by_ai: false,
  source_message_id: 'm-1',
  from: 'contact@asd-nord.example',
  to: ['jean.martin@clinique-martin.example'],
  subject: 'Re: Devis',
  body_text: 'Bonjour,\nvoici le devis.',
  has_html: false,
  created_at: '2026-11-30T09:00:00Z',
  size_bytes: 120
}
const ia: MailDraft = { ...base, id: 'prof-nord:2', origin: 'ia', prepared_by_ai: true, to: ['marie@exemple.fr'], subject: 'Re: Info' }

describe('VeridianDraftList', () => {
  it('le badge « Préparé par l’IA » n’apparaît que sur un brouillon d’origine ia', () => {
    renderMail(<VeridianDraftList drafts={[base, ia]} onSelect={vi.fn()} />)
    const badges = screen.getAllByTestId('draft-ai-badge')
    expect(badges).toHaveLength(1)
    const iaItem = screen.getByText('marie@exemple.fr').closest('[data-testid="draft-item"]') as HTMLElement
    expect(within(iaItem).getByTestId('draft-ai-badge')).toHaveTextContent('Prepared by AI')
    const humanItem = screen.getByText('jean.martin@clinique-martin.example').closest('[data-testid="draft-item"]') as HTMLElement
    expect(within(humanItem).queryByTestId('draft-ai-badge')).toBeNull()
  })

  it('un clic sur une ligne rend son identifiant opaque, tel quel', async () => {
    const onSelect = vi.fn()
    renderMail(<VeridianDraftList drafts={[base, ia]} onSelect={onSelect} />)
    await user.click(screen.getByText('marie@exemple.fr'))
    expect(onSelect).toHaveBeenCalledWith('prof-nord:2')
  })

  it('liste vide : phrase d’état, pas de liste', () => {
    renderMail(<VeridianDraftList drafts={[]} onSelect={vi.fn()} />)
    expect(screen.getByText('No draft waiting for a reply.')).toBeInTheDocument()
    expect(screen.queryByTestId('draft-list')).toBeNull()
  })
})
