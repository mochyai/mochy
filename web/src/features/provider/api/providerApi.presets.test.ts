import { beforeEach, describe, expect, it, vi } from 'vitest'

const mockGet = vi.fn()
const mockPost = vi.fn()

vi.mock('@/shared/api/base', () => ({
  chatApiClient: {
    get: (...args: unknown[]) => mockGet(...args),
    post: (...args: unknown[]) => mockPost(...args),
  },
}))

import {
  createProvider,
  fetchBalance,
  fetchProviderPresets,
  fetchProviders,
  probeChannel,
} from './providerApi'
import { ChannelReadError, fetchProviderModels } from './fetchProviderModels'
import { remoteModelsError } from '../composables/useRemoteModels'

const apiChannel = (over: Record<string, unknown> = {}) => ({
  id: 'ch_1',
  key: 'p1',
  name: 'DeepSeek',
  state: 'enabled',
  version: 1,
  location: { kind: 'server' },
  base_url: 'https://api.deepseek.com',
  has_api_key: true,
  formats: ['openai'],
  endpoints: {},
  unlinked: [],
  bindings: [],
  position: 0,
  ...over,
})

beforeEach(() => {
  mockGet.mockReset()
  mockPost.mockReset()
})

describe('a channel the server knows', () => {
  it('carries presetId and balanceAdapter when set, and omits them otherwise', async () => {
    mockGet.mockResolvedValue({
      data: [
        apiChannel({ preset_id: 'deepseek', balance_adapter: 'newapi_token' }),
        apiChannel({ id: 'ch_2', key: 'p2' }),
      ],
    })
    const [known, other] = await fetchProviders()
    expect(known!.presetId).toBe('deepseek')
    expect(known!.balanceAdapter).toBe('newapi_token')
    expect(other).not.toHaveProperty('presetId')
    expect(other).not.toHaveProperty('balanceAdapter')
  })

  it('forwards balance_adapter on createProvider', async () => {
    mockPost.mockResolvedValue({ data: apiChannel({ balance_adapter: 'newapi_token' }) })
    const created = await createProvider({
      id: 'p1',
      name: 'Relay',
      base_url: 'https://relay.example/v1',
      supported_formats: ['openai'],
      balance_adapter: 'newapi_token',
    })
    expect(mockPost.mock.lastCall![1]).toMatchObject({ balance_adapter: 'newapi_token' })
    expect(created.balanceAdapter).toBe('newapi_token')
  })
})

describe('fetchProviderPresets', () => {
  it('reads GET /api/channels/presets into the client’s shape, with what is left out empty', async () => {
    mockGet.mockResolvedValue({
      data: [
        {
          id: 'openrouter',
          name: 'OpenRouter',
          group: 'relay',
          match: ['openrouter.ai'],
          base_url: 'https://openrouter.ai/api/v1',
          formats: ['openrouter'],
          model_list: 'openrouter',
          balance: 'openrouter_key',
          key_prefixes: ['sk-or-v1-'],
          links: {
            api_key: 'https://openrouter.ai/settings/keys',
            docs: 'https://openrouter.ai/docs',
          },
        },
      ],
    })
    const [p] = await fetchProviderPresets()
    expect(mockGet).toHaveBeenCalledWith('/api/channels/presets')
    expect(p).toEqual({
      id: 'openrouter',
      name: 'OpenRouter',
      group: 'relay',
      match: ['openrouter.ai'],
      baseUrl: 'https://openrouter.ai/api/v1',
      formats: ['openrouter'],
      endpoints: {},
      modelList: 'openrouter',
      balance: 'openrouter_key',
      keyPrefixes: ['sk-or-v1-'],
      keyHints: [],
      links: {
        apiKey: 'https://openrouter.ai/settings/keys',
        console: undefined,
        docs: 'https://openrouter.ai/docs',
        models: undefined,
        billing: undefined,
      },
    })
  })
})

describe('probeChannel', () => {
  const answer = (data: Record<string, unknown>) => mockPost.mockResolvedValue({ data })

  it('reads a saved channel by channelId or client key, with stored key unless overridden', async () => {
    answer({ auth: 'ok', models: [] })
    await probeChannel({ providerId: 'p1' })
    expect(mockPost).toHaveBeenLastCalledWith(
      '/api/channels/probe',
      { key: 'p1', api_key: undefined },
      { signal: undefined }
    )
    await probeChannel({ providerId: 'p1', channelId: 'ch_1', apiKey: 'sk-new' })
    expect(mockPost.mock.lastCall![1]).toEqual({ channel: 'ch_1', api_key: 'sk-new' })
  })

  it('sends a draft’s key in the body and maps location with machine_id only in machine mode', async () => {
    answer({ auth: 'ok', models: [] })
    const draft = {
      baseUrl: 'https://api.deepseek.com',
      formats: ['openai'],
      endpoints: {},
      apiKey: 'sk-x',
      executionMode: 'server' as const,
      machineId: 'mbp',
    }
    await probeChannel(draft)
    expect(mockPost.mock.lastCall![1]).toEqual({
      base_url: 'https://api.deepseek.com',
      formats: ['openai'],
      endpoints: {},
      api_key: 'sk-x',
      location: { kind: 'server' },
    })
    await probeChannel({ ...draft, apiKey: '', executionMode: 'machine' })
    expect(mockPost.mock.lastCall![1]).toMatchObject({
      api_key: undefined,
      location: { kind: 'machine', machine_id: 'mbp' },
    })
    await probeChannel({ ...draft, executionMode: 'client' })
    expect(mockPost.mock.lastCall![1]).toMatchObject({
      location: { kind: 'browser' },
    })
  })

  it('maps the read: its models with what they say, its errors, its balance', async () => {
    answer({
      auth: 'ok',
      models: [
        {
          id: 'm',
          match: 'model',
          name: 'M',
          context_window: 200000,
          max_output: 8192,
          price_in: 3,
          price_out: 15,
          price_currency: 'USD',
          free: false,
        },
      ],
      models_error: undefined,
      balance: {
        kind: 'key_remaining',
        amount: '7.60',
        currency: 'USD',
        limit: 10,
        used_month: 2.4,
        used_total: 4.8,
        free_requests_left: 37,
      },
      balance_adapter: 'newapi_token',
      detected_formats: ['openai', 'openairesponses', 'anthropic'],
      detected_endpoints: {
        anthropic: { mode: 'base', url: 'https://relay.example.com' },
      },
    })
    const r = await probeChannel({ providerId: 'p1' })
    expect(r.models[0]).toEqual({
      id: 'm',
      match: 'model',
      name: 'M',
      contextWindow: 200000,
      maxOutput: 8192,
      priceIn: 3,
      priceOut: 15,
      priceCurrency: 'USD',
      free: false,
    })
    expect(r.balance).toEqual({
      kind: 'key_remaining',
      amount: '7.60',
      currency: 'USD',
      limit: 10,
      usedMonth: 2.4,
      usedTotal: 4.8,
      freeRequestsLeft: 37,
      low: undefined,
    })
    expect(r.balanceAdapter).toBe('newapi_token')
    expect(r.detectedFormats).toEqual(['openai', 'openairesponses', 'anthropic'])
    expect(r.detectedEndpoints).toEqual({
      anthropic: { mode: 'base', url: 'https://relay.example.com' },
    })
  })

  it('reads a missing model list as an empty one', async () => {
    answer({ auth: 'invalid', error: { kind: 'auth', status: 401 } })
    const r = await probeChannel({ providerId: 'p1' })
    expect(r.models).toEqual([])
    expect(r.error).toEqual({ kind: 'auth', status: 401 })
  })
})

describe('fetchBalance', () => {
  it('reads GET /api/channels/{id}/balance, the id escaped, its amount kept as the text it is', async () => {
    mockGet.mockResolvedValue({
      data: { kind: 'account', amount: '79.37', currency: 'CNY', low: false },
    })
    expect(await fetchBalance('a/b')).toEqual({
      kind: 'account',
      amount: '79.37',
      currency: 'CNY',
      limit: undefined,
      usedMonth: undefined,
      usedTotal: undefined,
      freeRequestsLeft: undefined,
      low: false,
    })
    expect(mockGet).toHaveBeenCalledWith(`/api/channels/${encodeURIComponent('a/b')}/balance`)
  })

  it('maps total_used, used_total, and balance_adapter fields from relay balance responses', async () => {
    mockGet.mockResolvedValue({
      data: {
        kind: 'total_used',
        amount: '12.40',
        currency: 'USD',
        used_total: 12.4,
        balance_adapter: 'newapi_token',
      },
    })
    expect(await fetchBalance('ch_relay')).toEqual({
      kind: 'total_used',
      amount: '12.40',
      currency: 'USD',
      limit: undefined,
      usedMonth: undefined,
      usedTotal: 12.4,
      freeRequestsLeft: undefined,
      low: undefined,
      balanceAdapter: 'newapi_token',
    })
  })
})

describe('fetchProviderModels: a channel’s list, read by the server', () => {
  it('lists the models by ID', async () => {
    mockPost.mockResolvedValue({ data: { auth: 'ok', models: [{ id: 'b' }, { id: 'a' }] } })
    expect((await fetchProviderModels({ providerId: 'p1' })).map((m) => m.id)).toEqual(['a', 'b'])
  })

  it('a read that failed to list says why; a public list with a rejected key still lists', async () => {
    mockPost.mockResolvedValue({
      data: { auth: 'unknown', models: [], models_error: { kind: 'network' } },
    })
    await expect(fetchProviderModels({ providerId: 'p1' })).rejects.toBeInstanceOf(ChannelReadError)

    mockPost.mockResolvedValue({
      data: { auth: 'invalid', error: { kind: 'auth', status: 401 }, models: [] },
    })
    await expect(fetchProviderModels({ providerId: 'p1' })).rejects.toMatchObject({
      probe: { kind: 'auth', status: 401 },
    })

    mockPost.mockResolvedValue({
      data: { auth: 'invalid', error: { kind: 'auth', status: 401 }, models: [{ id: 'x' }] },
    })
    expect(await fetchProviderModels({ providerId: 'p1' })).toHaveLength(1)
  })

  it('an empty list with nothing wrong is an empty list', async () => {
    mockPost.mockResolvedValue({ data: { auth: 'unknown', models: [] } })
    expect(await fetchProviderModels({ providerId: 'p1' })).toEqual([])
  })
})

describe('remoteModelsError: what a failed read says', () => {
  it('by what the channel did', () => {
    const say = (kind: 'auth' | 'network' | 'region' | 'quota' | 'http', status?: number) =>
      remoteModelsError(new ChannelReadError({ kind, status }))
    expect(say('auth', 401)).toBe('渠道拒绝了 Key，请检查或更换 Key')
    expect(say('network')).toBe('连不上渠道的服务器')
    expect(say('region', 403)).toBe('渠道不接受来自服务器所在地区的请求')
    expect(say('quota', 402)).toBe('Key 有效，但余额不足')
    expect(say('http', 502)).toBe('渠道返回了错误（HTTP 502）')
    expect(say('http')).toBe('渠道返回了错误')
  })

  it('a request to the server that failed is the network’s, not the key’s', () => {
    expect(remoteModelsError(new Error('Network Error'))).not.toContain('Key')
  })
})
