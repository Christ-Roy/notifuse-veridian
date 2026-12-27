// Veridian (27/12/2026) : retour à la connexion depuis un service d'API (session expirée, 401).
//
// Le routeur est chargé à la demande, jamais en import statique. Il importe toute l'application : un service qui l'importe se
// retrouve dans un cycle (service → routeur → gabarit → composant → même service). Constaté le 25/12 : un composant posé dans le
// gabarit a rendu 7 tests d'un AUTRE écran rouges, son vrai service étant chargé avant le remplacement posé par le test.
// Gardé par veridian_signin_redirect.test.ts : aucun fichier de services/api n'importe le routeur en statique.
export async function versConnexion(): Promise<void> {
  const { router } = await import('../../router')
  await router.navigate({ to: '/console/signin' })
}
