import { computed, readonly, ref } from 'vue'
import { readAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import { en } from './messages/en'
import { zhCN, type MessageKey, type ZhMessages } from './messages/zh-CN'
import type { AppLocale, ExtractParams, LocalePreference, TranslationParams } from './types'

export type { AppLocale, LocalePreference, MessageKey, TranslationParams, ZhMessages }

export type PlainMessageKey = {
  [K in MessageKey]: [ExtractParams<ZhMessages[K]>] extends [never] ? K : never
}[MessageKey]

export type NamedMessageKey = {
  [K in MessageKey]: 'name' extends ExtractParams<ZhMessages[K]> ? K : never
}[MessageKey]

interface DesktopLocaleSeed {
  locale?: string
  localePref?: string
}

type WindowWithDesktopLocale = Window & {
  __mochyDesktopLocale?: DesktopLocaleSeed
}

const LOCALE_STORAGE_SCOPED_KEY = 'eino_flow_ui:v1:locale'

const CATALOGS: Record<AppLocale, Record<MessageKey, string>> = {
  'zh-CN': zhCN,
  en,
}

const isAppLocale = (value: unknown): value is AppLocale => value === 'zh-CN' || value === 'en'

export const isLocalePreference = (value: unknown): value is LocalePreference =>
  value === 'system' || isAppLocale(value)

export const resolveLocaleTag = (tag: string | null | undefined): AppLocale | null => {
  const normalized = (tag ?? '').trim()
  if (!normalized) return null
  if (/^zh(?:[-_]|$)/i.test(normalized)) return 'zh-CN'
  if (/^[a-z]{2,3}(?:[-_]|$)/i.test(normalized)) return 'en'
  return null
}

export const resolveSystemLocale = (
  languages?: readonly (string | null | undefined)[] | string | null
): AppLocale => {
  const list =
    typeof languages === 'string'
      ? [languages]
      : Array.isArray(languages)
        ? languages
        : typeof navigator !== 'undefined'
          ? navigator.languages && navigator.languages.length > 0
            ? navigator.languages
            : [navigator.language]
          : []

  for (const candidate of list) {
    const resolved = resolveLocaleTag(candidate)
    if (resolved) return resolved
  }
  if (typeof window !== 'undefined') {
    const hostLoc = (window as WindowWithDesktopLocale).__mochyDesktopLocale?.locale
    if (isAppLocale(hostLoc)) return hostLoc
  }
  return 'en'
}

const readDesktopLocaleSeed = (): DesktopLocaleSeed | undefined =>
  typeof window !== 'undefined'
    ? (window as WindowWithDesktopLocale).__mochyDesktopLocale
    : undefined

const readStoredPreference = (): LocalePreference => {
  const saved = readAppStorage('locale')
  if (isLocalePreference(saved)) return saved
  const hostPref = readDesktopLocaleSeed()?.localePref
  return isLocalePreference(hostPref) ? hostPref : 'system'
}

const localePreferenceRef = ref<LocalePreference>('system')
const systemLocaleRef = ref<AppLocale>(resolveSystemLocale())

export const localePreference = readonly(localePreferenceRef)
export const locale = computed<AppLocale>(() =>
  localePreferenceRef.value === 'system' ? systemLocaleRef.value : localePreferenceRef.value
)

export const getActiveLocale = (): AppLocale => locale.value

const applyDocumentLocale = (nextLocale: AppLocale = locale.value): void => {
  if (typeof document !== 'undefined' && document.documentElement) {
    document.documentElement.lang = nextLocale
  }
}

let listenersInstalled = false

const handleSystemLanguageChange = (): void => {
  systemLocaleRef.value = resolveSystemLocale()
  if (localePreferenceRef.value === 'system') {
    applyDocumentLocale()
  }
}

const handleCrossTabStorage = (event: StorageEvent): void => {
  if (event.key !== null && event.key !== LOCALE_STORAGE_SCOPED_KEY) return
  localePreferenceRef.value = isLocalePreference(event.newValue)
    ? event.newValue
    : readStoredPreference()
  systemLocaleRef.value = resolveSystemLocale()
  applyDocumentLocale()
}

const handleDesktopHostLocale = (event: Event): void => {
  const detail = (event as CustomEvent<DesktopLocaleSeed>).detail
  if (!detail) return
  if (isLocalePreference(detail.localePref)) {
    const saved = readAppStorage('locale')
    if (saved === null || saved !== detail.localePref) {
      writeAppStorage('locale', detail.localePref)
    }
    localePreferenceRef.value = detail.localePref
  }
  systemLocaleRef.value =
    localePreferenceRef.value === 'system' && isAppLocale(detail.locale)
      ? detail.locale
      : resolveSystemLocale()
  applyDocumentLocale()
}

const ensureListeners = (): void => {
  if (listenersInstalled || typeof window === 'undefined') return
  window.addEventListener('languagechange', handleSystemLanguageChange)
  window.addEventListener('storage', handleCrossTabStorage)
  window.addEventListener('mochy:desktop-locale', handleDesktopHostLocale)
  listenersInstalled = true
}

export const initLocale = (): void => {
  localePreferenceRef.value = readStoredPreference()
  const seed = readDesktopLocaleSeed()
  systemLocaleRef.value =
    localePreferenceRef.value === 'system' && isAppLocale(seed?.locale)
      ? seed.locale
      : resolveSystemLocale()
  ensureListeners()
  applyDocumentLocale()
}

export const setLocalePreference = (next: LocalePreference): void => {
  localePreferenceRef.value = next
  writeAppStorage('locale', next)
  if (next === 'system') {
    systemLocaleRef.value = resolveSystemLocale()
  }
  applyDocumentLocale()
  if (typeof window !== 'undefined') {
    window.dispatchEvent(
      new CustomEvent('mochy:set-locale', {
        detail: { locale: locale.value, localePref: next },
      })
    )
  }
}

type ParamsArg<K extends MessageKey> = [ExtractParams<ZhMessages[K]>] extends [never]
  ? []
  : [params: { [P in ExtractParams<ZhMessages[K]>]: string | number }]

export function t<K extends MessageKey>(key: K, ...args: ParamsArg<K>): string {
  const template = CATALOGS[locale.value][key] ?? zhCN[key]
  const params = args[0] as TranslationParams | undefined
  if (!params) return template
  return template.replace(/\{([a-zA-Z0-9_]+)\}/g, (match, name: string) => {
    const value = params[name]
    return value === undefined ? match : String(value)
  })
}

export const useI18n = () => ({
  t,
  locale,
  localePreference,
  setLocalePreference,
})
