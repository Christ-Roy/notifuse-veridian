import type { Messages } from "@lingui/core"
import type { Locale } from "./index"

// Un import par catalogue, chemin littéral : Vite en fait un morceau par langue. Isolé dans ce module pour que les tests
// le remplacent par vi.mock('../i18n/catalogs') : sous vitest 5, un `.po` est demandé sous l'identifiant
// `en.po?import`, qu'un vi.mock('…/en.po') ne reconnaît plus (12 tests i18n rouges, 11/12/2026).
const catalogs: Record<Locale, () => Promise<{ messages: Messages }>> = {
  en: () => import("./locales/en.po"),
  fr: () => import("./locales/fr.po"),
  es: () => import("./locales/es.po"),
  de: () => import("./locales/de.po"),
  ca: () => import("./locales/ca.po"),
  "pt-BR": () => import("./locales/pt-BR.po"),
  ja: () => import("./locales/ja.po"),
  it: () => import("./locales/it.po"),
}

/** Catalogue compilé d'une langue ; rejette pour une langue inconnue (l'appelant retombe sur l'anglais). */
export function loadCatalog(locale: Locale): Promise<{ messages: Messages }> {
  const load = catalogs[locale]
  return load ? load() : Promise.reject(new Error(`unknown locale ${locale}`))
}
