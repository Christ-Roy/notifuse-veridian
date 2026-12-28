// deconnexion.mjs : partie navigateur de scripts/e2e/deconnexion.py (lancée par lui dans lourd --navigateur).
// COOKIES_HUB (session Hub d'un compte jetable), HUB_BASE et MAIL_BASE viennent de l'environnement ; rien de secret ne s'affiche.
import { chromium } from 'playwright'

const { COOKIES_HUB, HUB_BASE, MAIL_BASE, ESPACE } = process.env
const echecs = []
const dire = (ok, quoi) => { console.log((ok ? 'ok   ' : 'FAUX ') + quoi); if (!ok) echecs.push(quoi) }
const nav = await chromium.launch()
let courante = null, entre = false
const chemin = (page) => { const u = new URL(page.url()); return u.host + u.pathname }
const jeton = (page) => page.evaluate(() => { try { return !!localStorage.getItem('auth_token') } catch { return false } })
const sessionHub = async (ctx) => !!(await (await ctx.request.get(`${HUB_BASE}/api/auth/session`)).json().catch(() => null))?.user
const capture = async (page, nom) => console.log(`CAPTURE ${nom} ${(await page.screenshot()).toString('base64')}`)

// Une personne entre dans Mail avec sa seule session du Hub.
async function entrer() {
  const ctx = await nav.newContext({ viewport: { width: 1440, height: 900 }, locale: 'fr-FR' })
  await ctx.addCookies(JSON.parse(COOKIES_HUB))
  const page = await ctx.newPage()
  page.vues = []
  page.on('framenavigated', (f) => { if (f === page.mainFrame()) page.vues.push(new URL(f.url()).pathname) })
  courante = page
  await page.goto(`${MAIL_BASE}/veridian/oidc/start?next=${encodeURIComponent('/console/workspace/' + ESPACE)}`, { timeout: 60000, waitUntil: 'commit' })
  const fin = Date.now() + 60000
  while (Date.now() < fin && !(chemin(page).includes('/console/workspace/') && (await jeton(page).catch(() => false)))) await page.waitForTimeout(1000)
  const hub = await sessionHub(ctx), mail = await jeton(page)
  if (!hub || !mail) throw new Error(`entrée dans Mail impossible (session Hub ${hub}, session Mail ${mail}), arrivée ${chemin(page)}, chemin ${page.vues.join(' > ')}`)
  entre = true
  return { ctx, page }
}
async function deconnecter(page) {
  const plusTard = page.getByRole('button', { name: /^(Plus tard|Later)$/ })
  await plusTard.waitFor({ timeout: 15000 }).then(() => plusTard.click()).catch(() => {})
  await page.waitForTimeout(800)
  await page.getByRole('button', { name: /e2e-sso/ }).click()
  await page.getByRole('menuitem', { name: /Déconnexion|Se déconnecter|Logout/ }).click()
}

try {
  // La session de l'ancien monde d'abord : elle n'a pas d'id_token, le Hub demande confirmation. On ne confirme pas, sa session doit rester.
  {
    const { ctx, page } = await entrer()
    const indices = (await ctx.cookies()).filter((c) => c.name.startsWith('veridian_oidc_indice'))
    dire(indices.length > 0 && indices.every((c) => c.httpOnly && c.secure), "l'id_token est gardé hors de portée du JavaScript (HttpOnly, Secure)")
    await ctx.clearCookies({ name: /^veridian_oidc_indice/ })
    await deconnecter(page)
    await page.waitForTimeout(8000)
    dire(chemin(page).startsWith(new URL(HUB_BASE).host), `sans id_token : l'écran de confirmation du Hub (${chemin(page)})`)
    dire(!/erreur|error|invalid/i.test(await page.locator('body').innerText()), 'sans id_token : aucun message d’erreur')
    await capture(page, 'confirmation')
    await ctx.close()
  }
  const { ctx, page } = await entrer()
  await capture(page, 'avant')
  page.vues = []
  await deconnecter(page)
  await page.waitForTimeout(8000)
  await capture(page, 'apres')
  console.log('pages traversées : ' + page.vues.join(' > '))
  dire(!(await jeton(page)), 'Mail est fermé : plus de jeton dans le navigateur')
  dire(!(await sessionHub(ctx)), 'la session du Hub est fermée aussi')
  dire(/\/console\/signin$/.test(chemin(page)), `retour à la page de connexion de Mail, sans second écran (${chemin(page)})`)
  // Tout le monde arrive ici en se déconnectant : le lien du code ne sort pas de sa carte (28/12), ordinateur puis téléphone.
  for (const largeur of [1440, 360]) {
    await page.setViewportSize({ width: largeur, height: 800 })
    const [lien, carte] = [await page.getByTestId('signin-local-toggle').locator('span').first().boundingBox(), await page.locator('.ant-card').first().boundingBox()]
    dire(lien && carte && lien.x >= carte.x && lien.x + lien.width <= carte.x + carte.width && carte.x >= 0 && carte.x + carte.width <= largeur, `page de connexion : rien ne déborde à ${largeur} px`)
  }
  await capture(page, 'connexion-telephone')
  dire((await ctx.cookies()).every((c) => !c.name.startsWith('veridian_oidc_indice')), "l'id_token est effacé du navigateur")
  await page.goto(`${MAIL_BASE}/console`, { timeout: 60000 })
  await page.waitForTimeout(8000)
  dire(!(await jeton(page)) && !/\/workspace\//.test(page.url()), `revenir sur Mail ne reconnecte pas tout seul (${chemin(page)})`)
} catch (e) {
  console.log('FAUX parcours interrompu : ' + String(e.message).split('\n')[0])
  echecs.push('interrompu')
  if (courante) await capture(courante, 'interruption').catch(() => {})
} finally {
  await nav.close()
}
// Jamais entré : rien n'a été jugé, ce n'est pas un défaut de la déconnexion.
console.log(!entre ? 'VERDICT NON ABOUTI' : echecs.length ? 'VERDICT FAUX' : 'VERDICT VRAI')
