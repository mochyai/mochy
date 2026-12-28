import { beforeEach, describe, expect, it, vi } from 'vitest'

// Requirements under test: every experience-lab call reaches its route (§5)
// with ids escaped, the documented query or body, and hands back the payload;
// failures reach the caller.

const api = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('@/shared/api/base', () => ({
  chatApiClient: api,
  getRuntimeApiUrl: (path: string) => `https://api.test${path}`,
}))
const experience = await import('./experienceApi')

const bundle = { schema_version: 1, events: [{ id: 'e1' }] }
beforeEach(() => {
  vi.clearAllMocks()
  for (const method of Object.values(api)) method.mockResolvedValue({ data: {} })
})

describe('recordings', () => {
  it('lists with the given query and returns the page', async () => {
    const page = { items: [{ id: 'client:u:1' }], next_cursor: 'c2' }
    api.get.mockResolvedValue({ data: page })
    const query = {
      source: 'client' as const,
      run: 'r1',
      user: 'u1',
      errors_only: true as const,
      limit: 100,
      cursor: 'c1',
    }
    await expect(experience.listRecordings(query)).resolves.toEqual(page)
    expect(api.get).toHaveBeenCalledWith('/api/experience/recordings', { params: query })
  })

  it('looks up one recording by its id (a ?case= link)', async () => {
    api.get.mockResolvedValue({ data: { items: [] } })
    await experience.listRecordings({ id: 'client:u:1' })
    expect(api.get).toHaveBeenCalledWith('/api/experience/recordings', {
      params: { id: 'client:u:1' },
    })
  })

  it('reads one recording’s bundle by escaped id', async () => {
    api.get.mockResolvedValue({ data: bundle })
    await expect(experience.recordingBundle('client:u:a/b')).resolves.toEqual(bundle)
    expect(api.get).toHaveBeenCalledWith('/api/experience/recordings/client%3Au%3Aa%2Fb/bundle')
  })

  it('downloads the bundle as a file from the API origin', () => {
    expect(experience.recordingDownloadUrl('server:c 1')).toBe(
      'https://api.test/api/experience/recordings/server%3Ac%201/bundle?download=1'
    )
  })

  it('annotates with name, notes and the regression flag', async () => {
    const annotation = { name: 'n', notes: 'x', regression: true }
    await experience.annotateRecording('r 1', annotation)
    expect(api.patch).toHaveBeenCalledWith('/api/experience/recordings/r%201', annotation)
  })

  it('passes request failures to the caller', async () => {
    const failure = Object.assign(new Error('boom'), { response: { status: 503 } })
    api.get.mockRejectedValue(failure)
    await expect(experience.listRecordings({})).rejects.toBe(failure)
    await expect(experience.recordingBundle('r1')).rejects.toBe(failure)
  })
})
