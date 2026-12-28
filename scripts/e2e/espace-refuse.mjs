// espace-refuse.mjs : partie navigateur de scripts/e2e/espace-refuse.py (lancée par lui dans lourd --navigateur).
import { chromium } from 'playwright'

const { JWT_MAIL, MAIL_BASE, ESPACE, DISPARU, VOISIN } = process.env
const echecs = []
const dire = (ok, quoi) => { console.log((ok ? 'ok   ' : 'FAUX ') + quoi); if (!ok) echecs.push(quoi) }
const nav = await chromium.launch()
const capture = async (page, nom) => console.log(`CAPTURE ${nom} ${(await page.screenshot()).toString('base64')}`)
try {
  const ctx = await nav.newContext({ viewport: { width: 1440, height: 900 }, locale: 'fr-FR' })
  await ctx.addInitScript((t) => { try { localStorage.setItem('auth_token', t) } catch {} }, JWT_MAIL)
  const page = await ctx.newPage()
  const ecran = page.getByTestId('space-denied')
  await page.goto(`${MAIL_BASE}/console/workspace/${ESPACE}`, { timeout: 60000 })
  await page.locator('.ant-layout-sider, .ant-layout-header').first().waitFor({ timeout: 60000 })
  await page.waitForTimeout(4000)
  dire((await ecran.count()) === 0, "son propre espace s'ouvre normalement")
  for (const [nom, espace] of [['disparu', DISPARU], ['voisin', VOISIN]]) {
    const erreurs = []
    const noter = (r) => { if (r.status() >= 500) erreurs.push(`${r.status()} ${new URL(r.url()).pathname}`) }
    page.on('response', noter)
    await page.goto(`${MAIL_BASE}/console/workspace/${espace}/contacts`, { timeout: 60000 })
    const vu = await ecran.waitFor({ timeout: 30000 }).then(() => true).catch(() => false)
    dire(vu, `espace ${nom} : l'écran dit qu'on n'y a pas accès`)
    if (vu) dire(/pas accès à cet espace/.test(await ecran.innerText()), `espace ${nom} : le texte est en français`)
    dire(erreurs.length === 0, `espace ${nom} : aucune erreur serveur ${erreurs.join(', ')}`)
    await capture(page, `refus-${nom}`)
    page.off('response', noter)
  }
  await page.setViewportSize({ width: 360, height: 800 })
  await page.waitForTimeout(500)
  dire(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'rien ne déborde à 360 px')
  await capture(page, 'refus-telephone')
  await ecran.locator('button').first().click({ timeout: 10000 })
  await page.waitForTimeout(6000)
  dire((await ecran.count()) === 0, `le bouton ramène à ses espaces (${new URL(page.url()).pathname})`)
  console.log(echecs.length ? 'ECRAN FAUX' : 'ECRAN VRAI')
} catch (e) {
  console.log('NON ABOUTI : ' + String(e.message).split('\n')[0])
} finally {
  await nav.close()
}
