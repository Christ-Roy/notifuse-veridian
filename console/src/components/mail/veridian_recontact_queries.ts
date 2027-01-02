// À recontacter : clés React Query, lectures et actions. Une seule lecture de la liste pour tout l'écran.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { useOptionalAuth } from '../../contexts/AuthContext'
import { isWorkspaceAdministrator } from '../../lib/veridian_workspace_role'
import { workspaceService } from '../../services/api/workspace'
import { recontactService } from '../../services/api/veridian_recontact'
import { automationApi } from '../../services/api/automation'

export const recontactKeys = {
  all: (ws: string) => ['veridian-mail', ws, 'recontact'] as const,
  liste: (ws: string) => ['veridian-mail', ws, 'recontact', 'liste'] as const,
  compte: (ws: string) => ['veridian-mail', ws, 'recontact', 'compte'] as const,
  opposition: (ws: string, email: string) => ['veridian-mail', ws, 'recontact', 'opposition', email.toLowerCase()] as const,
  personne: (ws: string, email: string) => ['veridian-mail', ws, 'recontact', 'personne', email.toLowerCase()] as const,
  arret: (ws: string, email: string) => ['veridian-mail', ws, 'recontact', 'arret', email.toLowerCase()] as const,
  admin: (ws: string) => ['veridian-mail', ws, 'recontact', 'admin'] as const
}

/** Liste complète (dues + sans date). Sans rafraîchissement à l'horloge : la liste suit les actions de l'écran. */
export function useRecontactListe(workspaceId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: recontactKeys.liste(workspaceId ?? ''),
    queryFn: () => recontactService.liste(workspaceId as string),
    enabled: !!workspaceId && enabled,
    staleTime: 30_000,
    retry: false
  })
}

/** État d'une personne (fil d'un message) : la liste ne porte que les dates arrivées, pas une date posée pour plus tard. */
export function useRecontactPersonne(workspaceId: string | undefined, email: string, enabled = true) {
  const adresse = email.trim()
  return useQuery({
    queryKey: recontactKeys.personne(workspaceId ?? '', adresse),
    queryFn: () => recontactService.personne(workspaceId as string, adresse),
    enabled: !!workspaceId && !!adresse && enabled,
    staleTime: 30_000,
    retry: false
  })
}

/** Date du message qui a arrêté les envois automatiques vers cette personne, null si rien ne l'arrête. */
export function useArret(workspaceId: string, email: string) {
  const adresse = email.trim()
  return useQuery({
    queryKey: recontactKeys.arret(workspaceId, adresse),
    queryFn: () => recontactService.arret(workspaceId, adresse),
    enabled: !!workspaceId && !!adresse,
    staleTime: 30_000,
    retry: false
  })
}

/** Totaux exacts pour le dossier « À recontacter (N) ». */
export function useRecontactCompte(workspaceId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: recontactKeys.compte(workspaceId ?? ''),
    queryFn: () => recontactService.compte(workspaceId as string),
    enabled: !!workspaceId && enabled,
    staleTime: 30_000,
    retry: false
  })
}

/** Statut d'opposition d'une personne. Aucune adresse : pas de requête. */
export function useOpposition(workspaceId: string | undefined, email: string | undefined, enabled = true) {
  const adresse = (email ?? '').trim()
  return useQuery({
    queryKey: recontactKeys.opposition(workspaceId ?? '', adresse),
    queryFn: () => recontactService.opposition(workspaceId as string, adresse),
    enabled: !!workspaceId && !!adresse && enabled,
    staleTime: 30_000,
    retry: false
  })
}

/** Administrateur de l'espace (propriétaire ou admin) : seul il peut lever une opposition. */
export function useEstAdministrateur(workspaceId: string | undefined): boolean {
  // Lecture tolérante : sans AuthProvider (essais, écrans isolés), pas de session, donc pas d'administrateur et pas de requête.
  const user = useOptionalAuth()?.user
  const q = useQuery({
    queryKey: recontactKeys.admin(workspaceId ?? ''),
    queryFn: async () => {
      const res = await workspaceService.getMembers(workspaceId as string)
      return isWorkspaceAdministrator(res.members.find((m) => m.user_id === user?.id)?.role)
    },
    enabled: !!workspaceId && !!user,
    staleTime: 60_000,
    retry: false
  })
  return q.data === true
}

/** Actions de l'écran. Chacune rafraîchit la liste, le compte et l'opposition de la personne. */
export function useRecontactActions(workspaceId: string) {
  const queryClient = useQueryClient()
  const rafraichir = (email?: string) => {
    void queryClient.invalidateQueries({ queryKey: recontactKeys.all(workspaceId) })
    if (email) void queryClient.invalidateQueries({ queryKey: recontactKeys.opposition(workspaceId, email) })
  }
  const poser = useMutation({
    mutationFn: (v: { email: string; date: string }) => recontactService.poser(workspaceId, v.email, v.date),
    onSuccess: (_, v) => rafraichir(v.email)
  })
  const retirer = useMutation({
    mutationFn: (v: { email: string }) => recontactService.retirer(workspaceId, v.email),
    onSuccess: (_, v) => rafraichir(v.email)
  })
  const lever = useMutation({
    mutationFn: (v: { email: string }) => recontactService.lever(workspaceId, v.email),
    onSuccess: (_, v) => rafraichir(v.email)
  })
  const annuler = useMutation({
    mutationFn: (v: { email: string }) => recontactService.annulerOpposition(workspaceId, v.email),
    onSuccess: (_, v) => rafraichir(v.email)
  })
  return { poser, retirer, lever, annuler }
}

/** Séquences actives de l'espace, chargées à l'ouverture seulement. */
export function useSequencesActives(workspaceId: string, enabled: boolean) {
  return useQuery({
    queryKey: ['veridian-mail', workspaceId, 'sequences-actives'],
    queryFn: async () => (await automationApi.list({ workspace_id: workspaceId, status: ['live'], limit: 100 })).automations,
    enabled: enabled && !!workspaceId,
    staleTime: 30_000,
    retry: false
  })
}

