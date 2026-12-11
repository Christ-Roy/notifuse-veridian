/**
 * Veridian — bouton unique de connexion par le Hub (VER-275, fiche 108).
 *
 * Mail ne connaît plus de fournisseur : le bouton mène à l'entrée OIDC de Mail, qui envoie au Hub. Aucun bouton
 * Google, Microsoft ni mot de passe. Le Hub choisit la porte (fournisseur de l'organisation, sinon Veridian).
 * Affiché en mode géré seulement ; en instance autonome, le formulaire reste la seule entrée.
 */

import { Button } from 'antd'
import { useQuery } from '@tanstack/react-query'
import { useLingui } from '@lingui/react/macro'
import { veridianApi, type VeridianModeResponse } from '../services/api/veridian'

/** Entrée OIDC de Mail : le serveur lance l'autorisation vers le Hub. */
export const OIDC_START_URL = '/veridian/oidc/start'

export function VeridianOAuthButtons() {
  const { t } = useLingui()
  const { data, isLoading } = useQuery<VeridianModeResponse | null>({
    queryKey: ['veridian', 'mode'],
    queryFn: () => veridianApi.getMode().catch(() => null),
    staleTime: 10 * 60 * 1000,
    retry: false
  })

  // Pas de bouton tant qu'on ne sait pas si on est en mode géré (évite un flash en instance autonome).
  if (isLoading || !data) return null
  if (data.mode !== 'veridian-managed') return null

  return (
    <div data-testid="veridian-oauth-buttons">
      <Button block type="primary" size="large" href={OIDC_START_URL} data-testid="veridian-continue" style={{ marginBottom: 8 }}>
        {t`Sign in`}
      </Button>
    </div>
  )
}
