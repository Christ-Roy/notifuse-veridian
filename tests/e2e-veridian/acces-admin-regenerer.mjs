// acces-admin-regenerer.mjs : preuve en prod du rôle admin d'espace (fiche 95) sur un accès d'espace de test.
// MODE=admin : le compte est admin (non propriétaire). Il régénère le mot de passe par l'écran ; le neuf part en « SECRET »
//   (fichier 0600 côté harnais, jamais affiché).
// MODE=membre : le compte est simple membre. Pas de bouton, et un appel direct de la route est refusé (403, not_yours).
// Lancé par scripts/e2e/csp-parcours-prod.py <espace> --compte <adresse> --parcours acces-admin-regenerer.mjs --env MODE=admin
// Accès visé : celui dont le libellé commence par « PREUVE admin » (accès d'espace, créé pour la preuve, révoqué ensuite).
// Sortie : « CAPTURE », « RESULTAT {...} » (sans secret), « SECRET base64 » (mode admin seulement).
// Code : 0 = parcours joué ; 2 = non abouti.
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
const MODE = process.env.MODE || 'admin'
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: 'fr-FR' })
const page = await ctx.newPage()
const capture = async (nom) => console.log(`CAPTURE ${MODE}_${nom} ${(await page.screenshot({ type: 'jpeg', quality: 70 })).toString('base64')}`)
const pause = (ms) => page.waitForTimeout(ms)

await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); await browser.close(); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/settings/mailboxes`, { timeout: 90000 })
await page.waitForLoadState('networkidle', { timeout: 30000 }).catch(() => {})
await pause(2000)

// Qui est connecté, et quel accès de test est visible.
const liste = await page.evaluate(async (ws) => {
  const t = localStorage.getItem('auth_token')
  const r = await fetch(`/api/veridian/mail.access.list?workspace_id=${ws}`, { headers: { Authorization: `Bearer ${t}` } })
  return { status: r.status, accesses: r.ok ? (await r.json()).accesses : [] }
}, WS)
const cible = (liste.accesses || []).find((a) => /^PREUVE admin/.test(a.label || '') && !a.revoked_at)
const res = { mode: MODE, liste_status: liste.status, acces_trouve: Boolean(cible), can_reset_serveur: cible ? Boolean(cible.can_reset) : null,
  bouton_visible: false, regeneree: false, secret_visible_avant: false, appel_direct: null }
if (!cible) { console.log('RESULTAT ' + JSON.stringify(res)); console.log('NON ABOUTI : accès de preuve introuvable pour ce compte'); await browser.close(); process.exit(2) }

const carte = page.locator('[data-state="active"]').filter({ hasText: 'PREUVE admin' }).first()
await carte.waitFor({ timeout: 20000 }).catch(() => {})
const boutonRegler = carte.getByRole('button', { name: /Régler mon application|Set up my app/ }).first()
const reglerVisible = (await boutonRegler.count()) > 0

if (MODE === 'admin') {
  await boutonRegler.click()
  const dialogue = page.getByRole('dialog').first()
  await dialogue.waitFor({ timeout: 15000 })
  await dialogue.getByRole('button', { name: /Une autre application|Another app/ }).first().click()
  await pause(1500)
  const bouton = dialogue.getByRole('button', { name: /Créer un nouveau mot de passe|Create a new password/ })
  res.bouton_visible = (await bouton.count()) > 0
  res.secret_visible_avant = (await dialogue.locator('[data-testid="secret-value"]').count()) > 0
  await capture('regler_avant')
  if (!res.bouton_visible) { console.log('RESULTAT ' + JSON.stringify(res)); console.log('NON ABOUTI : pas de bouton pour l\'admin'); await browser.close(); process.exit(2) }
  await bouton.first().click()
  await page.getByRole('button', { name: /Créer un nouveau mot de passe|Create a new password/ }).last().click()
  const groupe = dialogue.locator('[role="group"][aria-label]').filter({ hasText: /Mot de passe|Password/ }).first()
  await groupe.locator('[data-testid="secret-value"]').waitFor({ timeout: 20000 }).catch(() => {})
  res.regeneree = (await groupe.locator('[data-testid="secret-value"]').count()) > 0
  await pause(800)
  await capture('regler_apres_masque')
  await groupe.getByRole('button', { name: /Afficher|Show/ }).first().click()
  await pause(300)
  const clair = ((await groupe.locator('[data-testid="secret-value"]').innerText()) || '').trim()
  if (clair && !clair.includes('•')) console.log('SECRET ' + Buffer.from(clair, 'utf8').toString('base64'))
  res.secret_transmis = Boolean(clair && !clair.includes('•'))
} else {
  // Membre : aucun bouton de régénération, et la route refuse un appel direct.
  res.bouton_visible = reglerVisible && (await carte.getByRole('button', { name: /Créer un nouveau mot de passe/ }).count()) > 0
  await boutonRegler.click().catch(() => {})
  await pause(1500)
  const dialogue = page.getByRole('dialog').first()
  await dialogue.getByRole('button', { name: /Une autre application|Another app/ }).first().click().catch(() => {})
  await pause(1000)
  res.bouton_visible = res.bouton_visible || ((await dialogue.getByRole('button', { name: /Créer un nouveau mot de passe/ }).count()) > 0)
  await capture('regler_membre')
  const appel = await page.evaluate(async ({ ws, id }) => {
    const t = localStorage.getItem('auth_token')
    const r = await fetch('/api/veridian/mail.access.resetSecret', { method: 'POST',
      headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${t}` }, body: JSON.stringify({ workspace_id: ws, id }) })
    let code = ''
    try { code = (await r.json()).code || '' } catch { code = '' }
    return { status: r.status, code }
  }, { ws: WS, id: cible.id })
  res.appel_direct = appel
}

console.log('RESULTAT ' + JSON.stringify(res))
await browser.close()
process.exit(0)
