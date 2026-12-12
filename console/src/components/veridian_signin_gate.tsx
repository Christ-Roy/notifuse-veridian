// Page de connexion de Mail, connexion par le Hub seul (CONTRAT-HUB §6bis.8.0.1, parente 29/11/2026).
//  - Aucun rebond silencieux maison ici : Robert a décidé le 29/11 que le Hub devient fournisseur OIDC ; la connexion
//    silencieuse viendra de prompt=none, et la page finira avec un seul bouton « Se connecter ».
//  - En mode géré, le bouton « Continuer avec mon compte Veridian » est la seule entrée affichée. Le code par mail reste
//    derrière un lien, pour les comptes sans Veridian (service, test, clients d'avant le Hub non encore rattachés) ; le serveur
//    refuse ce code à un compte relié (403 connexion_par_le_hub, internal/veridian/hubsignin).
import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { veridianApi, type VeridianModeResponse } from '../services/api/veridian'
import { consumeAutoBounceMark, hasCookie, AUTO_BOUNCE_COOKIE, signinPageTarget } from '../lib/veridian_auto_bounce'

/** Code d'erreur du serveur pour un compte relié qui demande un code (internal/veridian/hubsignin). */
export const HUB_SIGNIN_ERROR = 'connexion_par_le_hub'

function localRequested(): boolean {
  try {
    return new URLSearchParams(window.location.search).get('local') === '1'
  } catch {
    return false
  }
}

export interface VeridianSignin {
  /** Mode géré par le Hub (sinon : instance autonome, le formulaire reste la seule entrée). */
  managed: boolean
  /** Le formulaire du code par mail est affiché. */
  localOpen: boolean
  openLocal: () => void
}

export function useVeridianSignin(email: string | undefined): VeridianSignin {
  const [localOpen, setLocalOpen] = useState(() => !!email || localRequested())
  const { data } = useQuery<VeridianModeResponse | null>({
    queryKey: ['veridian', 'mode'],
    queryFn: () => veridianApi.getMode().catch(() => null),
    staleTime: 10 * 60 * 1000,
    retry: false
  })

  const managed = data?.mode === 'veridian-managed'
  return { managed, localOpen: !managed || localOpen, openLocal: () => setLocalOpen(true) }
}

function hasStoredToken(): boolean {
  try {
    return !!window.localStorage.getItem('auth_token')
  } catch {
    return false
  }
}

/**
 * Cas 61 (§6bis.8.0 point 1) : la page de connexion tente prompt=none vers le Hub AVANT d'afficher le formulaire.
 * Renvoie true tant que la tentative est décidée (rien à afficher) ; false quand la page doit s'afficher.
 * Retour du Hub en erreur : le repère posé par le serveur fait tomber la tentative, on montre « Se connecter ».
 */
export function useSilentSignin(next: string | undefined): boolean {
  const { data, isLoading } = useQuery<VeridianModeResponse | null>({
    queryKey: ['veridian', 'mode'],
    queryFn: () => veridianApi.getMode().catch(() => null),
    staleTime: 10 * 60 * 1000,
    retry: false
  })
  // Décision figée au premier rendu où le mode est connu : un re-rendu (clic, saisie, refetch) ne relit pas les cookies,
  // sinon le repère consommé ci-dessous relancerait prompt=none en pleine saisie (boucle à chaque interaction).
  const decision = useRef<{ target: string | null; marker: boolean } | null>(null)
  if (decision.current === null && !isLoading) {
    const cookie = document.cookie
    const target = data
      ? signinPageTarget({ mode: data.mode, hasToken: hasStoredToken(), isTopWindow: window.top === window, cookie, next })
      : null
    decision.current = {
      target,
      marker: target === null && data?.mode === 'veridian-managed' && hasCookie(AUTO_BOUNCE_COOKIE, cookie)
    }
  }
  const target = decision.current?.target ?? null
  const markerShown = decision.current?.marker === true
  useEffect(() => {
    if (target) window.location.replace(target)
  }, [target])
  // Repère de retour consommé une fois affiché : la visite SUIVANTE retente la connexion silencieuse, une fois.
  useEffect(() => {
    if (markerShown) consumeAutoBounceMark()
  }, [markerShown])
  return isLoading || target !== null
}
