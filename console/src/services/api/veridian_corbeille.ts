// Corbeille (fiche 137). Miroir de internal/veridian/corbeille/api.go. Restaurer n'envoie rien et ne démarre aucune séquence.
import { api } from './client'

export type CorbeilleGenre = 'contact' | 'campagne'

export interface CorbeilleEntree {
  id: string
  genre: CorbeilleGenre
  cle: string
  titre: string
  supprime_le: string
  supprime_par?: string
  garde_au_moins: string
}

const BASE = '/api/veridian'

export const corbeilleService = {
  liste: async (workspaceId: string, genre: CorbeilleGenre, recherche: string): Promise<CorbeilleEntree[]> => {
    const q = new URLSearchParams({ workspace_id: workspaceId, genre, recherche })
    return (await api.get<{ entrees: CorbeilleEntree[] }>(`${BASE}/corbeille.list?${q}`)).entrees
  },
  restaurer: (workspaceId: string, id: string): Promise<unknown> => api.post(`${BASE}/corbeille.restaurer`, { workspace_id: workspaceId, id }),
  /** Efface pour de bon : aucune restauration ensuite. */
  vider: (workspaceId: string, id: string): Promise<unknown> => api.post(`${BASE}/corbeille.vider`, { workspace_id: workspaceId, id, confirme: true })
}
