// Brouillons : clés React Query et lecture partagées par la page Boîte et l'écran de réglages.

import { useQuery } from '@tanstack/react-query'

import { mailService } from '../../services/api/veridian_mail'

export const draftKeys = {
  list: (ws: string) => ['veridian-mail', ws, 'drafts'] as const,
  settings: (ws: string, scope: string) => ['veridian-mail', ws, 'draft-settings', scope] as const
}

/** Brouillons de l'espace entier : le compteur et la liste filtrée par boîte lisent le même cache. */
export function useDrafts(workspaceId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: draftKeys.list(workspaceId ?? ''),
    queryFn: () => mailService.drafts.list(workspaceId as string),
    enabled: !!workspaceId && enabled,
    staleTime: 30_000,
    retry: false
  })
}
