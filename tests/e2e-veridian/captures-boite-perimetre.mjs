// captures-boite-perimetre.mjs : preuve du périmètre de la réception (fiche 105), dans un vrai navigateur, lecture seule.
// Lancé par scripts/e2e/csp-parcours-prod.py --parcours captures-boite-perimetre.mjs --sortie DIR (lien SSO en mémoire, LIEN).
//   MOTIF : texte attendu dans la réception par défaut (Prospects) ; défaut « Gravure laser pour Pompes Funebres de l'Olivier ».
// Sortie : « CAPTURE nom base64 » (JPEG) par vue, et « RESULTAT {...} » : le motif est-il dans Prospects, absent de Hors prospection,
// le bloc « En réponse à notre message » est-il rendu, et le filtre est-il présent.
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }
const MOTIF = process.env.MOTIF || "Gravure laser pour Pompes Funebres de l'Olivier"

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 }, deviceScaleFactor: 1, locale: 'fr-FR' })
const page = await ctx.newPage()
await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); process.exit(2) }
const base = page.url().split('/console')[0]
const res = { motif: MOTIF }
const vue = async (nom, url) => {
  await page.goto(url, { timeout: 90000 })
  await page.waitForLoadState('networkidle', { timeout: 30000 }).catch(() => {})
  await page.waitForTimeout(3000)
  const texte = await page.evaluate(() => document.body.innerText)
  const b = await page.screenshot({ type: 'jpeg', quality: 70 })
  console.log(`CAPTURE ${nom} ${b.toString('base64')}`)
  return { motif: texte.includes(MOTIF), origine: texte.includes('En réponse à notre message') || texte.includes('Réponse à une campagne'), filtre: texte.includes('Hors prospection') }
}
const inbox = `${base}/console/workspace/${WS}/inbox`
res.prospects = await vue('boite_prospects', inbox)
res.hors = await vue('boite_hors_prospection', `${inbox}?perimetre=hors`)
await browser.close()
console.log('RESULTAT ' + JSON.stringify(res))
