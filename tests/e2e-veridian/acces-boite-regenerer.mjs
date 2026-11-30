// acces-boite-regenerer.mjs : preuve en prod qu'un propriétaire ou admin de l'espace retrouve les réglages d'un accès et
// régénère son mot de passe en un clic (fiche 92), dans un vrai navigateur. Il agit sur le PREMIER accès actif de l'écran :
// à lancer seulement sur un accès de test (jamais la boîte d'un client).
// Lancé par scripts/e2e/csp-parcours-prod.py <espace> --parcours acces-boite-regenerer.mjs --sortie DIR (lien SSO en mémoire, LIEN).
// Sortie : « CAPTURE nom base64 », « RESULTAT {...} » (réglages et états, sans secret) et, une seule fois, « SECRET base64 » :
// le nouveau mot de passe, que le harnais écrit dans un fichier 0600 (jamais dans les journaux).
// Code : 0 = parcours joué (le résultat dit ce qui est vrai) ; 2 = non abouti.
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: 'fr-FR' })
const page = await ctx.newPage()
const capture = async (nom) => console.log(`CAPTURE ${nom} ${(await page.screenshot({ type: 'jpeg', quality: 70 })).toString('base64')}`)
const pause = (ms) => page.waitForTimeout(ms)

await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); await browser.close(); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/settings/mailboxes`, { timeout: 90000 })
await page.waitForLoadState('networkidle', { timeout: 30000 }).catch(() => {})
await pause(2000)

const res = { actifs: 0, bouton_reglage: false, mot_de_passe_affiche_avant: false, bouton_regenerer: false, regeneree: false,
  ancien_message_absent: false, reglages: [], secret_masque_apres: false }
const cartes = page.locator('[data-state="active"]')
res.actifs = await cartes.count()
if (res.actifs === 0) { console.log('RESULTAT ' + JSON.stringify(res)); console.log('NON ABOUTI : aucun accès actif'); await browser.close(); process.exit(2) }
const carte = cartes.first()
await carte.getByRole('button', { name: /Régler mon application|Set up my app/ }).first().click()
const dialogue = page.getByRole('dialog').first()
await dialogue.waitFor({ timeout: 15000 })
await dialogue.getByRole('button', { name: /Une autre application|Another app/ }).first().click()
await pause(1500)
res.bouton_reglage = true

// Réglages affichés : une valeur par ligne (libellé + valeur), sans mot de passe.
const lignes = dialogue.locator('[role="group"][aria-label]')
const n = await lignes.count()
for (let i = 0; i < n; i++) {
  const g = lignes.nth(i)
  const libelle = (await g.getAttribute('aria-label')) || ''
  if (/Mot de passe|Password/.test(libelle)) continue
  const code = await g.locator('code').first().innerText().catch(() => '')
  if (code) res.reglages.push([libelle, code.trim()])
}
res.mot_de_passe_affiche_avant = (await dialogue.locator('[data-testid="secret-value"]').count()) > 0
res.ancien_message_absent = !/créez un nouvel accès|create a new access/i.test((await dialogue.innerText()) || '')
const bouton = dialogue.getByRole('button', { name: /Créer un nouveau mot de passe|Create a new password/ })
res.bouton_regenerer = (await bouton.count()) > 0
await capture('regler_avant')
if (!res.bouton_regenerer) { console.log('RESULTAT ' + JSON.stringify(res)); console.log('NON ABOUTI : pas de bouton de régénération'); await browser.close(); process.exit(2) }

// Confirmation (bulle) : le dernier bouton du même nom est celui de la bulle.
await bouton.first().click()
const ok = page.getByRole('button', { name: /Créer un nouveau mot de passe|Create a new password/ }).last()
await ok.click()
const groupeMdp = dialogue.locator('[role="group"][aria-label]').filter({ hasText: /Mot de passe|Password/ }).first()
await groupeMdp.locator('[data-testid="secret-value"]').waitFor({ timeout: 20000 }).catch(() => {})
res.regeneree = (await dialogue.locator('[data-testid="secret-value"]').count()) > 0
await pause(800)
res.secret_masque_apres = res.regeneree && /•/.test((await groupeMdp.locator('[data-testid="secret-value"]').innerText()) || '')
await capture('regler_apres_masque')

// Affichage le temps de le lire côté harnais : valeur transmise en base64, jamais écrite dans les journaux.
await groupeMdp.getByRole('button', { name: /Afficher|Show/ }).first().click()
await pause(300)
const clair = ((await groupeMdp.locator('[data-testid="secret-value"]').innerText()) || '').trim()
if (clair && !clair.includes('•')) console.log('SECRET ' + Buffer.from(clair, 'utf8').toString('base64'))
res.reglages_et_secret_transmis = Boolean(clair && !clair.includes('•'))

console.log('RESULTAT ' + JSON.stringify(res))
await browser.close()
process.exit(res.regeneree && res.reglages_et_secret_transmis ? 0 : 1)
