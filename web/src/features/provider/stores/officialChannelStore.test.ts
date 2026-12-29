import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { officialChannelExhausted, type OfficialChannel } from '../types'

const mockFetchOfficialChannels = vi.fn()
const resetListeners: (() => void)[] = []
const originListeners: (() => void)[] = []
const timeZoneListeners: (() => void)[] = []

vi.mock('@/features/provider/api/providerApi', () => ({
  fetchOfficialChannels: () => mockFetchOfficialChannels(),
}))
vi.mock('@/shared/lib/accountReset', () => ({
  onAccountReset: (cb: () => void) => {
    resetListeners.push(cb)
    return () => {
      const idx = resetListeners.indexOf(cb)
      if (idx >= 0) resetListeners.splice(idx, 1)
    }
  },
}))
vi.mock('@/shared/api/timeZoneApi', () => ({
  onTimeZoneSaved: (cb: () => void) => {
    timeZoneListeners.push(cb)
    return () => {
      const idx = timeZoneListeners.indexOf(cb)
      if (idx >= 0) timeZoneListeners.splice(idx, 1)
    }
  },
}))
vi.mock('@/shared/api/base', () => ({
  onRuntimeApiOriginChange: (cb: () => void) => {
    originListeners.push(cb)
    return () => {
      const idx = originListeners.indexOf(cb)
      if (idx >= 0) originListeners.splice(idx, 1)
    }
  },
}))

import { useOfficialChannelStore } from './officialChannelStore'

const channel = (overrides: Partial<OfficialChannel> = {}): OfficialChannel => ({
  id: 'managed:official',
  name: '官方渠道',
  label: '官方',
  models: ['deepseek-v4.1-flash', 'deepseek-v4-pro'],
  balance: 8.42,
  position: null,
  ...overrides,
})

describe('useOfficialChannelStore', () => {
  beforeEach(() => {
    resetListeners.length = 0
    originListeners.length = 0
    timeZoneListeners.length = 0
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('starts with no channel', () => {
    expect(useOfficialChannelStore().channels).toEqual([])
  })

  describe('loadFromApi', () => {
    it('loads the channels with their balance and position', async () => {
      const loaded = [channel(), channel({ id: 'managed:b', balance: 0, position: 1 })]
      mockFetchOfficialChannels.mockResolvedValue(loaded)
      const store = useOfficialChannelStore()

      await store.loadFromApi()

      expect(store.channels).toEqual(loaded)
    })

    it('holds an empty list when the deployment configures none', async () => {
      mockFetchOfficialChannels.mockResolvedValue([])
      const store = useOfficialChannelStore()
      store.channels = [channel()]

      await store.loadFromApi()

      expect(store.channels).toEqual([])
    })

    it('keeps a null balance as null', async () => {
      mockFetchOfficialChannels.mockResolvedValue([channel({ balance: null })])
      const store = useOfficialChannelStore()

      await store.loadFromApi()

      expect(store.channels[0]?.balance).toBeNull()
    })

    it('keeps the last channels and does not throw when the request fails', async () => {
      mockFetchOfficialChannels.mockRejectedValue(new Error('network'))
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      const store = useOfficialChannelStore()
      store.channels = [channel()]

      await expect(store.loadFromApi()).resolves.toBeUndefined()

      expect(store.channels).toEqual([channel()])
      warn.mockRestore()
    })

    it('drops stale responses when a newer request or account reset happens first', async () => {
      let resolveFirst!: (rows: OfficialChannel[]) => void
      let resolveSecond!: (rows: OfficialChannel[]) => void
      mockFetchOfficialChannels
        .mockImplementationOnce(() => new Promise((r) => (resolveFirst = r)))
        .mockImplementationOnce(() => new Promise((r) => (resolveSecond = r)))

      const store = useOfficialChannelStore()
      const p1 = store.loadFromApi()
      const p2 = store.loadFromApi()

      resolveSecond([channel({ id: 'managed:new', currency: 'USD' })])
      await p2
      resolveFirst([channel({ id: 'managed:old', currency: 'CNY' })])
      await p1

      expect(store.channels.map((c) => c.id)).toEqual(['managed:new'])
      expect(store.channels[0]?.currency).toBe('USD')
      expect(store.loaded).toBe(true)

      resetListeners.forEach((cb) => cb())
      expect(store.channels).toEqual([])
      expect(store.loaded).toBe(false)
    })

    it('clears state on runtime API origin change', async () => {
      mockFetchOfficialChannels.mockResolvedValue([channel({ id: 'managed:old' })])
      const store = useOfficialChannelStore()
      await store.loadFromApi()
      expect(store.channels).toHaveLength(1)

      originListeners.forEach((cb) => cb())
      expect(store.channels).toEqual([])
      expect(store.loaded).toBe(false)
    })

    it('reloads channels after a time zone save once loading has started', async () => {
      let resolveFirst!: (rows: OfficialChannel[]) => void
      mockFetchOfficialChannels.mockImplementationOnce(() => new Promise((r) => (resolveFirst = r)))
      const store = useOfficialChannelStore()

      timeZoneListeners.forEach((cb) => cb())
      expect(mockFetchOfficialChannels).not.toHaveBeenCalled()

      const first = store.loadFromApi()
      expect(mockFetchOfficialChannels).toHaveBeenCalledTimes(1)

      mockFetchOfficialChannels.mockResolvedValueOnce([channel({ id: 'managed:after' })])
      timeZoneListeners.forEach((cb) => cb())
      expect(mockFetchOfficialChannels).toHaveBeenCalledTimes(2)

      // Stale response from before the time-zone save must not overwrite the fresh list.
      resolveFirst([channel({ id: 'managed:before' })])
      await first
      await Promise.resolve()
      await Promise.resolve()
      expect(store.channels.map((c) => c.id)).toEqual(['managed:after'])
    })
  })

  describe('applyOrder', () => {
    it('sets each channel to its index in the order, null when left out', () => {
      const store = useOfficialChannelStore()
      store.channels = [channel({ id: 'managed:a' }), channel({ id: 'managed:b', position: 0 })]

      store.applyOrder(['p1', 'managed:a', 'p2'])

      expect(store.channels.map((c) => c.position)).toEqual([1, null])
    })
  })
})

describe('officialChannelExhausted', () => {
  it('is true at or below zero', () => {
    expect(officialChannelExhausted(channel({ balance: 0 }))).toBe(true)
    expect(officialChannelExhausted(channel({ balance: -0.01 }))).toBe(true)
  })

  it('is false with balance left', () => {
    expect(officialChannelExhausted(channel({ balance: 0.01 }))).toBe(false)
  })

  it('is false without credits (null balance)', () => {
    expect(officialChannelExhausted(channel({ balance: null }))).toBe(false)
  })
})
