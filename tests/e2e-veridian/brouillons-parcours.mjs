// brouillons-parcours.mjs : preuve en prod du dossier Brouillons (fiche 84, Brique 1). Ouvre la boîte, passe sur le dossier
// Brouillons, vérifie le badge « Préparé par l'IA », ouvre le brouillon, « Relire et envoyer » (confirmation, envoi par le
// chemin existant), puis vérifie que le brouillon a disparu.
//   scripts/e2e/csp-parcours-prod.py robertbrunon --parcours brouillons-parcours.mjs
// Sortie : « CAPTURE nom base64 » et « RESULTAT {...} ». Code : 0 = vert, 1 = écart, 2 = non abouti.
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'fr-FR' })
const page = await ctx.newPage()
const cap = async (n) => console.log(`CAPTURE ${n} ${(await page.screenshot({ type: 'jpeg', quality: 72 })).toString('base64')}`)
const res = { liste: false, badge_ia: false, fiche: false, envoye: false, brouillon_retire: false, statut: '' }

await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/inbox`, { timeout: 90000 })
const dossier = page.getByTestId('inbox-folder')
try { await dossier.waitFor({ timeout: 60000 }) } catch { console.log('NON ABOUTI : sélecteur de dossier absent'); await cap('sans_dossier'); process.exit(2) }
await dossier.getByText(/Brouillons|Drafts/).first().click()
const liste = page.getByTestId('draft-list')
try { await liste.waitFor({ timeout: 45000 }); res.liste = true } catch { console.log('NON ABOUTI : liste des brouillons absente'); await cap('sans_liste'); process.exit(2) }
await page.waitForTimeout(500)
res.badge_ia = await page.getByTestId('draft-ai-badge').first().isVisible().catch(() => false)
await cap('brouillons_liste')
const premier = page.getByTestId('draft-item').first()
if (!(await premier.isVisible().catch(() => false))) { console.log('NON ABOUTI : aucun brouillon dans la liste'); process.exit(2) }
await premier.click()
res.fiche = await page.getByTestId('draft-view').waitFor({ timeout: 30000 }).then(() => true).catch(() => false)
await page.waitForTimeout(500)
await cap('brouillon_fiche')
await page.getByRole('button', { name: /Relire et envoyer/ }).click()
await page.getByText('Envoyer ce message ?').waitFor({ timeout: 15000 }).catch(() => {})
await cap('confirmation')
await page.locator('.ant-modal').getByRole('button', { name: /^Envoyer$/ }).click()
const issue = page.getByTestId('compose-outcome')
await issue.waitFor({ timeout: 60000 }).catch(() => {})
res.statut = (await page.getByText('Le mail est parti').isVisible().catch(() => false)) ? 'sent' : ((await page.getByText('Envoi refusé').isVisible().catch(() => false)) ? 'refused' : '')
res.envoye = res.statut === 'sent'
await page.getByTestId('draft-sent').waitFor({ timeout: 30000 }).catch(() => {})
await page.waitForTimeout(800)
await cap('issue')
res.brouillon_retire = (await page.getByTestId('draft-sent').isVisible().catch(() => false)) || (await page.getByTestId('draft-item').count()) === 0
console.log('RESULTAT ' + JSON.stringify(res))
await browser.close()
process.exit(res.badge_ia && res.fiche && res.envoye && res.brouillon_retire ? 0 : 1)
