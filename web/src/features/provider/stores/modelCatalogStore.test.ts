import { nextTick } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { createPinia, setActivePinia } from 'pinia'
import { MODEL_CATALOG_CACHE_VERSION as V, useModelCatalogStore } from './modelCatalogStore'
import { readJsonCache, writeJsonCache } from '@/shared/lib/storage/jsonCache'

const sampleModel = (id: string) => ({
  id,
  name: id.toUpperCase(),
  description: '',
  providerPriorityEnabled: false,
  thinkingLevels: null,
  officialThinkingLevels: null,
  position: 0,
  createdAt: '2025-01-01T00:00:00Z',
  updatedAt: '2025-01-01T00:00:00Z',
})

// vi.hoisted so the mock fn exists when the (hoisted) vi.mock factory runs.
const { fetchModelsMock, fetchPresetsMock, reorderModelsMock } = vi.hoisted(() => ({
  fetchModelsMock: vi.fn(async (): Promise<ReturnType<typeof sampleModel>[]> => []),
  fetchPresetsMock: vi.fn(async (): Promise<unknown[]> => []),
  reorderModelsMock: vi.fn(async () => undefined),
}))

// Mock the model API so tests don't hit a real backend
vi.mock('@/features/provider/api/modelApi', () => ({
  fetchModels: fetchModelsMock,
  createModel: vi.fn(async (req: { id: string; name: string; description?: string }) => ({
    id: req.id,
    name: req.name,
    description: req.description ?? '',
    providerPriorityEnabled: false,
    position: 0,
    createdAt: '2025-01-01T00:00:00Z',
    updatedAt: '2025-01-01T00:00:00Z',
  })),
  updateModel: vi.fn(
    async (
      _id: string,
      req: {
        name?: string
        description?: string
        provider_priority_enabled?: boolean
        provider_priority?: string[]
      }
    ) => ({
      id: _id,
      name: req.name ?? '',
      description: req.description ?? '',
      providerPriorityEnabled: req.provider_priority_enabled ?? false,
      providerPriority: req.provider_priority,
      position: 0,
      createdAt: '2025-01-01T00:00:00Z',
      updatedAt: '2025-01-01T00:00:00Z',
    })
  ),
  deleteModel: vi.fn(async () => undefined),
  reorderModels: reorderModelsMock,
  resetModels: vi.fn(async () => []),
  fetchModelPresets: fetchPresetsMock,
}))

// Deleting a model reads the channels again.
vi.mock('@/features/provider/api/providerApi', () => ({
  fetchProviders: vi.fn(async () => []),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(async () => undefined),
  reorderProviders: vi.fn(async () => undefined),
  resetProviders: vi.fn(async () => []),
  addBinding: vi.fn(async () => undefined),
  updateBinding: vi.fn(async () => undefined),
  deleteBinding: vi.fn(async () => undefined),
  fetchRequestFormats: vi.fn(async () => []),
  fetchOfficialChannels: vi.fn(async () => []),
}))

describe('useModelCatalogStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    fetchModelsMock.mockReset()
    fetchModelsMock.mockResolvedValue([])
    fetchPresetsMock.mockReset()
    fetchPresetsMock.mockResolvedValue([])
  })

  describe('stale-while-revalidate cache', () => {
    it('seeds models synchronously from cache before any fetch', () => {
      writeJsonCache('modelCatalog', [sampleModel('cached')], V)
      const store = useModelCatalogStore()
      // Available immediately on construction — no await, no empty flash.
      expect(store.models.map((m) => m.id)).toEqual(['cached'])
    })

    it('replaces cached data with the fresh API result on load', async () => {
      writeJsonCache('modelCatalog', [sampleModel('stale')], V)
      fetchModelsMock.mockResolvedValue([sampleModel('fresh')])

      const store = useModelCatalogStore()
      expect(store.models.map((m) => m.id)).toEqual(['stale'])

      await store.loadFromApi()
      expect(store.models.map((m) => m.id)).toEqual(['fresh'])
    })

    it('keeps stale cache visible when the API load fails', async () => {
      writeJsonCache('modelCatalog', [sampleModel('stale')], V)
      fetchModelsMock.mockRejectedValue(new Error('network down'))

      const store = useModelCatalogStore()
      await store.loadFromApi()

      // Revalidation failed — last-known data must remain rather than blanking out.
      expect(store.models.map((m) => m.id)).toEqual(['stale'])
    })

    it('writes mutations back to the cache (debounced deep watch)', async () => {
      vi.useFakeTimers()
      try {
        const store = useModelCatalogStore()
        await store.addModel('persisted', { name: 'Persisted', description: '' })
        await nextTick()

        // Advance past the 300ms debounce, then read through the cache helper so the
        // {v,data} envelope is unwrapped for us.
        vi.advanceTimersByTime(350)
        const cached = readJsonCache<{ id: string }[]>('modelCatalog', V)
        expect(cached).not.toBeNull()
        expect(cached!.map((m) => m.id)).toContain('persisted')
      } finally {
        vi.useRealTimers()
      }
    })
  })

  describe('addModel', () => {
    it('adds a model to the catalog', async () => {
      const store = useModelCatalogStore()
      const created = await store.addModel('new-model', {
        name: 'New Model',
        description: 'A new model',
      })

      expect(created.id).toBe('new-model')
      expect(store.models.length).toBe(1)
      const added = store.models.find((m) => m.id === 'new-model')
      expect(added?.name).toBe('New Model')
    })

    it('sends the context window it was given', async () => {
      const { createModel } = await import('@/features/provider/api/modelApi')
      const store = useModelCatalogStore()
      await store.addModel('windowed', { name: 'Windowed', description: '', contextWindow: 128000 })

      expect(createModel).toHaveBeenLastCalledWith(
        expect.objectContaining({ id: 'windowed', context_window: 128000 })
      )
    })

    it('rejects duplicate ids, saying so', async () => {
      const store = useModelCatalogStore()
      await store.addModel('dup-model', { name: 'Dup', description: 'First' })
      await expect(
        store.addModel('dup-model', { name: 'Dup2', description: 'Second' })
      ).rejects.toThrow('该模型 ID 已存在')
      expect(store.models).toHaveLength(1)
    })

    it('sends a thinking ladder of its own, and none to follow the official one', async () => {
      const { createModel } = await import('@/features/provider/api/modelApi')
      const store = useModelCatalogStore()
      await store.addModel('own', { name: 'O', description: '', thinkingLevels: ['off', 'high'] })
      expect(createModel).toHaveBeenLastCalledWith(
        expect.objectContaining({ id: 'own', thinking_levels: ['off', 'high'] })
      )
      await store.addModel('official', { name: 'F', description: '', thinkingLevels: null })
      expect(vi.mocked(createModel).mock.lastCall![0].thinking_levels).toBeUndefined()
    })

    it('passes a failed create on to the caller', async () => {
      const { createModel } = await import('@/features/provider/api/modelApi')
      vi.mocked(createModel).mockRejectedValueOnce(new Error('offline'))
      const store = useModelCatalogStore()
      await expect(store.addModel('x', { name: 'X', description: '' })).rejects.toThrow('offline')
      expect(store.models).toHaveLength(0)
    })
  })

  describe('updateModel', () => {
    it('updates name and description', async () => {
      const store = useModelCatalogStore()
      await store.addModel('upd-model', { name: 'Old Name', description: 'Old Desc' })

      await store.updateModel('upd-model', { name: 'New Name', description: 'New Desc' })

      const model = store.getModelById('upd-model')
      expect(model?.name).toBe('New Name')
    })

    it('sends a changed context window', async () => {
      const { updateModel } = await import('@/features/provider/api/modelApi')
      const store = useModelCatalogStore()
      await store.addModel('win-model', { name: 'Win', description: '' })

      await store.updateModel('win-model', { contextWindow: 0 })

      expect(updateModel).toHaveBeenLastCalledWith(
        'win-model',
        expect.objectContaining({ context_window: 0 })
      )
    })

    it('sends null to go back to the official ladder, and leaves it out to keep it', async () => {
      const { updateModel } = await import('@/features/provider/api/modelApi')
      const store = useModelCatalogStore()
      await store.addModel('lad', { name: 'L', description: '' })
      await store.updateModel('lad', { thinkingLevels: null })
      expect(vi.mocked(updateModel).mock.lastCall![1]).toHaveProperty('thinking_levels', null)
      await store.updateModel('lad', { name: 'L2' })
      expect(vi.mocked(updateModel).mock.lastCall![1].thinking_levels).toBeUndefined()
    })

    it('rejects a model that is not in the list', async () => {
      const store = useModelCatalogStore()
      await expect(store.updateModel('ghost', { name: 'X' })).rejects.toThrow()
    })

    it('uses catalogId and version for update, delete, and chained setChannelOrder writes', async () => {
      const { updateModel, deleteModel } = await import('@/features/provider/api/modelApi')
      const store = useModelCatalogStore()
      store.models = [{ ...sampleModel('gpt-4'), catalogId: 'mdl_42', version: 2 }]

      vi.mocked(updateModel)
        .mockResolvedValueOnce({ ...sampleModel('gpt-4'), catalogId: 'mdl_42', version: 3 })
        .mockResolvedValueOnce({ ...sampleModel('gpt-4'), catalogId: 'mdl_42', version: 4 })

      const first = store.setChannelOrder('gpt-4', [{ providerId: 'p1', apiModelId: 'gpt-4' }])
      const second = store.setChannelOrder('gpt-4', [{ providerId: 'p2', apiModelId: 'gpt-4' }])
      await Promise.all([first, second])

      const calls = vi.mocked(updateModel).mock.calls.slice(-2)
      expect(calls[0]![0]).toBe('mdl_42')
      expect(calls[0]![1]).toMatchObject({ version: 2 })
      expect(calls[1]![0]).toBe('mdl_42')
      expect(calls[1]![1]).toMatchObject({ version: 3 })
      // Local optimistic order from the second drag stays, while version advanced to 4.
      expect(store.getModelById('gpt-4')?.providerPriority).toEqual([
        { providerId: 'p2', apiModelId: 'gpt-4' },
      ])
      expect(store.getModelById('gpt-4')?.version).toBe(4)

      await store.removeModel('gpt-4')
      expect(deleteModel).toHaveBeenLastCalledWith('mdl_42', 4)
    })
  })

  describe('removeModel', () => {
    it('removes an existing model', async () => {
      const store = useModelCatalogStore()
      await store.addModel('rm-model', { name: 'M', description: 'D' })
      const count = store.models.length

      await store.removeModel('rm-model')

      expect(store.models.length).toBe(count - 1)
    })

    it('keeps the model when the delete fails', async () => {
      const { deleteModel } = await import('@/features/provider/api/modelApi')
      vi.mocked(deleteModel).mockRejectedValueOnce(new Error('500'))
      const store = useModelCatalogStore()
      await store.addModel('keep', { name: 'K', description: '' })
      await expect(store.removeModel('keep')).rejects.toThrow('500')
      expect(store.getModelById('keep')).toBeDefined()
    })
  })

  describe('built-in models', () => {
    const preset = {
      id: 'claude-haiku-5-5',
      name: 'Claude Haiku 5.5',
      description: 'fast',
      contextWindow: 1_000_000,
      officialThinkingLevels: ['off', 'low', 'high'],
    }

    it('reads them once; a model linked to one joins the list with its fields', async () => {
      const { createModel } = await import('@/features/provider/api/modelApi')
      fetchPresetsMock.mockResolvedValue([preset])
      const store = useModelCatalogStore()
      await Promise.all([store.loadPresets(), store.loadPresets()])
      expect(fetchPresetsMock).toHaveBeenCalledOnce()
      expect(store.modelName('claude-haiku-5-5')).toBe('Claude Haiku 5.5')

      await store.adoptModel('claude-haiku-5-5')
      expect(createModel).toHaveBeenLastCalledWith({
        id: 'claude-haiku-5-5',
        name: 'Claude Haiku 5.5',
        description: 'fast',
        context_window: 1_000_000,
        thinking_levels: undefined,
      })
      expect(store.getModelById('claude-haiku-5-5')?.name).toBe('Claude Haiku 5.5')
    })

    it('a model the site does not know joins named by its ID', async () => {
      const { createModel } = await import('@/features/provider/api/modelApi')
      fetchPresetsMock.mockResolvedValue([preset])
      const store = useModelCatalogStore()
      await store.loadPresets()
      expect(store.modelName('acme-1')).toBe('acme-1')
      await store.adoptModel('acme-1')
      expect(createModel).toHaveBeenLastCalledWith({
        id: 'acme-1',
        name: 'acme-1',
        description: '',
        context_window: undefined,
        thinking_levels: undefined,
      })
      expect(store.getModelById('acme-1')).toBeDefined()
    })

    it('adopting a model already in the list writes nothing, and keeps the user’s name', async () => {
      const { createModel } = await import('@/features/provider/api/modelApi')
      fetchPresetsMock.mockResolvedValue([preset])
      const store = useModelCatalogStore()
      await store.loadPresets()
      await store.addModel('claude-haiku-5-5', { name: 'Mine', description: '' })
      await store.addModel('acme-1', { name: 'Acme', description: '' })
      vi.mocked(createModel).mockClear()
      await store.adoptModel('claude-haiku-5-5')
      await store.adoptModel('acme-1')
      expect(createModel).not.toHaveBeenCalled()
      expect(store.modelName('claude-haiku-5-5')).toBe('Mine')
      expect(store.modelName('acme-1')).toBe('Acme')
    })

    it('a failed read is tried again next time', async () => {
      fetchPresetsMock.mockRejectedValueOnce(new Error('offline')).mockResolvedValue([preset])
      const store = useModelCatalogStore()
      await store.loadPresets()
      expect(store.presets).toEqual([])
      await store.loadPresets()
      expect(store.presets).toEqual([preset])
    })
  })

  describe('getModelById & resolveModelKey', () => {
    it('returns the model when it exists by key or catalogId, preferring key match first', async () => {
      const store = useModelCatalogStore()
      store.models = [
        { ...sampleModel('first'), catalogId: 'mdl_1' },
        { ...sampleModel('mdl_1'), catalogId: 'mdl_2' },
        { ...sampleModel('gpt-4'), catalogId: 'mdl_42' },
      ]

      expect(store.getModelById('gpt-4')?.name).toBe('GPT-4')
      expect(store.getModelById('mdl_42')?.id).toBe('gpt-4')
      // Exact key match takes priority over an earlier model's catalogId.
      expect(store.getModelById('mdl_1')?.catalogId).toBe('mdl_2')
      expect(store.getModelById('')).toBeUndefined()
    })

    it('returns undefined when not found', () => {
      const store = useModelCatalogStore()
      expect(store.getModelById('ghost')).toBeUndefined()
    })

    it('resolves model key or catalogId to canonical key and falls back to raw id when unloaded', () => {
      const store = useModelCatalogStore()
      store.models = [{ ...sampleModel('gpt-4'), catalogId: 'mdl_42' }]

      expect(store.resolveModelKey('gpt-4')).toBe('gpt-4')
      expect(store.resolveModelKey('mdl_42')).toBe('gpt-4')
      expect(store.resolveModelKey('mdl_unknown')).toBe('mdl_unknown')
      expect(store.resolveModelKey(undefined)).toBeUndefined()
      expect(store.resolveModelKey('')).toBeUndefined()
    })

    it('resolves like getModelById and follows catalog changes', () => {
      const store = useModelCatalogStore()
      store.models = [
        { ...sampleModel('first'), catalogId: 'mdl_1' },
        { ...sampleModel('mdl_1'), catalogId: 'mdl_2' },
      ]
      // An exact key wins over an earlier model's catalogId, as in getModelById.
      expect(store.resolveModelKey('mdl_1')).toBe('mdl_1')
      expect(store.resolveModelKey('mdl_2')).toBe('mdl_1')

      store.models = [{ ...sampleModel('gpt-4'), catalogId: 'mdl_2' }]
      expect(store.resolveModelKey('mdl_2')).toBe('gpt-4')
      expect(store.resolveModelKey('mdl_1')).toBe('mdl_1')
      expect(store.getModelById('mdl_2')?.id).toBe('gpt-4')
      expect(store.getModelById('mdl_1')).toBeUndefined()

      store.models.push({ ...sampleModel('mdl_1'), catalogId: 'mdl_3' })
      expect(store.getModelById('mdl_3')?.id).toBe('mdl_1')
      expect(store.resolveModelKey('mdl_1')).toBe('mdl_1')
    })
  })

  describe('reorderModel', () => {
    it('moves a model to a new position', async () => {
      const store = useModelCatalogStore()
      await store.addModel('a', { name: 'A', description: '' })
      await store.addModel('b', { name: 'B', description: '' })
      await store.addModel('c', { name: 'C', description: '' })

      store.reorderModel(0, 2)

      expect(store.models.map((m) => m.id)).toEqual(['b', 'c', 'a'])
    })

    it('returns false for invalid indices', () => {
      const store = useModelCatalogStore()
      expect(store.reorderModel(-1, 0)).toBe(false)
      expect(store.reorderModel(0, 999)).toBe(false)
      expect(store.reorderModel(0, 0)).toBe(false)
    })
  })

  describe('a change of account', () => {
    it('ignores a list received after the account changed', async () => {
      fetchModelsMock.mockResolvedValueOnce([sampleModel('old')])
      const store = useModelCatalogStore()
      const pending = store.loadFromApi()
      notifyAccountReset()
      await pending
      expect(store.models).toEqual([])
    })
    it("drops the previous account's models", () => {
      writeJsonCache('modelCatalog', [sampleModel('mine')], V)
      const store = useModelCatalogStore()
      expect(store.models.map((m) => m.id)).toEqual(['mine'])
      store.loadFailed = true

      notifyAccountReset()

      expect(store.models).toEqual([])
      expect(store.loadFailed).toBe(false)
    })
    it('cancels pending debounced cache and reorder writes on account reset', async () => {
      vi.useFakeTimers()
      try {
        const store = useModelCatalogStore()
        store.models = [sampleModel('m1'), sampleModel('m2')]
        store.reorderModel(0, 1)
        await nextTick()

        notifyAccountReset()
        localStorage.clear()
        reorderModelsMock.mockClear()

        await vi.advanceTimersByTimeAsync(500)
        expect(reorderModelsMock).not.toHaveBeenCalled()
        expect(readJsonCache('modelCatalog', V)).toBeNull()
      } finally {
        vi.useRealTimers()
      }
    })
    it('drops an older concurrent loadFromApi response when a newer load settles first', async () => {
      let resolveFirst!: (v: ReturnType<typeof sampleModel>[]) => void
      let resolveSecond!: (v: ReturnType<typeof sampleModel>[]) => void
      fetchModelsMock
        .mockReturnValueOnce(new Promise((r) => (resolveFirst = r)))
        .mockReturnValueOnce(new Promise((r) => (resolveSecond = r)))
      const store = useModelCatalogStore()
      const p1 = store.loadFromApi()
      const p2 = store.loadFromApi()
      resolveSecond([sampleModel('fresh')])
      await p2
      resolveFirst([sampleModel('stale')])
      await p1
      expect(store.models.map((m) => m.id)).toEqual(['fresh'])
    })
  })
})
