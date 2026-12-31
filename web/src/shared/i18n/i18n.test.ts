import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import {
  clearAccountCaches,
  getAppStorageKey,
  readAppStorage,
  writeAppStorage,
} from '@/shared/lib/storage/appStorage'
import { en } from './messages/en'
import { zhCN, type MessageKey } from './messages/zh-CN'
import {
  formatMessage,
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

const PLACEHOLDER_RE = /\{([a-zA-Z0-9_]+)(?:\|([^{}|]*)\|([^{}|]*))?\}/g

const extractPlaceholders = (template: string): string[] =>
  [...new Set([...template.matchAll(PLACEHOLDER_RE)].map((m) => m[1]!))].sort()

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

  it('inflects singular and plural English templates cleanly for 1, "1", 0, 2, and multi-param keys', () => {
    setLocalePreference('en')
    expect(t('env.totalCount', { count: 1 })).toBe('1 item')
    expect(t('env.totalCount', { count: '1' })).toBe('1 item')
    expect(t('env.totalCount', { count: 0 })).toBe('0 items')
    expect(t('env.totalCount', { count: 2 })).toBe('2 items')

    expect(t('files.siblingCopiesNote', { count: 1 })).toBe(
      '1 other copy shares the same content and will not be affected.'
    )
    expect(t('files.siblingCopiesNote', { count: 2 })).toBe(
      '2 other copies share the same content and will not be affected.'
    )

    expect(t('files.deleteDirRefsBody', { files: 1, refs: 1 })).toBe(
      '1 file in this folder is referenced by past chats (1 reference). Deleting makes it unavailable there. Delete anyway?'
    )
    expect(t('files.deleteDirRefsBody', { files: 2, refs: 3 })).toBe(
      '2 files in this folder are referenced by past chats (3 references). Deleting makes them unavailable there. Delete anyway?'
    )

    expect(t('tools.grep.contentSummary', { matches: 1, files: 1 })).toBe('Found 1 match in 1 file')
    expect(t('tools.grep.contentSummary', { matches: 5, files: 2 })).toBe(
      'Found 5 matches in 2 files'
    )
  })

  it('never renders uninflected singular nouns, (s), or uninterpolated tokens across all en keys when params are 1', () => {
    setLocalePreference('en')
    const singularPluralBugRe =
      /\b1 (?:items|files|chats|models|channels|turns|messages|tools|lines|matches|results|bytes|sessions|branches|retries|images|skills|chars|levels|previews|references|copies|bubbles|formats|requests|bindings|endpoints|calls)\b/i

    for (const key of Object.keys(en) as MessageKey[]) {
      const names = extractPlaceholders(en[key])
      const rendered =
        names.length === 0
          ? (t as (k: MessageKey) => string)(key)
          : (t as (k: MessageKey, p: Record<string, number>) => string)(
              key,
              Object.fromEntries(names.map((name) => [name, 1]))
            )

      expect(rendered, `singular pluralization bug in ${key}: ${rendered}`).not.toMatch(
        singularPluralBugRe
      )
      expect(rendered, `parenthetical (s) in ${key}: ${rendered}`).not.toMatch(/\([sS]\)/)
      expect(rendered, `uninterpolated placeholder in ${key}: ${rendered}`).not.toMatch(
        /\{[^{}]*\}/
      )
    }
  })

  it('formats templates directly via exported formatMessage', () => {
    expect(formatMessage('{count} {count|item|items}', { count: 1 })).toBe('1 item')
    expect(formatMessage('{count} {count|item|items}', { count: 2 })).toBe('2 items')
    expect(formatMessage('plain text')).toBe('plain text')
  })

  it.each([
    ['zh-CN', 'en-US', 'zh-CN'],
    ['en', 'zh-CN', 'en'],
    ['system', 'en-US', 'en'],
    ['system', 'zh-TW', 'zh-CN'],
    [null, 'en-GB', 'en'],
    ['invalid-locale', 'zh-Hans-CN', 'zh-CN'],
  ])(
    'sets <html lang> on first paint in lockstep with initLocale (stored=%s, nav=%s)',
    (stored, navLang, expected) => {
      const html = readFileSync(resolve(__dirname, '../../../index.html'), 'utf-8')
      const source = html.match(/<script id="first-paint-theme">([\s\S]*?)<\/script>/)?.[1] ?? ''
      localStorage.clear()
      if (stored !== null) writeAppStorage('locale', stored)
      Object.defineProperty(window.navigator, 'languages', {
        configurable: true,
        value: [navLang],
      })
      Object.defineProperty(window.navigator, 'language', {
        configurable: true,
        value: navLang,
      })
      initLocale()

      const root = document.createElement('html')
      new Function('document', 'localStorage', 'matchMedia', source)(
        { documentElement: root },
        localStorage,
        () => ({ matches: false })
      )
      expect(locale.value).toBe(expected)
      expect(root.lang).toBe(expected)
    }
  )
})
