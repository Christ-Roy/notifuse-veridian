// connecter-claude.mjs : preuve en prod du bouton « Connecter Claude » de l'en-tête (CONTRAT-HUB §5.24.2, VER-278), dans un vrai
// navigateur, sur la console servie. Lecture seule : ouvre l'option repliée, suit le lien vers le Hub sans rien y cliquer
// (le Hub ne crée l'atelier qu'au clic de l'utilisateur sur SA page). Lancé par
//   scripts/e2e/csp-parcours-prod.py <espace> --parcours connecter-claude.mjs
// Sortie : « CAPTURE nom base64 » (en-tête, option dépliée, page du Hub) et « RESULTAT {...} ».
// Code : 0 = un seul bouton, libellé exact, lien du Hub, clé repliée sans champ ; 1 = écart ; 2 = non abouti (connexion, ou
// l'espace a déjà un moteur : la marque est « prete », il faut un espace sans moteur).
import { chromium } from '@playwright/test'

const WS = process.argv[2]
const LIEN = process.env.LIEN
if (!WS || !LIEN) { console.log('NON ABOUTI : espace ou LIEN absent'); process.exit(2) }

const browser = await chromium.launch({ args: ['--no-sandbox'] })
const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 1, locale: 'fr-FR' })
const page = await ctx.newPage()
const capture = async (nom) => console.log(`CAPTURE ${nom} ${(await page.screenshot({ type: 'jpeg', quality: 70 })).toString('base64')}`)
await page.goto(LIEN, { timeout: 90000 })
try { await page.waitForURL('**/console/**', { timeout: 90000 }) } catch { console.log('NON ABOUTI : connexion'); process.exit(2) }
const base = page.url().split('/console')[0]
await page.goto(`${base}/console/workspace/${WS}/contacts`, { timeout: 90000 })
const marque = page.locator('[data-mon-ia]')
try { await marque.first().waitFor({ timeout: 45000 }) } catch {
  console.log('NON ABOUTI : aucune marque data-mon-ia (IA éteinte ou Hub muet pour cet espace)'); await browser.close(); process.exit(2)
}
const etat = await marque.first().getAttribute('data-mon-ia')
if (etat !== 'sans_moteur') {
  await capture('entete_prete')
  console.log('RESULTAT ' + JSON.stringify({ etat }))
  console.log('NON ABOUTI : cet espace a déjà un moteur, choisir un espace sans moteur'); await browser.close(); process.exit(2)
}
const res = { etat, boutons: 0, libelle: '', lien_ok: false, cle_repliee: false, lien_cle_ok: false, champs: 0, mot_cle_hors_lien: false, hub: '' }
const boutons = page.locator('[data-veridian-ia="connecter-claude"]')
res.boutons = await boutons.count()
const bouton = boutons.first()
if (res.boutons === 0) {
  await capture('entete_sans_bouton')
  console.log('RESULTAT ' + JSON.stringify(res)); await browser.close(); process.exit(1)
}
res.libelle = ((await bouton.innerText().catch(() => '')) || '').trim()
const href = (await bouton.getAttribute('href')) || ''
const u = new URL(href)
res.lien_ok = u.pathname === '/dashboard/ia' && u.searchParams.get('connecter') === 'claude' && u.searchParams.get('app') === 'notifuse' &&
  (u.searchParams.get('retour') || '').startsWith(base)
const details = page.locator('[data-mon-ia="sans_moteur"] details')
res.cle_repliee = (await details.count()) === 1 && !(await details.evaluate((d) => d.open))
const zone = page.locator('[data-mon-ia="sans_moteur"]')
res.champs = await zone.locator('input, textarea, select').count()
await page.mouse.move(0, 0)
await capture('entete')
await details.locator('summary').click()
const lienCle = details.getByRole('link')
const hrefCle = (await lienCle.getAttribute('href')) || ''
const uc = new URL(hrefCle)
res.lien_cle_ok = uc.pathname === '/dashboard/ia' && uc.searchParams.get('cle') === '1' && uc.searchParams.get('app') === 'notifuse'
const texteZone = (await zone.innerText()) || ''
const texteLien = (await lienCle.innerText()) || ''
res.mot_cle_hors_lien = /clé/i.test(texteZone.replace(texteLien, ''))
await capture('option_cle')
// Le lien du Hub, suivi sans geste sur la page d'arrivée.
await Promise.all([page.waitForURL((x) => !x.href.startsWith(base), { timeout: 45000 }).catch(() => {}), bouton.click()])
await page.waitForLoadState('networkidle', { timeout: 30000 }).catch(() => {})
res.hub = new URL(page.url()).host
await capture('hub')
console.log('RESULTAT ' + JSON.stringify(res))
await browser.close()
const ok = res.boutons === 1 && res.libelle === 'Connecter Claude' && res.lien_ok && res.cle_repliee && res.lien_cle_ok && res.champs === 0 && !res.mot_cle_hors_lien
process.exit(ok ? 0 : 1)
