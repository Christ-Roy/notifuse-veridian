// inbox-interet.mjs : capture de la boîte unifiée triée « Par intérêt » et filtrée « Chauds » (fiche 104), dans un vrai
// navigateur, en lecture seule. Lancé par scripts/e2e/csp-parcours-prod.py --parcours inbox-interet.mjs (lien SSO en mémoire).
//   LARGEUR=1280 (défaut) ; sortie : « CAPTURE nom base64 » (JPEG) par vue, puis « RESULTAT {...} » : nombre de lignes
//   affichées et pastilles d'intérêt lues dans le DOM (label, score), pour recouper avec l'API.
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }
const LARGEUR = Number(process.env.LARGEUR || 1280)
const VUES = [
  { nom: 'inbox_par_interet', query: 'tri=interet' },
  { nom: 'inbox_chauds', query: 'tri=interet&chauds=oui' },
]

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: LARGEUR, height: 900 }, deviceScaleFactor: 1, locale: 'fr-FR' })
const page = await ctx.newPage()
await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); process.exit(2) }
const base = page.url().split('/console')[0]
const res = { largeur: LARGEUR, vues: [] }
for (const v of VUES) {
  await page.goto(`${base}/console/workspace/${WS}/inbox?${v.query}`, { timeout: 90000 })
  await page.waitForLoadState('networkidle', { timeout: 30000 }).catch(() => {})
  await page.waitForTimeout(3000)
  const pastilles = await page.$$eval('[data-testid="interest-badge"]', (els) => els.map((e) => ({ label: e.getAttribute('data-label'), texte: e.textContent })))
  res.vues.push({ vue: v.nom, pastilles: pastilles.length, premieres: pastilles.slice(0, 12) })
  const b = await page.screenshot({ type: 'jpeg', quality: 70 })
  console.log(`CAPTURE ${v.nom}_${LARGEUR} ${b.toString('base64')}`)
}
await browser.close()
console.log('RESULTAT ' + JSON.stringify(res))
