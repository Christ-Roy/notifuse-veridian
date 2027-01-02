// rattachement.mjs : partie navigateur de scripts/e2e/rattachement.py (lancée par lui dans lourd --navigateur). Rien de secret ne s'affiche.
import { chromium } from 'playwright'

const { COOKIES_HUB, MAIL_BASE, ESPACE, CAS } = process.env
const echecs = []
const dire = (ok, quoi) => { console.log((ok ? 'ok ' : 'FAUX ') + quoi); if (!ok) echecs.push(quoi) }
const nav = await chromium.launch()
const ctx = await nav.newContext({ viewport: { width: 1280, height: 800 }, locale: 'fr-FR' })
const page = await ctx.newPage()
const chemin = () => { const u = new URL(page.url()); return u.host + u.pathname }
const jeton = () => page.evaluate(() => { try { return !!localStorage.getItem('auth_token') } catch { return false } }).catch(() => false)
let juge = false
try {
  await ctx.addCookies(JSON.parse(COOKIES_HUB))
  await page.goto(`${MAIL_BASE}/veridian/oidc/start?next=${encodeURIComponent('/console/workspace/' + ESPACE)}`, { timeout: 60000, waitUntil: 'commit' })
  const fin = Date.now() + 60000
  const arrive = async () => (CAS === 'refus' ? chemin().endsWith('/veridian/oidc/callback') : chemin().includes('/console/workspace/' + ESPACE) && (await jeton()))
  while (Date.now() < fin && !(await arrive())) await page.waitForTimeout(1000)
  await page.waitForTimeout(CAS === 'refus' ? 1000 : 8000)
  console.log('arrivée ' + chemin())
  // Arrêté au Hub : la session d'épreuve ne passe pas, Mail n'a rien jugé.
  juge = new URL(page.url()).host === new URL(MAIL_BASE).host
  const texte = await page.locator('body').innerText()
  console.log(`CAPTURE ${CAS} ${(await page.screenshot()).toString('base64')}`)
  if (CAS === 'refus') {
    dire(/relié à un autre compte Veridian/.test(texte), 'la page dit pourquoi et vers qui se tourner')
    dire(!(await jeton()), 'aucune session Mail ouverte')
  } else {
    dire(await arrive(), 'la personne est dans son espace, session ouverte')
    dire(!/a échoué|Réessayez|refusée/.test(texte), 'aucune erreur à l’écran')
  }
} catch (e) {
  dire(false, 'parcours interrompu : ' + String(e.message).split('\n')[0])
} finally {
  await nav.close()
}
console.log(!juge ? 'VERDICT NON ABOUTI' : echecs.length ? 'VERDICT FAUX' : 'VERDICT VRAI')
