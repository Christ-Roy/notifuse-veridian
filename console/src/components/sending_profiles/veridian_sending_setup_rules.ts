// Veridian — « Reliez la boîte qui enverra vos mails » (accueil et bannière de la console).
//
// Règle pure, sans React : une boîte d'envoi est RELIÉE quand l'espace porte au moins une intégration
// d'envoi (type `email`) dont le fournisseur est réglé (`email_provider.kind`) et non mise en pause.
// Pourquoi ce critère et pas les réglages `marketing_email_provider_id` / `transactional_email_provider_id` :
// ce sont des pointeurs vers ces mêmes intégrations ; une boîte reliée (Gmail par le Hub, fiche 112) naît sans
// pointeur et sans rotation, et doit tout de même lever l'accueil. Une boîte en pause n'envoie rien : elle ne compte pas.
// L'IMAP de retour (type `imap`) n'est pas une boîte d'envoi : il ne compte pas non plus.

export interface IntegrationBoite {
  type?: string
  email_provider?: {
    kind?: string
    veridian_paused?: boolean
  }
}

export function boiteReliee(integrations: IntegrationBoite[] | null | undefined): boolean {
  return (integrations ?? []).some(
    (i) => i.type === 'email' && !!i.email_provider?.kind && !i.email_provider?.veridian_paused
  )
}

// L'accueil ne s'ouvre qu'une fois par espace et par navigateur : « Plus tard » le ferme pour de bon.
// La bannière, elle, reste tant qu'aucune boîte n'est reliée.
export function cleAccueilFerme(workspaceId: string): string {
  return `veridian.accueil-boite.ferme.${workspaceId}`
}

export function accueilFerme(workspaceId: string, stockage: Pick<Storage, 'getItem'> = localStorage): boolean {
  try {
    return stockage.getItem(cleAccueilFerme(workspaceId)) === '1'
  } catch {
    return false // stockage indisponible (navigation privée stricte) : l'accueil s'affiche, c'est le bon côté à se tromper
  }
}

export function marquerAccueilFerme(workspaceId: string, stockage: Pick<Storage, 'setItem'> = localStorage): void {
  try {
    stockage.setItem(cleAccueilFerme(workspaceId), '1')
  } catch {
    // stockage indisponible : rien à retenir, l'accueil reviendra au prochain chargement
  }
}
