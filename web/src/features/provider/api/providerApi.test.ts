import { beforeEach, describe, expect, it, vi } from 'vitest'

// Mock chatApiClient before importing the module under test
const mockGet = vi.fn()
const mockPost = vi.fn()
const mockPut = vi.fn()
const mockPatch = vi.fn()
const mockDelete = vi.fn()

vi.mock('@/shared/api/base', () => ({
  chatApiClient: {
    get: (...args: unknown[]) => mockGet(...args),
    post: (...args: unknown[]) => mockPost(...args),
    put: (...args: unknown[]) => mockPut(...args),
    patch: (...args: unknown[]) => mockPatch(...args),
    delete: (...args: unknown[]) => mockDelete(...args),
  },
}))

import {
  fetchProviders,
  createProvider,
  updateProvider,
  deleteProvider,
  reorderProviders,
  resetProviders,
  addBinding,
  matchUpstream,
  replaceBinding,
  updateBinding,
  deleteBinding,
  fetchRequestFormats,
  fetchOfficialChannels,
  getRoutingPolicy,
  updateRoutingPolicy,
} from './providerApi'

// Factory for a raw native channel response
function apiChannel(overrides: Record<string, unknown> = {}) {
  return {
    id: 'ch_1',
    key: 'prov-1',
    scope: 'owner',
    name: 'OpenAI',
    state: 'enabled',
    version: 2,
    location: { kind: 'server' },
    base_url: 'https://api.openai.com/v1',
    has_api_key: true,
    format: 'openai',
    formats: ['openai'],
    endpoints: {},
    unlinked: [],
    bindings: [{ model: 'mdl_1', model_key: 'gpt-4', upstream: 'gpt-4', formats: ['openai'] }],
    position: 0,
    ...overrides,
  }
}

describe('providerApi', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  describe('fetchProviders', () => {
    it('maps native channel fields to Provider with channelId and version', async () => {
      mockGet.mockResolvedValue({ data: [apiChannel()] })

      const result = await fetchProviders()

      expect(mockGet).toHaveBeenCalledWith('/api/channels')
      expect(result).toHaveLength(1)
      const p = result[0]!
      expect(p.id).toBe('prov-1')
      expect(p.channelId).toBe('ch_1')
      expect(p.version).toBe(2)
      expect(p.name).toBe('OpenAI')
      expect(p.enabled).toBe(true)
      expect(p.executionMode).toBe('server')
      expect(p.baseUrl).toBe('https://api.openai.com/v1')
      expect(p.hasApiKey).toBe(true)
      expect(p.supportedFormats).toEqual(['openai'])
      expect(p.endpoints).toEqual({})
      expect(p.position).toBe(0)
      expect(p.bindings).toEqual([{ modelId: 'gpt-4', supportedFormats: ['openai'] }])
    })

    it('maps browser location to client execution mode and disabled state', async () => {
      mockGet.mockResolvedValue({
        data: [
          apiChannel({ location: undefined }),
          apiChannel({ location: { kind: 'browser' }, state: 'disabled' }),
        ],
      })

      const result = await fetchProviders()

      expect(result.map((provider) => provider.executionMode)).toEqual(['server', 'client'])
      expect(result.map((provider) => provider.enabled)).toEqual([true, false])
    })

    it('maps machine location and machine_id', async () => {
      mockGet.mockResolvedValue({
        data: [
          apiChannel({ location: { kind: 'machine', machine_id: 'm-1' } }),
          apiChannel({ location: { kind: 'server' } }),
        ],
      })

      const [bound, server] = await fetchProviders()

      expect(bound).toMatchObject({ executionMode: 'machine', machineId: 'm-1' })
      expect(server!.machineId).toBe('')
    })

    it('maps inline images, defaulting to false', async () => {
      mockGet.mockResolvedValue({
        data: [apiChannel({ inline_images: true }), apiChannel({ inline_images: undefined })],
      })

      const result = await fetchProviders()

      expect(result.map((p) => p.inlineImages)).toEqual([true, false])
    })

    it('lists unlinked bindings before linked bindings and preserves overrideApiId', async () => {
      mockGet.mockResolvedValue({
        data: [
          apiChannel({
            unlinked: [{ upstream: 'orphan-1', formats: ['openai'] }],
            bindings: [
              {
                model: 'mdl_c',
                model_key: 'claude-3',
                upstream: 'custom-id',
                formats: ['anthropic', 'openai'],
              },
              {
                model: 'mdl_g',
                model_key: 'gpt-4',
                upstream: 'gpt-4',
                formats: ['openairesponses'],
              },
            ],
          }),
        ],
      })

      const result = await fetchProviders()
      expect(result[0]!.bindings).toEqual([
        { modelId: '', overrideApiId: 'orphan-1', supportedFormats: ['openai'] },
        {
          modelId: 'claude-3',
          overrideApiId: 'custom-id',
          supportedFormats: ['anthropic', 'openai'],
        },
        { modelId: 'gpt-4', supportedFormats: ['openairesponses'] },
      ])
    })

    it('handles null bindings and unlinked arrays gracefully', async () => {
      mockGet.mockResolvedValue({
        data: [apiChannel({ bindings: null, unlinked: null })],
      })

      const result = await fetchProviders()

      expect(result[0]!.bindings).toEqual([])
    })
    it('handles empty provider list', async () => {
      mockGet.mockResolvedValue({ data: [] })

      const result = await fetchProviders()

      expect(result).toEqual([])
    })

    it('handles provider with empty bindings', async () => {
      mockGet.mockResolvedValue({ data: [apiChannel({ bindings: [], unlinked: [] })] })

      const result = await fetchProviders()

      expect(result[0]!.bindings).toEqual([])
    })

    it('maps per-channel routing_policy overrides and omits when empty or absent', async () => {
      mockGet.mockResolvedValue({
        data: [
          apiChannel({
            id: 'ch_1',
            key: 'with-policy',
            routing_policy: {
              sticky_ttl_sec: 1800,
              slow_ttft_sec: 30,
              slow_ttft_auto: true,
              first_frame_timeout_sec: 180,
            },
          }),
          apiChannel({ id: 'ch_2', key: 'empty-policy', routing_policy: {} }),
          apiChannel({ id: 'ch_3', key: 'no-policy' }),
        ],
      })

      const [withPolicy, emptyPolicy, noPolicy] = await fetchProviders()

      expect(withPolicy!.routingPolicy).toEqual({
        stickyTtlSec: 1800,
        slowTtftSec: 30,
        slowTtftAuto: true,
        firstFrameTimeoutSec: 180,
      })
      expect(emptyPolicy).not.toHaveProperty('routingPolicy')
      expect(noPolicy).not.toHaveProperty('routingPolicy')
    })
  })

  describe('createProvider', () => {
    it('translates to POST /api/channels with browser location and key object', async () => {
      const req = {
        id: 'new-prov',
        name: 'Custom',
        enabled: true,
        execution_mode: 'client' as const,
        base_url: 'https://custom.ai/v1',
        api_key: 'sk-123',
        supported_formats: ['openai'],
      }
      mockPost.mockResolvedValue({
        data: apiChannel({
          id: 'ch_new',
          key: 'new-prov',
          name: 'Custom',
          base_url: 'https://custom.ai/v1',
        }),
      })

      const result = await createProvider(req)

      expect(mockPost).toHaveBeenCalledWith('/api/channels', {
        client_key: 'new-prov',
        name: 'Custom',
        base_url: 'https://custom.ai/v1',
        formats: ['openai'],
        location: { kind: 'browser' },
        inline_images: false,
        enabled: true,
        key: { plain: 'sk-123' },
      })
      expect(result.id).toBe('new-prov')
      expect(result.channelId).toBe('ch_new')
    })

    it('sends no_key when api_key is omitted', async () => {
      mockPost.mockResolvedValue({ data: apiChannel({ has_api_key: false }) })

      await createProvider({
        id: 'ollama',
        name: 'Ollama',
        base_url: 'http://localhost:11434',
        supported_formats: ['ollama'],
      })

      expect(mockPost).toHaveBeenCalledWith(
        '/api/channels',
        expect.objectContaining({ client_key: 'ollama', no_key: true })
      )
    })
  })

  describe('updateProvider', () => {
    it('sends PATCH /api/channels/{id} with version', async () => {
      const id = 'ch/special'
      mockPatch.mockResolvedValue({ data: apiChannel({ id, name: 'Renamed', version: 3 }) })

      const result = await updateProvider(id, { version: 2, name: 'Renamed' })

      expect(mockPatch).toHaveBeenCalledWith(`/api/channels/${encodeURIComponent(id)}`, {
        version: 2,
        name: 'Renamed',
      })
      expect(result.name).toBe('Renamed')
      expect(result.version).toBe(3)
    })

    it('maps execution_mode, api_key, clear_key, and formats', async () => {
      mockPatch.mockResolvedValue({ data: apiChannel() })

      await updateProvider('ch_1', {
        version: 4,
        base_url: 'https://new.api.com',
        api_key: 'sk-new',
        execution_mode: 'client',
        supported_formats: ['anthropic'],
      })

      expect(mockPatch).toHaveBeenCalledWith('/api/channels/ch_1', {
        version: 4,
        endpoint: { base_url: 'https://new.api.com' },
        key: { plain: 'sk-new' },
        location: { kind: 'browser' },
        formats: ['anthropic'],
      })

      await updateProvider('ch_1', { version: 5, api_key: '' })
      expect(mockPatch).toHaveBeenLastCalledWith('/api/channels/ch_1', {
        version: 5,
        clear_key: true,
      })

      await updateProvider('ch_1', { version: 6, machine_id: 'm-9' })
      expect(mockPatch).toHaveBeenLastCalledWith('/api/channels/ch_1', {
        version: 6,
        location: { kind: 'machine', machine_id: 'm-9' },
      })
    })

    it('handles enabled-only update', async () => {
      mockPatch.mockResolvedValue({ data: apiChannel({ state: 'disabled' }) })

      const result = await updateProvider('ch_1', { version: 2, enabled: false })

      expect(mockPatch).toHaveBeenCalledWith('/api/channels/ch_1', { version: 2, enabled: false })
      expect(result.enabled).toBe(false)
    })

    it('forwards routing_policy overrides including empty object to clear', async () => {
      mockPatch.mockResolvedValue({ data: apiChannel({ routing_policy: undefined }) })

      await updateProvider('ch_1', { version: 2, routing_policy: {} })

      expect(mockPatch).toHaveBeenCalledWith('/api/channels/ch_1', {
        version: 2,
        routing_policy: {},
      })
    })
  })

  describe('routing policy API', () => {
    it('fetches and maps user default routing policy', async () => {
      mockGet.mockResolvedValue({
        data: {
          sticky_ttl_sec: 900,
          slow_ttft_sec: 30,
          slow_ttft_auto: true,
          first_frame_timeout_sec: 180,
        },
      })

      const policy = await getRoutingPolicy()

      expect(mockGet).toHaveBeenCalledWith('/api/routing-policy')
      expect(policy).toEqual({
        stickyTtlSec: 900,
        slowTtftSec: 30,
        slowTtftAuto: true,
        firstFrameTimeoutSec: 180,
      })
    })

    it('updates routing policy with snake_case partial patch', async () => {
      mockPut.mockResolvedValue({
        data: {
          sticky_ttl_sec: 0,
          slow_ttft_sec: 20,
          slow_ttft_auto: false,
          first_frame_timeout_sec: 120,
        },
      })

      const policy = await updateRoutingPolicy({ stickyTtlSec: 0 })

      expect(mockPut).toHaveBeenCalledWith('/api/routing-policy', {
        sticky_ttl_sec: 0,
      })
      expect(policy.stickyTtlSec).toBe(0)
    })
  })

  describe('deleteProvider', () => {
    it('calls DELETE /api/channels/{id} with version param', async () => {
      mockDelete.mockResolvedValue({})

      await deleteProvider('ch/x', 3)

      expect(mockDelete).toHaveBeenCalledWith(`/api/channels/${encodeURIComponent('ch/x')}`, {
        params: { version: 3 },
      })
    })
  })

  describe('reorderProviders', () => {
    it('posts ids to /api/channels/reorder', async () => {
      mockPost.mockResolvedValue({})

      await reorderProviders(['c', 'a', 'b'])

      expect(mockPost).toHaveBeenCalledWith('/api/channels/reorder', { ids: ['c', 'a', 'b'] })
    })
  })

  describe('fetchOfficialChannels', () => {
    it('gets /api/channels/official and returns its channels', async () => {
      const channel = {
        id: 'managed:official',
        name: '官方渠道',
        label: '官方',
        models: ['deepseek-v4.1-flash'],
        balance: 8.42,
        position: null,
      }
      mockGet.mockResolvedValue({ data: { channels: [channel] } })

      const result = await fetchOfficialChannels()

      expect(mockGet).toHaveBeenCalledWith('/api/channels/official')
      expect(result).toEqual([channel])
    })

    it('maps model_details pricing and rolling health fields when present', async () => {
      mockGet.mockResolvedValue({
        data: {
          channels: [
            {
              id: 'managed:official',
              name: '官方渠道',
              label: '官方',
              currency: 'CNY',
              models: ['model-a', 'model-b'],
              model_details: [
                {
                  id: 'model-a',
                  price: { input: 2.5, cached: 0.25, cache_write: 3.125, output: 10 },
                  health: {
                    status: 'healthy',
                    total: 12,
                    succeeded: 11,
                    failed: 1,
                    median_ttft_ms: 420,
                    buckets: [
                      { status: 'idle' },
                      { status: 'healthy', total: 10, succeeded: 10, failed: 0 },
                      { status: 'degraded', total: 2, succeeded: 1, failed: 1 },
                    ],
                  },
                },
                {
                  id: 'model-b',
                  price: { input: 1, cached: 0.1, output: 4 },
                  health: { status: 'idle', total: 0, succeeded: 0, failed: 0 },
                },
              ],
              balance: 8.42,
              position: 1,
            },
          ],
        },
      })

      const result = await fetchOfficialChannels()

      expect(result).toEqual([
        {
          id: 'managed:official',
          name: '官方渠道',
          label: '官方',
          currency: 'CNY',
          models: ['model-a', 'model-b'],
          modelDetails: [
            {
              id: 'model-a',
              price: { input: 2.5, cached: 0.25, cacheWrite: 3.125, output: 10 },
              health: {
                status: 'healthy',
                total: 12,
                succeeded: 11,
                failed: 1,
                medianTtftMs: 420,
                buckets: [
                  { status: 'idle', total: 0, succeeded: 0, failed: 0 },
                  { status: 'healthy', total: 10, succeeded: 10, failed: 0 },
                  { status: 'degraded', total: 2, succeeded: 1, failed: 1 },
                ],
              },
            },
            {
              id: 'model-b',
              price: { input: 1, cached: 0.1, output: 4 },
              health: { status: 'idle', total: 0, succeeded: 0, failed: 0 },
            },
          ],
          balance: 8.42,
          position: 1,
        },
      ])
    })

    it('defaults missing optional model_details fields cleanly', async () => {
      mockGet.mockResolvedValue({
        data: {
          channels: [
            {
              id: 'managed:official',
              name: '官方渠道',
              label: '',
              models: ['model-c'],
              model_details: [{ id: 'model-c' }],
              balance: null,
              position: null,
            },
          ],
        },
      })

      const result = await fetchOfficialChannels()

      expect(result[0]!.modelDetails).toEqual([
        {
          id: 'model-c',
          price: { input: 0, cached: 0, output: 0 },
          health: { status: 'idle', total: 0, succeeded: 0, failed: 0 },
        },
      ])
    })

    it('maps tiered and search pricing fields', async () => {
      mockGet.mockResolvedValue({
        data: {
          channels: [
            {
              id: 'managed:global',
              name: 'Global',
              label: '官方',
              currency: 'USD',
              models: ['model-rich'],
              model_details: [
                {
                  id: 'model-rich',
                  price: {
                    input: 1.1,
                    cached: 0.055,
                    cache_write: 1.375,
                    output: 5.5,
                    search: 0.0055,
                    tiers: [
                      {
                        above_tokens: 272000,
                        input: 2.2,
                        cached: 0.11,
                        cache_write: 2.75,
                        output: 8.25,
                      },
                    ],
                  },
                  health: { status: 'healthy', total: 4, succeeded: 4, failed: 0 },
                },
              ],
              balance: 10,
              position: 0,
            },
          ],
        },
      })

      const [ch] = await fetchOfficialChannels()
      expect(ch!.modelDetails![0]!.price).toEqual({
        input: 1.1,
        cached: 0.055,
        cacheWrite: 1.375,
        output: 5.5,
        search: 0.0055,
        tiers: [
          {
            aboveTokens: 272000,
            input: 2.2,
            cached: 0.11,
            cacheWrite: 2.75,
            output: 8.25,
          },
        ],
      })
    })
  })

  describe('resetProviders', () => {
    it('posts to /api/channels/reset and maps channels', async () => {
      mockPost.mockResolvedValue({
        data: [apiChannel({ id: 'ch_1', key: 'd1' }), apiChannel({ id: 'ch_2', key: 'd2' })],
      })

      const result = await resetProviders()

      expect(mockPost).toHaveBeenCalledWith('/api/channels/reset')
      expect(result.map((p) => p.id)).toEqual(['d1', 'd2'])
    })
  })

  describe('fetchRequestFormats', () => {
    it('returns the formats array from /api/request-formats', async () => {
      mockGet.mockResolvedValue({ data: { formats: ['openai', 'openairesponses', 'anthropic'] } })

      const result = await fetchRequestFormats()

      expect(mockGet).toHaveBeenCalledWith('/api/request-formats')
      expect(result).toEqual(['openai', 'openairesponses', 'anthropic'])
    })
  })

  // --- Binding CRUD (linked via /api/catalog, unlinked via /api/channels) ---

  describe('addBinding', () => {
    it('binds a linked model via POST /api/catalog/{id}/bind', async () => {
      mockPost.mockResolvedValue({ data: { version: 4 } })

      const res = await addBinding(
        'prov-1',
        { model_id: 'gpt-4', override_api_id: 'custom', supported_formats: ['openai'] },
        { channelId: 'ch_1', catalogId: 'mdl_1', modelVersion: 3 }
      )

      expect(mockPost).toHaveBeenCalledWith('/api/catalog/mdl_1/bind', {
        version: 3,
        channel: 'ch_1',
        upstream: 'custom',
        formats: ['openai'],
      })
      expect(res).toEqual({ version: 4 })
    })

    it('adds an unlinked binding via POST /api/channels/{id}/unlinked when model_id is empty', async () => {
      mockPost.mockResolvedValue({ data: { version: 5 } })

      const res = await addBinding(
        'prov-1',
        { model_id: '', override_api_id: 'acme-1', supported_formats: ['openai'] },
        { channelId: 'ch_1', channelVersion: 4 }
      )

      expect(mockPost).toHaveBeenCalledWith('/api/channels/ch_1/unlinked', {
        version: 4,
        upstream: 'acme-1',
        formats: ['openai'],
      })
      expect(res).toEqual({ version: 5 })
    })
  })

  it('sends literal IDs in the body and applies both committed versions', async () => {
    const edit = {
      from: { model: 'mdl_1', upstream: 'old', version: 4 },
      to: { model: '', upstream: 'vendor/new', version: 7 },
      formats: ['openai'],
    }
    mockPut.mockResolvedValueOnce({ data: { from_version: 5, to_version: 8 } })
    expect(await replaceBinding('ch/1', edit)).toEqual({ from_version: 5, to_version: 8 })
    expect(mockPut).toHaveBeenCalledWith('/api/channels/ch%2F1/binding', edit)
    mockPost.mockResolvedValueOnce({ data: { match: '' } })
    expect(await matchUpstream('vendor/new')).toBe('')
    expect(mockPost).toHaveBeenCalledWith('/api/models/match', { upstream: 'vendor/new' })
  })

  describe('updateBinding', () => {
    it('updates a linked binding via PUT /api/catalog/{id}/bindings', async () => {
      mockPut.mockResolvedValue({ data: { version: 6 } })

      const res = await updateBinding(
        'prov-1',
        'gpt-4',
        'new-id',
        { supported_formats: ['anthropic'] },
        { channelId: 'ch_1', catalogId: 'mdl_1', modelVersion: 5 }
      )

      expect(mockPut).toHaveBeenCalledWith('/api/catalog/mdl_1/bindings', {
        version: 5,
        channel: 'ch_1',
        upstream: 'new-id',
        formats: ['anthropic'],
      })
      expect(res).toEqual({ version: 6 })
    })

    it('updates an unlinked binding via PUT /api/channels/{id}/unlinked', async () => {
      mockPut.mockResolvedValue({ data: { version: 7 } })

      const res = await updateBinding(
        'prov-1',
        '',
        'acme-1',
        { supported_formats: ['openai'] },
        { channelId: 'ch_1', channelVersion: 6 }
      )

      expect(mockPut).toHaveBeenCalledWith('/api/channels/ch_1/unlinked', {
        version: 6,
        upstream: 'acme-1',
        formats: ['openai'],
      })
      expect(res).toEqual({ version: 7 })
    })
  })

  describe('deleteBinding', () => {
    it('unbinds a linked model via POST /api/catalog/{id}/unbind', async () => {
      mockPost.mockResolvedValue({ data: { version: 8 } })

      const res = await deleteBinding('prov-1', 'gpt-4', undefined, {
        channelId: 'ch_1',
        catalogId: 'mdl_1',
        modelVersion: 7,
      })

      expect(mockPost).toHaveBeenCalledWith('/api/catalog/mdl_1/unbind', {
        version: 7,
        channel: 'ch_1',
        upstream: 'gpt-4',
      })
      expect(res).toEqual({ version: 8 })
    })

    it('removes an unlinked binding via DELETE /api/channels/{id}/unlinked', async () => {
      mockDelete.mockResolvedValue({ data: { version: 9 } })

      const res = await deleteBinding('prov-1', '', 'acme-1', {
        channelId: 'ch_1',
        channelVersion: 8,
      })

      expect(mockDelete).toHaveBeenCalledWith('/api/channels/ch_1/unlinked', {
        params: { version: 8, upstream: 'acme-1' },
      })
      expect(res).toEqual({ version: 9 })
    })
  })
})
