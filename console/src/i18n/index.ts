import { i18n, type Messages } from "@lingui/core"
import { setDayjsLocale } from "../lib/dayjs"

// Keep this list in sync with the backend's canonical set:
// domain.SupportedUILanguages (internal/domain/languages.go) and the
// pkg/mailer translation registry. The two backend lists are guarded by a
// test; this frontend list is not automatically guarded against them.
export type Locale = "en" | "fr" | "es" | "de" | "ca" | "pt-BR" | "ja" | "it"

export const locales: Locale[] = ["en", "fr", "es", "de", "ca", "pt-BR", "ja", "it"]

// Console assumée (07/10/2026) : seules fr et en sont maintenues (les autres
// catalogues ont ~589 trous chacun). Le sélecteur ne propose que celles-ci.
export const selectableLocales: Locale[] = ["fr", "en"]

export const localeNames: Record<Locale, string> = {
  en: "English",
  fr: "Français",
  es: "Español",
  de: "Deutsch",
  ca: "Català",
  "pt-BR": "Português (Brasil)",
  ja: "日本語",
  it: "Italiano",
}

// Un import par catalogue, chemin littéral : Vite en fait un morceau par langue comme avant, et vitest 5 sait les
// remplacer par vi.mock (un import à gabarit `./locales/${locale}.po` lui échappe : 12 tests i18n rouges, 11/12/2026).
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

/**
 * Load and activate a locale
 */
export async function loadLocale(locale: Locale): Promise<void> {
  try {
    const { messages } = await catalogs[locale]()
    i18n.load(locale, messages)
    setDayjsLocale(locale)
    i18n.activate(locale)
    localStorage.setItem("locale", locale)
  } catch (error) {
    console.error(`Failed to load locale ${locale}:`, error)
    // Fallback to English
    if (locale !== "en") {
      await loadLocale("en")
    }
  }
}

/**
 * Get the initial locale from localStorage or default to English
 */
export function getInitialLocale(): Locale {
  const stored = localStorage.getItem("locale")
  if (stored && locales.includes(stored as Locale)) {
    return stored as Locale
  }
  return "en"
}

/**
 * Initialize i18n with the stored or default locale
 */
export async function initI18n(): Promise<void> {
  const locale = getInitialLocale()
  await loadLocale(locale)
}

export { i18n }
