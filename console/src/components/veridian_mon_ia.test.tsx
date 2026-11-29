import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within, fireEvent } from '@testing-library/react'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { compileMessageOrThrow } from '@lingui/message-utils/compileMessage'
import { generateMessageId } from '@lingui/message-utils/generateMessageId'
import { VeridianMonIA } from './veridian_mon_ia'
import { affichageMonIA, urlCadreMonIA, urlCleApiMonIA, urlConnecterClaude } from '../lib/veridian_mon_ia'

i18n.loadAndActivate({ locale: 'en', messages: {} })

/** Le catalogue français réel (fr.po), pour les libellés exacts du contrat : msgid anglais, msgstr français. */
function catalogueFr(ids: string[]): Record<string, ReturnType<typeof compileMessageOrThrow>> {
  const po = readFileSync(resolve(__dirname, '../i18n/locales/fr.po'), 'utf8')
  const out: Record<string, ReturnType<typeof compileMessageOrThrow>> = {}
  for (const id of ids) {
    const tete = `msgid ${JSON.stringify(id)}\nmsgstr `
    const i = po.indexOf(tete)
    if (i < 0) throw new Error(`absent de fr.po : ${id}`)
    const ligne = po.slice(i + tete.length, po.indexOf('\n', i + tete.length))
    const message = compileMessageOrThrow(JSON.parse(ligne) as string)
    // Les deux clés : l'identifiant haché (macro réelle) et le texte brut (mock de src/__tests__/setup.tsx).
    out[generateMessageId(id)] = message
    out[id] = message
  }
  return out
}

vi.mock('../services/api/client', () => ({ api: { get: vi.fn() } }))
import { api } from '../services/api/client'

const HUB = 'https://app.veridian.site'
const TENANT = '80945a9e-a5c7-499f-bd9c-87920ad19c8d'
const ESPACE = 'e2esso5yd8jj8ljzwxtr'

const monter = () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <I18nProvider i18n={i18n}>
        <VeridianMonIA workspaceId={ESPACE} />
      </I18nProvider>
    </QueryClientProvider>
  )
}

const hubDit = (corps: unknown) => vi.mocked(api.get).mockResolvedValue(corps)

describe('règle d’affichage (lib)', () => {
  it('seul `prete` ouvre le cadre ; `sans_moteur` la carte ; le reste, rien', () => {
    expect(affichageMonIA('prete')).toBe('cadre')
    expect(affichageMonIA('sans_moteur')).toBe('carte')
    for (const e of ['eteinte', 'indisponible', '', undefined, null, 'autre']) {
      expect(affichageMonIA(e)).toBe('rien')
    }
  })

  it('le cadre pointe {HUB}/ia/chat avec l’organisation du Hub ; « Connecter Claude » le parcours du Hub (§5.24.2)', () => {
    expect(urlCadreMonIA(HUB, TENANT)).toBe(`${HUB}/ia/chat?app=notifuse&tenant=${TENANT}`)
    const retour = 'https://notifuse.app.veridian.site/console/workspace/x/contacts?a=1&b=2'
    expect(urlConnecterClaude(HUB, retour)).toBe(
      `${HUB}/dashboard/ia?connecter=claude&app=notifuse&retour=${encodeURIComponent(retour)}`
    )
    expect(urlCleApiMonIA(HUB, retour)).toBe(`${HUB}/dashboard/ia?cle=1&app=notifuse&retour=${encodeURIComponent(retour)}`)
  })

  it('refuse une adresse de Hub douteuse et un tenant qui n’est pas un UUID (identifiant d’espace)', () => {
    expect(urlCadreMonIA(HUB, ESPACE)).toBeNull()
    expect(urlCadreMonIA('http://app.veridian.site', TENANT)).toBeNull()
    expect(urlCadreMonIA('https://u:p@app.veridian.site', TENANT)).toBeNull()
    expect(urlCadreMonIA('javascript:alert(1)', TENANT)).toBeNull()
    expect(urlConnecterClaude('', 'https://x')).toBeNull()
    expect(urlConnecterClaude('javascript:alert(1)', 'https://x')).toBeNull()
    expect(urlCleApiMonIA('http://app.veridian.site', 'https://x')).toBeNull()
  })
})

describe('VeridianMonIA, marques communes (CONTRAT-HUB §5.24.1)', () => {
  beforeEach(() => vi.clearAllMocks())

  it('prete : bouton « Mon IA », et le cadre n’est inséré qu’au clic, dans un dialogue « Mon IA »', async () => {
    hubDit({ etat: 'prete', hub_url: HUB, tenant_id: TENANT })
    const { container } = monter()
    await waitFor(() => expect(container.querySelector('[data-mon-ia="prete"]')).not.toBeNull())
    expect(api.get).toHaveBeenCalledWith(`/api/veridian/ia/etat?workspace_id=${ESPACE}`)
    expect(container.querySelector('[data-mon-ia="sans_moteur"]')).toBeNull()
    // Avant le clic : aucun cadre, nulle part dans la page.
    expect(document.querySelector('iframe')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Mon IA' }))
    const dialogue = await screen.findByRole('dialog', { name: 'Mon IA' })
    const cadre = within(dialogue).getByTestId('veridian-mon-ia-cadre')
    expect(cadre.getAttribute('src')).toBe(`${HUB}/ia/chat?app=notifuse&tenant=${TENANT}`)
    expect(cadre.getAttribute('src')).not.toContain(ESPACE)
  })

  it('sans_moteur, en français : un seul bouton « Connecter Claude » vers le parcours du Hub, la clé repliée, AUCUN cadre ni champ', async () => {
    i18n.loadAndActivate({
      locale: 'fr',
      messages: catalogueFr(['Connect Claude', 'Other options', 'Use an API key instead'])
    })
    try {
      hubDit({ etat: 'sans_moteur', hub_url: HUB, tenant_id: TENANT })
      const { container } = monter()
      await waitFor(() => expect(container.querySelector('[data-mon-ia="sans_moteur"]')).not.toBeNull())
      expect(container.querySelector('[data-mon-ia="prete"]')).toBeNull()
      expect(screen.queryByRole('button', { name: 'Mon IA' })).toBeNull()
      const boutons = container.querySelectorAll('[data-veridian-ia="connecter-claude"]')
      expect(boutons).toHaveLength(1)
      const bouton = boutons[0] as HTMLElement
      expect(bouton.textContent).toBe('Connecter Claude')
      const retour = encodeURIComponent(window.location.href)
      expect(bouton.getAttribute('href')).toBe(`${HUB}/dashboard/ia?connecter=claude&app=notifuse&retour=${retour}`)
      // La clé d'API : seulement un lien dans un <details> replié, jamais un champ.
      const details = container.querySelector('details') as HTMLDetailsElement
      expect(details).not.toBeNull()
      expect(details.open).toBe(false)
      const lienCle = "Utiliser une clé d'API à la place"
      const cle = within(details).getByRole('link', { name: lienCle })
      expect(cle.getAttribute('href')).toBe(`${HUB}/dashboard/ia?cle=1&app=notifuse&retour=${retour}`)
      // Le mot « clé » n'apparaît nulle part hors de ce lien (règle de Robert du 25/11).
      expect((container.textContent ?? '').replace(lienCle, '')).not.toMatch(/clé/i)
      expect(container.querySelector('input, textarea, select')).toBeNull()
      expect(document.querySelector('iframe')).toBeNull()
      // Rien n'est appelé d'autre que l'état : l'app ne crée jamais d'atelier.
      expect(api.get).toHaveBeenCalledTimes(1)
    } finally {
      i18n.loadAndActivate({ locale: 'en', messages: {} })
    }
  })

  it.each([
    ['éteinte', { etat: 'eteinte' }],
    ['indisponible (404, Hub muet, 5xx : le serveur le dit ainsi)', { etat: 'indisponible' }],
    ['état inconnu', { etat: 'autre', hub_url: HUB, tenant_id: TENANT }],
    ['réponse vide', {}],
    ['prete sans organisation du Hub', { etat: 'prete', hub_url: HUB }],
    ['prete avec un identifiant d’espace au lieu de l’organisation', { etat: 'prete', hub_url: HUB, tenant_id: ESPACE }]
  ])('%s : aucune marque, aucun cadre', async (_nom, corps) => {
    hubDit(corps)
    const { container } = monter()
    await waitFor(() => expect(api.get).toHaveBeenCalled())
    await new Promise((r) => setTimeout(r, 30))
    expect(container.querySelector('[data-mon-ia]')).toBeNull()
    expect(container.querySelector('button')).toBeNull()
    expect(document.querySelector('iframe')).toBeNull()
  })

  it('la route de la console en échec (4xx, 5xx, réseau) : on se tait', async () => {
    vi.mocked(api.get).mockRejectedValue(new Error('500'))
    const { container } = monter()
    await waitFor(() => expect(api.get).toHaveBeenCalled())
    await new Promise((r) => setTimeout(r, 30))
    expect(container.querySelector('[data-mon-ia]')).toBeNull()
  })

  it('dans un cadre (console ouverte par une autre app) : rien n’est imbriqué', async () => {
    hubDit({ etat: 'prete', hub_url: HUB, tenant_id: TENANT })
    const top = Object.getOwnPropertyDescriptor(window, 'top')
    Object.defineProperty(window, 'top', { value: {}, configurable: true })
    try {
      const { container } = monter()
      await waitFor(() => expect(api.get).toHaveBeenCalled())
      await new Promise((r) => setTimeout(r, 30))
      expect(container.querySelector('[data-mon-ia]')).toBeNull()
    } finally {
      if (top) Object.defineProperty(window, 'top', top)
    }
  })
})
