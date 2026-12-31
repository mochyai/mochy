import { computed, readonly, ref } from 'vue'
import { getAppStorageKey, readAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import { en } from './messages/en'
import { zhCN, type MessageKey, type ZhMessages } from './messages/zh-CN'
import type {
  AppLocale,
  ExactLocaleShape,
  ExtractParams,
  LocalePreference,
  TranslationParams,
} from './types'

export type {
  AppLocale,
  ExactLocaleShape,
  ExtractParams,
  LocalePreference,
  MessageKey,
  TranslationParams,
  ZhMessages,
}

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

const LOCALE_STORAGE_SCOPED_KEY = getAppStorageKey('locale')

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
  return 'en'
}

const readDesktopLocaleSeed = (): DesktopLocaleSeed | undefined =>
  typeof window !== 'undefined'
    ? (window as WindowWithDesktopLocale).__mochyDesktopLocale
    : undefined

// Authoritative desktop host snapshot (shell.json + OS language). When present,
// desktop shell state takes precedence over localStorage and navigator.languages.
let desktopHostSeed: DesktopLocaleSeed | null = null

const resolveEffectiveSystemLocale = (): AppLocale => {
  const hostSeed = desktopHostSeed ?? readDesktopLocaleSeed()
  if (hostSeed?.localePref === 'system' && isAppLocale(hostSeed.locale)) return hostSeed.locale
  return resolveSystemLocale()
}

const readStoredPreference = (): LocalePreference => {
  const hostPref = desktopHostSeed?.localePref ?? readDesktopLocaleSeed()?.localePref
  if (isLocalePreference(hostPref)) return hostPref
  const saved = readAppStorage('locale')
  return isLocalePreference(saved) ? saved : 'system'
}

const localePreferenceRef = ref<LocalePreference>('system')
const systemLocaleRef = ref<AppLocale>(resolveEffectiveSystemLocale())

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
  systemLocaleRef.value = resolveEffectiveSystemLocale()
  if (localePreferenceRef.value === 'system') {
    applyDocumentLocale()
  }
}

const handleCrossTabStorage = (event: StorageEvent): void => {
  if (event.key !== null && event.key !== LOCALE_STORAGE_SCOPED_KEY) return
  localePreferenceRef.value = isLocalePreference(event.newValue)
    ? event.newValue
    : readStoredPreference()
  systemLocaleRef.value = resolveEffectiveSystemLocale()
  applyDocumentLocale()
}

const handleDesktopHostLocale = (event: Event): void => {
  const detail = (event as CustomEvent<DesktopLocaleSeed>).detail
  if (!detail) return
  desktopHostSeed = detail
  if (isLocalePreference(detail.localePref)) {
    const saved = readAppStorage('locale')
    if (saved === null || saved !== detail.localePref) {
      writeAppStorage('locale', detail.localePref)
    }
    localePreferenceRef.value = detail.localePref
  }
  systemLocaleRef.value = resolveEffectiveSystemLocale()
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
  desktopHostSeed = readDesktopLocaleSeed() ?? null
  localePreferenceRef.value = readStoredPreference()
  if (isLocalePreference(desktopHostSeed?.localePref)) {
    const saved = readAppStorage('locale')
    if (saved !== desktopHostSeed.localePref) {
      writeAppStorage('locale', desktopHostSeed.localePref)
    }
  }
  systemLocaleRef.value = resolveEffectiveSystemLocale()
  ensureListeners()
  applyDocumentLocale()
}

export const setLocalePreference = (next: LocalePreference): void => {
  localePreferenceRef.value = next
  writeAppStorage('locale', next)
  if (next === 'system') {
    systemLocaleRef.value = resolveEffectiveSystemLocale()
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

export const hasMessageKey = (key: string): key is MessageKey =>
  Object.prototype.hasOwnProperty.call(zhCN, key)

export function formatMessage(template: string, params?: TranslationParams): string {
  if (!params) return template
  return template.replace(
    /\{([a-zA-Z0-9_]+)(?:\|([^{}|]*)\|([^{}|]*))?\}/g,
    (match, name: string, one?: string, other?: string) => {
      const value = params[name]
      if (value === undefined) return match
      if (one !== undefined && other !== undefined) {
        return value === 1 || value === '1' ? one : other
      }
      return String(value)
    }
  )
}

export function t<K extends MessageKey>(key: K, ...args: ParamsArg<K>): string {
  const template = CATALOGS[locale.value][key] ?? zhCN[key]
  return formatMessage(template, args[0] as TranslationParams | undefined)
}

export const useI18n = () => ({
  t,
  locale,
  localePreference,
  setLocalePreference,
})
