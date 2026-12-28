import { nextTick } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { readAppStorage } from '@/shared/lib/storage/appStorage'
import { useProviderStore } from './providerStore'
import { useOfficialChannelStore } from './officialChannelStore'
import { useModelCatalogStore } from './modelCatalogStore'
import { ApiClientError } from '@/shared/api/errors'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import {
  DEFAULT_ROUTING_POLICY,
  type CatalogModel,
  type OfficialChannel,
  type Provider,
  type RoutingPolicy,
} from '../types'

// Mock the provider API so tests don't hit a real backend
const mockFetchProviders = vi.fn()
const mockCreateProvider = vi.fn()
const mockUpdateProvider = vi.fn()
const mockDeleteProvider = vi.fn()
const mockReorderProviders = vi.fn()
const mockResetProviders = vi.fn()
const mockAddBinding = vi.fn()
const mockReplaceBinding = vi.fn()
const mockUpdateBinding = vi.fn()
const mockDeleteBinding = vi.fn()
const mockFetchOfficialChannels = vi.fn()
const mockFetchProviderPresets = vi.fn()
const mockFetchBalance = vi.fn()
const mockGetRoutingPolicy = vi.fn()
const mockUpdateRoutingPolicy = vi.fn()

vi.mock('@/features/provider/api/providerApi', () => ({
  fetchProviders: () => mockFetchProviders(),
  createProvider: (req: unknown) => mockCreateProvider(req),
  updateProvider: (id: unknown, req: unknown) => mockUpdateProvider(id, req),
  deleteProvider: (id: unknown, version?: unknown) => mockDeleteProvider(id, version),
  reorderProviders: (ids: unknown) => mockReorderProviders(ids),
  resetProviders: () => mockResetProviders(),
  addBinding: (pid: unknown, req: unknown, target?: unknown) => mockAddBinding(pid, req, target),
  replaceBinding: (...args: unknown[]) => mockReplaceBinding(...args),
  updateBinding: (
    pid: unknown,
    mid: unknown,
    overrideApiId: unknown,
    req: unknown,
    target?: unknown
  ) => mockUpdateBinding(pid, mid, overrideApiId, req, target),
  deleteBinding: (pid: unknown, mid: unknown, overrideApiId?: unknown, target?: unknown) =>
    mockDeleteBinding(pid, mid, overrideApiId, target),
  fetchOfficialChannels: () => mockFetchOfficialChannels(),
  fetchProviderPresets: () => mockFetchProviderPresets(),
  fetchBalance: (id: unknown) => mockFetchBalance(id),
  getRoutingPolicy: () => mockGetRoutingPolicy(),
  updateRoutingPolicy: (patch: unknown) => mockUpdateRoutingPolicy(patch),
}))

const mockCreateModel = vi.fn()
const mockFetchModels = vi.fn()
vi.mock('@/features/provider/api/modelApi', () => ({
  createModel: (req: unknown) => mockCreateModel(req),
  fetchModels: () => mockFetchModels(),
}))

function fakeProvider(overrides: Partial<Provider> = {}): Provider {
  return {
    id: overrides.id ?? 'p1',
    name: overrides.name ?? 'P',
    enabled: overrides.enabled ?? true,
    executionMode: overrides.executionMode ?? 'server',
    machineId: overrides.machineId ?? '',
    inlineImages: overrides.inlineImages ?? false,
    baseUrl: overrides.baseUrl ?? '',
    hasApiKey: overrides.hasApiKey ?? false,
    supportedFormats: overrides.supportedFormats ?? ['OpenAI'],
    endpoints: overrides.endpoints ?? {},
    bindings: overrides.bindings ?? [],
    position: overrides.position ?? 0,
    createdAt: '2025-01-01T00:00:00Z',
    updatedAt: '2025-01-01T00:00:00Z',
    ...(overrides.presetId !== undefined ? { presetId: overrides.presetId } : {}),
    ...(overrides.balanceAdapter !== undefined ? { balanceAdapter: overrides.balanceAdapter } : {}),
  }
}

describe('useProviderStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear() // isolate the new SWR cache between tests
    vi.clearAllMocks()
    mockFetchProviders.mockResolvedValue([])
    mockCreateProvider.mockImplementation(async (req: Record<string, unknown>) =>
      fakeProvider({
        id: req.id as string,
        name: req.name as string,
        enabled: (req.enabled as boolean) ?? true,
        executionMode: (req.execution_mode as Provider['executionMode']) ?? 'server',
        baseUrl: (req.base_url as string) || '',
        hasApiKey: !!req.api_key,
        supportedFormats: req.supported_formats as string[],
        endpoints: req.endpoints as Provider['endpoints'],
        balanceAdapter: req.balance_adapter as string | undefined,
      })
    )
    mockUpdateProvider.mockImplementation(async (id: string, req: Record<string, unknown>) =>
      fakeProvider({
        id,
        name: (req.name as string) ?? 'P',
        enabled: (req.enabled as boolean) ?? true,
        executionMode: (req.execution_mode as Provider['executionMode']) ?? 'server',
        baseUrl: (req.base_url as string) ?? '',
        hasApiKey: !!req.api_key,
        supportedFormats: (req.supported_formats as string[]) ?? ['OpenAI'],
        endpoints: req.endpoints as Provider['endpoints'],
      })
    )
    mockDeleteProvider.mockResolvedValue(undefined)
    mockReorderProviders.mockResolvedValue(undefined)
    mockResetProviders.mockResolvedValue([])
    mockAddBinding.mockResolvedValue(undefined)
    mockUpdateBinding.mockResolvedValue(undefined)
    mockReplaceBinding.mockResolvedValue({ from_version: 2, to_version: 2 })
    mockDeleteBinding.mockResolvedValue(undefined)
    mockFetchOfficialChannels.mockResolvedValue([])
    mockFetchProviderPresets.mockResolvedValue([])
    mockFetchBalance.mockResolvedValue({ kind: 'account', amount: '10.00', currency: 'USD' })
    mockFetchModels.mockResolvedValue([])
    mockGetRoutingPolicy.mockResolvedValue({
      stickyTtlSec: 300,
      slowTtftSec: 20,
      slowTtftAuto: false,
      firstFrameTimeoutSec: 120,
    })
    mockUpdateRoutingPolicy.mockImplementation(async (patch: Record<string, unknown>) => ({
      stickyTtlSec: 300,
      slowTtftSec: 20,
      slowTtftAuto: false,
      firstFrameTimeoutSec: 120,
      ...patch,
    }))
    mockCreateModel.mockImplementation(
      async (req: { id: string; name: string }) => ({ id: req.id, name: req.name }) as CatalogModel
    )
  })

  // --- Provider CRUD ---

  describe('addProvider', () => {
    it('adds a provider with generated id', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('TestProv', ['OpenAI'])

      expect(p.id).toBeTruthy()
      expect(p.name).toBe('TestProv')
      expect(store.providers.length).toBe(1)
      expect(mockCreateProvider).toHaveBeenCalledOnce()
    })

    it('stores optional baseUrl and apiKey', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('X', ['OpenAI'], 'https://api.x.com', 'sk-123')

      expect(p.baseUrl).toBe('https://api.x.com')
      expect(p.hasApiKey).toBe(true)
    })

    it('creates providers in client execution mode only when requested', async () => {
      const store = useProviderStore()
      const provider = await store.addProvider(
        'Browser Provider',
        ['OpenAI'],
        'https://api.example.com/v1',
        'secret',
        { mode: 'client', machineId: '', inlineImages: false }
      )

      expect(provider.executionMode).toBe('client')
      expect(mockCreateProvider).toHaveBeenCalledWith(
        expect.objectContaining({ execution_mode: 'client' })
      )
      expect(mockCreateProvider.mock.calls[0]![0]).not.toHaveProperty('machine_id')
    })

    it('creates a provider bound to a computer', async () => {
      const store = useProviderStore()
      await store.addProvider('Ollama', ['ollama'], 'http://localhost:11434', undefined, {
        mode: 'machine',
        machineId: 'm-1',
        inlineImages: false,
      })

      expect(mockCreateProvider).toHaveBeenCalledWith(
        expect.objectContaining({ execution_mode: 'machine', machine_id: 'm-1' })
      )
    })

    it('propagates API errors to caller', async () => {
      mockCreateProvider.mockRejectedValue(new Error('network'))
      const store = useProviderStore()

      await expect(store.addProvider('X', ['OpenAI'])).rejects.toThrow('network')
      expect(store.providers.length).toBe(0)
    })
  })

  describe('updateProvider', () => {
    it('updates name and formats', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('Old', ['OpenAI'])

      await store.updateProvider(p.id, 'New', ['Anthropic'])

      const updated = store.providers.find((x) => x.id === p.id)
      expect(updated?.name).toBe('New')
      expect(updated?.supportedFormats).toEqual(['Anthropic'])
    })

    it('updates execution mode together with provider settings', async () => {
      const store = useProviderStore()
      const provider = await store.addProvider('P', ['OpenAI'])

      await store.updateProvider(
        provider.id,
        provider.name,
        provider.supportedFormats,
        undefined,
        undefined,
        { mode: 'client', machineId: '', inlineImages: false }
      )

      expect(mockUpdateProvider).toHaveBeenCalledWith(
        provider.id,
        expect.objectContaining({ execution_mode: 'client' })
      )
      expect(store.providers[0]!.executionMode).toBe('client')
    })

    it('sends the machine only in machine mode', async () => {
      const store = useProviderStore()
      const provider = await store.addProvider('P', ['OpenAI'])

      await store.updateProvider(provider.id, 'P', ['OpenAI'], undefined, undefined, {
        mode: 'machine',
        machineId: 'm-2',
        inlineImages: false,
      })
      expect(mockUpdateProvider).toHaveBeenLastCalledWith(
        provider.id,
        expect.objectContaining({ execution_mode: 'machine', machine_id: 'm-2' })
      )

      // Leaving the machine mode sends no stale machine; the server drops it.
      await store.updateProvider(provider.id, 'P', ['OpenAI'], undefined, undefined, {
        mode: 'server',
        machineId: 'm-2',
        inlineImages: false,
      })
      expect(mockUpdateProvider.mock.lastCall![1]).not.toHaveProperty('machine_id')
      expect(mockUpdateProvider.mock.lastCall![1]).toMatchObject({ execution_mode: 'server' })
    })

    it('sends inline images only when the form says so', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('GW', ['anthropic'], undefined, undefined, {
        mode: 'server',
        machineId: '',
        inlineImages: true,
      })
      expect(mockCreateProvider).toHaveBeenLastCalledWith(
        expect.objectContaining({ inline_images: true })
      )

      await store.updateProvider(p.id, 'GW', ['anthropic'], undefined, undefined, {
        mode: 'server',
        machineId: '',
        inlineImages: false,
      })
      expect(mockUpdateProvider.mock.lastCall![1]).toMatchObject({ inline_images: false })
    })

    it('is a no-op for nonexistent provider', async () => {
      const store = useProviderStore()
      await store.updateProvider('nonexistent', 'X', ['OpenAI'])
      expect(mockUpdateProvider).not.toHaveBeenCalled()
    })
  })

  describe('removeProvider', () => {
    it('removes a provider by id', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('ToRemove', ['OpenAI'])

      await store.removeProvider(p.id)

      expect(store.providers.length).toBe(0)
      expect(mockDeleteProvider).toHaveBeenCalledWith(p.id, undefined)
    })
  })

  describe('failures reach the caller', () => {
    it('update, delete and the switches reject and leave the provider as it was', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('P', ['OpenAI'])
      mockUpdateProvider.mockRejectedValue(new Error('down'))
      mockDeleteProvider.mockRejectedValue(new Error('down'))

      await expect(store.updateProvider(p.id, 'Q', ['OpenAI'])).rejects.toThrow('down')
      await expect(store.setProviderEnabled(p.id, false)).rejects.toThrow('down')
      await expect(store.setProviderInlineImages(p.id, true)).rejects.toThrow('down')
      await expect(store.removeProvider(p.id)).rejects.toThrow('down')

      expect(store.providers).toHaveLength(1)
      expect(store.providers[0]).toMatchObject({ name: 'P', enabled: true, inlineImages: false })
    })
  })

  describe('setProviderInlineImages', () => {
    it('sends only the inline images field and keeps what the server returns', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('P', ['OpenAI'])
      mockUpdateProvider.mockResolvedValueOnce(fakeProvider({ id: p.id, inlineImages: true }))

      await store.setProviderInlineImages(p.id, true)

      expect(mockUpdateProvider).toHaveBeenCalledWith(p.id, { inline_images: true })
      expect(store.providers[0]?.inlineImages).toBe(true)
    })
  })

  describe('per-format request addresses', () => {
    const endpoints = { google: { mode: 'base' as const, url: 'https://relay.example.com/gemini' } }

    it('are sent with the channel, the first one included, and kept as the server answers', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('P', ['google'], '', '', undefined, endpoints)
      expect(mockCreateProvider.mock.lastCall![0]).toMatchObject({ endpoints })
      expect(p.endpoints).toEqual(endpoints)

      await store.updateProvider(p.id, 'P', ['google'], '', '', undefined, {})
      expect(mockUpdateProvider.mock.lastCall![1]).toMatchObject({ endpoints: {} })
      expect(store.providers[0]?.endpoints).toEqual({})
    })
  })

  it('takes a channel’s bindings as the server answers an update (its formats cascade)', async () => {
    const store = useProviderStore()
    store.providers = [
      fakeProvider({
        supportedFormats: ['openai', 'anthropic'],
        bindings: [{ modelId: 'claude-x', supportedFormats: ['anthropic'] }],
      }),
    ]
    mockUpdateProvider.mockResolvedValueOnce(
      fakeProvider({
        supportedFormats: ['openai'],
        bindings: [{ modelId: 'claude-x', supportedFormats: ['openai'] }],
      })
    )

    await store.updateProvider('p1', 'P', ['openai'])

    expect(store.providers[0]!.bindings[0]!.supportedFormats).toEqual(['openai'])
    expect(mockUpdateBinding).not.toHaveBeenCalled()
    expect(mockFetchModels).toHaveBeenCalledOnce()
  })

  describe('setProviderEnabled', () => {
    it('disables a provider', async () => {
      const store = useProviderStore()
      const p = await store.addProvider('P', ['OpenAI'])

      await store.setProviderEnabled(p.id, false)

      expect(mockUpdateProvider).toHaveBeenCalledWith(p.id, { enabled: false })
    })

    it('is a no-op for nonexistent provider', async () => {
      const store = useProviderStore()
      await store.setProviderEnabled('ghost', true)
      expect(mockUpdateProvider).not.toHaveBeenCalled()
    })
  })

  // --- Bindings ---

  describe('attach: an ID put on a channel, linked to a model', () => {
    // The models linked here are in the user's list unless a case says otherwise.
    const channel = (bindings: Provider['bindings'] = []) => {
      const store = useProviderStore()
      store.providers = [
        fakeProvider({ name: 'Relay', supportedFormats: ['openai', 'anthropic'], bindings }),
      ]
      useModelCatalogStore().models = [
        'claude-opus-5-5',
        'gemini-3-pro',
        'gpt-5.5',
        'other',
        'a',
        'b',
        'c',
      ].map((id) => ({ id, name: id }) as CatalogModel)
      return { store, p: store.providers[0]! }
    }

    it('adds it in the model’s native format where the channel speaks it, else the first', async () => {
      const { store, p } = channel()
      await store.attach(p.id, 'claude-opus-5-5', 'claude-opus-5-5')
      await store.attach(p.id, 'gemini-3-pro', 'gemini-3-pro')
      expect(p.bindings).toEqual([
        { modelId: 'claude-opus-5-5', supportedFormats: ['anthropic'] },
        { modelId: 'gemini-3-pro', supportedFormats: ['openai'] },
      ])
      expect(mockAddBinding).toHaveBeenLastCalledWith(
        p.id,
        {
          model_id: 'gemini-3-pro',
          override_api_id: undefined,
          supported_formats: ['openai'],
        },
        expect.objectContaining({ channelId: p.id, catalogId: 'gemini-3-pro' })
      )
    })

    it('keeps the ID as an override only where it is not the model’s own; unlinked has none', async () => {
      const { store, p } = channel()
      await store.attach(p.id, 'anthropic/claude-opus-5-5', 'claude-opus-5-5')
      await store.attach(p.id, 'acme-1', '')
      expect(p.bindings).toEqual([
        {
          modelId: 'claude-opus-5-5',
          overrideApiId: 'anthropic/claude-opus-5-5',
          supportedFormats: ['anthropic'],
        },
        { modelId: '', overrideApiId: 'acme-1', supportedFormats: ['openai'] },
      ])
    })

    it('links the ID the channel holds unlinked instead of adding it again, in the model’s format', async () => {
      const { store, p } = channel([
        { modelId: '', overrideApiId: 'x-claude', supportedFormats: ['openai'] },
        { modelId: 'gpt-5.5', supportedFormats: ['openai'] },
      ])
      await store.attach(p.id, 'x-claude', 'claude-opus-5-5')
      expect(mockDeleteBinding).not.toHaveBeenCalled()
      expect(mockReplaceBinding).toHaveBeenCalledWith(p.id, {
        from: { model: '', upstream: 'x-claude', version: 1 },
        to: { model: 'claude-opus-5-5', upstream: 'x-claude', version: 1 },
        formats: ['anthropic'],
      })
      expect(p.version).toBe(2)
      expect(useModelCatalogStore().getModelById('claude-opus-5-5')?.version).toBe(2)
      expect(p.bindings[0]).toEqual({
        modelId: 'claude-opus-5-5',
        overrideApiId: 'x-claude',
        supportedFormats: ['anthropic'],
      })
      expect(p.bindings).toHaveLength(2)
    })

    it('leaves an unlinked ID added again unlinked as it is', async () => {
      const { store, p } = channel([
        { modelId: '', overrideApiId: 'acme-1', supportedFormats: ['anthropic'] },
      ])
      await store.attach(p.id, 'acme-1', '')
      expect(mockAddBinding).not.toHaveBeenCalled()
      expect(mockDeleteBinding).not.toHaveBeenCalled()
      expect(p.bindings[0]!.supportedFormats).toEqual(['anthropic'])
    })

    it('adds a model the site knows to the model list first, with its name', async () => {
      const { store, p } = channel()
      const catalog = useModelCatalogStore()
      catalog.presets = [
        {
          id: 'claude-haiku-5-5',
          name: 'Claude Haiku 5.5',
          description: 'd',
          officialThinkingLevels: null,
        },
      ]
      await store.attach(p.id, 'claude-haiku-5-5', 'claude-haiku-5-5')
      expect(mockCreateModel).toHaveBeenCalledWith(
        expect.objectContaining({ id: 'claude-haiku-5-5', name: 'Claude Haiku 5.5' })
      )
      expect(mockCreateModel.mock.invocationCallOrder[0]).toBeLessThan(
        mockAddBinding.mock.invocationCallOrder[0]!
      )
      expect(catalog.getModelById('claude-haiku-5-5')).toBeDefined()
    })

    it('creates any other model not in the list under its ID', async () => {
      const { store, p } = channel([
        { modelId: '', overrideApiId: 'acme-1', supportedFormats: ['openai'] },
      ])
      await store.attach(p.id, 'acme-1', 'acme-1', { replaces: 'acme-1' })
      expect(mockCreateModel).toHaveBeenCalledWith(
        expect.objectContaining({ id: 'acme-1', name: 'acme-1' })
      )
      expect(useModelCatalogStore().getModelById('acme-1')).toBeDefined()
      expect(p.bindings).toEqual([{ modelId: 'acme-1', supportedFormats: ['openai'] }])
    })

    it('creates no model for one already in the list, nor for an unlinked ID', async () => {
      const { store, p } = channel()
      await store.attach(p.id, 'anthropic/claude-opus-5-5', 'claude-opus-5-5')
      await store.attach(p.id, 'acme-1', '')
      expect(mockCreateModel).not.toHaveBeenCalled()
    })

    it('refuses an ID the channel already holds linked, sending and creating nothing', async () => {
      const { store, p } = channel([{ modelId: 'gpt-5.5', supportedFormats: ['openai'] }])
      await expect(store.attach(p.id, 'gpt-5.5', 'new-one')).rejects.toThrow('Relay 中已有 gpt-5.5')
      expect(mockAddBinding).not.toHaveBeenCalled()
      expect(mockCreateModel).not.toHaveBeenCalled()
    })

    it('refuses an ID the channel cannot take at all', async () => {
      const { store, p } = channel()
      await expect(store.attach(p.id, 'a b', 'a')).rejects.toThrow('渠道内 ID 不能包含空格')
      expect(mockAddBinding).not.toHaveBeenCalled()
    })

    it('renaming, refuses an ID another binding holds, even unlinked', async () => {
      const { store, p } = channel([
        { modelId: 'a', supportedFormats: ['openai'] },
        { modelId: '', overrideApiId: 'x', supportedFormats: ['openai'] },
      ])
      await expect(store.attach(p.id, 'x', 'a', { replaces: 'a' })).rejects.toThrow(
        'Relay 中已有 x'
      )
      expect(mockDeleteBinding).not.toHaveBeenCalled()
    })

    it('replaces a renamed or relinked binding in its place, in the format asked for', async () => {
      const { store, p } = channel([
        { modelId: 'a', supportedFormats: ['openai'] },
        { modelId: 'b', supportedFormats: ['openai'] },
        { modelId: 'c', supportedFormats: ['openai'] },
      ])
      await store.attach(p.id, 'b-renamed', 'b', { replaces: 'b', format: 'anthropic' })
      expect(p.bindings.map((b) => b.overrideApiId || b.modelId)).toEqual(['a', 'b-renamed', 'c'])
      expect(p.bindings[1]).toEqual({
        modelId: 'b',
        overrideApiId: 'b-renamed',
        supportedFormats: ['anthropic'],
      })
      await expect(store.attach(p.id, 'a', 'b', { replaces: 'b-renamed' })).rejects.toThrow(
        'Relay 中已有 a'
      )
    })

    it('only updates the format when the binding stays the same', async () => {
      const { store, p } = channel([{ modelId: 'a', supportedFormats: ['openai'] }])
      await store.attach(p.id, 'a', 'a', { replaces: 'a', format: 'anthropic' })
      expect(mockDeleteBinding).not.toHaveBeenCalled()
      expect(mockUpdateBinding).toHaveBeenCalledWith(
        p.id,
        'a',
        '',
        {
          supported_formats: ['anthropic'],
        },
        expect.any(Object)
      )
      expect(p.bindings[0]!.supportedFormats).toEqual(['anthropic'])
    })

    it('leaves the old binding intact without a compensating write on failure', async () => {
      const { store, p } = channel([
        { modelId: '', overrideApiId: 'x', supportedFormats: ['openai'] },
      ])
      mockReplaceBinding.mockRejectedValueOnce(new Error('500'))
      await expect(store.attach(p.id, 'x', 'gpt-5.5')).rejects.toThrow('500')
      expect(mockReplaceBinding).toHaveBeenCalledOnce()
      expect(mockDeleteBinding).not.toHaveBeenCalled()
      expect(mockAddBinding).not.toHaveBeenCalled()
      expect(p.version).toBeUndefined()
      expect(p.bindings[0]).toEqual({
        modelId: '',
        overrideApiId: 'x',
        supportedFormats: ['openai'],
      })
    })
  })

  describe('updateBinding', () => {
    it('updates formats locally', async () => {
      const store = useProviderStore()
      store.providers = [
        fakeProvider({ bindings: [{ modelId: 'model-1', supportedFormats: ['OpenAI'] }] }),
      ]

      await store.updateBinding('p1', 'model-1', ['Anthropic'])

      expect(store.providers[0]!.bindings[0]!.supportedFormats).toEqual(['Anthropic'])
      expect(mockUpdateBinding).toHaveBeenCalledOnce()
    })

    it('is a no-op for nonexistent binding', async () => {
      const store = useProviderStore()
      store.providers = [fakeProvider()]

      await store.updateBinding('p1', 'nonexistent', ['OpenAI'])

      expect(mockUpdateBinding).not.toHaveBeenCalled()
    })
  })

  describe('removeBinding', () => {
    it('removes a binding by key', async () => {
      const store = useProviderStore()
      store.providers = [
        fakeProvider({
          bindings: [
            { modelId: 'model-1', supportedFormats: ['OpenAI'] },
            { modelId: 'model-2', supportedFormats: ['OpenAI'] },
          ],
        }),
      ]
      const p = store.providers[0]!

      await store.removeBinding(p.id, 'model-1')

      const bindings = store.providers.find((x) => x.id === p.id)?.bindings
      expect(bindings?.length).toBe(1)
      expect(bindings?.[0]?.modelId).toBe('model-2')
      // overrideApiId is undefined for a plain binding; deleteBinding takes it as a 3rd arg.
      expect(mockDeleteBinding).toHaveBeenCalledWith(p.id, 'model-1', undefined, expect.any(Object))
    })
  })

  describe('native channelId / catalogId and CAS version tracking', () => {
    it('passes channelId and version on channel updates/deletes and chains binding versions', async () => {
      const store = useProviderStore()
      const catalog = useModelCatalogStore()
      store.providers = [
        {
          ...fakeProvider({
            id: 'relay-key',
            supportedFormats: ['openai', 'anthropic'],
            bindings: [{ modelId: 'claude', supportedFormats: ['anthropic'] }],
          }),
          channelId: 'ch_9',
          version: 2,
        },
      ]
      const claudeModel: CatalogModel = {
        id: 'claude',
        catalogId: 'mdl_7',
        version: 5,
        name: 'Claude',
        description: '',
        providerPriorityEnabled: false,
        thinkingLevels: null,
        officialThinkingLevels: null,
        position: 0,
        createdAt: '',
        updatedAt: '',
      }
      catalog.models = [claudeModel]

      // Changing channel formats reloads the catalog so server-bumped model versions stay synced.
      mockUpdateProvider.mockResolvedValueOnce({
        ...fakeProvider({
          id: 'relay-key',
          supportedFormats: ['openai'],
          bindings: [{ modelId: 'claude', supportedFormats: ['openai'] }],
        }),
        channelId: 'ch_9',
        version: 3,
      })
      mockFetchModels.mockResolvedValueOnce([{ ...claudeModel, version: 6 }])
      await store.updateProvider('relay-key', 'P', ['openai'])
      expect(mockUpdateProvider).toHaveBeenLastCalledWith(
        'ch_9',
        expect.objectContaining({ version: 2, supported_formats: ['openai'] })
      )
      expect(mockFetchModels).toHaveBeenCalledOnce()
      expect(catalog.getModelById('claude')?.version).toBe(6)

      // Updating a channel without changing formats does not trigger a catalog reload.
      mockUpdateProvider.mockResolvedValueOnce({
        ...fakeProvider({
          id: 'relay-key',
          name: 'Renamed',
          supportedFormats: ['openai'],
          bindings: [{ modelId: 'claude', supportedFormats: ['openai'] }],
        }),
        channelId: 'ch_9',
        version: 4,
      })
      await store.updateProvider('relay-key', 'Renamed', ['openai'])
      expect(mockFetchModels).toHaveBeenCalledOnce()

      const model = catalog.getModelById('claude')!
      model.providerPriority = [
        { providerId: 'relay-key', apiModelId: 'claude-v2' },
        { providerId: 'other', apiModelId: 'claude' },
        { providerId: 'relay-key', apiModelId: 'claude' },
      ]
      mockReplaceBinding.mockResolvedValueOnce({ from_version: 7, to_version: 7 })
      await store.attach('relay-key', 'claude-v2', 'claude', { replaces: 'claude' })
      expect(mockDeleteBinding).not.toHaveBeenCalled()
      expect(mockAddBinding).not.toHaveBeenCalled()
      expect(mockReplaceBinding).toHaveBeenCalledExactlyOnceWith('ch_9', {
        from: { model: 'mdl_7', upstream: 'claude', version: 6 },
        to: { model: 'mdl_7', upstream: 'claude-v2', version: 6 },
        formats: ['openai'],
      })
      expect(model.version).toBe(7)
      expect(model.providerPriority).toEqual([
        { providerId: 'other', apiModelId: 'claude' },
        { providerId: 'relay-key', apiModelId: 'claude-v2' },
      ])

      await store.removeProvider('relay-key')
      expect(mockDeleteProvider).toHaveBeenLastCalledWith('ch_9', 4)
    })
  })

  // --- Reset ---

  describe('resetToDefaults', () => {
    const official = (position: number | null): OfficialChannel => ({
      id: 'managed:official',
      name: '官方渠道',
      label: '官方',
      models: [],
      balance: 1,
      position,
    })

    it('replaces the providers and reloads official channels and model catalog', async () => {
      const store = useProviderStore()
      const officialStore = useOfficialChannelStore()
      const catalog = useModelCatalogStore()
      store.providers = [fakeProvider({ id: 'custom' })]
      officialStore.channels = [official(0)]
      catalog.models = [
        { id: 'gpt-4', catalogId: 'mdl_1', version: 2, name: 'GPT-4' } as CatalogModel,
      ]
      mockResetProviders.mockResolvedValue([fakeProvider({ id: 'default' })])
      mockFetchOfficialChannels.mockResolvedValue([official(null)])
      mockFetchModels.mockResolvedValue([
        { id: 'gpt-4', catalogId: 'mdl_1', version: 3, name: 'GPT-4' } as CatalogModel,
      ])

      await store.resetToDefaults()

      expect(store.providers.map((p) => p.id)).toEqual(['default'])
      expect(mockFetchOfficialChannels).toHaveBeenCalledOnce()
      expect(officialStore.channels[0]?.position).toBeNull()
      expect(mockFetchModels).toHaveBeenCalledOnce()
      expect(catalog.getModelById('gpt-4')?.version).toBe(3)
    })

    it('keeps everything as it was when the reset fails, and says so to the caller', async () => {
      const store = useProviderStore()
      const officialStore = useOfficialChannelStore()
      store.providers = [fakeProvider({ id: 'custom' })]
      officialStore.channels = [official(0)]
      mockResetProviders.mockRejectedValue(new Error('boom'))

      await expect(store.resetToDefaults()).rejects.toThrow('boom')

      expect(store.providers.map((p) => p.id)).toEqual(['custom'])
      expect(mockFetchOfficialChannels).not.toHaveBeenCalled()
      expect(mockFetchModels).not.toHaveBeenCalled()
      expect(officialStore.channels[0]?.position).toBe(0)
    })
  })

  // --- Reorder ---

  describe('saveOrder', () => {
    afterEach(() => {
      vi.useRealTimers()
    })

    it('reorders locally, writes positions back and saves the whole list', async () => {
      const store = useProviderStore()
      store.providers = [
        fakeProvider({ id: 'a', name: 'A', position: 0 }),
        fakeProvider({ id: 'b', name: 'B', position: 1, enabled: false }),
        fakeProvider({ id: 'c', name: 'C', position: 2 }),
      ]
      vi.useFakeTimers()

      store.saveOrder(['c', 'managed:official', 'a', 'b'])

      expect(store.providers.map((p) => [p.id, p.position])).toEqual([
        ['c', 0],
        ['a', 2],
        ['b', 3],
      ])
      expect(mockReorderProviders).not.toHaveBeenCalled()
      vi.advanceTimersByTime(300)
      expect(mockReorderProviders).toHaveBeenCalledTimes(1)
      expect(mockReorderProviders).toHaveBeenCalledWith(['c', 'managed:official', 'a', 'b'])
    })

    it('sends only the last of quick successive orders', () => {
      const store = useProviderStore()
      store.providers = [fakeProvider({ id: 'a' }), fakeProvider({ id: 'b', position: 1 })]
      vi.useFakeTimers()

      store.saveOrder(['b', 'a'])
      store.saveOrder(['a', 'b'])
      vi.advanceTimersByTime(300)

      expect(mockReorderProviders).toHaveBeenCalledTimes(1)
      expect(mockReorderProviders).toHaveBeenCalledWith(['a', 'b'])
    })
  })

  // --- Routing policy ---

  describe('routing policy', () => {
    it('lazy-fetches user default policy once unless forced', async () => {
      mockGetRoutingPolicy.mockResolvedValue({
        stickyTtlSec: 900,
        slowTtftSec: 30,
        slowTtftAuto: true,
        firstFrameTimeoutSec: 180,
      })
      const store = useProviderStore()

      await store.fetchRoutingPolicy()
      await store.fetchRoutingPolicy()
      expect(mockGetRoutingPolicy).toHaveBeenCalledTimes(1)
      expect(store.routingPolicy).toEqual({
        stickyTtlSec: 900,
        slowTtftSec: 30,
        slowTtftAuto: true,
        firstFrameTimeoutSec: 180,
      })

      await store.fetchRoutingPolicy(true)
      expect(mockGetRoutingPolicy).toHaveBeenCalledTimes(2)
    })

    it('keeps defaults without throwing when fetching routing policy fails', async () => {
      mockGetRoutingPolicy.mockRejectedValue(new Error('offline'))
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      const store = useProviderStore()

      await expect(store.fetchRoutingPolicy()).resolves.toBeUndefined()
      expect(store.routingPolicyLoaded).toBe(false)
      expect(store.routingPolicy.stickyTtlSec).toBe(300)
      warn.mockRestore()
    })

    it('saves routing policy patches and updates store state', async () => {
      const store = useProviderStore()
      await store.saveRoutingPolicy({ stickyTtlSec: 1800, slowTtftAuto: true })

      expect(mockUpdateRoutingPolicy).toHaveBeenCalledWith({
        stickyTtlSec: 1800,
        slowTtftAuto: true,
      })
      expect(store.routingPolicy.stickyTtlSec).toBe(1800)
      expect(store.routingPolicy.slowTtftAuto).toBe(true)
    })

    it('ignores a stale fetchRoutingPolicy response that resolves after saveRoutingPolicy', async () => {
      let resolveFetch!: (value: RoutingPolicy) => void
      mockGetRoutingPolicy.mockReturnValueOnce(
        new Promise<RoutingPolicy>((resolve) => {
          resolveFetch = resolve
        })
      )
      const store = useProviderStore()

      const pendingFetch = store.fetchRoutingPolicy()
      await store.saveRoutingPolicy({ stickyTtlSec: 1800, slowTtftAuto: true })
      expect(store.routingPolicy.stickyTtlSec).toBe(1800)
      expect(store.routingPolicy.slowTtftAuto).toBe(true)

      resolveFetch({
        stickyTtlSec: 300,
        slowTtftSec: 20,
        slowTtftAuto: false,
        firstFrameTimeoutSec: 120,
      })
      await pendingFetch

      expect(store.routingPolicy.stickyTtlSec).toBe(1800)
      expect(store.routingPolicy.slowTtftAuto).toBe(true)
      expect(store.routingPolicyLoaded).toBe(true)
    })

    it('preserves the newer write when overlapping saveRoutingPolicy calls settle out of order', async () => {
      let resolveFirst!: (value: RoutingPolicy) => void
      let resolveSecond!: (value: RoutingPolicy) => void
      mockUpdateRoutingPolicy
        .mockReturnValueOnce(
          new Promise<RoutingPolicy>((resolve) => {
            resolveFirst = resolve
          })
        )
        .mockReturnValueOnce(
          new Promise<RoutingPolicy>((resolve) => {
            resolveSecond = resolve
          })
        )
      const store = useProviderStore()

      const firstSave = store.saveRoutingPolicy({ stickyTtlSec: 600 })
      const secondSave = store.saveRoutingPolicy({ stickyTtlSec: 1800, slowTtftAuto: true })

      resolveSecond({
        stickyTtlSec: 1800,
        slowTtftSec: 20,
        slowTtftAuto: true,
        firstFrameTimeoutSec: 120,
      })
      await secondSave
      expect(store.routingPolicy.stickyTtlSec).toBe(1800)
      expect(store.routingPolicy.slowTtftAuto).toBe(true)

      resolveFirst({
        stickyTtlSec: 600,
        slowTtftSec: 20,
        slowTtftAuto: false,
        firstFrameTimeoutSec: 120,
      })
      await firstSave
      expect(store.routingPolicy.stickyTtlSec).toBe(1800)
      expect(store.routingPolicy.slowTtftAuto).toBe(true)
    })

    it('distinguishes omitted routingPolicy vs explicit empty object on updateProvider', async () => {
      const store = useProviderStore()
      const p = await store.addProvider(
        'P',
        ['openai'],
        'https://x.com',
        '',
        undefined,
        {},
        {
          stickyTtlSec: 900,
        }
      )
      expect(mockCreateProvider.mock.lastCall![0]).toMatchObject({
        routing_policy: { sticky_ttl_sec: 900 },
      })

      // Omitted (undefined): routing_policy is not included in the PUT body.
      await store.updateProvider(p.id, 'P2', ['openai'])
      expect(mockUpdateProvider.mock.lastCall![1]).not.toHaveProperty('routing_policy')

      // Explicit empty object ({}): sends routing_policy: {} to clear overrides on server.
      await store.updateProvider(p.id, 'P2', ['openai'], '', '', undefined, {}, {})
      expect(mockUpdateProvider.mock.lastCall![1]).toMatchObject({ routing_policy: {} })

      // Non-empty override: maps camelCase to snake_case.
      await store.updateProvider(
        p.id,
        'P2',
        ['openai'],
        '',
        '',
        undefined,
        {},
        {
          slowTtftSec: 30,
          firstFrameTimeoutSec: 180,
        }
      )
      expect(mockUpdateProvider.mock.lastCall![1]).toMatchObject({
        routing_policy: { slow_ttft_sec: 30, first_frame_timeout_sec: 180 },
      })
    })
  })

  describe('a change of account', () => {
    it('ignores a list received after the account changed', async () => {
      mockFetchProviders.mockResolvedValueOnce([fakeProvider({ id: 'old' })])
      const store = useProviderStore()
      const pending = store.loadFromApi()
      notifyAccountReset()
      await pending
      expect(store.providers).toEqual([])
    })
    it("drops the previous account's channels, formats, balances and routing", async () => {
      const store = useProviderStore()
      store.providers = [fakeProvider({ id: 'mine' })]
      store.requestFormats = ['openai']
      store.balances.mine = { value: null, at: 1, loading: false, failed: false }
      mockGetRoutingPolicy.mockResolvedValue({ ...DEFAULT_ROUTING_POLICY, slowTtftSec: 99 })
      await store.fetchRoutingPolicy()
      expect(store.routingPolicyLoaded).toBe(true)

      notifyAccountReset()

      expect(store.providers).toEqual([])
      expect(store.requestFormats).toEqual([])
      expect(store.balances).toEqual({})
      expect(store.routingPolicy).toEqual(DEFAULT_ROUTING_POLICY)
      expect(store.routingPolicyLoaded).toBe(false)
    })

    it("drops the previous account's routing still on its way", async () => {
      const store = useProviderStore()
      let answer!: (policy: RoutingPolicy) => void
      mockGetRoutingPolicy.mockReturnValue(new Promise((resolve) => (answer = resolve)))
      const pending = store.fetchRoutingPolicy()

      notifyAccountReset()
      answer({ ...DEFAULT_ROUTING_POLICY, slowTtftSec: 99 })
      await pending

      expect(store.routingPolicy).toEqual(DEFAULT_ROUTING_POLICY)
      expect(store.routingPolicyLoaded).toBe(false)
    })

    it('cancels pending debounced cache and reorder writes on account reset', async () => {
      vi.useFakeTimers()
      try {
        const store = useProviderStore()
        store.providers = [fakeProvider({ id: 'a1' }), fakeProvider({ id: 'a2' })]
        store.saveOrder(['a2', 'a1'])
        await nextTick()

        notifyAccountReset()
        localStorage.clear()
        mockReorderProviders.mockClear()

        await vi.advanceTimersByTimeAsync(500)
        expect(mockReorderProviders).not.toHaveBeenCalled()
        expect(readAppStorage('providerData')).toBeNull()
      } finally {
        vi.useRealTimers()
      }
    })
  })

  describe('balance adapters and custom relay detection', () => {
    it('reports balance for preset balance adapters and non-none custom adapters', () => {
      const store = useProviderStore()
      store.presets = [
        {
          id: 'deepseek',
          name: 'DeepSeek',
          group: 'cn',
          match: ['api.deepseek.com'],
          baseUrl: 'https://api.deepseek.com',
          formats: ['openai'],
          endpoints: {},
          modelList: 'openai',
          balance: 'deepseek',
          keyPrefixes: [],
          keyHints: [],
          links: {},
        },
      ]

      expect(store.reportsBalance(fakeProvider({ presetId: 'deepseek', hasApiKey: true }))).toBe(
        true
      )
      expect(store.reportsBalance(fakeProvider({ presetId: 'deepseek', hasApiKey: false }))).toBe(
        false
      )
      expect(
        store.reportsBalance(fakeProvider({ hasApiKey: true, balanceAdapter: 'newapi_token' }))
      ).toBe(true)
      expect(
        store.reportsBalance(fakeProvider({ hasApiKey: false, balanceAdapter: 'newapi_token' }))
      ).toBe(false)
      expect(store.reportsBalance(fakeProvider({ hasApiKey: true, balanceAdapter: 'none' }))).toBe(
        false
      )
      expect(store.reportsBalance(fakeProvider({ hasApiKey: true }))).toBe(false)
    })

    it('threads balanceAdapter into addProvider, seeds balance via seedBalance, and clears cached balance on connection changes', async () => {
      const store = useProviderStore()
      const created = await store.addProvider(
        'Relay',
        ['openai'],
        'https://relay.example/v1',
        'sk-1',
        undefined,
        {},
        undefined,
        'newapi_token'
      )
      expect(mockCreateProvider.mock.lastCall![0]).toMatchObject({
        balance_adapter: 'newapi_token',
      })
      expect(created.balanceAdapter).toBe('newapi_token')

      const seeded = { kind: 'key_remaining' as const, amount: '9.00', currency: 'USD' }
      store.seedBalance(created.id, seeded)
      expect(store.balances[created.id]).toMatchObject({
        value: seeded,
        loading: false,
        failed: false,
      })

      // Renaming alone preserves the cached balance.
      await store.updateProvider(
        created.id,
        'Relay 2',
        ['openai'],
        'https://relay.example/v1',
        undefined,
        { mode: 'server', machineId: '', inlineImages: false }
      )
      expect(store.balances[created.id]).toBeDefined()

      // Changing baseUrl clears the cached balance.
      await store.updateProvider(
        created.id,
        'Relay 2',
        ['openai'],
        'https://other.example/v1',
        undefined,
        { mode: 'server', machineId: '', inlineImages: false }
      )
      expect(store.balances[created.id]).toBeUndefined()
    })

    it('detectCustomBalance applies balanceAdapter from GET balance without reloading providers, marks none only on no_balance, and leaves other errors retryable', async () => {
      const store = useProviderStore()
      const relay = fakeProvider({ id: 'relay-1', hasApiKey: true })
      const plain = fakeProvider({ id: 'plain-1', hasApiKey: true })
      const missing = fakeProvider({ id: 'missing-1', hasApiKey: true })
      const flaky = fakeProvider({ id: 'flaky-1', hasApiKey: true })
      store.providers = [relay, plain, missing, flaky]

      const detected = {
        kind: 'key_remaining' as const,
        amount: '17.60',
        currency: 'USD',
        balanceAdapter: 'newapi_token',
      }
      mockFetchBalance.mockResolvedValueOnce(detected)

      await store.detectCustomBalance(relay)
      expect(store.balances['relay-1']?.value).toEqual(detected)
      expect(relay.balanceAdapter).toBe('newapi_token')
      expect(store.providers.find((p) => p.id === 'relay-1')?.balanceAdapter).toBe('newapi_token')
      expect(mockFetchProviders).not.toHaveBeenCalled()

      mockFetchBalance.mockRejectedValueOnce(
        new ApiClientError({
          kind: 'http',
          status: 404,
          code: 'no_balance',
          message: 'Channel does not report a balance',
        })
      )
      await store.detectCustomBalance(plain)
      expect(plain.balanceAdapter).toBe('none')
      expect(store.balances['plain-1']).toBeUndefined()

      // Second call after marking 'none' is a no-op.
      await store.detectCustomBalance(plain)
      expect(mockFetchBalance).toHaveBeenCalledTimes(2)

      // Generic 404 not_found does not permanently mark 'none'.
      mockFetchBalance.mockRejectedValueOnce(
        new ApiClientError({
          kind: 'http',
          status: 404,
          code: 'not_found',
          message: 'Channel not found',
        })
      )
      await store.detectCustomBalance(missing)
      expect(missing.balanceAdapter).toBeUndefined()

      mockFetchBalance.mockRejectedValueOnce(new Error('network down'))
      await store.detectCustomBalance(flaky)
      expect(flaky.balanceAdapter).toBeUndefined()
      expect(store.balances['flaky-1']).toBeUndefined()

      // In-flight detection must not overwrite a provider edited while waiting,
      // and the new version must immediately trigger its own detection instead of being deduped.
      const edited = fakeProvider({ id: 'edited-1', hasApiKey: true, version: 1 })
      store.providers = [...store.providers, edited]
      let resolveOld!: (val: typeof detected) => void
      const v2Balance = {
        kind: 'account' as const,
        amount: '99.00',
        currency: 'USD',
        balanceAdapter: 'sub2api_usage',
      }
      mockFetchBalance
        .mockReturnValueOnce(
          new Promise((r) => {
            resolveOld = r
          })
        )
        .mockResolvedValueOnce(v2Balance)
      const pendingOld = store.detectCustomBalance(edited)
      const editedV2 = store.providers.find((x) => x.id === 'edited-1')!
      editedV2.version = 2
      const pendingNew = store.detectCustomBalance(editedV2)
      await pendingNew
      expect(store.providers.find((x) => x.id === 'edited-1')?.balanceAdapter).toBe('sub2api_usage')
      expect(store.balances['edited-1']?.value).toEqual(v2Balance)
      resolveOld(detected)
      await pendingOld
      expect(store.providers.find((x) => x.id === 'edited-1')?.balanceAdapter).toBe('sub2api_usage')
      expect(store.balances['edited-1']?.value).toEqual(v2Balance)
    })
  })
})
