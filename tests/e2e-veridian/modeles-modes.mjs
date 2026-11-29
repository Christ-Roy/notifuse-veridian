// modeles-modes.mjs : preuve, dans un vrai navigateur et sur la console servie, que le mode d'un modele
// existant se change (doc 102). LECTURE SEULE : ouvre le premier modele en code MJML de l'espace, passe
// son editeur de Code a Visuel, capture, puis ferme SANS enregistrer. Aucune requete d'ecriture n'est
// envoyee (verifie : templates.create / templates.update absents du trafic).
// Lance par
//   scripts/e2e/csp-parcours-prod.py <espace> --parcours modeles-modes.mjs [--env LARGEUR=1440]
// Sortie : « CAPTURE nom base64 » (JPEG) et « RESULTAT {...} ».
// Code : 0 = selecteur actif, bascule faite dans l'editeur, aucune ecriture ; 1 = selecteur verrouille ou
// bascule refusee ; 2 = non abouti (connexion, espace sans modele en code, liste absente).
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }
const LARGEUR = Number(process.env.LARGEUR || 1440)

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: LARGEUR, height: 900 }, deviceScaleFactor: 1, locale: 'fr-FR' })
const page = await ctx.newPage()

const ecritures = []
page.on('request', (req) => {
  if (req.method() === 'POST' && /\/api\/templates\.(create|update)/.test(req.url())) ecritures.push(req.url())
})

await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); await browser.close(); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/templates`, { timeout: 90000 })
try { await page.locator('.ant-table-tbody tr.ant-table-row').first().waitFor({ timeout: 45000 }) } catch {
  console.log('NON ABOUTI : liste des modeles absente'); await browser.close(); process.exit(2)
}

const mode = page.getByTestId('template-editor-mode')
const fermerTiroir = async () => {
  await page.locator('.ant-drawer-open .ant-drawer-close').first().click({ timeout: 5000 }).catch(() => {})
  await page.locator('.ant-drawer-open').first().waitFor({ state: 'detached', timeout: 10000 }).catch(() => {})
  // Un tiroir qui demande « quitter sans enregistrer » : on quitte sans enregistrer.
  await page.getByRole('button', { name: /^(Discard|Quitter sans enregistrer|Ignorer|Leave)$/ }).click({ timeout: 2000 }).catch(() => {})
}
const res = { largeur: LARGEUR, modeles_essayes: 0, modele_en_code: false, selecteur_actif: false, bascule: false, ecritures: 0 }
const lignes = await page.locator('.ant-table-tbody tr.ant-table-row').count()
let trouve = false
for (let i = 0; i < Math.min(lignes, 25) && !trouve; i++) {
  res.modeles_essayes++
  const ouvert = await page.locator('.ant-table-tbody tr.ant-table-row').nth(i).locator('button').first()
    .click({ timeout: 15000 }).then(() => true).catch(() => false)
  if (!ouvert) continue
  await mode.waitFor({ timeout: 20000 }).catch(() => {})
  const actif = await mode.locator('input:checked').getAttribute('value').catch(() => null)
  if (actif === 'code') { trouve = true; break }
  // Échap ne ferme pas le tiroir de l'éditeur (29/11/2026 : le tiroir restait et interceptait le clic suivant).
  await fermerTiroir()
}
if (!trouve) {
  console.log('RESULTAT ' + JSON.stringify(res))
  console.log('NON ABOUTI : aucun modele en code MJML parmi les premiers modeles de l\'espace')
  await browser.close()
  process.exit(2)
}
res.modele_en_code = true

const visuel = mode.locator('input[value="visual"]')
res.selecteur_actif = !(await visuel.isDisabled())
await mode.locator('label', { hasText: 'Visual' }).click()
await page.waitForTimeout(1200)

const confirmation = page.locator('.ant-modal-confirm')
if (await confirmation.isVisible().catch(() => false)) {
  res.confirmation = (await confirmation.innerText().catch(() => '')).slice(0, 200)
  const b = await page.screenshot({ type: 'jpeg', quality: 70 })
  console.log(`CAPTURE confirmation_${LARGEUR} ${b.toString('base64')}`)
  await confirmation.getByRole('button', { name: /^Switch to Visual$|^Passer en visuel$/ }).click()
  await page.waitForTimeout(1200)
}

res.bascule = await visuel.isChecked().catch(() => false)
const capture = await page.screenshot({ type: 'jpeg', quality: 70 })
console.log(`CAPTURE visuel_${LARGEUR} ${capture.toString('base64')}`)

// Fermer sans enregistrer : aucune ecriture n'est envoyee.
await fermerTiroir()
await page.waitForTimeout(800)
res.ecritures = ecritures.length
console.log('RESULTAT ' + JSON.stringify(res))
await browser.close()
process.exit(res.selecteur_actif && res.bascule && res.ecritures === 0 ? 0 : 1)
