import { describe, it, expect, beforeEach } from 'vitest'
import {
  autoBounceTarget,
  signinPageTarget,
  consumeAutoBounceMark,
  bounceUrl,
  hubOrigin,
  hasCookie,
  markAutoBounceAttempt,
  markExplicitLogout,
  clearBounceMarks,
  LOGOUT_COOKIE,
  AUTO_BOUNCE_COOKIE,
  type AutoBounceInput
} from './veridian_auto_bounce'

const base: AutoBounceInput = {
  mode: 'veridian-managed',
  hubUrl: 'https://app.veridian.site/dashboard',
  pathname: '/console/workspace/ws1/contacts',
  href: 'https://notifuse.app.veridian.site/console/workspace/ws1/contacts?a=1',
  cookie: '',
  isTopWindow: true,
  hasToken: false
}

describe('autoBounceTarget', () => {
  it('repart vers l’entrée OIDC de Mail en prompt=none, avec le chemin de la console seul', () => {
    expect(autoBounceTarget(base)).toBe(
      '/veridian/oidc/start?prompt=none&next=' +
        encodeURIComponent('/console/workspace/ws1/contacts?a=1')
    )
  })

  it.each([
    ['instance autonome', { mode: 'self-hosted' }],
    ['session locale présente', { hasToken: true }],
    ['dans une iframe', { isTopWindow: false }],
    ['page de connexion', { pathname: '/console/signin' }],
    ['déconnexion', { pathname: '/console/logout' }],
    ['installation', { pathname: '/console/setup' }],
    ['invitation', { pathname: '/console/accept-invitation' }],
    ['hors console', { pathname: '/veridian/auto-login' }],
    ['déconnexion explicite', { cookie: `${LOGOUT_COOKIE}=1` }],
    ['un essai déjà fait', { cookie: `a=b; ${AUTO_BOUNCE_COOKIE}=1` }]
  ])('ne repart pas : %s', (_name, patch) => {
    expect(autoBounceTarget({ ...base, ...patch })).toBeNull()
  })
})

describe('hubOrigin / bounceUrl', () => {
  it('normalise sur l’origine et refuse les valeurs libres', () => {
    expect(hubOrigin('https://app.veridian.site/dashboard')).toBe('https://app.veridian.site')
    expect(hubOrigin('https://hub.staging.veridian.site')).toBe('https://hub.staging.veridian.site')
    expect(hubOrigin('https://veridian.site.evil.example')).toBeNull()
    expect(hubOrigin('javascript:alert(1)')).toBeNull()
  })

  it('sans auto pour le bouton « Continuer »', () => {
    expect(bounceUrl('https://app.veridian.site', 'https://x/console', false)).toBe(
      'https://app.veridian.site/api/auth/bounce/prepare?next=' + encodeURIComponent('https://x/console')
    )
  })
})

describe('repères locaux', () => {
  beforeEach(() => {
    clearBounceMarks()
  })

  it('posent, lisent et lèvent les cookies', () => {
    expect(hasCookie(AUTO_BOUNCE_COOKIE, document.cookie)).toBe(false)
    markAutoBounceAttempt()
    expect(hasCookie(AUTO_BOUNCE_COOKIE, document.cookie)).toBe(true)
    markExplicitLogout()
    expect(hasCookie(LOGOUT_COOKIE, document.cookie)).toBe(true)
    clearBounceMarks()
    expect(hasCookie(AUTO_BOUNCE_COOKIE, document.cookie)).toBe(false)
    expect(hasCookie(LOGOUT_COOKIE, document.cookie)).toBe(false)
  })

  it('boucle : après un essai, le même contexte ne repart plus', () => {
    const first = autoBounceTarget({ ...base, cookie: document.cookie })
    expect(first).not.toBeNull()
    markAutoBounceAttempt()
    expect(autoBounceTarget({ ...base, cookie: document.cookie })).toBeNull()
  })
})

describe('signinPageTarget (cas 61 : prompt=none avant tout affichage)', () => {
  const page = { mode: 'veridian-managed', hasToken: false, isTopWindow: true, cookie: '' }

  it('session Hub possible : sans repère, la page part en prompt=none avant tout écran', () => {
    expect(signinPageTarget(page)).toBe('/veridian/oidc/start?prompt=none')
  })

  it('porte la page demandée, sans redirection ouverte', () => {
    expect(signinPageTarget({ ...page, next: '/console/workspace/ws1' })).toBe(
      '/veridian/oidc/start?prompt=none&next=' + encodeURIComponent('/console/workspace/ws1')
    )
  })

  it('pas de session Hub : au retour login_required, le repère anti-boucle est là, on affiche « Se connecter »', () => {
    expect(signinPageTarget({ ...page, cookie: `${AUTO_BOUNCE_COOKIE}=1` })).toBeNull()
  })

  it('déconnexion explicite : jamais de tentative silencieuse', () => {
    expect(signinPageTarget({ ...page, cookie: `${LOGOUT_COOKIE}=1` })).toBeNull()
  })

  it('session Mail ouverte, iframe, instance autonome : aucune tentative', () => {
    expect(signinPageTarget({ ...page, hasToken: true })).toBeNull()
    expect(signinPageTarget({ ...page, isTopWindow: false })).toBeNull()
    expect(signinPageTarget({ ...page, mode: 'self-hosted' })).toBeNull()
  })
})

describe('consumeAutoBounceMark (repère de retour montré une fois)', () => {
  beforeEach(() => {
    clearBounceMarks()
  })

  it('consomme le repère de retour, garde le repère de déconnexion explicite', () => {
    markAutoBounceAttempt()
    markExplicitLogout()
    consumeAutoBounceMark()
    expect(hasCookie(AUTO_BOUNCE_COOKIE, document.cookie)).toBe(false)
    expect(hasCookie(LOGOUT_COOKIE, document.cookie)).toBe(true)
    // La visite suivante retente la connexion silencieuse (hors déconnexion explicite).
    clearBounceMarks()
    expect(signinPageTarget({ mode: 'veridian-managed', hasToken: false, isTopWindow: true, cookie: document.cookie })).toBe(
      '/veridian/oidc/start?prompt=none'
    )
  })
})
