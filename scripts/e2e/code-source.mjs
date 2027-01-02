// code-source.mjs : partie navigateur de scripts/e2e/code-source.py (lancée par lui dans lourd --navigateur).
// JETON (session Mail d'un compte jetable), MAIL_BASE et ESPACE viennent de l'environnement ; le jeton ne s'affiche jamais. Lecture seule.
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { chromium } from 'playwright'

const { JETON, MAIL_BASE, ESPACE } = process.env
const echecs = []
const dire = (ok, quoi) => { console.log((ok ? 'ok   ' : 'FAUX ') + quoi); if (!ok) echecs.push(quoi) }
const nav = await chromium.launch()
try {
  for (const [nom, viewport] of [['ordinateur', { width: 1440, height: 900 }], ['telephone', { width: 390, height: 844 }]]) {
    const ctx = await nav.newContext({ viewport, locale: 'fr-FR', acceptDownloads: true })
    await ctx.route('**/api/**', (r) => (['GET', 'HEAD', 'OPTIONS'].includes(r.request().method()) || r.request().url().includes('/api/analytics.query') ? r.continue() : r.abort()))
    await ctx.addInitScript((j) => { try { localStorage.setItem('auth_token', j) } catch { /* page sans stockage */ } }, JETON)
    const page = await ctx.newPage()
    await page.goto(`${MAIL_BASE}/console/workspace/${ESPACE}/lists`, { timeout: 60000 })
    const lien = page.getByRole('link', { name: 'Code source', exact: true })
    await lien.waitFor({ timeout: 40000 })
    const plusTard = page.getByRole('button', { name: 'Plus tard' }) // l'accueil d'un espace neuf couvre la page
    await plusTard.waitFor({ timeout: 40000 })
    await plusTard.click()
    await plusTard.waitFor({ state: 'hidden', timeout: 20000 })
    await page.waitForTimeout(800)
    await lien.scrollIntoViewIfNeeded()
    dire(await lien.isVisible(), `${nom} : le lien « Code source » est au pied de la page`)
    dire((await lien.evaluate((e) => e.getClientRects().length)) === 1, `${nom} : le lien tient sur une ligne`)
    const large = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    dire(large <= 1, `${nom} : rien ne déborde (${large} px)`)
    console.log(`CAPTURE code-source-${nom} ${(await page.screenshot()).toString('base64')}`)
    if (nom === 'ordinateur') {
      const [fichier] = await Promise.all([page.waitForEvent('download', { timeout: 60000 }), lien.click()])
      const octets = readFileSync(await fichier.path())
      dire(/^notifuse-veridian-.*\.tar\.gz$/.test(fichier.suggestedFilename()), `un clic télécharge ${fichier.suggestedFilename()}`)
      dire(octets.length > 1e6 && octets[0] === 0x1f && octets[1] === 0x8b, `archive lisible, ${octets.length} octets`)
      console.log(`EMPREINTE ${createHash('sha256').update(octets).digest('hex')}`)
    }
    await ctx.close()
  }
  console.log(echecs.length ? 'VERDICT FAUX' : 'VERDICT VRAI')
} finally {
  await nav.close()
}
