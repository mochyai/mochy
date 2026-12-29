import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiClientError } from '@/shared/api/errors'

// Mock chatApiClient before importing the module under test
const mockGet = vi.fn()
const mockPost = vi.fn()
const mockPatch = vi.fn()
const mockDelete = vi.fn()

vi.mock('@/shared/api/base', () => ({
  chatApiClient: {
    get: (...args: unknown[]) => mockGet(...args),
    post: (...args: unknown[]) => mockPost(...args),
    patch: (...args: unknown[]) => mockPatch(...args),
    delete: (...args: unknown[]) => mockDelete(...args),
  },
}))

import {
  fetchModels,
  createModel,
  updateModel,
  deleteModel,
  reorderModels,
  resetModels,
  fetchModelRoute,
  fetchModelPresets,
} from './modelApi'

// Factory for a raw native model API response
function apiModel(overrides: Record<string, unknown> = {}) {
  return {
    id: 'mdl_1',
    key: 'gpt-4',
    scope: 'owner',
    name: 'GPT-4',
    description: 'Large model',
    priority: {
      enabled: false,
      order: [
        { channel: 'ch_1', key: 'openai', upstream: 'gpt-4' },
        { channel: 'ch_2', key: 'azure', upstream: 'gpt-4' },
      ],
    },
    thinking_levels: null,
    official_thinking_levels: ['off', 'low', 'high'],
    position: 0,
    version: 3,
    available: true,
    official_only: false,
    ...overrides,
  }
}

describe('modelApi', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  describe('fetchModels', () => {
    it('maps native model fields to CatalogModel, keeping available official_only models and filtering unavailable ones', async () => {
      mockGet.mockResolvedValue({
        data: [
          apiModel(),
          apiModel({
            id: 'mdl_off_unavail',
            key: 'official-unavail',
            official_only: true,
            available: false,
          }),
          apiModel({ id: 'mdl_off', key: 'official-only', official_only: true, available: true }),
        ],
      })

      const result = await fetchModels()

      expect(mockGet).toHaveBeenCalledWith('/api/models')
      expect(result).toHaveLength(2)
      const m = result[0]!
      expect(m.id).toBe('gpt-4')
      expect(m.catalogId).toBe('mdl_1')
      expect(m.version).toBe(3)
      expect(m.name).toBe('GPT-4')
      expect(m.description).toBe('Large model')
      expect(m.officialOnly).toBeUndefined()
      expect(m.providerPriority).toEqual([
        { providerId: 'openai', apiModelId: 'gpt-4' },
        { providerId: 'azure', apiModelId: 'gpt-4' },
      ])
      expect(m.officialThinkingLevels).toEqual(['off', 'low', 'high'])
      expect(m.position).toBe(0)
      expect(result[1]!.id).toBe('official-only')
      expect(result[1]!.officialOnly).toBe(true)
    })

    it('reads the context window, and treats 0 or a missing one as unknown', async () => {
      mockGet.mockResolvedValue({
        data: [
          apiModel({ key: 'a', context_window: 128000 }),
          apiModel({ key: 'b', context_window: 0 }),
          apiModel({ key: 'c' }),
        ],
      })

      const result = await fetchModels()

      expect(result.map((m) => m.contextWindow)).toEqual([128000, undefined, undefined])
    })

    it('maps compaction modes, thresholds, reference model, and instructions fields', async () => {
      mockGet.mockResolvedValue({
        data: [
          apiModel({
            key: 'relay-model',
            compaction_mode: 'sweet',
            sweet_compaction_threshold: 272000,
            full_compaction_threshold: 890000,
            effective_compaction_threshold: 272000,
            reference_model: 'gpt-6.3-astra',
            instructions: 'Keep going until done.',
            official_instructions_template: 'Default template.',
          }),
        ],
      })

      const [m] = await fetchModels()

      expect(m).toMatchObject({
        id: 'relay-model',
        compactionMode: 'sweet',
        sweetCompactionThreshold: 272000,
        fullCompactionThreshold: 890000,
        effectiveCompactionThreshold: 272000,
        referenceModel: 'gpt-6.3-astra',
        instructions: 'Keep going until done.',
        officialInstructionsTemplate: 'Default template.',
      })
    })

    it('handles empty response array', async () => {
      mockGet.mockResolvedValue({ data: [] })

      const result = await fetchModels()

      expect(result).toEqual([])
    })

    it('maps multiple models with optional priority', async () => {
      mockGet.mockResolvedValue({
        data: [apiModel({ key: 'a', priority: { enabled: false } }), apiModel({ key: 'b' })],
      })

      const result = await fetchModels()

      expect(result).toHaveLength(2)
      expect(result[0]!.providerPriority).toBeUndefined()
      expect(result[1]!.id).toBe('b')
    })
  })

  describe('createModel', () => {
    it('sends the native catalog create payload and maps the response', async () => {
      const req = {
        id: 'new-model',
        name: 'New',
        description: 'Desc',
        provider_priority_enabled: true,
        provider_priority: [{ provider_id: 'p1', api_model_id: 'mid' }],
      }
      mockPost.mockResolvedValue({
        data: apiModel({ id: 'mdl_new', key: 'new-model', name: 'New', version: 1 }),
      })

      const result = await createModel(req)

      expect(mockPost).toHaveBeenCalledWith('/api/catalog', {
        key: 'new-model',
        name: 'New',
        description: 'Desc',
        priority: {
          enabled: true,
          order: [{ channel: 'p1', upstream: 'mid' }],
        },
      })
      expect(result.id).toBe('new-model')
      expect(result.catalogId).toBe('mdl_new')
      expect(result.version).toBe(1)
    })

    it('works without optional fields', async () => {
      const req = { id: 'minimal', name: 'Minimal' }
      mockPost.mockResolvedValue({
        data: apiModel({
          id: 'mdl_min',
          key: 'minimal',
          name: 'Minimal',
          priority: { enabled: false },
        }),
      })

      const result = await createModel(req)

      expect(mockPost).toHaveBeenCalledWith('/api/catalog', { key: 'minimal', name: 'Minimal' })
      expect(result.providerPriority).toBeUndefined()
    })
  })

  describe('updateModel', () => {
    it('sends context window, 0 to clear it, and omits when unchanged', async () => {
      mockPatch.mockResolvedValue({ data: apiModel() })

      await updateModel('mdl_1', { version: 2, context_window: 200000 })
      await updateModel('mdl_1', { version: 3, context_window: 0 })
      await updateModel('mdl_1', { version: 4, name: 'Only name' })

      expect(mockPatch.mock.calls.map(([, body]) => body.context_window)).toEqual([
        200000,
        0,
        undefined,
      ])
      expect(mockPatch.mock.calls.map(([, body]) => body.version)).toEqual([2, 3, 4])
    })

    it('encodes the catalog ID in the URL and maps priority', async () => {
      const rawId = 'mdl/special'
      mockPatch.mockResolvedValue({ data: apiModel({ id: rawId, name: 'Updated', version: 4 }) })

      const priority = [
        { providerId: 'azure', apiModelId: 'gpt-4' },
        { providerId: 'openai', apiModelId: 'gpt-4' },
      ]
      const result = await updateModel(rawId, {
        version: 3,
        name: 'Updated',
        provider_priority_enabled: true,
        provider_priority: priority,
      })

      expect(mockPatch).toHaveBeenCalledWith(`/api/catalog/${encodeURIComponent(rawId)}`, {
        version: 3,
        name: 'Updated',
        priority: {
          enabled: true,
          order: [
            { channel: 'azure', upstream: 'gpt-4' },
            { channel: 'openai', upstream: 'gpt-4' },
          ],
        },
      })
      expect(result.name).toBe('Updated')
      expect(result.version).toBe(4)
    })

    it('forwards compaction_mode, reference_model, and instructions on create and update', async () => {
      mockPost.mockResolvedValue({ data: apiModel({ id: 'mdl_c', key: 'custom-m' }) })
      await createModel({
        id: 'custom-m',
        name: 'Custom M',
        compaction_mode: 'full',
        compaction_threshold: 0,
        reference_model: 'gpt-6.3-astra',
        instructions: 'Verify before finishing.',
      })
      expect(mockPost).toHaveBeenCalledWith('/api/catalog', {
        key: 'custom-m',
        name: 'Custom M',
        compaction_mode: 'full',
        compaction_threshold: 0,
        reference_model: 'gpt-6.3-astra',
        instructions: 'Verify before finishing.',
      })

      mockPatch.mockResolvedValue({ data: apiModel({ id: 'mdl_c', version: 2 }) })
      await updateModel('mdl_c', {
        version: 1,
        compaction_mode: 'custom',
        compaction_threshold: 320000,
        reference_model: '',
        instructions: '',
      })
      expect(mockPatch).toHaveBeenCalledWith('/api/catalog/mdl_c', {
        version: 1,
        compaction_mode: 'custom',
        compaction_threshold: 320000,
        reference_model: '',
        instructions: '',
      })
    })

    it('preserves tri-state thinking_levels (null vs array vs absent)', async () => {
      mockPatch.mockResolvedValue({ data: apiModel() })

      await updateModel('mdl_1', { version: 1, thinking_levels: null })
      expect(mockPatch.mock.lastCall![1]).toHaveProperty('thinking_levels', null)

      await updateModel('mdl_1', { version: 2, thinking_levels: ['off', 'high'] })
      expect(mockPatch.mock.lastCall![1]).toHaveProperty('thinking_levels', ['off', 'high'])

      await updateModel('mdl_1', { version: 3, name: 'Keep' })
      expect(mockPatch.mock.lastCall![1]).not.toHaveProperty('thinking_levels')
    })
  })

  describe('deleteModel', () => {
    it('calls DELETE /api/catalog/{id} with version query param', async () => {
      mockDelete.mockResolvedValue({})

      await deleteModel('model/special', 5)

      expect(mockDelete).toHaveBeenCalledWith(
        `/api/catalog/${encodeURIComponent('model/special')}`,
        { params: { version: 5 } }
      )
    })

    it('defaults version to 1 and returns void', async () => {
      mockDelete.mockResolvedValue({})

      const result = await deleteModel('mdl_1')

      expect(mockDelete).toHaveBeenCalledWith('/api/catalog/mdl_1', { params: { version: 1 } })
      expect(result).toBeUndefined()
    })
  })

  describe('reorderModels', () => {
    it('sends ids array to /api/catalog/reorder', async () => {
      mockPost.mockResolvedValue({})

      await reorderModels(['c', 'a', 'b'])

      expect(mockPost).toHaveBeenCalledWith('/api/catalog/reorder', { ids: ['c', 'a', 'b'] })
    })
  })

  describe('resetModels', () => {
    it('calls /api/catalog/reset and retains available official_only models', async () => {
      mockPost.mockResolvedValue({
        data: [
          apiModel({ id: 'mdl_1', key: 'default-1', position: 0 }),
          apiModel({
            id: 'mdl_off_unavail',
            key: 'off-unavail',
            official_only: true,
            available: false,
            position: 1,
          }),
          apiModel({
            id: 'mdl_off',
            key: 'off',
            official_only: true,
            available: true,
            position: 2,
          }),
          apiModel({ id: 'mdl_2', key: 'default-2', position: 3 }),
        ],
      })

      const result = await resetModels()

      expect(mockPost).toHaveBeenCalledWith('/api/catalog/reset')
      expect(result).toHaveLength(3)
      expect(result[0]!.id).toBe('default-1')
      expect(result[1]!.id).toBe('off')
      expect(result[1]!.officialOnly).toBe(true)
      expect(result[2]!.id).toBe('default-2')
      expect(result[2]!.position).toBe(3)
    })
  })

  describe('fetchModelRoute', () => {
    it('calls /api/models/{id}/route-preview, maps browser->client, and filters skipped reasons', async () => {
      mockGet.mockResolvedValue({
        data: {
          hops: [
            {
              channel: 'ch_1',
              key: 'p-disabled',
              name: 'Disabled',
              location: { kind: 'server' },
              available: false,
              reason: 'disabled',
            },
            {
              channel: 'ch_2',
              key: 'p-mac',
              name: 'My Mac',
              location: { kind: 'machine', machine_id: 'm1' },
              available: false,
              reason: 'machine_unavailable',
            },
            {
              channel: 'ch_3',
              key: 'p-tab',
              name: 'Browser Tab',
              location: { kind: 'browser' },
              available: true,
            },
          ],
        },
      })

      const hops = await fetchModelRoute('gpt-4')

      expect(mockGet).toHaveBeenCalledWith('/api/models/gpt-4/route-preview')
      expect(hops).toEqual([
        {
          providerId: 'p-mac',
          providerName: 'My Mac',
          executionMode: 'machine',
          available: false,
          reason: 'machine_unavailable',
        },
        {
          providerId: 'p-tab',
          providerName: 'Browser Tab',
          executionMode: 'client',
          available: true,
          reason: undefined,
        },
      ])
    })

    it('returns empty hops on 409 no_candidate or 404 not_found, rethrows network/500 errors', async () => {
      mockGet.mockRejectedValueOnce(
        new ApiClientError({ kind: 'http', status: 409, message: 'no_candidate' })
      )
      expect(await fetchModelRoute('gpt-4')).toEqual([])

      mockGet.mockRejectedValueOnce(
        new ApiClientError({ kind: 'http', status: 404, message: 'not_found' })
      )
      expect(await fetchModelRoute('missing')).toEqual([])

      mockGet.mockRejectedValueOnce(
        new ApiClientError({ kind: 'http', status: 500, message: 'boom' })
      )
      await expect(fetchModelRoute('gpt-4')).rejects.toThrow('boom')
    })

    it('omits branch when not provided and maps hops without sticky', async () => {
      mockGet.mockResolvedValue({
        data: {
          hops: [
            {
              channel: 'ch_1',
              key: 'p1',
              name: 'Primary',
              location: { kind: 'server' },
              available: true,
            },
          ],
        },
      })

      const hops = await fetchModelRoute('claude')

      expect(mockGet).toHaveBeenCalledWith('/api/models/claude/route-preview')
      expect(hops).toEqual([
        {
          providerId: 'p1',
          providerName: 'Primary',
          executionMode: 'server',
          available: true,
          reason: undefined,
        },
      ])
      expect(hops[0]).not.toHaveProperty('sticky')
      expect(hops[0]).not.toHaveProperty('stickyExpiresInMs')
    })

    it('sends branch query param and maps sticky flag and positive sticky_expires_in_ms', async () => {
      mockGet.mockResolvedValue({
        data: {
          hops: [
            {
              channel: 'ch_2',
              key: 'p2',
              name: 'Fallback',
              location: { kind: 'server' },
              available: true,
              sticky: true,
              sticky_expires_in_ms: 45_000,
            },
            {
              channel: 'ch_1',
              key: 'p1',
              name: 'Primary',
              location: { kind: 'server' },
              available: true,
              sticky_expires_in_ms: 0,
            },
          ],
        },
      })

      const hops = await fetchModelRoute('claude', 'sess-42')

      expect(mockGet).toHaveBeenCalledWith('/api/models/claude/route-preview', {
        params: { branch: 'sess-42' },
      })
      expect(hops[0]).toMatchObject({ providerId: 'p2', sticky: true, stickyExpiresInMs: 45_000 })
      expect(hops[1]).not.toHaveProperty('stickyExpiresInMs')
    })
  })

  describe('fetchModelPresets', () => {
    it('reads /api/models/presets including sweet_spot and official_instructions_template', async () => {
      mockGet.mockResolvedValue({
        data: [
          {
            id: 'claude-sonnet',
            name: 'Claude Sonnet',
            description: 'Fast',
            context_window: 200000,
            sweet_spot: 160000,
            official_instructions_template: 'Use tools directly.',
            official_instructions_template_default: true,
            official_thinking_levels: ['off', 'high'],
          },
        ],
      })
      const presets = await fetchModelPresets()
      expect(mockGet).toHaveBeenCalledWith('/api/models/presets')
      expect(presets).toEqual([
        {
          id: 'claude-sonnet',
          name: 'Claude Sonnet',
          description: 'Fast',
          contextWindow: 200000,
          sweetSpot: 160000,
          officialInstructionsTemplate: 'Use tools directly.',
          officialInstructionsTemplateDefault: true,
          officialThinkingLevels: ['off', 'high'],
        },
      ])
    })
  })
})
