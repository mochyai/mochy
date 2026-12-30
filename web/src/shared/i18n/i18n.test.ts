import { describe, expect, it, vi } from 'vitest'
import {
  clearAccountCaches,
  getAppStorageKey,
  readAppStorage,
} from '@/shared/lib/storage/appStorage'
import { en } from './messages/en'
import { zhCN, type MessageKey } from './messages/zh-CN'
import {
  getActiveLocale,
  initLocale,
  isLocalePreference,
  locale,
  localePreference,
  resolveLocaleTag,
  resolveSystemLocale,
  setLocalePreference,
  t,
  useI18n,
} from './index'

const extractPlaceholders = (template: string): string[] =>
  [...template.matchAll(/\{([a-zA-Z0-9_]+)\}/g)].map((m) => m[1]!).sort()

describe('shared i18n foundation', () => {
  it('enforces 100% key and placeholder parity between zh-CN and en dictionaries', () => {
    const zhKeys = Object.keys(zhCN).sort()
    const enKeys = Object.keys(en).sort()
    expect(enKeys).toEqual(zhKeys)

    for (const key of zhKeys as MessageKey[]) {
      expect(zhCN[key].trim().length, `empty zh-CN value for ${key}`).toBeGreaterThan(0)
      expect(en[key].trim().length, `empty en value for ${key}`).toBeGreaterThan(0)
      expect(extractPlaceholders(en[key]), `placeholder mismatch for ${key}`).toEqual(
        extractPlaceholders(zhCN[key])
      )
    }
  })

  it('resolves BCP 47 browser and OS language tags to zh-CN or en', () => {
    expect(resolveLocaleTag('zh')).toBe('zh-CN')
    expect(resolveLocaleTag('zh-CN')).toBe('zh-CN')
    expect(resolveLocaleTag('zh_CN')).toBe('zh-CN')
    expect(resolveLocaleTag('zh-Hans-CN')).toBe('zh-CN')
    expect(resolveLocaleTag('zh-TW')).toBe('zh-CN')
    expect(resolveLocaleTag('zh-HK')).toBe('zh-CN')
    expect(resolveLocaleTag('en')).toBe('en')
    expect(resolveLocaleTag('en-US')).toBe('en')
    expect(resolveLocaleTag('en-GB')).toBe('en')
    expect(resolveLocaleTag('ja-JP')).toBe('en')
    expect(resolveLocaleTag('fr-FR')).toBe('en')
    expect(resolveLocaleTag('')).toBeNull()
    expect(resolveLocaleTag('   ')).toBeNull()
    expect(resolveLocaleTag('123')).toBeNull()

    // Primary preferred language in navigator.languages wins
    expect(resolveSystemLocale(['en-US', 'zh-CN'])).toBe('en')
    expect(resolveSystemLocale(['zh-TW', 'en-US'])).toBe('zh-CN')
    expect(resolveSystemLocale(['', '  ', '*', 'zh-SG'])).toBe('zh-CN')
    expect(resolveSystemLocale([])).toBe('en')
    expect(resolveSystemLocale('fr')).toBe('en')
  })

  it('validates locale preference values', () => {
    expect(isLocalePreference('system')).toBe(true)
    expect(isLocalePreference('zh-CN')).toBe(true)
    expect(isLocalePreference('en')).toBe(true)
    expect(isLocalePreference('fr')).toBe(false)
    expect(isLocalePreference('')).toBe(false)
  })

  it('persists manual locale preference across reloads and account cache clears, syncs <html lang>, and notifies desktop bridge', () => {
    expect(localePreference.value).toBe('system')
    expect(locale.value).toBe('zh-CN')
    expect(document.documentElement.lang).toBe('zh-CN')

    const setLocaleEvents: Array<{ locale: string; localePref: string }> = []
    const onSetLocale = (e: Event) => {
      setLocaleEvents.push((e as CustomEvent).detail)
    }
    window.addEventListener('mochy:set-locale', onSetLocale)

    try {
      setLocalePreference('en')
      expect(localePreference.value).toBe('en')
      expect(locale.value).toBe('en')
      expect(getActiveLocale()).toBe('en')
      expect(readAppStorage('locale')).toBe('en')
      expect(document.documentElement.lang).toBe('en')
      expect(t('login.title')).toBe('Sign in to Mochy')
      expect(setLocaleEvents).toEqual([{ locale: 'en', localePref: 'en' }])

      // Device-level UI preference must survive account logout / cache clear
      clearAccountCaches()
      initLocale()
      expect(localePreference.value).toBe('en')
      expect(locale.value).toBe('en')

      // Switching back to system follows live browser language and reacts to languagechange
      Object.defineProperty(navigator, 'languages', {
        configurable: true,
        value: ['en-GB'],
      })
      setLocalePreference('system')
      expect(locale.value).toBe('en')
      expect(document.documentElement.lang).toBe('en')
      expect(setLocaleEvents.at(-1)).toEqual({ locale: 'en', localePref: 'system' })

      Object.defineProperty(navigator, 'languages', {
        configurable: true,
        value: ['zh-CN'],
      })
      window.dispatchEvent(new Event('languagechange'))
      expect(locale.value).toBe('zh-CN')
      expect(document.documentElement.lang).toBe('zh-CN')
      expect(t('login.title')).toBe('登录 Mochy')
    } finally {
      window.removeEventListener('mochy:set-locale', onSetLocale)
    }
  })

  it('synchronizes live across same-origin tabs via storage events and inherits desktop host locale seed without echoing mochy:set-locale', () => {
    const echoSpy = vi.fn()
    window.addEventListener('mochy:set-locale', echoSpy)
    try {
      // Simulate another tab updating localStorage
      const scopedLocaleKey = getAppStorageKey('locale')
      localStorage.setItem(scopedLocaleKey, 'en')
      window.dispatchEvent(
        new StorageEvent('storage', {
          key: scopedLocaleKey,
          newValue: 'en',
        })
      )
      expect(localePreference.value).toBe('en')
      expect(locale.value).toBe('en')
      expect(document.documentElement.lang).toBe('en')
      expect(echoSpy).not.toHaveBeenCalled()

      // Simulate desktop host pushing shell.json locale to a fresh ephemeral origin
      localStorage.clear()
      window.dispatchEvent(
        new CustomEvent('mochy:desktop-locale', {
          detail: { locale: 'en', localePref: 'en' },
        })
      )
      expect(localePreference.value).toBe('en')
      expect(locale.value).toBe('en')
      expect(readAppStorage('locale')).toBe('en')
      expect(echoSpy).not.toHaveBeenCalled()
    } finally {
      window.removeEventListener('mochy:set-locale', echoSpy)
    }
  })

  it('treats desktop host shell.json and OS locale as authoritative regardless of localStorage or navigator.languages', () => {
    const win = window as Window & {
      __mochyDesktopLocale?: { locale?: string; localePref?: string }
    }
    try {
      Object.defineProperty(navigator, 'languages', {
        configurable: true,
        value: ['en-US'],
      })
      localStorage.setItem(getAppStorageKey('locale'), 'en')
      win.__mochyDesktopLocale = { locale: 'zh-CN', localePref: 'system' }

      initLocale()
      expect(localePreference.value).toBe('system')
      expect(locale.value).toBe('zh-CN')
      expect(readAppStorage('locale')).toBe('system')

      setLocalePreference('en')
      expect(locale.value).toBe('en')

      // Switching back to system in desktop mode uses the host OS locale rather than navigator.languages
      setLocalePreference('system')
      expect(locale.value).toBe('zh-CN')

      // When desktop booted with an explicit localePref ('en'), hostSeed.locale is the active
      // override rather than the OS locale, so switching to 'system' falls back to navigator.languages.
      Object.defineProperty(navigator, 'languages', {
        configurable: true,
        value: ['zh-CN'],
      })
      win.__mochyDesktopLocale = { locale: 'en', localePref: 'en' }
      initLocale()
      expect(localePreference.value).toBe('en')
      expect(locale.value).toBe('en')

      setLocalePreference('system')
      expect(localePreference.value).toBe('system')
      expect(locale.value).toBe('zh-CN')
    } finally {
      delete win.__mochyDesktopLocale
      initLocale()
    }
  })

  it('interpolates parameters cleanly across both locales', () => {
    const i18n = useI18n()
    setLocalePreference('zh-CN')
    expect(i18n.t('common.backTo', { target: '显示' })).toBe('返回显示')
    expect(i18n.t('session.panel.mountAria', { name: 'MacBook' })).toBe('挂载 MacBook')
    expect(i18n.t('tools.ask.replayMissingCard', { id: 'tc_1' })).toBe('回放找不到问答卡片：tc_1')
    expect(i18n.t('apiError.preview_ports_exhausted')).toBe('预览端口已用尽，请关闭部分预览后再试')

    setLocalePreference('en')
    expect(i18n.t('common.backTo', { target: 'Display' })).toBe('Back to Display')
    expect(i18n.t('session.panel.mountAria', { name: 'MacBook' })).toBe('Mount MacBook')
    expect(i18n.t('tools.ask.replayMissingCard', { id: 'tc_1' })).toBe(
      'Question card not found during replay: tc_1'
    )
    expect(i18n.t('apiError.preview_ports_exhausted')).toBe(
      'No preview ports available. Close an existing preview and try again.'
    )
  })
})
