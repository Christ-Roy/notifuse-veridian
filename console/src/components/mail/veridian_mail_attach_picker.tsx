import React, { useRef, useState } from 'react'
import { Alert, Button, Space, Typography } from 'antd'
import { CloseOutlined, PaperClipOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'

import { attachProblem, humanSize, type AttachProblem } from './veridian_mail_attach_files'

// Pièces jointes d'un mail écrit dans la boîte (30/11/2026, Robert : « il faut qu'on puisse mettre des pièces jointes dans
// les mails quand on utilise la boîte notifuse »). Mêmes règles que le serveur (domain.ValidateAttachments de l'upstream,
// relais SMTP) : 20 fichiers au plus, 3 Mo chacun, 10 Mo en tout, extensions refusées par les relais. Le serveur revérifie.

interface Props {
  files: readonly File[]
  onChange: (files: File[]) => void
  disabled?: boolean
  testId?: string
}

/** Bouton « Joindre des fichiers » et liste des pièces jointes, chacune retirable. */
export const VeridianMailAttachPicker: React.FC<Props> = ({ files, onChange, disabled, testId = 'mail-attach-picker' }) => {
  const { t, i18n } = useLingui()
  const input = useRef<HTMLInputElement>(null)
  const [problem, setProblem] = useState<string | null>(null)

  const say = (p: AttachProblem): string => {
    switch (p.kind) {
      case 'too_many':
        return t`20 attachments at most.`
      case 'blocked':
        return t`${p.name}: this file type (${p.ext}) cannot be sent by email.`
      case 'too_big':
        return t`${p.name} is larger than 3 MB.`
      case 'total':
        return t`${p.name} not added: attachments would exceed 10 MB in total.`
    }
  }

  const add = (picked: FileList | null) => {
    if (!picked) return
    const next = [...files]
    let first: string | null = null
    for (const f of Array.from(picked)) {
      const p = attachProblem(next, f)
      if (p) first ??= say(p)
      else next.push(f)
    }
    setProblem(first)
    onChange(next)
    if (input.current) input.current.value = ''
  }

  return (
    <div data-testid={testId}>
      <input
        ref={input}
        type="file"
        multiple
        hidden
        onChange={(e) => add(e.target.files)}
        data-testid={`${testId}-input`}
        aria-label={t`Attach files`}
      />
      <Button icon={<PaperClipOutlined />} onClick={() => input.current?.click()} disabled={disabled}>
        {t`Attach files`}
      </Button>
      {problem && (
        <Alert type="warning" showIcon style={{ marginTop: 8 }} message={problem} closable onClose={() => setProblem(null)} data-testid={`${testId}-problem`} />
      )}
      {files.length > 0 && (
        <Space direction="vertical" size={4} style={{ display: 'flex', marginTop: 8 }} data-testid={`${testId}-list`}>
          {files.map((f, i) => (
            <Space key={`${f.name}-${i}`} size={8} style={{ fontSize: 13 }}>
              <PaperClipOutlined aria-hidden />
              <Typography.Text style={{ maxWidth: 360 }} ellipsis={{ tooltip: f.name }}>
                {f.name}
              </Typography.Text>
              <Typography.Text type="secondary">{humanSize(f.size, i18n.locale)}</Typography.Text>
              <Button
                type="text"
                size="small"
                icon={<CloseOutlined />}
                aria-label={t`Remove ${f.name}`}
                disabled={disabled}
                onClick={() => onChange(files.filter((_, j) => j !== i))}
              />
            </Space>
          ))}
        </Space>
      )}
    </div>
  )
}
