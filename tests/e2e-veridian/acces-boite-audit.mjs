// acces-boite-audit.mjs : ce que le propriétaire (ou l'admin) de l'espace voit AUJOURD'HUI sur « Mailbox access » pour un accès
// déjà créé : le mot de passe est-il retrouvable, les réglages à recopier le sont-ils ? Lecture seule, dans un vrai navigateur.
// Lancé par scripts/e2e/csp-parcours-prod.py <espace> --parcours acces-boite-audit.mjs --sortie DIR (lien SSO en mémoire, LIEN).
// Sortie : « CAPTURE nom base64 » (JPEG) et « RESULTAT {...} ».
// Code : 0 = l'audit a été mené (le résultat dit ce qui est visible) ; 2 = non abouti (connexion, ou aucun accès actif à régler).
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: 'fr-FR' })
const page = await ctx.newPage()
const capture = async (nom) => console.log(`CAPTURE ${nom} ${(await page.screenshot({ type: 'jpeg', quality: 70 })).toString('base64')}`)

await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); await browser.close(); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/settings/mailboxes`, { timeout: 90000 })
await page.waitForLoadState('networkidle', { timeout: 30000 }).catch(() => {})
await page.waitForTimeout(2000)

const res = { cartes: 0, actives: 0, mot_de_passe_retrouvable: false, reglages_dans_la_carte: false, message_nouvel_acces: false, dialogue: {} }
res.cartes = await page.locator('[data-state]').count()
res.actives = await page.locator('[data-state="active"]').count()
await capture('acces_liste')
if (res.actives === 0) {
  console.log('RESULTAT ' + JSON.stringify(res)); console.log('NON ABOUTI : aucun accès actif à régler'); await browser.close(); process.exit(2)
}
const carte = page.locator('[data-state="active"]').first()
res.reglages_dans_la_carte = (await carte.getByText(/Mot de passe|Password|imap|smtp/i).count()) > 0
await carte.getByRole('button').first().click()
const dialogue = page.getByRole('dialog').first()
await dialogue.waitFor({ timeout: 15000 }).catch(() => {})
await page.waitForTimeout(1500)
// Étape « Quelle application ? » : les réglages ne s'affichent qu'après le choix. On prend « Une autre application », le cas général.
await dialogue.getByRole('button', { name: /Une autre application|Another app/ }).first().click().catch(() => {})
await page.waitForTimeout(1500)
const texte = (await dialogue.innerText().catch(() => '')) || ''
res.serveurs_affiches = /imap\.veridian\.site|smtp\.veridian\.site/.test(texte)
res.dialogue = {
  secret_visible: (await dialogue.locator('[data-testid="secret-value"]').count()) > 0,
  texte_nouvel_acces: /cannot be shown again|create a new access|nouvel accès|ne peut plus être affiché/i.test(texte),
  serveur_imap: /IMAP/i.test(texte),
  serveur_smtp: /SMTP/i.test(texte),
  identifiant: texte.includes((await carte.locator('strong, .ant-typography').first().innerText().catch(() => '')).trim())
}
res.mot_de_passe_retrouvable = res.dialogue.secret_visible
res.bouton_regenerer = (await dialogue.getByRole('button', { name: /Créer un nouveau mot de passe|Create a new password/ }).count()) > 0
res.message_nouvel_acces = res.dialogue.texte_nouvel_acces
await capture('dialogue_regler')
console.log('RESULTAT ' + JSON.stringify(res))
await browser.close()
process.exit(0)
