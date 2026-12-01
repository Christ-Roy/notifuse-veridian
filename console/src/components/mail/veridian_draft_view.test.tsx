import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

vi.mock('../../router', () => ({ router: { navigate: vi.fn() } }))
vi.mock('../../services/api/veridian_mail', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api/veridian_mail')>()
  return {
    ...actual,
    mailService: {
      ...actual.mailService,
      get: vi.fn(),
      reply: vi.fn(),
      drafts: { ...actual.mailService.drafts, delete: vi.fn() }
    }
  }
})

import { ApiError } from '../../services/api/client'
import { mailService, type MailDraft } from '../../services/api/veridian_mail'
import { inboxFixture, MAILBOXES, WS } from './veridian_mail_fixtures'
import { VeridianDraftView } from './veridian_draft_view'
import { renderMail } from './veridian_mail_test_utils'

const user = userEvent.setup({ delay: null })
const { reply } = inboxFixture()

const draft: MailDraft = {
  id: 'prof-nord:42',
  profile_id: 'prof-nord',
  origin: 'ia',
  prepared_by_ai: true,
  source_message_id: 'm-reply',
  from: 'contact@asd-nord.example',
  to: ['jean.martin@clinique-martin.example'],
  subject: 'Re: Compléments articulaires pour votre clinique',
  body_text: 'Bonjour Docteur, jeudi 10h vous convient ?',
  has_html: false,
  created_at: '2026-11-30T09:00:00Z',
  size_bytes: 80
}

const renderDraft = (over: Partial<MailDraft> = {}, onDeleted = vi.fn()) =>
  renderMail(
    <VeridianDraftView workspaceId={WS} draft={{ ...draft, ...over }} mailboxes={MAILBOXES} onDeleted={onDeleted} />
  )

describe('VeridianDraftView : relire puis envoyer un brouillon', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(mailService.get).mockResolvedValue(reply)
    vi.mocked(mailService.drafts.delete).mockResolvedValue({ deleted: true, id: draft.id })
  })

  it('le composeur s’ouvre prérempli avec le texte du brouillon, et le badge IA est visible', async () => {
    renderDraft()
    expect(await screen.findByTestId('reply-text')).toHaveValue('Bonjour Docteur, jeudi 10h vous convient ?')
    expect(screen.getByTestId('reply-subject')).toHaveValue('Re: Compléments articulaires pour votre clinique')
    expect(screen.getByTestId('draft-ai-badge')).toHaveTextContent('Prepared by AI')
  })

  it('envoi réussi : même confirmation que pour une réponse, puis le brouillon est supprimé', async () => {
    vi.mocked(mailService.reply).mockResolvedValue({ message_id: 'ws_x', status: 'sending', thread_id: 'th-1' })
    renderDraft()
    await screen.findByTestId('reply-text')
    await user.click(screen.getByRole('button', { name: /Review and send/ }))
    expect(mailService.reply).not.toHaveBeenCalled()
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(mailService.drafts.delete).toHaveBeenCalledTimes(1))
    expect(mailService.reply).toHaveBeenCalledWith(
      expect.objectContaining({ in_reply_to_message: 'm-reply', text: 'Bonjour Docteur, jeudi 10h vous convient ?', profile_id: 'prof-nord' })
    )
    expect(mailService.drafts.delete).toHaveBeenCalledWith(WS, 'prof-nord:42')
    expect(await screen.findByTestId('draft-sent')).toBeInTheDocument()
  })

  it('envoi refusé : le brouillon reste, rien n’est supprimé', async () => {
    vi.mocked(mailService.reply).mockRejectedValue(new ApiError('panne', 503))
    renderDraft()
    await screen.findByTestId('reply-text')
    await user.click(screen.getByRole('button', { name: /Review and send/ }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(mailService.reply).toHaveBeenCalledTimes(1))
    await new Promise((r) => setTimeout(r, 0))
    expect(mailService.drafts.delete).not.toHaveBeenCalled()
    expect(screen.queryByTestId('draft-sent')).toBeNull()
  })

  it('supprimer : confirmation d’abord, puis suppression et désélection', async () => {
    const onDeleted = vi.fn()
    renderDraft({}, onDeleted)
    await user.click(await screen.findByTestId('draft-delete'))
    expect(mailService.drafts.delete).not.toHaveBeenCalled()
    const pop = await screen.findByRole('tooltip')
    await user.click(within(pop).getByRole('button', { name: 'Delete the draft' }))
    await waitFor(() => expect(onDeleted).toHaveBeenCalledTimes(1))
    expect(mailService.drafts.delete).toHaveBeenCalledWith(WS, 'prof-nord:42')
  })

  it('brouillon sans message d’origine : aucun composeur, seule la suppression reste', async () => {
    renderDraft({ source_message_id: undefined })
    expect(await screen.findByText(/not attached to a received mail/)).toBeInTheDocument()
    expect(screen.queryByTestId('reply-text')).toBeNull()
    expect(screen.getByTestId('draft-delete')).toBeEnabled()
  })
})
