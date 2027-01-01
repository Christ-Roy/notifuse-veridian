import DOMPurify from 'dompurify'

/**
 * Assainit un fragment HTML avant de le monter dans le DOM de la console
 * (dangerouslySetInnerHTML). Le contenu d'un modèle vient de l'API, d'un import
 * ou d'un autre membre : il ne doit jamais pouvoir exécuter un script dans
 * l'origine de la console (jeton en localStorage). Défaut S2/GHSA-pff3 de v42.
 *
 * Conserve la mise en forme d'un e-mail (balises de texte, style en ligne,
 * liens), retire scripts, gestionnaires d'événements, URL javascript: et
 * éléments actifs (iframe, object, embed, form, base, meta).
 *
 * L'éditeur inline marque ses blocs par des attributs data-* : `donneesAttributs`
 * les garde (attributs inertes, lus seulement par l'éditeur).
 */
const FORBID_TAGS = ['script', 'iframe', 'object', 'embed', 'form', 'base', 'meta', 'link', 'style']

export interface OptionsAssainissement {
  donneesAttributs?: boolean
}

export function veridianSanitizeHtml(
  html: string | null | undefined,
  options: OptionsAssainissement = {}
): string {
  if (!html) return ''
  return DOMPurify.sanitize(html, {
    FORBID_TAGS,
    FORBID_ATTR: ['srcdoc', 'formaction'],
    ALLOW_DATA_ATTR: options.donneesAttributs === true
  })
}

/**
 * Échappe un texte destiné à être inséré dans du HTML (replis en texte seul).
 * Sans cela, un texte extrait qui contient « < » redevient du balisage.
 */
export function veridianEchappeTexte(texte: string): string {
  return texte
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}
