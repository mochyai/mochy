import { nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { getRuntimeApiOrigin, setBaseUrl } from '@/shared/api/base'
import type { UserPreferences } from '@/shared/api/preferencesApi'

const mocks = vi.hoisted(() => ({
  getPreferences: vi.fn(),
  updatePreferences: vi.fn(),
  setRecordingConsent: vi.fn(),
  getTimeZone: vi.fn(),
  setTimeZone: vi.fn(),
  user: undefined as unknown as import('vue').Ref<{ sub: string } | null>,
}))
vi.mock('@/shared/api/preferencesApi', () => ({
  getPreferences: mocks.getPreferences,
  updatePreferences: mocks.updatePreferences,
}))
vi.mock('@/features/experience/api/timeZoneApi', () => ({
  getTimeZone: mocks.getTimeZone,
  setTimeZone: mocks.setTimeZone,
}))
vi.mock('@/shared/experience/recorder', () => ({ setRecordingConsent: mocks.setRecordingConsent }))
vi.mock('@/features/auth/composables/useAuth', () => ({ useAuth: () => ({ user: mocks.user }) }))

import {
  PREFERENCES_RETRY_MAX_MS,
  PREFERENCES_RETRY_MS,
  startPreferencesSync,
  syncTimeZone,
} from '@/features/experience/preferencesSync'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'

const on: UserPreferences = {
  memory_enabled: true,
  memory_model: '',
  memory_default_model: '',
  memory_retry_at: '',
  experience_improvement_enabled: true,
  manual_channel_switch: true,
  default_image_model: '',
  title_summary_enabled: true,
  title_summary_model: '',
}
const off: UserPreferences = {
  memory_enabled: false,
  memory_model: '',
  memory_default_model: '',
  memory_retry_at: '',
  experience_improvement_enabled: false,
  manual_channel_switch: false,
  default_image_model: '',
  title_summary_enabled: false,
  title_summary_model: '',
}
const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone
// A zone that is not the browser's, whichever the browser's is.
const otherZone = browserZone === 'Asia/Shanghai' ? 'Europe/London' : 'Asia/Shanghai'
let stop: (() => void) | undefined
const flushAsync = async () => {
  for (let i = 0; i < 5; i++) await Promise.resolve()
  await nextTick()
}

beforeEach(() => {
  mocks.user = ref({ sub: 'alice' })
  mocks.getPreferences.mockReset().mockRejectedValue(new Error('offline'))
  mocks.updatePreferences.mockReset()
  mocks.setRecordingConsent.mockReset()
  mocks.getTimeZone.mockReset().mockResolvedValue(browserZone)
  mocks.setTimeZone.mockReset().mockResolvedValue(undefined)
})
const hiddenDescriptor = Object.getOwnPropertyDescriptor(document, 'hidden')

afterEach(() => {
  stop?.()
  stop = undefined
  if (hiddenDescriptor) {
    Object.defineProperty(document, 'hidden', hiddenDescriptor)
  } else {
    Reflect.deleteProperty(document, 'hidden')
  }
  vi.useRealTimers()
})

describe('preferences sync', () => {
  it('loads server preferences on boot and confirms consent', async () => {
    mocks.getPreferences.mockResolvedValueOnce(on)
    stop = startPreferencesSync()
    await flushAsync()
    const prefs = usePreferenceStore()
    expect(prefs.memoryEnabled).toBe(true)
    expect(prefs.experienceImprovementEnabled).toBe(true)
    expect(prefs.manualChannelSwitch).toBe(true)
    expect(mocks.setRecordingConsent.mock.calls).toEqual([[true]])
  })

  it('reconnecting keeps the confirmed values until replaced and writes no consent drop', async () => {
    mocks.getPreferences.mockResolvedValueOnce(on).mockRejectedValueOnce(new Error('offline'))
    stop = startPreferencesSync()
    await flushAsync()
    window.dispatchEvent(new Event('online'))
    await flushAsync()
    const prefs = usePreferenceStore()
    expect(prefs.experienceImprovementEnabled).toBe(true)
    expect(prefs.memoryEnabled).toBe(true)
    expect(mocks.setRecordingConsent.mock.calls).toEqual([[true]])
  })

  it('ignores a response from a superseded load generation', async () => {
    let resolveFirst!: (value: UserPreferences) => void
    mocks.getPreferences
      .mockReturnValueOnce(new Promise((resolve) => (resolveFirst = resolve)))
      .mockReturnValueOnce(new Promise(() => {}))
    stop = startPreferencesSync()
    await flushAsync()
    window.dispatchEvent(new Event('online'))
    await flushAsync()
    resolveFirst(on)
    await flushAsync()
    expect(mocks.setRecordingConsent).not.toHaveBeenCalled()
  })

  it('a first login is not an account switch', async () => {
    mocks.user = ref(null)
    stop = startPreferencesSync()
    await flushAsync()
    const prefs = usePreferenceStore()
    const reset = vi.spyOn(prefs, 'resetServerPreferences')
    mocks.user.value = { sub: 'alice' }
    await flushAsync()
    expect(reset).not.toHaveBeenCalled()
  })

  it('only a real account switch resets the previous values', async () => {
    mocks.getPreferences.mockResolvedValueOnce(on).mockResolvedValueOnce(off)
    stop = startPreferencesSync()
    await flushAsync()
    const prefs = usePreferenceStore()
    mocks.user.value = { sub: 'alice' }
    await flushAsync()
    expect(prefs.experienceImprovementEnabled).toBe(true)
    mocks.user.value = { sub: 'bob' }
    await flushAsync()
    expect(prefs.experienceImprovementEnabled).toBe(false)
    expect(prefs.memoryEnabled).toBe(false)
    expect(mocks.setRecordingConsent.mock.calls).toEqual([[true], [false]])
  })

  it('retries failed initial loads with doubling backoff up to the cap', async () => {
    vi.useFakeTimers()
    stop = startPreferencesSync()
    await flushAsync()
    expect(mocks.getPreferences).toHaveBeenCalledTimes(1)
    const waits: number[] = []
    let delay = PREFERENCES_RETRY_MS
    for (let attempt = 0; attempt < 6; attempt++) {
      const before = mocks.getPreferences.mock.calls.length
      await vi.advanceTimersByTimeAsync(delay - 1)
      expect(mocks.getPreferences).toHaveBeenCalledTimes(before)
      await vi.advanceTimersByTimeAsync(1)
      expect(mocks.getPreferences).toHaveBeenCalledTimes(before + 1)
      waits.push(delay)
      delay = Math.min(delay * 2, PREFERENCES_RETRY_MAX_MS)
    }
    expect(waits).toEqual([2000, 4000, 8000, 16000, 30000, 30000])
  })

  it('retries immediately on online and restarts from the shortest delay', async () => {
    vi.useFakeTimers()
    stop = startPreferencesSync()
    await flushAsync()
    for (const wait of [2000, 4000]) {
      await vi.advanceTimersByTimeAsync(wait)
    }
    expect(mocks.getPreferences).toHaveBeenCalledTimes(3)
    window.dispatchEvent(new Event('online'))
    await flushAsync()
    expect(mocks.getPreferences).toHaveBeenCalledTimes(4)
    await vi.advanceTimersByTimeAsync(PREFERENCES_RETRY_MS)
    expect(mocks.getPreferences).toHaveBeenCalledTimes(5)
  })

  it('reloads on window focus and visible visibilitychange, ignoring hidden and duplicate bursts', async () => {
    mocks.getPreferences
      .mockResolvedValueOnce(off)
      .mockResolvedValueOnce(on)
      .mockResolvedValueOnce(off)
    stop = startPreferencesSync()
    await flushAsync()
    const prefs = usePreferenceStore()
    expect(prefs.experienceImprovementEnabled).toBe(false)
    expect(mocks.getPreferences).toHaveBeenCalledTimes(1)

    // Hidden tab does not trigger a reload.
    Object.defineProperty(document, 'hidden', { configurable: true, value: true })
    document.dispatchEvent(new Event('visibilitychange'))
    await flushAsync()
    expect(mocks.getPreferences).toHaveBeenCalledTimes(1)

    // Returning to visible + immediate focus fires a single HTTP reload.
    Object.defineProperty(document, 'hidden', { configurable: true, value: false })
    document.dispatchEvent(new Event('visibilitychange'))
    window.dispatchEvent(new Event('focus'))
    await flushAsync()
    expect(mocks.getPreferences).toHaveBeenCalledTimes(2)
    expect(prefs.experienceImprovementEnabled).toBe(true)

    // Subsequent focus once settled reloads again.
    window.dispatchEvent(new Event('focus'))
    await flushAsync()
    expect(mocks.getPreferences).toHaveBeenCalledTimes(3)
    expect(prefs.experienceImprovementEnabled).toBe(false)

    // Disposer removes both listeners.
    stop()
    stop = undefined
    window.dispatchEvent(new Event('focus'))
    document.dispatchEvent(new Event('visibilitychange'))
    await flushAsync()
    expect(mocks.getPreferences).toHaveBeenCalledTimes(3)
  })
})

describe('server-backed preference toggles', () => {
  it.each([
    [
      'setExperienceImprovementEnabled',
      'experienceImprovementEnabled',
      'experience_improvement_enabled',
    ],
    ['setMemoryEnabled', 'memoryEnabled', 'memory_enabled'],
    ['setManualChannelSwitch', 'manualChannelSwitch', 'manual_channel_switch'],
  ] as const)('%s takes effect only after the server confirms', async (setter, field, key) => {
    const prefs = usePreferenceStore()
    let confirm!: (value: UserPreferences) => void
    mocks.updatePreferences.mockReturnValue(new Promise((resolve) => (confirm = resolve)))
    const saving = prefs[setter](true)
    expect(mocks.updatePreferences).toHaveBeenCalledWith({ [key]: true })
    expect(prefs[field]).toBe(false)
    confirm({ ...off, [key]: true })
    await saving
    expect(prefs[field]).toBe(true)
  })

  it.each([
    ['setExperienceImprovementEnabled'],
    ['setMemoryEnabled'],
    ['setManualChannelSwitch'],
  ] as const)('%s rejects and keeps the value when the server fails', async (setter) => {
    const prefs = usePreferenceStore()
    mocks.updatePreferences.mockRejectedValue(new Error('500'))
    await expect(prefs[setter](true)).rejects.toThrow('500')
    expect(prefs.experienceImprovementEnabled).toBe(false)
    expect(prefs.memoryEnabled).toBe(false)
    expect(prefs.manualChannelSwitch).toBe(false)
    expect(mocks.setRecordingConsent).not.toHaveBeenCalled()
  })

  it.each([
    ['setExperienceImprovementEnabled', 'experienceImprovementEnabled'],
    ['setMemoryEnabled', 'memoryEnabled'],
    ['setManualChannelSwitch', 'manualChannelSwitch'],
  ] as const)(
    '%s: a save whose answer was lost after the commit shows the committed value',
    async (setter, field) => {
      const prefs = usePreferenceStore()
      mocks.updatePreferences.mockRejectedValue(new Error('network'))
      mocks.getPreferences.mockResolvedValue(on)
      await expect(prefs[setter](true)).rejects.toThrow('network')
      expect(mocks.getPreferences).toHaveBeenCalledTimes(1)
      expect(prefs[field]).toBe(true)
      if (setter === 'setExperienceImprovementEnabled') {
        expect(mocks.setRecordingConsent).toHaveBeenLastCalledWith(true)
      } else {
        expect(mocks.setRecordingConsent).not.toHaveBeenCalled()
      }
    }
  )

  it('a save the server refused reads back the unchanged value', async () => {
    const prefs = usePreferenceStore()
    mocks.getPreferences.mockResolvedValueOnce(on)
    await prefs.loadServerPreferences()
    mocks.updatePreferences.mockRejectedValue(new Error('500'))
    mocks.getPreferences.mockResolvedValue(on)
    await expect(prefs.setMemoryEnabled(false)).rejects.toThrow('500')
    expect(prefs.memoryEnabled).toBe(true)
  })
})

describe('time zone sync', () => {
  it("stores the browser's zone when the user's differs", async () => {
    mocks.getTimeZone.mockResolvedValue(otherZone)
    await syncTimeZone()
    expect(mocks.setTimeZone.mock.calls).toEqual([[browserZone]])
  })

  it('stores the zone when the user has none yet', async () => {
    mocks.getTimeZone.mockResolvedValue('')
    await syncTimeZone()
    expect(mocks.setTimeZone.mock.calls).toEqual([[browserZone]])
  })

  it('writes nothing when the zones agree', async () => {
    await syncTimeZone()
    expect(mocks.getTimeZone).toHaveBeenCalledOnce()
    expect(mocks.setTimeZone).not.toHaveBeenCalled()
  })

  it('reads the stored zone as the browser does, so its case alone is no change', async () => {
    mocks.getTimeZone.mockResolvedValue(browserZone.toLowerCase())
    await syncTimeZone()
    expect(mocks.setTimeZone).not.toHaveBeenCalled()
  })

  it('writes nothing once the sync is no longer current when the read answers', async () => {
    mocks.getTimeZone.mockResolvedValue(otherZone)
    await syncTimeZone(() => false)
    expect(mocks.setTimeZone).not.toHaveBeenCalled()
  })

  it('does not write the old server’s answer to a server switched while the read was pending', async () => {
    let answer!: (zone: string) => void
    mocks.getTimeZone
      .mockImplementationOnce(() => new Promise<string>((resolve) => (answer = resolve)))
      .mockResolvedValue(browserZone)
    stop = startPreferencesSync()
    await flushAsync()
    const before = getRuntimeApiOrigin()
    setBaseUrl('https://other-server.example')
    try {
      await flushAsync()
      answer(otherZone)
      await flushAsync()
      expect(mocks.getTimeZone).toHaveBeenCalledTimes(2)
      expect(mocks.setTimeZone).not.toHaveBeenCalled()
    } finally {
      setBaseUrl(before)
    }
  })

  it('writes nothing when the read fails, and does not throw', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    mocks.getTimeZone.mockRejectedValue(new Error('offline'))
    await expect(syncTimeZone()).resolves.toBeUndefined()
    expect(mocks.setTimeZone).not.toHaveBeenCalled()
    expect(warn).toHaveBeenCalledOnce()
    warn.mockRestore()
  })

  it('does not throw when the write is refused', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    mocks.getTimeZone.mockResolvedValue('')
    mocks.setTimeZone.mockRejectedValue(new Error('400'))
    await expect(syncTimeZone()).resolves.toBeUndefined()
    expect(warn).toHaveBeenCalledOnce()
    warn.mockRestore()
  })

  it('syncs on boot and on every reconnect', async () => {
    mocks.getTimeZone.mockResolvedValue('')
    stop = startPreferencesSync()
    await flushAsync()
    expect(mocks.setTimeZone).toHaveBeenCalledTimes(1)
    window.dispatchEvent(new Event('online'))
    await flushAsync()
    expect(mocks.setTimeZone).toHaveBeenCalledTimes(2)
  })
})
