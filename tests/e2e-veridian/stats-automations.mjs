// stats-automations.mjs : ouvre « Voir les statistiques du flux » de chaque automation, sur la console servie, dans un
// vrai navigateur (lecture seule). Relève les erreurs de page, l'écran « Something went wrong » et les infobulles
// restées affichées après le clic (29/11/2026 : les deux remontés par Robert, aucun parcours n'ouvrait ce tiroir).
// Lancé par : scripts/e2e/csp-parcours-prod.py <espace> --parcours stats-automations.mjs
// Sortie : « CAPTURE nom base64 », « RESULTAT {...} ». Code : 0 sain, 1 erreur, infobulle collée, tiroir vide ou nœuds
// qui se recouvrent, 2 non abouti.
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }
const MAX = Number(process.env.MAX || 6)

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'fr-FR' })
const page = await ctx.newPage()
const erreurs = []
page.on('pageerror', (e) => erreurs.push(String(e.message || e).slice(0, 400)))
await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/automations`, { timeout: 90000 })
const boutons = page.locator('[data-testid="automation-stats-button"], button:has(svg.lucide-pie-chart), button:has(svg.lucide-chart-pie)')
try { await boutons.first().waitFor({ timeout: 45000 }) } catch { console.log('NON ABOUTI : aucune automation'); process.exit(2) }

const res = { automations: await boutons.count(), ouvertes: 0, plantages: 0, infobulles_collees: 0, tiroirs_vides: 0, chevauchements: 0, ecart_min_px: null, erreurs }
for (let i = 0; i < Math.min(res.automations, MAX); i++) {
  await boutons.nth(i).hover()
  await page.waitForTimeout(400)
  await boutons.nth(i).click()
  await page.waitForTimeout(2500)
  if (await page.getByText('Something went wrong').isVisible().catch(() => false)) {
    res.plantages++
    if (!res.message) {
      await page.getByText('Show Error').click().catch(() => {})
      await page.waitForTimeout(800)
      res.message = ((await page.locator('body').innerText().catch(() => '')) || '').slice(0, 1500)
    }
    const b = await page.screenshot({ type: 'jpeg', quality: 70 })
    console.log(`CAPTURE plantage_${i} ${b.toString('base64')}`)
    await page.goto(`${base}/console/workspace/${WS}/automations`, { timeout: 90000 })
    await boutons.first().waitFor({ timeout: 45000 }).catch(() => {})
    continue
  }
  res.ouvertes++
  // 30/11/2026 : un tiroir VIDE (aucun nœud visible) passait pour sain (plantages 0). On compte les nœuds réellement
  // visibles et on mesure leurs boîtes : un recouvrement est un échec, l'écart vertical minimal est relevé.
  await page.waitForTimeout(1500)
  const boites = await page.locator('.react-flow__node').evaluateAll((els) =>
    els
      .filter((e) => getComputedStyle(e).visibility !== 'hidden' && e.getBoundingClientRect().height > 0)
      .map((e) => { const r = e.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height } })
  ).catch(() => [])
  if (boites.length === 0) res.tiroirs_vides++
  for (let a = 0; a < boites.length; a++) {
    for (let c = a + 1; c < boites.length; c++) {
      const A = boites[a], B = boites[c]
      const dx = Math.min(A.x + A.w, B.x + B.w) - Math.max(A.x, B.x)
      const dy = Math.min(A.y + A.h, B.y + B.h) - Math.max(A.y, B.y)
      if (dx > 1 && dy > 1) res.chevauchements++
      else if (dx > 1) {
        const ecart = Math.round(-dy)
        res.ecart_min_px = res.ecart_min_px === null ? ecart : Math.min(res.ecart_min_px, ecart)
      }
    }
  }
  if (i === 0) {
    const b = await page.screenshot({ type: 'jpeg', quality: 70 })
    console.log(`CAPTURE tiroir_${i} ${b.toString('base64')}`)
  }
  await page.keyboard.press('Escape')
  await page.waitForTimeout(800)
  await page.mouse.move(5, 5)
  await page.waitForTimeout(800)
  const collees = await page.locator('.ant-tooltip:not(.ant-tooltip-hidden)').count()
  if (collees) {
    res.infobulles_collees += collees
    const b = await page.screenshot({ type: 'jpeg', quality: 70 })
    console.log(`CAPTURE infobulle_${i} ${b.toString('base64')}`)
  }
}
await browser.close()
console.log('RESULTAT ' + JSON.stringify(res))
process.exit(res.plantages || res.infobulles_collees || res.tiroirs_vides || res.chevauchements || erreurs.length ? 1 : 0)
