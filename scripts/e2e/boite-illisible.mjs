// boite-illisible.mjs : partie navigateur de scripts/e2e/boite-illisible.py (lancée par lui dans lourd --navigateur).
import { chromium } from 'playwright'

const { JWT_MAIL, MAIL_BASE, ESPACE } = process.env
const echecs = []
const dire = (ok, quoi) => { console.log((ok ? 'ok   ' : 'FAUX ') + quoi); if (!ok) echecs.push(quoi) }
const nav = await chromium.launch()
const capture = async (page, nom) => console.log(`CAPTURE ${nom} ${(await page.screenshot()).toString('base64')}`)
try {
  const ctx = await nav.newContext({ viewport: { width: 1440, height: 900 }, locale: 'fr-FR' })
  await ctx.addInitScript((t) => { try { localStorage.setItem('auth_token', t) } catch {} }, JWT_MAIL)
  const page = await ctx.newPage()
  await page.goto(`${MAIL_BASE}/console/workspace/${ESPACE}/inbox`, { timeout: 60000 })
  const tete = page.getByTestId('inbox-unread')
  await tete.waitFor({ timeout: 60000 })
  dire(/n'a jamais été lue/.test(await tete.innerText()), 'boîte de réception : la boîte muette est annoncée, en français')
  await capture(page, 'boite-de-reception')
  await tete.getByRole('button', { name: 'Réparer' }).click()
  await page.waitForURL('**/sending-profiles**', { timeout: 30000 })
  dire(true, '« Réparer » mène aux profils d’envoi')
  const alerte = page.getByTestId('inbox-reading').first()
  await alerte.waitFor({ timeout: 60000 })
  await alerte.scrollIntoViewIfNeeded()
  const texte = await alerte.innerText()
  dire(/refuse le mot de passe de lecture/.test(texte) && /recevoir une relance/.test(texte), 'profils : la cause et la conséquence')
  await capture(page, 'profils-ordinateur')
  await page.setViewportSize({ width: 360, height: 800 })
  await alerte.scrollIntoViewIfNeeded()
  await page.waitForTimeout(500)
  dire(await alerte.evaluate((e) => e.getBoundingClientRect().right <= window.innerWidth + 1), 'l’alerte tient à 360 px')
  await capture(page, 'profils-telephone')
  await page.setViewportSize({ width: 1440, height: 900 })
  await alerte.getByRole('button', { name: "Utiliser le mot de passe d'envoi" }).click()
  await page.waitForTimeout(600)
  await capture(page, 'profils-confirmation')
  await page.getByRole('button', { name: "L'utiliser" }).click()
  const retour = page.getByText(/refuse aussi le mot de passe d'envoi/)
  dire(await retour.waitFor({ timeout: 40000 }).then(() => true).catch(() => false), 'le refus du serveur est dit, avec quoi faire')
  await capture(page, 'profils-refus')
  console.log(echecs.length ? 'ECRAN FAUX' : 'ECRAN VRAI')
} catch (e) {
  console.log('NON ABOUTI : ' + String(e.message).split('\n')[0])
} finally {
  await nav.close()
}
