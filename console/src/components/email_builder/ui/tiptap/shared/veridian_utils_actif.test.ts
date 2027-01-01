import { describe, it, expect, afterEach } from 'vitest'
import {
  convertBlockToInline,
  getInitialInlineContent,
  processInlineContent,
  stripPlainSpans
} from './utils'
import { veridianEchappeTexte, veridianSanitizeHtml } from '../../../../../lib/veridian_sanitize_html'

// Contenu actif : un gestionnaire d'événement et un script. Aucun n'a le droit d'atteindre le DOM de la console.
const ACTIF = 'Bonjour <img src="x" onerror="window.__veridianXss=1"> <b onmouseover="window.__veridianXss=2">ici</b>' +
  '<script>window.__veridianXss=3</script><a href="javascript:window.__veridianXss=4">lien</a>'

type Fonction = (html: string) => string
const fonctions: Array<[string, Fonction]> = [
  ['stripPlainSpans', stripPlainSpans],
  ['convertBlockToInline', convertBlockToInline],
  ['processInlineContent', processInlineContent],
  ['getInitialInlineContent', getInitialInlineContent]
]

describe('contenu actif dans l’éditeur', () => {
  afterEach(() => {
    delete (window as unknown as Record<string, unknown>).__veridianXss
  })

  it.each(fonctions)('%s retire le contenu actif avant tout innerHTML', (_nom, fonction) => {
    const sortie = fonction(ACTIF)
    expect(sortie).not.toMatch(/onerror|onmouseover|<script|javascript:/i)
    expect((window as unknown as Record<string, unknown>).__veridianXss).toBeUndefined()
    // Le texte ordinaire survit.
    expect(sortie).toContain('Bonjour')
    expect(sortie).toContain('ici')
  })

  it('l’assainisseur partagé retire les gestionnaires et les URL javascript:', () => {
    const propre = veridianSanitizeHtml(ACTIF)
    expect(propre).not.toMatch(/onerror|onmouseover|<script|javascript:/i)
  })

  it('le texte ordinaire et sa mise en forme ne changent pas', () => {
    const ordinaire = '<strong>Gras</strong> et <em>italique</em>, <span style="color: rgb(255, 0, 0)">rouge</span>'
    const sortie = getInitialInlineContent(ordinaire)
    expect(sortie).toContain('<strong>Gras</strong>')
    expect(sortie).toContain('<em>italique</em>')
    expect(sortie).toContain('color: rgb(255, 0, 0)')
  })

  it('les attributs data-* de l’éditeur inline sont conservés', () => {
    const sortie = veridianSanitizeHtml('<span data-inline-doc="">x</span>', { donneesAttributs: true })
    expect(sortie).toContain('data-inline-doc')
  })

  it('un texte de repli est échappé avant d’être réinséré comme HTML', () => {
    expect(veridianEchappeTexte('<img src=x onerror=alert(1)>')).toBe('&lt;img src=x onerror=alert(1)&gt;')
    expect(veridianEchappeTexte('a & "b"')).toBe('a &amp; &quot;b&quot;')
  })
})
