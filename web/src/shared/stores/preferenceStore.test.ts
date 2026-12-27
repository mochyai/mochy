import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

const apiMocks = vi.hoisted(() => ({
  getPreferences: vi.fn(),
  updatePreferences: vi.fn(),
  setRecordingConsent: vi.fn(),
}))
vi.mock('@/shared/api/preferencesApi', () => ({
  getPreferences: apiMocks.getPreferences,
  updatePreferences: apiMocks.updatePreferences,
}))
vi.mock('@/shared/experience/recorder', () => ({
  setRecordingConsent: apiMocks.setRecordingConsent,
}))

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { locale } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { UserPreferences } from '@/shared/api/preferencesApi'
import { readAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'

const installMatchMediaMock = (matches: boolean): void => {
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation(() => ({
      matches,
      media: '(prefers-color-scheme: dark)',
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  })
}

describe('usePreferenceStore', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    setActivePinia(createPinia())
    localStorage.clear()
    document.documentElement.classList.remove('dark')
    document.getElementById('accent-preset')?.remove()
    document.head.innerHTML = '<meta name="theme-color" content="#000000" />'
    installMatchMediaMock(false)
  })

  it('defaults live tool expansion on and remembers an explicit opt-out', () => {
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.autoExpandStreamingTools).toBe(true)
    store.setAutoExpandStreamingTools(false)
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.autoExpandStreamingTools).toBe(false)
    reloaded.setAutoExpandStreamingTools(true)
    expect(readAppStorage('autoExpandStreamingTools')).toBe('true')
  })

  it('keeps system notifications off by default and restores this device’s choice', () => {
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.systemNotifications).toBe(false)
    store.setSystemNotifications(true)
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.systemNotifications).toBe(true)
    reloaded.setSystemNotifications(false)
    expect(readAppStorage('systemNotifications')).toBe('false')
  })

  it('opens links to other sites in a new tab by default and restores this device’s choice', () => {
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.openLinksInNewTab).toBe(true)
    store.setOpenLinksInNewTab(false)
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.openLinksInNewTab).toBe(false)
    reloaded.setOpenLinksInNewTab(true)
    expect(readAppStorage('openLinksInNewTab')).toBe('true')
  })

  it('defaults to avatar halos and restores the saved spinner choice', () => {
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.conversationRunningHalo).toBe(true)
    store.setConversationRunningHalo(false)
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.conversationRunningHalo).toBe(false)
    reloaded.setConversationRunningHalo(true)
    expect(readAppStorage('conversationRunningHalo')).toBe('true')
  })

  it('ignores a retired header_fade storage entry and exposes no headerFade setting', () => {
    localStorage.setItem('eino_flow_ui:v1:header_fade', 'true')
    const store = usePreferenceStore()
    store.initTheme()
    expect('headerFade' in store).toBe(false)
    expect('setHeaderFade' in store).toBe(false)
  })

  it('peeks the open conversation by default and restores the saved choice', () => {
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.conversationPeek).toBe(true)
    store.setConversationPeek(false)
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.conversationPeek).toBe(false)
    reloaded.setConversationPeek(true)
    expect(readAppStorage('conversationPeek')).toBe('true')
  })

  it('lists sub-agent conversations by default and restores the saved choice', () => {
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.hideSubagentConversations).toBe(false)
    store.setHideSubagentConversations(true)
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.hideSubagentConversations).toBe(true)
  })

  it('initTheme 会按系统主题更新暗色状态', () => {
    installMatchMediaMock(true)
    localStorage.setItem('theme', 'system')

    const store = usePreferenceStore()
    store.initTheme()

    expect(store.theme).toBe('system')
    expect(store.isDark).toBe(true)
    expect(document.documentElement.classList.contains('dark')).toBe(true)
  })

  it('cycleTheme 会按顺序切换并持久化', () => {
    const store = usePreferenceStore()
    store.initTheme()

    store.cycleTheme()
    expect(store.theme).toBe('light')
    expect(readAppStorage('theme')).toBe('light')

    store.cycleTheme()
    expect(store.theme).toBe('dark')
    expect(store.isDark).toBe(true)
    expect(readAppStorage('theme')).toBe('dark')
  })
  it('defaults to the static violet palette without injecting styles', () => {
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.accentPreset).toBe('violet')
    expect(store.lightStyle).toBe('clear')
    expect(document.getElementById('accent-preset')).toBeNull()
    expect(document.querySelector('meta[name="theme-color"]')?.getAttribute('content')).toBe(
      '#ededf1'
    )
  })

  it('injects a non-default preset, persists it and restores it on reload', () => {
    const store = usePreferenceStore()
    store.initTheme()
    store.setAccentPreset('pine')
    expect(readAppStorage('accentPreset')).toBe('pine')
    expect(document.getElementById('accent-preset')?.textContent).toContain('html:root')

    document.getElementById('accent-preset')?.remove()
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.accentPreset).toBe('pine')
    expect(document.querySelectorAll('#accent-preset')).toHaveLength(1)

    reloaded.setAccentPreset('violet')
    expect(document.getElementById('accent-preset')).toBeNull()
  })

  it('ignores an unknown stored preset', () => {
    localStorage.setItem('eino_flow_ui:v1:accent_preset', 'neon')
    const store = usePreferenceStore()
    store.initTheme()
    expect(store.accentPreset).toBe('violet')
    expect(document.getElementById('accent-preset')).toBeNull()
  })

  it('restores classic independently of the accent and removes the override on return to clear', () => {
    const store = usePreferenceStore()
    store.initTheme()
    store.setLightStyle('classic')
    expect(document.getElementById('accent-preset')?.textContent).toContain('0.0049 286)')
    expect(readAppStorage('lightStyle')).toBe('classic')
    store.setAccentPreset('champagne')
    const meta = () => document.querySelector('meta[name="theme-color"]')?.getAttribute('content')
    expect(meta()).toBe('#f0edea')

    document.getElementById('accent-preset')?.remove()
    setActivePinia(createPinia())
    const reloaded = usePreferenceStore()
    reloaded.initTheme()
    expect(reloaded.lightStyle).toBe('classic')
    expect(document.getElementById('accent-preset')?.textContent).toContain('0.0049 66)')
    reloaded.setLightStyle('clear')
    expect(meta()).toBe('#efedec')
    expect(readAppStorage('lightStyle')).toBe('clear')
    reloaded.setAccentPreset('violet')
    expect(document.getElementById('accent-preset')).toBeNull()
  })

  it('keeps the status-bar color on the current scheme and preset', () => {
    const store = usePreferenceStore()
    store.initTheme()
    const meta = () => document.querySelector('meta[name="theme-color"]')?.getAttribute('content')
    store.setTheme('dark')
    expect(meta()).toBe('#0d0d0e')
    store.setAccentPreset('champagne')
    expect(meta()).toBe('#0e0d0c')
    store.setTheme('light')
    expect(meta()).toBe('#efedec')
  })

  it('preserves confirmed consent when a partial load omits capture', async () => {
    const store = usePreferenceStore()
    apiMocks.updatePreferences.mockResolvedValueOnce({ experience_improvement_enabled: true })
    await store.setExperienceImprovementEnabled(true)
    expect(apiMocks.setRecordingConsent).toHaveBeenCalledWith(true)
    apiMocks.setRecordingConsent.mockClear()

    apiMocks.getPreferences.mockResolvedValue({
      memory_enabled: true,
      manual_channel_switch: true,
    })
    await expect(store.loadServerPreferences()).resolves.toBe(false)
    expect(store.memoryEnabled).toBe(true)
    expect(store.manualChannelSwitch).toBe(true)
    expect(store.experienceImprovementEnabled).toBe(true)
    expect(apiMocks.setRecordingConsent).not.toHaveBeenCalled()
  })

  it('reloads wildcard and individual topics independently', async () => {
    const store = usePreferenceStore()
    apiMocks.getPreferences.mockResolvedValueOnce({
      memory_enabled: true,
      experience_improvement_enabled: false,
      manual_channel_switch: true,
    })
    await expect(store.reloadPreferenceTopic('*')).resolves.toBe(true)
    expect(apiMocks.getPreferences).toHaveBeenCalledTimes(1)
    expect(store.memoryEnabled).toBe(true)
    expect(store.manualChannelSwitch).toBe(true)

    apiMocks.getPreferences.mockResolvedValueOnce({ memory_enabled: false })
    await expect(store.reloadPreferenceTopic('memory')).resolves.toBe(true)
    expect(apiMocks.getPreferences).toHaveBeenLastCalledWith('memory')
    expect(store.memoryEnabled).toBe(false)
    expect(store.manualChannelSwitch).toBe(true)
  })

  it('discards an in-flight load superseded by an account switch reset', async () => {
    const store = usePreferenceStore()
    let resolveLoad!: (value: {
      memory_enabled: boolean
      experience_improvement_enabled: boolean
      manual_channel_switch: boolean
    }) => void
    apiMocks.getPreferences.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveLoad = resolve
      })
    )
    const loading = store.loadServerPreferences()
    store.resetServerPreferences()
    resolveLoad({
      memory_enabled: true,
      experience_improvement_enabled: true,
      manual_channel_switch: true,
    })
    await expect(loading).resolves.toBe(false)
    expect(store.memoryEnabled).toBe(false)
    expect(store.experienceImprovementEnabled).toBe(false)
    expect(store.manualChannelSwitch).toBe(false)
  })

  it('ignores a stale in-flight load after consent revocation while applying other topics', async () => {
    const store = usePreferenceStore()
    apiMocks.updatePreferences.mockResolvedValueOnce({ experience_improvement_enabled: true })
    await store.setExperienceImprovementEnabled(true)
    apiMocks.setRecordingConsent.mockClear()

    let resolveLoad!: (value: {
      memory_enabled: boolean
      experience_improvement_enabled: boolean
      manual_channel_switch: boolean
    }) => void
    apiMocks.getPreferences.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveLoad = resolve
      })
    )
    apiMocks.updatePreferences.mockResolvedValueOnce({
      experience_improvement_enabled: false,
    })

    const loading = store.loadServerPreferences()
    await store.setExperienceImprovementEnabled(false)
    expect(store.experienceImprovementEnabled).toBe(false)
    expect(apiMocks.setRecordingConsent).toHaveBeenLastCalledWith(false)
    apiMocks.setRecordingConsent.mockClear()

    resolveLoad({
      memory_enabled: true,
      experience_improvement_enabled: true,
      manual_channel_switch: true,
    })
    await expect(loading).resolves.toBe(false)
    expect(store.experienceImprovementEnabled).toBe(false)
    expect(apiMocks.setRecordingConsent).not.toHaveBeenCalled()
    expect(store.memoryEnabled).toBe(true)
    expect(store.manualChannelSwitch).toBe(true)
  })

  it('ignores a topic reload started while a consent revocation write is in flight', async () => {
    const store = usePreferenceStore()
    apiMocks.updatePreferences.mockResolvedValueOnce({ experience_improvement_enabled: true })
    await store.setExperienceImprovementEnabled(true)
    apiMocks.setRecordingConsent.mockClear()

    let resolvePut!: (value: { experience_improvement_enabled: boolean }) => void
    apiMocks.updatePreferences.mockReturnValueOnce(
      new Promise((resolve) => {
        resolvePut = resolve
      })
    )
    let resolveReload!: (value: { experience_improvement_enabled: boolean }) => void
    apiMocks.getPreferences.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveReload = resolve
      })
    )

    const revoking = store.setExperienceImprovementEnabled(false)
    const reloading = store.reloadPreferenceTopic('capture')

    // Reload returns stale true while PUT is still in flight: must be dropped.
    resolveReload({ experience_improvement_enabled: true })
    await expect(reloading).resolves.toBe(false)
    expect(apiMocks.setRecordingConsent).not.toHaveBeenCalled()

    // Now PUT finishes and confirms false.
    resolvePut({ experience_improvement_enabled: false })
    await revoking
    expect(store.experienceImprovementEnabled).toBe(false)
    expect(apiMocks.setRecordingConsent).toHaveBeenCalledWith(false)
  })

  it('ignores an out-of-order older write superseded by a newer consent revocation', async () => {
    const store = usePreferenceStore()
    let resolveEnable!: (value: { experience_improvement_enabled: boolean }) => void
    let resolveDisable!: (value: { experience_improvement_enabled: boolean }) => void
    apiMocks.updatePreferences
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveEnable = resolve
        })
      )
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveDisable = resolve
        })
      )

    const enable = store.setExperienceImprovementEnabled(true)
    const disable = store.setExperienceImprovementEnabled(false)

    resolveDisable({ experience_improvement_enabled: false })
    await disable
    expect(store.experienceImprovementEnabled).toBe(false)
    apiMocks.setRecordingConsent.mockClear()

    resolveEnable({ experience_improvement_enabled: true })
    await enable
    expect(store.experienceImprovementEnabled).toBe(false)
    expect(apiMocks.setRecordingConsent).not.toHaveBeenCalled()
  })

  it('drops a read started while an older superseded write was still in flight', async () => {
    const store = usePreferenceStore()
    let resolveEnable!: (value: { experience_improvement_enabled: boolean }) => void
    let resolveDisable!: (value: { experience_improvement_enabled: boolean }) => void
    let resolveRead!: (value: { experience_improvement_enabled: boolean }) => void
    apiMocks.updatePreferences
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveEnable = resolve
        })
      )
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveDisable = resolve
        })
      )
    apiMocks.getPreferences.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveRead = resolve
      })
    )

    const enable = store.setExperienceImprovementEnabled(true)
    const disable = store.setExperienceImprovementEnabled(false)
    resolveDisable({ experience_improvement_enabled: false })
    await disable
    apiMocks.setRecordingConsent.mockClear()

    // Start a read while the older enable write is still in flight.
    const reading = store.reloadPreferenceTopic('capture')
    // Older write completes and exits early; it must still invalidate `reading`.
    resolveEnable({ experience_improvement_enabled: true })
    await enable

    resolveRead({ experience_improvement_enabled: true })
    await expect(reading).resolves.toBe(false)
    expect(store.experienceImprovementEnabled).toBe(false)
    expect(apiMocks.setRecordingConsent).not.toHaveBeenCalled()
  })

  it('recovers authoritative state once overlapping writes finish after the latest write fails', async () => {
    const store = usePreferenceStore()
    let resolveFirst!: (value: { experience_improvement_enabled: boolean }) => void
    let rejectSecond!: (reason?: unknown) => void
    apiMocks.updatePreferences
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveFirst = resolve
        })
      )
      .mockReturnValueOnce(
        new Promise((_resolve, reject) => {
          rejectSecond = reject
        })
      )
    apiMocks.getPreferences.mockResolvedValueOnce({ experience_improvement_enabled: true })

    const first = store.setExperienceImprovementEnabled(true)
    const second = store.setExperienceImprovementEnabled(false)

    rejectSecond(new Error('network'))
    await expect(second).rejects.toThrow('network')
    // First write is still in flight, so recovery reload waits until it settles.
    expect(apiMocks.getPreferences).not.toHaveBeenCalled()

    resolveFirst({ experience_improvement_enabled: true })
    await first
    expect(apiMocks.getPreferences).toHaveBeenCalledWith('capture')
    expect(store.experienceImprovementEnabled).toBe(true)
    expect(apiMocks.setRecordingConsent).toHaveBeenLastCalledWith(true)
  })

  describe('memory model', () => {
    it('reads the memory model with the memory topic, as a wildcard or on its own', async () => {
      const store = usePreferenceStore()
      expect(store.memoryModel).toBe('')
      apiMocks.getPreferences.mockResolvedValueOnce({
        memory_enabled: true,
        memory_model: 'claude-opus-5-5',
        memory_default_model: 'grok-5',
        memory_retry_at: '2026-12-01T10:30:00Z',
        experience_improvement_enabled: false,
        manual_channel_switch: false,
      })
      await expect(store.loadServerPreferences()).resolves.toBe(true)
      expect(store.memoryModel).toBe('claude-opus-5-5')
      expect(store.memoryDefaultModel).toBe('grok-5')
      expect(store.memoryRetryAt).toBe('2026-12-01T10:30:00Z')

      // A change hint for the memory topic re-reads every memory field.
      apiMocks.getPreferences.mockResolvedValueOnce({
        memory_enabled: true,
        memory_model: '',
        memory_default_model: '',
        memory_retry_at: '',
      })
      await expect(store.reloadPreferenceTopic('memory')).resolves.toBe(true)
      expect(apiMocks.getPreferences).toHaveBeenLastCalledWith('memory')
      expect(store.memoryModel).toBe('')
      expect(store.memoryDefaultModel).toBe('')
      expect(store.memoryRetryAt).toBe('')
      expect(store.memoryEnabled).toBe(true)
    })

    it('shows a chosen model only once the server confirms it, clearing with an empty id', async () => {
      const store = usePreferenceStore()
      let resolvePut!: (value: { memory_enabled: boolean; memory_model: string }) => void
      apiMocks.updatePreferences.mockReturnValueOnce(
        new Promise((resolve) => {
          resolvePut = resolve
        })
      )
      const saving = store.setMemoryModel('claude-opus-5-5')
      expect(apiMocks.updatePreferences).toHaveBeenCalledWith({ memory_model: 'claude-opus-5-5' })
      expect(store.memoryModel).toBe('')
      resolvePut({ memory_enabled: true, memory_model: 'claude-opus-5-5' })
      await saving
      expect(store.memoryModel).toBe('claude-opus-5-5')

      apiMocks.updatePreferences.mockResolvedValueOnce({ memory_enabled: true, memory_model: '' })
      await store.setMemoryModel('')
      expect(apiMocks.updatePreferences).toHaveBeenLastCalledWith({ memory_model: '' })
      expect(store.memoryModel).toBe('')
    })

    it('rejects a failed save and keeps the model it had', async () => {
      const store = usePreferenceStore()
      apiMocks.updatePreferences.mockResolvedValueOnce({
        memory_enabled: true,
        memory_model: 'grok-5',
      })
      await store.setMemoryModel('grok-5')

      apiMocks.updatePreferences.mockRejectedValueOnce(new Error('500'))
      apiMocks.getPreferences.mockRejectedValueOnce(new Error('offline'))
      await expect(store.setMemoryModel('claude-opus-5-5')).rejects.toThrow('500')
      expect(store.memoryModel).toBe('grok-5')
      // The answer may be lost after the commit, so the topic is read once to correct it.
      expect(apiMocks.getPreferences).toHaveBeenCalledWith('memory')
    })

    it('drops a memory read started while a model write is in flight', async () => {
      const store = usePreferenceStore()
      let resolveRead!: (value: { memory_enabled: boolean; memory_model: string }) => void
      apiMocks.getPreferences.mockReturnValueOnce(
        new Promise((resolve) => {
          resolveRead = resolve
        })
      )
      apiMocks.updatePreferences.mockResolvedValueOnce({
        memory_enabled: true,
        memory_model: 'claude-opus-5-5',
      })
      const reading = store.reloadPreferenceTopic('memory')
      await store.setMemoryModel('claude-opus-5-5')
      resolveRead({ memory_enabled: true, memory_model: 'grok-5' })
      await expect(reading).resolves.toBe(false)
      expect(store.memoryModel).toBe('claude-opus-5-5')
    })

    it('converges on the server when an older memory write’s answer is dropped', async () => {
      const store = usePreferenceStore()
      let resolveModel!: (value: Partial<UserPreferences>) => void
      let resolveSwitch!: (value: Partial<UserPreferences>) => void
      apiMocks.updatePreferences
        .mockReturnValueOnce(new Promise((resolve) => (resolveModel = resolve)))
        .mockReturnValueOnce(new Promise((resolve) => (resolveSwitch = resolve)))
      const model = store.setMemoryModel('grok-5')
      const off = store.setMemoryEnabled(false)
      // The server took the switch first: its answer still has the old model, and
      // the model write's answer, now older, is dropped.
      resolveSwitch({ memory_enabled: false, memory_model: '' })
      await off
      expect(store.memoryModel).toBe('')
      apiMocks.getPreferences.mockResolvedValueOnce({
        memory_enabled: false,
        memory_model: 'grok-5',
      })
      resolveModel({ memory_enabled: false, memory_model: 'grok-5' })
      await model
      expect(apiMocks.getPreferences).toHaveBeenCalledTimes(1)
      expect(apiMocks.getPreferences).toHaveBeenCalledWith('memory')
      expect(store.memoryModel).toBe('grok-5')
      expect(store.memoryEnabled).toBe(false)
    })

    it('reads once more even when the latest memory write answers after a dropped one', async () => {
      const store = usePreferenceStore()
      let resolveModel!: (value: Partial<UserPreferences>) => void
      let resolveSwitch!: (value: Partial<UserPreferences>) => void
      apiMocks.updatePreferences
        .mockReturnValueOnce(new Promise((resolve) => (resolveModel = resolve)))
        .mockReturnValueOnce(new Promise((resolve) => (resolveSwitch = resolve)))
      const model = store.setMemoryModel('grok-5')
      const off = store.setMemoryEnabled(false)
      resolveModel({ memory_enabled: true, memory_model: 'grok-5' })
      await model
      expect(apiMocks.getPreferences).not.toHaveBeenCalled()
      apiMocks.getPreferences.mockResolvedValueOnce({
        memory_enabled: false,
        memory_model: 'grok-5',
      })
      resolveSwitch({ memory_enabled: false, memory_model: '' })
      await off
      expect(apiMocks.getPreferences).toHaveBeenCalledWith('memory')
      expect(store.memoryModel).toBe('grok-5')
    })

    it('keeps the switch working with a server that sends no model fields', async () => {
      const store = usePreferenceStore()
      apiMocks.getPreferences.mockResolvedValueOnce({ memory_enabled: true, memory_retry_at: '' })
      await expect(store.reloadPreferenceTopic('memory')).resolves.toBe(true)
      expect(store.memoryEnabled).toBe(true)
      expect(store.memoryModel).toBe('')
      expect(store.memoryDefaultModel).toBe('')

      apiMocks.updatePreferences.mockResolvedValueOnce({
        memory_enabled: false,
        memory_retry_at: '',
      })
      await store.setMemoryEnabled(false)
      expect(store.memoryEnabled).toBe(false)
      expect(store.memoryModel).toBe('')
    })

    it('forgets the previous account’s memory settings on an account switch', async () => {
      const store = usePreferenceStore()
      apiMocks.updatePreferences.mockResolvedValueOnce({
        memory_enabled: true,
        memory_model: 'grok-5',
        memory_default_model: 'claude-opus-5-5',
        memory_retry_at: '2026-12-01T10:30:00Z',
      })
      await store.setMemoryModel('grok-5')
      store.resetServerPreferences()
      expect(store.memoryModel).toBe('')
      expect(store.memoryDefaultModel).toBe('')
      expect(store.memoryRetryAt).toBe('')
    })

    it('defaults title summary enabled, persists updates, and resets on account switch', async () => {
      const store = usePreferenceStore()
      expect(store.titleSummaryEnabled).toBe(true)
      expect(store.titleSummaryModel).toBe('')

      apiMocks.updatePreferences.mockResolvedValueOnce({
        manual_channel_switch: false,
        title_summary_enabled: false,
        title_summary_model: '',
      })
      await store.setTitleSummaryEnabled(false)
      expect(apiMocks.updatePreferences).toHaveBeenLastCalledWith({ title_summary_enabled: false })
      expect(store.titleSummaryEnabled).toBe(false)

      apiMocks.updatePreferences.mockResolvedValueOnce({
        manual_channel_switch: false,
        title_summary_enabled: false,
        title_summary_model: 'summary-fast',
      })
      await store.setTitleSummaryModel('summary-fast')
      expect(apiMocks.updatePreferences).toHaveBeenLastCalledWith({
        title_summary_model: 'summary-fast',
      })
      expect(store.titleSummaryModel).toBe('summary-fast')

      store.resetServerPreferences()
      expect(store.titleSummaryEnabled).toBe(true)
      expect(store.titleSummaryModel).toBe('')
    })
  })
})

// The inline <script id="first-paint-theme"> in index.html sets the first frame's scheme before
// any bundle runs. It is tested as shipped: whatever it picks, initTheme must pick too, or the
// page paints one scheme and flips to the other on boot.
describe('first-paint theme script in index.html', () => {
  const html = readFileSync(resolve(__dirname, '../../../index.html'), 'utf-8')
  const source = html.match(/<script id="first-paint-theme">([\s\S]*?)<\/script>/)?.[1] ?? ''
  const firstPaint = (storage: Pick<Storage, 'getItem'>, systemDark: boolean, initial = '') => {
    const root = document.createElement('html')
    root.className = initial
    new Function('document', 'localStorage', 'matchMedia', source)(
      { documentElement: root },
      storage,
      () => ({ matches: systemDark })
    )
    return root.classList.contains('dark')
  }

  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
  })

  it('is in index.html, and <html> carries no scheme of its own', () => {
    expect(source).toContain('classList')
    expect(html).toMatch(/<html lang="en">/)
  })

  it.each([
    ['light', false],
    ['light', true],
    ['dark', false],
    ['dark', true],
    ['system', false],
    ['system', true],
    [null, false],
    [null, true],
    ['not-a-theme', true],
  ])('stored %s, system dark %s: picks what initTheme applies', (stored, systemDark) => {
    if (stored !== null) writeAppStorage('theme', stored)
    installMatchMediaMock(systemDark)
    const store = usePreferenceStore()
    store.initTheme()

    expect(firstPaint(localStorage, systemDark)).toBe(store.isDark)
    expect(firstPaint(localStorage, systemDark, 'dark')).toBe(store.isDark)
  })

  it('follows the system when storage cannot be read', () => {
    const blocked = {
      getItem: () => {
        throw new DOMException('denied', 'SecurityError')
      },
    }
    expect(firstPaint(blocked, true)).toBe(true)
    expect(firstPaint(blocked, false, 'dark')).toBe(false)
  })

  it.each([
    ['zh-CN', 'en-US', 'zh-CN'],
    ['en', 'zh-CN', 'en'],
    ['system', 'en-US', 'en'],
    ['system', 'zh-TW', 'zh-CN'],
    [null, 'en-GB', 'en'],
    ['invalid-locale', 'zh-Hans-CN', 'zh-CN'],
  ])(
    'sets <html lang> on first paint in lockstep with initTheme (stored=%s, nav=%s)',
    (stored, navLang, expected) => {
      if (stored !== null) writeAppStorage('locale', stored)
      Object.defineProperty(window.navigator, 'languages', {
        configurable: true,
        value: [navLang],
      })
      Object.defineProperty(window.navigator, 'language', {
        configurable: true,
        value: navLang,
      })
      const store = usePreferenceStore()
      store.initTheme()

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
