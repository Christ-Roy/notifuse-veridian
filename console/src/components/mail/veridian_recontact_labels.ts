// À recontacter : phrases d'état et de refus. Une seule table, pour la liste, le fil et l'avertissement d'opposition.

import { useLingui } from '@lingui/react/macro'

import type { RecontactRefus } from '../../services/api/veridian_recontact'

export function useRecontactLabels() {
  const { t } = useLingui()

  /** Phrase claire pour un refus. Jamais « Error » ni un code brut. Toujours « rien n'a changé » : le serveur n'a rien écrit. */
  const refus = (kind: RecontactRefus): string => {
    switch (kind) {
      case 'droit':
        return t`You do not have the right to do this in this space. Nothing was changed.`
      case 'opposition_active':
        return t`This person asked not to be contacted anymore. Nothing was changed.`
      case 'pas_de_reponse':
        return t`No reply is recorded for this person. Nothing was changed.`
      case 'acces':
        return t`You are not a member of this space.`
      case 'date':
        return t`This date is not valid. Nothing was changed.`
      case 'reseau':
        return t`No connection. Check your network, then try again.`
      case 'espace':
      case 'lecture':
      case 'ecriture':
        return t`The space is not reachable right now. Nothing was changed. Try again in a moment.`
      default:
        return t`Something went wrong. Nothing was changed.`
    }
  }

  return { refus }
}
