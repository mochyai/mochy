import { beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/shared/api/base', () => ({ chatApiClient: api }))

import { fetchCapabilities } from './capabilitiesApi'

describe('capabilitiesApi', () => {
  beforeEach(() => {
    api.get.mockReset()
  })

  it('fetches GET /api/capabilities and parses desktop flags with cloud_space disabled', async () => {
    api.get.mockResolvedValue({
      data: {
        form: 'desktop',
        identity: 'local',
        sandboxes: [],
        web_search: true,
        blob_public_url: false,
        cloud_space: false,
        machines_enabled: true,
      },
    })

    const caps = await fetchCapabilities()
    expect(api.get).toHaveBeenCalledWith('/api/capabilities', {
      signal: undefined,
      withCredentials: false,
    })
    expect(caps).toEqual({
      form: 'desktop',
      identity: 'local',
      sandboxes: [],
      sandboxTiers: [],
      sandboxProfiles: [],
      previewMode: 'disabled',
      isolationAvailable: false,
      strongIsolation: false,
      webSearch: true,
      blobPublicUrl: false,
      blobPublicOrigin: '',
      cloudSpace: false,
      machinesEnabled: true,
      clientExecutor: false,
      extensions: [],
      memory: false,
    })
  })

  it('parses cloud deployment flags with cloud_space, sandboxes, isolation and preview enabled', async () => {
    const controller = new AbortController()
    api.get.mockResolvedValue({
      data: {
        form: 'cloud',
        identity: 'oidc',
        sandboxes: ['docker'],
        sandbox_tiers: ['standard', 'elevated'],
        sandbox_profiles: ['default', 'heavy'],
        preview_mode: 'isolated_proxy',
        isolation_available: true,
        strong_isolation: true,
        web_search: false,
        blob_public_url: true,
        blob_public_origin: 'https://storage.example.com/bucket/prefix?x=1',
        cloud_space: true,
        machines_enabled: true,
        client_executor: true,
        memory: true,
        custom: true,
        extensions: ['extra', false],
      },
    })

    const caps = await fetchCapabilities(controller.signal)
    expect(api.get).toHaveBeenCalledWith('/api/capabilities', {
      signal: controller.signal,
      withCredentials: false,
    })
    expect(caps).toEqual({
      form: 'cloud',
      identity: 'oidc',
      sandboxes: ['docker'],
      sandboxTiers: ['standard', 'elevated'],
      sandboxProfiles: ['default', 'heavy'],
      previewMode: 'isolated_proxy',
      isolationAvailable: true,
      strongIsolation: true,
      webSearch: false,
      blobPublicUrl: true,
      blobPublicOrigin: 'https://storage.example.com',
      cloudSpace: true,
      machinesEnabled: true,
      clientExecutor: true,
      extensions: ['extra'],
      memory: true,
    })
  })

  it('rejects non-https, credentialed, or relative blob_public_origin values', async () => {
    for (const raw of [
      'http://storage.example.com',
      'https://user:pass@storage.example.com',
      '/api/blob',
      'javascript:alert(1)',
      123,
    ]) {
      api.get.mockResolvedValueOnce({ data: { blob_public_origin: raw } })
      const caps = await fetchCapabilities()
      expect(caps.blobPublicOrigin).toBe('')
    }
  })

  it('defaults cloudSpace to true and new sandbox flags safely when an older server omits them', async () => {
    api.get.mockResolvedValue({
      data: {
        form: 'single',
        sandboxes: ['docker', 123],
      },
    })

    const caps = await fetchCapabilities()
    expect(caps.cloudSpace).toBe(true)
    expect(caps.sandboxes).toEqual(['docker'])
    expect(caps.sandboxTiers).toEqual([])
    expect(caps.sandboxProfiles).toEqual([])
    expect(caps.previewMode).toBe('disabled')
    expect(caps.isolationAvailable).toBe(false)
    expect(caps.strongIsolation).toBe(false)
    expect(caps.webSearch).toBe(false)
    expect(caps.blobPublicOrigin).toBe('')
    // Without the flag memory is not known to run: nothing reads its sections.
    expect(caps.machinesEnabled).toBe(false)
    expect(caps.clientExecutor).toBe(false)
    expect(caps.memory).toBe(false)
  })
})
