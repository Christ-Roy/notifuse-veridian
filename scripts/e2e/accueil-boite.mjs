// accueil-boite.mjs : partie navigateur de scripts/e2e/accueil-boite.py (lancée par lui dans lourd --navigateur).
// JETON (session Mail d'un compte jetable), MAIL_BASE et ESPACE viennent de l'environnement ; le jeton ne s'affiche jamais.
// Lecture seule : toute écriture /api/ et tout autre espace sont coupés avant de partir. Captures rendues en base64 sur stdout.
import { chromium } from 'playwright'

const { JETON, MAIL_BASE, ESPACE } = process.env
const TITRE = /Reliez la boîte qui enverra vos (mails|e-mails)|Link the mailbox that will send your emails/
const echecs = []
const dire = (ok, quoi) => { console.log((ok ? 'ok   ' : 'FAUX ') + quoi); if (!ok) echecs.push(quoi) }
const nav = await chromium.launch()

async function ouvrir(viewport, options = {}) {
  const ctx = await nav.newContext({ viewport, locale: 'fr-FR', ...options })
  await ctx.route('**/api/**', (r) => {
    const q = r.request(), u = new URL(q.url()), ws = u.searchParams.get('workspace_id')
    const ecrit = !['GET', 'HEAD', 'OPTIONS'].includes(q.method()) && u.pathname !== '/api/analytics.query'
    return ecrit || (ws && ws !== ESPACE) ? r.abort() : r.continue()
  })
  await ctx.addInitScript((j) => { try { localStorage.setItem('auth_token', j) } catch { /* page sans stockage */ } }, JETON)
  const page = await ctx.newPage()
  page.erreurs = []
  page.on('pageerror', (e) => page.erreurs.push(e.message))
  await page.goto(`${MAIL_BASE}/console/workspace/${ESPACE}`, { timeout: 60000 })
  return page
}
const capture = async (page, nom) => console.log(`CAPTURE ${nom} ${(await page.screenshot()).toString('base64')}`)

try {
  const page = await ouvrir({ width: 1440, height: 900 })
  const accueil = page.getByText(TITRE)
  await accueil.waitFor({ timeout: 40000 })
  await page.waitForTimeout(1200)
  dire(true, "l'accueil s'ouvre seul dans un espace sans boîte")
  dire((await page.locator('[data-veridian-choix]').count()) === 3, 'trois façons de relier une boîte')
  dire((await page.locator('[data-veridian-choix]').first().getAttribute('data-veridian-choix')) === 'connecter-gmail', 'Gmail par le Hub en premier')
  const texte = await page.locator('.ant-modal').last().innerText()
  const gmail = page.locator('[data-veridian-choix="connecter-gmail"]')
  dire((await gmail.locator('[data-veridian-connect-gmail]').innerText()).trim() === 'Continuer avec Google', 'bouton Google au libellé de sa charte')
  dire((await gmail.locator('[data-veridian-connect-gmail] svg path').count()) === 4, 'logo Google en quatre couleurs')
  const termes = await gmail.locator('[data-veridian-gmail-terms]').innerText()
  dire(/envoie en votre nom et ne lit pas votre boîte/.test(termes), 'la carte dit que Veridian ne lit pas la boîte')
  dire(/arrivent dans Veridian, pas dans votre Gmail/.test(termes), 'la carte dit où arrivent les réponses, avant la connexion')
  dire(!/[—–]/.test(texte), 'aucun tiret cadratin')
  dire(!/\b(tu|ton|ta|tes)\b/i.test(texte), 'vouvoiement')
  dire(!/choose yours|recommended|your emails/i.test(texte), 'textes en français')
  await capture(page, 'accueil')

  await page.locator('[data-veridian-choix="autre-fournisseur"] button').click()
  await page.getByRole('button', { name: /Créer et tester|Create and test/ }).waitFor({ timeout: 20000 })
  await page.waitForTimeout(800)
  dire(true, "« un autre fournisseur » charge l'assistant sur ses réglages SMTP")
  await capture(page, 'assistant')

  await page.reload()
  await accueil.waitFor({ timeout: 40000 })
  await page.getByRole('button', { name: /^(Plus tard|Later)$/ }).click()
  await page.locator('[data-veridian-banniere-boite]').waitFor({ timeout: 10000 })
  await page.waitForTimeout(800)
  dire(!(await accueil.isVisible().catch(() => false)), '« Plus tard » ferme la fenêtre, la bannière reste')
  await capture(page, 'banniere')
  await page.reload()
  await page.locator('[data-veridian-banniere-boite]').waitFor({ timeout: 40000 })
  await page.waitForTimeout(2500)
  dire(!(await accueil.isVisible().catch(() => false)), "l'accueil ne se rouvre pas tout seul, la bannière si")
  await page.locator('[data-veridian-banniere-boite] button').click()
  await accueil.waitFor({ timeout: 10000 })
  dire(true, "la bannière rouvre l'accueil")
  dire(page.erreurs.length === 0, `aucune erreur dans la page ${page.erreurs.slice(0, 2).join(' | ')}`)

  const tel = await ouvrir({ width: 390, height: 844 }, { deviceScaleFactor: 2, isMobile: true, hasTouch: true })
  await tel.getByText(TITRE).waitFor({ timeout: 40000 })
  await tel.waitForTimeout(1200)
  // 30/12/2026 : l'étiquette « Recommandé, sans mot de passe » coupait le titre en « Connecter G… » sur téléphone.
  dire(await tel.locator('[data-veridian-choix="connecter-gmail"] .ant-card-head-title').evaluate((e) => e.scrollWidth <= e.clientWidth), 'téléphone : le titre de la carte Gmail est entier')
  dire(await tel.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'téléphone : rien ne déborde')
  await capture(tel, 'telephone')
} catch (e) {
  console.log('FAUX parcours interrompu : ' + String(e.message).split('\n')[0]); echecs.push('parcours')
  const p = nav.contexts().at(-1)?.pages().at(-1); if (p) await capture(p, 'interruption').catch(() => {})
}
await nav.close()
console.log(echecs.length ? `VERDICT FAUX (${echecs.length})` : 'VERDICT VRAI')
process.exit(echecs.length ? 1 : 0)
