import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock('@/shared/api/base', () => ({ chatApiClient: api }))

const zones = await import('./timeZoneApi')

beforeEach(() => {
  vi.clearAllMocks()
})

describe('timeZoneApi', () => {
  it("reads the user's zone", async () => {
    api.get.mockResolvedValue({ data: { time_zone: 'Asia/Shanghai' } })
    await expect(zones.getTimeZone()).resolves.toBe('Asia/Shanghai')
    expect(api.get).toHaveBeenCalledExactlyOnceWith('/api/user/time-zone')
  })

  it('reads no zone as an empty name', async () => {
    api.get.mockResolvedValue({ data: { time_zone: '' } })
    await expect(zones.getTimeZone()).resolves.toBe('')
    api.get.mockResolvedValue({ data: {} })
    await expect(zones.getTimeZone()).resolves.toBe('')
  })

  it('passes a failed read to its caller', async () => {
    api.get.mockRejectedValue(new Error('offline'))
    await expect(zones.getTimeZone()).rejects.toThrow('offline')
  })

  it('stores a zone', async () => {
    api.put.mockResolvedValue({ data: { time_zone: 'Europe/London' } })
    await zones.setTimeZone('Europe/London')
    expect(api.put).toHaveBeenCalledExactlyOnceWith('/api/user/time-zone', {
      time_zone: 'Europe/London',
    })
  })

  it('passes a refused write to its caller', async () => {
    api.put.mockRejectedValue(new Error('400'))
    await expect(zones.setTimeZone('Mars/Base')).rejects.toThrow('400')
  })

  it('notifies saved listeners only after a successful write and supports unsubscribe', async () => {
    const seen: string[] = []
    const stop = zones.onTimeZoneSaved(() => seen.push('saved'))

    api.put.mockRejectedValueOnce(new Error('400'))
    await expect(zones.setTimeZone('Mars/Base')).rejects.toThrow('400')
    expect(seen).toEqual([])

    api.put.mockResolvedValueOnce({ data: { time_zone: 'Asia/Tokyo' } })
    await zones.setTimeZone('Asia/Tokyo')
    expect(seen).toEqual(['saved'])

    stop()
    api.put.mockResolvedValueOnce({ data: { time_zone: 'Europe/London' } })
    await zones.setTimeZone('Europe/London')
    expect(seen).toEqual(['saved'])
  })
})
