// pieces-jointes.mjs : preuve en prod des pièces jointes d'un mail écrit dans la boîte (30/11/2026, Robert : « il faut qu'on
// puisse mettre des pièces jointes dans les mails quand on utilise la boîte notifuse »). Écrit un nouveau message, joint un
// PDF, relit la confirmation, ENVOIE (un mail de TEST libellé, à une adresse à nous seulement : A=…@veridian.site).
//   scripts/e2e/csp-parcours-prod.py <espace> --parcours pieces-jointes.mjs --env A=r.brunon@veridian.site --env PROFIL=relai-agence-2
// Sortie : « CAPTURE nom base64 » (composeur, confirmation, issue) et « RESULTAT {...} ».
// Code : 0 = parti avec sa pièce jointe, 1 = écart, 2 = non abouti.
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
const A = process.env.A || ''
const PROFIL = process.env.PROFIL || ''
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }
if (!/@veridian\.site$/i.test(A)) { console.log('NON ABOUTI : destinataire hors veridian.site refusé (A=…@veridian.site)'); process.exit(2) }

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'fr-FR' })
const page = await ctx.newPage()
const cap = async (n) => console.log(`CAPTURE ${n} ${(await page.screenshot({ type: 'jpeg', quality: 72 })).toString('base64')}`)
await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/inbox?ecrire=${encodeURIComponent(A)}`, { timeout: 90000 })
try { await page.getByTestId('compose-subject').waitFor({ timeout: 45000 }) } catch { console.log('NON ABOUTI : composeur absent'); await cap('sans_composeur'); process.exit(2) }

const res = { profil: false, piece_listee: false, confirmation: false, statut: '' }
const sujet = `TEST pièce jointe depuis la boîte (${new Date().toISOString().slice(0, 16)}Z)`
await page.getByTestId('compose-subject').fill(sujet)
await page.getByTestId('compose-text').fill('TEST : mail de preuve des pièces jointes, écrit et envoyé depuis la console Mail. À ignorer.')
// Profil d'envoi : celui demandé (PROFIL), dans la liste déroulante.
const select = page.getByRole('combobox', { name: "Profil d'envoi" })
if (await select.isVisible().catch(() => false)) {
  await select.click()
  const opt = page.locator('.ant-select-item-option').filter({ hasText: PROFIL }).first()
  if (await opt.isVisible().catch(() => false)) { await opt.click(); res.profil = true }
}
const pdf = Buffer.from('%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n')
await page.getByTestId('compose-attachments-input').setInputFiles({ name: 'devis-test-veridian.pdf', mimeType: 'application/pdf', buffer: pdf })
res.piece_listee = /devis-test-veridian\.pdf/.test((await page.getByTestId('compose-attachments-list').innerText().catch(() => '')) || '')
await page.waitForTimeout(500)
await cap('composeur')
await page.getByRole('button', { name: /Relire et envoyer/ }).click()
await page.getByText('Envoyer ce message ?').waitFor({ timeout: 15000 }).catch(() => {})
res.confirmation = /devis-test-veridian\.pdf/.test((await page.getByTestId('compose-confirm-attachments').innerText().catch(() => '')) || '')
await cap('confirmation')
await page.locator('.ant-modal').getByRole('button', { name: /^Envoyer$/ }).click()
const issue = page.getByTestId('compose-outcome')
await issue.waitFor({ timeout: 60000 }).catch(() => {})
res.statut = (await issue.getAttribute('data-outcome').catch(() => '')) || ''
res.sujet = sujet
await page.waitForTimeout(800)
await cap('issue')
console.log('RESULTAT ' + JSON.stringify(res))
await browser.close()
process.exit(res.profil && res.piece_listee && res.confirmation && (res.statut === 'sent' || res.statut === 'sending') ? 0 : 1)
