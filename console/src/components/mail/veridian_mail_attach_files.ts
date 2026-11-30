import type { MailAttachmentIn } from '../../services/api/veridian_mail'

// Règles des pièces jointes d'un mail écrit dans la boîte (30/11/2026) : les mêmes que le serveur (domain.ValidateAttachments
// de l'upstream) ; le serveur revérifie. Fichier sans composant (React Fast Refresh) : le sélecteur vit dans
// veridian_mail_attach_picker.tsx.

export const MAIL_ATTACH_MAX_FILES = 20
export const MAIL_ATTACH_MAX_FILE_BYTES = 3 * 1024 * 1024
export const MAIL_ATTACH_MAX_TOTAL_BYTES = 10 * 1024 * 1024

// Extensions refusées par les relais (copie de la liste de l'upstream, internal/domain/attachment.go).
const BLOCKED_EXTENSIONS = new Set(
  (
    '.ade .adp .app .asp .bas .bat .cer .chm .cmd .com .cpl .crt .csh .der .exe .fxp .gadget .hlp .hta .inf .ins .isp .its .js .jse ' +
    '.ksh .lib .lnk .mad .maf .mag .mam .maq .mar .mas .mat .mau .mav .maw .mda .mdb .mde .mdt .mdw .mdz .msc .msh .msh1 .msh2 ' +
    '.mshxml .msh1xml .msh2xml .msi .msp .mst .ops .pcd .pif .plg .prf .prg .reg .scf .scr .sct .shb .shs .sys .ps1 .ps1xml .ps2 ' +
    '.ps2xml .psc1 .psc2 .tmp .url .vb .vbe .vbs .vps .vsmacros .vss .vst .vsw .vxd .ws .wsc .wsf .wsh .xnk'
  ).split(' ')
)

export type AttachProblem =
  | { kind: 'too_many' }
  | { kind: 'too_big'; name: string }
  | { kind: 'total'; name: string }
  | { kind: 'blocked'; name: string; ext: string }

function extensionOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i > 0 ? name.slice(i).toLowerCase() : ''
}

/** Ce qui empêche d'ajouter `next` aux fichiers déjà joints (null : on peut l'ajouter). */
export function attachProblem(current: readonly File[], next: File): AttachProblem | null {
  if (current.length >= MAIL_ATTACH_MAX_FILES) return { kind: 'too_many' }
  const ext = extensionOf(next.name)
  if (BLOCKED_EXTENSIONS.has(ext)) return { kind: 'blocked', name: next.name, ext }
  if (next.size > MAIL_ATTACH_MAX_FILE_BYTES) return { kind: 'too_big', name: next.name }
  const total = current.reduce((s, f) => s + f.size, 0) + next.size
  if (total > MAIL_ATTACH_MAX_TOTAL_BYTES) return { kind: 'total', name: next.name }
  return null
}

/** Taille lisible (« 1,2 Mo », « 340 ko »). */
export function humanSize(bytes: number, locale = 'fr'): string {
  const fmt = (v: number) => new Intl.NumberFormat(locale, { maximumFractionDigits: 1 }).format(v)
  if (bytes >= 1024 * 1024) return `${fmt(bytes / (1024 * 1024))} Mo`
  if (bytes >= 1024) return `${fmt(bytes / 1024)} ko`
  return `${bytes} o`
}

function readBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onerror = () => reject(r.error ?? new Error('lecture impossible'))
    r.onload = () => {
      const s = String(r.result ?? '')
      const i = s.indexOf(',')
      resolve(i >= 0 ? s.slice(i + 1) : s)
    }
    r.readAsDataURL(file)
  })
}

/** Les fichiers choisis, au format de l'API (nom, contenu en base64, type). */
export async function toMailAttachments(files: readonly File[]): Promise<MailAttachmentIn[]> {
  return Promise.all(
    files.map(async (f) => ({ filename: f.name, content: await readBase64(f), ...(f.type ? { content_type: f.type } : {}) }))
  )
}

