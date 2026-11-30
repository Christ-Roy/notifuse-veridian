import { describe, it, expect, vi, beforeEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

vi.mock('../../router', () => ({ router: { navigate: vi.fn() } }))
vi.mock('../../services/api/veridian_mail', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api/veridian_mail')>()
  return { ...actual, mailService: { ...actual.mailService, reply: vi.fn(), send: vi.fn() } }
})

import { mailService } from '../../services/api/veridian_mail'
import { attachProblem, humanSize, toMailAttachments, MAIL_ATTACH_MAX_FILE_BYTES } from './veridian_mail_attach_files'
import { inboxFixture, MAILBOXES, WS } from './veridian_mail_fixtures'
import { VeridianMailReply } from './veridian_mail_reply'
import { VeridianMailCompose } from './veridian_mail_compose'
import { renderMail } from './veridian_mail_test_utils'

// 30/11/2026 (Robert : « il faut qu'on puisse mettre des pièces jointes dans les mails quand on utilise la boîte notifuse »).
const user = userEvent.setup({ delay: null, applyAccept: false })
const fichier = (name: string, size: number, type = 'application/pdf') => {
  const f = new File(['x'], name, { type })
  Object.defineProperty(f, 'size', { value: size })
  return f
}

describe('règles des pièces jointes (les mêmes que le serveur)', () => {
  it('refuse un exécutable, un fichier de plus de 3 Mo, plus de 10 Mo en tout et plus de 20 fichiers', () => {
    expect(attachProblem([], fichier('devis.pdf', 1000))).toBeNull()
    expect(attachProblem([], fichier('facture.EXE', 10))).toEqual({ kind: 'blocked', name: 'facture.EXE', ext: '.exe' })
    expect(attachProblem([], fichier('gros.pdf', MAIL_ATTACH_MAX_FILE_BYTES + 1))?.kind).toBe('too_big')
    const quatre = [1, 2, 3].map((i) => fichier(`p${i}.pdf`, 3 * 1024 * 1024))
    expect(attachProblem(quatre, fichier('p4.pdf', 2 * 1024 * 1024))?.kind).toBe('total')
    const vingt = Array.from({ length: 20 }, (_, i) => fichier(`f${i}.txt`, 1))
    expect(attachProblem(vingt, fichier('f21.txt', 1))?.kind).toBe('too_many')
  })

  it('tailles lisibles', () => {
    expect(humanSize(512).replace(/\s/g, ' ')).toBe('512 o')
    expect(humanSize(1536).replace(/\s/g, ' ')).toBe('1,5 ko')
    expect(humanSize(2.5 * 1024 * 1024).replace(/\s/g, ' ')).toBe('2,5 Mo')
  })

  it('le contenu part en base64, avec son nom et son type', async () => {
    const [a] = await toMailAttachments([new File(['Bonjour'], 'note.txt', { type: 'text/plain' })])
    expect(a).toEqual({ filename: 'note.txt', content: btoa('Bonjour'), content_type: 'text/plain' })
  })
})

describe('joindre un fichier depuis la boîte', () => {
  beforeEach(() => vi.clearAllMocks())

  it('une réponse emporte ses pièces jointes, listées dans la confirmation ; une pièce se retire', async () => {
    vi.mocked(mailService.reply).mockResolvedValue({ message_id: 'ws_x', status: 'sending', thread_id: 't' })
    const { reply } = inboxFixture()
    renderMail(<VeridianMailReply workspaceId={WS} message={reply} mailboxes={MAILBOXES} />)
    await user.click(screen.getByRole('button', { name: /Reply/ }))
    await user.type(screen.getByTestId('reply-text'), 'Ci-joint le devis.')
    const input = screen.getByTestId('reply-attachments-input')
    await user.upload(input, [new File(['%PDF'], 'devis.pdf', { type: 'application/pdf' }), new File(['a'], 'brouillon.txt', { type: 'text/plain' })])
    const liste = screen.getByTestId('reply-attachments-list')
    expect(liste).toHaveTextContent('devis.pdf')
    await user.click(within(liste).getByRole('button', { name: 'Remove brouillon.txt' }))
    expect(liste).not.toHaveTextContent('brouillon.txt')
    await user.click(screen.getByRole('button', { name: /Review and send/ }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByTestId('reply-confirm-attachments')).toHaveTextContent('devis.pdf')
    await user.click(within(dialog).getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(mailService.reply).toHaveBeenCalledTimes(1))
    expect(vi.mocked(mailService.reply).mock.calls[0][0].attachments).toEqual([
      { filename: 'devis.pdf', content: btoa('%PDF'), content_type: 'application/pdf' }
    ])
  })

  it('un exécutable est refusé avec la raison, rien n’est ajouté', async () => {
    const { reply } = inboxFixture()
    renderMail(<VeridianMailReply workspaceId={WS} message={reply} mailboxes={MAILBOXES} />)
    await user.click(screen.getByRole('button', { name: /Reply/ }))
    await user.upload(screen.getByTestId('reply-attachments-input'), new File(['MZ'], 'facture.exe'))
    expect(screen.getByTestId('reply-attachments-problem')).toHaveTextContent('facture.exe: this file type (.exe) cannot be sent by email.')
    expect(screen.queryByTestId('reply-attachments-list')).toBeNull()
  })

  it('un nouveau message emporte ses pièces jointes', async () => {
    vi.mocked(mailService.send).mockResolvedValue({ message_id: 'ws_y', status: 'sent', thread_id: 't' })
    renderMail(<VeridianMailCompose workspaceId={WS} to="paul@cabinet.example" mailboxes={MAILBOXES.filter((m) => m.profile_id).slice(0, 1)} onClose={vi.fn()} />)
    await user.type(await screen.findByTestId('compose-subject'), 'Votre devis')
    await user.type(screen.getByTestId('compose-text'), 'Ci-joint.')
    await user.upload(screen.getByTestId('compose-attachments-input'), new File(['%PDF'], 'devis.pdf', { type: 'application/pdf' }))
    await user.click(screen.getByRole('button', { name: /Review and send/ }))
    await screen.findByText('Send this message?')
    const dialog = screen.getAllByRole('dialog').at(-1) as HTMLElement
    expect(within(dialog).getByTestId('compose-confirm-attachments')).toHaveTextContent('devis.pdf')
    await user.click(within(dialog).getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(mailService.send).toHaveBeenCalledTimes(1))
    expect(vi.mocked(mailService.send).mock.calls[0][0].attachments).toEqual([
      { filename: 'devis.pdf', content: btoa('%PDF'), content_type: 'application/pdf' }
    ])
  })
})
