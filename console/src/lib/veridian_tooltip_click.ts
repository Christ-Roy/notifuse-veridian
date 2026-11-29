// Infobulles qui restent affichées après un clic (Robert, 29/11/2026).
//
// Antd ferme une infobulle sur le `mouseleave` de son déclencheur. Quand le clic ouvre un tiroir ou une modale
// par-dessus le bouton, ou que le bouton est re-rendu ou désactivé, ce `mouseleave` n'arrive jamais : l'infobulle
// reste à l'écran. Ici : à chaque clic, si une infobulle est ouverte, on simule la sortie du curseur du SEUL bouton
// cliqué (mouseout vers son parent). React n'émet alors `onMouseLeave` que sur ce bouton, là où Antd l'écoute ;
// un popover au survol qui contient le bouton n'est pas touché (son déclencheur est un ancêtre).

const OUVERTE = '.ant-tooltip:not(.ant-tooltip-hidden)'
const CIBLE = 'button, a, [role="button"], [role="menuitem"], .ant-btn'

export function veridianCloseTooltipOnClick(event: Event): void {
  const target = event.target
  if (!(target instanceof Element)) return
  if (!document.querySelector(OUVERTE)) return
  const trigger = target.closest(CIBLE) ?? target
  const parent = trigger.parentElement
  if (!parent) return
  trigger.dispatchEvent(new MouseEvent('mouseout', { bubbles: true, cancelable: true, relatedTarget: parent }))
}

let installed = false

export function installVeridianTooltipClickGuard(): void {
  if (installed || typeof document === 'undefined') return
  installed = true
  // Capture : on passe avant les gestionnaires du bouton (qui peuvent le démonter ou ouvrir un tiroir).
  document.addEventListener('click', veridianCloseTooltipOnClick, true)
}
