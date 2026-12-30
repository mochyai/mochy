import type {
  ChannelBalance,
  ChannelPreset,
  OfficialChannel,
  OfficialChannelModel,
  OfficialChannelModelHealth,
  OfficialChannelModelHealthBucket,
  OfficialChannelModelPrice,
  OfficialModelPriceTier,
  ProbeResult,
  ProbeTarget,
  Provider,
  ProviderEndpoints,
  ProviderExecutionMode,
  ProviderModelBinding,
  RoutingPolicy,
  RoutingPolicyOverride,
} from '@/features/provider/types'
import {
  routingOverrideFromApi,
  routingOverrideToApi,
  routingPolicyFromApi,
  type ApiRoutingPolicy,
  type ApiRoutingPolicyOverride,
} from '@/features/provider/routingPolicy'
import { chatApiClient } from '@/shared/api/base'

// --- Native API ↔ domain mapping ---

interface ApiLocation {
  kind: 'server' | 'browser' | 'machine'
  machine_id?: string
}

const locationToMode = (kind?: ApiLocation['kind']): ProviderExecutionMode => {
  if (kind === 'browser') return 'client'
  if (kind === 'machine') return 'machine'
  return 'server'
}

const modeToLocation = (mode?: ProviderExecutionMode, machineId?: string): ApiLocation => {
  if (mode === 'client') return { kind: 'browser' }
  if (mode === 'machine')
    return { kind: 'machine', ...(machineId ? { machine_id: machineId } : {}) }
  return { kind: 'server' }
}

interface ApiUnlinked {
  upstream: string
  formats?: string[]
}

interface ApiChannelBinding {
  model: string
  model_key?: string
  upstream: string
  formats?: string[]
}

interface ApiChannel {
  id: string
  key?: string
  scope?: string
  name: string
  base_url: string
  format?: string
  formats?: string[]
  location?: ApiLocation
  state?: string
  version?: number
  inline_images?: boolean
  has_api_key?: boolean
  endpoints?: ProviderEndpoints
  unlinked?: ApiUnlinked[] | null
  bindings?: ApiChannelBinding[] | null
  position?: number
  preset_id?: string
  balance_adapter?: string
  routing_policy?: ApiRoutingPolicyOverride
}

const bindingsFromApi = (c: ApiChannel): ProviderModelBinding[] => {
  const unlinked: ProviderModelBinding[] = (c.unlinked ?? []).map((u) => ({
    modelId: '',
    overrideApiId: u.upstream,
    supportedFormats: u.formats ?? [],
  }))
  const linked: ProviderModelBinding[] = (c.bindings ?? []).map((b) => {
    const modelId = b.model_key || b.model
    return {
      modelId,
      ...(b.upstream && b.upstream !== modelId ? { overrideApiId: b.upstream } : {}),
      supportedFormats: b.formats ?? [],
    }
  })
  return [...unlinked, ...linked]
}

const fromApi = (c: ApiChannel): Provider => {
  const routingPolicy = routingOverrideFromApi(c.routing_policy)
  return {
    id: c.key || c.id,
    channelId: c.id,
    version: c.version ?? 1,
    name: c.name,
    enabled: c.state !== 'disabled',
    executionMode: locationToMode(c.location?.kind),
    machineId: c.location?.machine_id ?? '',
    inlineImages: c.inline_images ?? false,
    baseUrl: c.base_url,
    hasApiKey: c.has_api_key ?? false,
    supportedFormats: c.formats?.length ? c.formats : c.format ? [c.format] : [],
    endpoints: c.endpoints ?? {},
    bindings: bindingsFromApi(c),
    position: c.position ?? 0,
    createdAt: '',
    updatedAt: '',
    ...(c.preset_id ? { presetId: c.preset_id } : {}),
    ...(c.balance_adapter ? { balanceAdapter: c.balance_adapter } : {}),
    ...(routingPolicy ? { routingPolicy } : {}),
  }
}

// --- API functions ---

export const fetchProviders = async (): Promise<Provider[]> => {
  const { data } = await chatApiClient.get<ApiChannel[]>('/api/channels')
  return data.map(fromApi)
}

export const createProvider = async (req: {
  id: string
  name: string
  enabled?: boolean
  execution_mode?: ProviderExecutionMode
  machine_id?: string
  inline_images?: boolean
  base_url: string
  api_key?: string
  supported_formats: string[]
  endpoints?: ProviderEndpoints
  routing_policy?: ApiRoutingPolicyOverride
  balance_adapter?: string
}): Promise<Provider> => {
  const body: Record<string, unknown> = {
    client_key: req.id,
    name: req.name,
    base_url: req.base_url,
    formats: req.supported_formats,
    location: modeToLocation(req.execution_mode, req.machine_id),
    inline_images: req.inline_images ?? false,
    ...(req.enabled !== undefined ? { enabled: req.enabled } : {}),
    ...(req.endpoints !== undefined ? { endpoints: req.endpoints } : {}),
    ...(req.routing_policy !== undefined ? { routing_policy: req.routing_policy } : {}),
    ...(req.balance_adapter !== undefined ? { balance_adapter: req.balance_adapter } : {}),
    ...(req.api_key ? { key: { plain: req.api_key } } : { no_key: true }),
  }
  const { data } = await chatApiClient.post<ApiChannel>('/api/channels', body)
  return fromApi(data)
}

export const updateProvider = async (
  id: string,
  req: {
    version?: number
    name?: string
    enabled?: boolean
    execution_mode?: ProviderExecutionMode
    machine_id?: string
    inline_images?: boolean
    base_url?: string
    api_key?: string
    supported_formats?: string[]
    endpoints?: ProviderEndpoints
    routing_policy?: ApiRoutingPolicyOverride
  }
): Promise<Provider> => {
  const body: Record<string, unknown> = {
    version: req.version ?? 1,
  }
  if (req.name !== undefined) body.name = req.name
  if (req.enabled !== undefined) body.enabled = req.enabled
  if (req.execution_mode !== undefined || req.machine_id !== undefined) {
    const mode = req.execution_mode ?? (req.machine_id !== undefined ? 'machine' : 'server')
    body.location = modeToLocation(mode, req.machine_id)
  }
  if (req.inline_images !== undefined) body.inline_images = req.inline_images
  if (req.base_url !== undefined) body.endpoint = { base_url: req.base_url }
  if (req.supported_formats !== undefined) body.formats = req.supported_formats
  if (req.endpoints !== undefined) body.endpoints = req.endpoints
  if (req.routing_policy !== undefined) body.routing_policy = req.routing_policy
  if (req.api_key !== undefined) {
    if (req.api_key === '') body.clear_key = true
    else body.key = { plain: req.api_key }
  }
  const { data } = await chatApiClient.patch<ApiChannel>(
    `/api/channels/${encodeURIComponent(id)}`,
    body
  )
  return fromApi(data)
}

export const getRoutingPolicy = async (): Promise<RoutingPolicy> => {
  const { data } = await chatApiClient.get<ApiRoutingPolicy>('/api/routing-policy')
  return routingPolicyFromApi(data)
}

export const updateRoutingPolicy = async (patch: RoutingPolicyOverride): Promise<RoutingPolicy> => {
  const { data } = await chatApiClient.put<ApiRoutingPolicy>(
    '/api/routing-policy',
    routingOverrideToApi(patch)
  )
  return routingPolicyFromApi(data)
}

export const deleteProvider = async (id: string, version = 1): Promise<void> => {
  await chatApiClient.delete(`/api/channels/${encodeURIComponent(id)}`, {
    params: { version },
  })
}

export const reorderProviders = async (ids: string[]): Promise<void> => {
  await chatApiClient.post('/api/channels/reorder', { ids })
}

interface ApiOfficialPriceTier {
  above_tokens: number
  input?: number
  cached?: number
  cache_write?: number
  output?: number
}

interface ApiOfficialChannelModelPrice {
  input?: number
  cached?: number
  cache_write?: number
  output?: number
  search?: number
  tiers?: ApiOfficialPriceTier[]
}

interface ApiOfficialChannelModelHealthBucket {
  status?: OfficialChannelModelHealth['status']
  total?: number
  succeeded?: number
  failed?: number
}

interface ApiOfficialChannelModelHealth {
  status?: OfficialChannelModelHealth['status']
  total?: number
  succeeded?: number
  failed?: number
  median_ttft_ms?: number
  buckets?: ApiOfficialChannelModelHealthBucket[]
}

interface ApiOfficialChannelModel {
  id: string
  price?: ApiOfficialChannelModelPrice
  health?: ApiOfficialChannelModelHealth
}

interface ApiOfficialChannel {
  id: string
  name: string
  label: string
  currency?: string
  models?: string[]
  model_details?: ApiOfficialChannelModel[] | null
  balance: number | null
  position: number | null
}

const OFFICIAL_HEALTH_STATUSES = new Set<OfficialChannelModelHealth['status']>([
  'idle',
  'healthy',
  'degraded',
  'unavailable',
])

const officialPriceTiersFromApi = (
  tiers?: ApiOfficialPriceTier[]
): OfficialModelPriceTier[] | undefined => {
  if (!Array.isArray(tiers) || tiers.length === 0) return undefined
  return tiers.map((t) => ({
    aboveTokens: t.above_tokens,
    input: t.input ?? 0,
    cached: t.cached ?? 0,
    output: t.output ?? 0,
    ...(t.cache_write != null ? { cacheWrite: t.cache_write } : {}),
  }))
}

const officialChannelModelFromApi = (m: ApiOfficialChannelModel): OfficialChannelModel => {
  const tiers = officialPriceTiersFromApi(m.price?.tiers)
  const price: OfficialChannelModelPrice = {
    input: m.price?.input ?? 0,
    cached: m.price?.cached ?? 0,
    output: m.price?.output ?? 0,
    ...(m.price?.cache_write != null ? { cacheWrite: m.price.cache_write } : {}),
    ...(m.price?.search != null ? { search: m.price.search } : {}),
    ...(tiers ? { tiers } : {}),
  }
  const status =
    m.health?.status && OFFICIAL_HEALTH_STATUSES.has(m.health.status) ? m.health.status : 'idle'
  const buckets: OfficialChannelModelHealthBucket[] | undefined = Array.isArray(m.health?.buckets)
    ? m.health.buckets.map((b) => ({
        status: b.status && OFFICIAL_HEALTH_STATUSES.has(b.status) ? b.status : 'idle',
        total: b.total ?? 0,
        succeeded: b.succeeded ?? 0,
        failed: b.failed ?? 0,
      }))
    : undefined
  const health: OfficialChannelModelHealth = {
    status,
    total: m.health?.total ?? 0,
    succeeded: m.health?.succeeded ?? 0,
    failed: m.health?.failed ?? 0,
    ...(m.health?.median_ttft_ms != null ? { medianTtftMs: m.health.median_ttft_ms } : {}),
    ...(buckets && buckets.length > 0 ? { buckets } : {}),
  }
  return { id: m.id, price, health }
}

const officialChannelFromApi = (c: ApiOfficialChannel): OfficialChannel => {
  const currency = typeof c.currency === 'string' ? c.currency.trim() : ''
  return {
    id: c.id,
    name: c.name,
    label: c.label,
    ...(currency ? { currency } : {}),
    models: c.models ?? [],
    balance: c.balance,
    position: c.position,
    ...(Array.isArray(c.model_details)
      ? { modelDetails: c.model_details.map(officialChannelModelFromApi) }
      : {}),
  }
}

export const fetchOfficialChannels = async (): Promise<OfficialChannel[]> => {
  const { data } = await chatApiClient.get<{ channels: ApiOfficialChannel[] }>(
    '/api/channels/official'
  )
  return (data.channels ?? []).map(officialChannelFromApi)
}

export const resetProviders = async (): Promise<Provider[]> => {
  const { data } = await chatApiClient.post<ApiChannel[]>('/api/channels/reset')
  return data.map(fromApi)
}

export interface BindingTarget {
  channelId?: string
  channelVersion?: number
  catalogId?: string
  modelVersion?: number
}

export interface BindingVersionResult {
  version?: number
}

export const addBinding = async (
  providerId: string,
  req: { model_id: string; override_api_id?: string; supported_formats?: string[] },
  target: BindingTarget = {}
): Promise<BindingVersionResult> => {
  const channelId = target.channelId ?? providerId
  if (req.model_id === '') {
    const { data } = await chatApiClient.post<{ version?: number }>(
      `/api/channels/${encodeURIComponent(channelId)}/unlinked`,
      {
        version: target.channelVersion ?? 1,
        upstream: req.override_api_id ?? '',
        ...(req.supported_formats !== undefined ? { formats: req.supported_formats } : {}),
      }
    )
    return { version: data?.version }
  }
  const catalogId = target.catalogId ?? req.model_id
  const { data } = await chatApiClient.post<{ version?: number }>(
    `/api/catalog/${encodeURIComponent(catalogId)}/bind`,
    {
      version: target.modelVersion ?? 1,
      channel: channelId,
      upstream: req.override_api_id || req.model_id,
      ...(req.supported_formats !== undefined ? { formats: req.supported_formats } : {}),
    }
  )
  return { version: data?.version }
}

interface BindingSide {
  model: string
  upstream: string
  version: number
}

export const replaceBinding = async (
  channel: string,
  edit: { from: BindingSide; to: BindingSide; formats: string[] }
) => {
  const { data } = await chatApiClient.put<{ from_version: number; to_version: number }>(
    `/api/channels/${encodeURIComponent(channel)}/binding`,
    edit
  )
  return data
}

export const updateBinding = async (
  providerId: string,
  modelId: string,
  overrideApiId: string,
  req: { supported_formats?: string[] },
  target: BindingTarget = {}
): Promise<BindingVersionResult> => {
  const channelId = target.channelId ?? providerId
  if (modelId === '') {
    const { data } = await chatApiClient.put<{ version?: number }>(
      `/api/channels/${encodeURIComponent(channelId)}/unlinked`,
      {
        version: target.channelVersion ?? 1,
        upstream: overrideApiId,
        formats: req.supported_formats ?? [],
      }
    )
    return { version: data?.version }
  }
  const catalogId = target.catalogId ?? modelId
  const { data } = await chatApiClient.put<{ version?: number }>(
    `/api/catalog/${encodeURIComponent(catalogId)}/bindings`,
    {
      version: target.modelVersion ?? 1,
      channel: channelId,
      upstream: overrideApiId || modelId,
      formats: req.supported_formats ?? [],
    }
  )
  return { version: data?.version }
}

export const deleteBinding = async (
  providerId: string,
  modelId: string,
  overrideApiId?: string,
  target: BindingTarget = {}
): Promise<BindingVersionResult> => {
  const channelId = target.channelId ?? providerId
  if (modelId === '') {
    const { data } = await chatApiClient.delete<{ version?: number }>(
      `/api/channels/${encodeURIComponent(channelId)}/unlinked`,
      {
        params: {
          version: target.channelVersion ?? 1,
          upstream: overrideApiId ?? '',
        },
      }
    )
    return { version: data?.version }
  }
  const catalogId = target.catalogId ?? modelId
  const { data } = await chatApiClient.post<{ version?: number }>(
    `/api/catalog/${encodeURIComponent(catalogId)}/unbind`,
    {
      version: target.modelVersion ?? 1,
      channel: channelId,
      upstream: overrideApiId || modelId,
    }
  )
  return { version: data?.version }
}

export const fetchRequestFormats = async (): Promise<string[]> => {
  const { data } = await chatApiClient.get<{ formats: string[] }>('/api/request-formats')
  return data.formats
}

// --- Known channels -------------------------------------------------------------

interface ApiPreset {
  id: string
  name: string
  group: ChannelPreset['group']
  match: string[]
  base_url: string
  formats: string[]
  endpoints?: ProviderEndpoints
  model_list: string
  balance?: string
  key_prefixes?: string[]
  key_hints?: ChannelPreset['keyHints']
  links?: { api_key?: string; console?: string; docs?: string; models?: string; billing?: string }
}

const presetFromApi = (p: ApiPreset): ChannelPreset => ({
  id: p.id,
  name: p.name,
  group: p.group,
  match: p.match,
  baseUrl: p.base_url,
  formats: p.formats,
  endpoints: p.endpoints ?? {},
  modelList: p.model_list,
  balance: p.balance,
  keyPrefixes: p.key_prefixes ?? [],
  keyHints: p.key_hints ?? [],
  links: {
    apiKey: p.links?.api_key,
    console: p.links?.console,
    docs: p.links?.docs,
    models: p.links?.models,
    billing: p.links?.billing,
  },
})

export const fetchProviderPresets = async (): Promise<ChannelPreset[]> => {
  const { data } = await chatApiClient.get<ApiPreset[]>('/api/channels/presets')
  return data.map(presetFromApi)
}

interface ApiBalance {
  kind: ChannelBalance['kind']
  amount: string
  currency: string
  limit?: number
  used_month?: number
  used_total?: number
  free_requests_left?: number
  low?: boolean
  balance_adapter?: string
}

const balanceFromApi = (b: ApiBalance): ChannelBalance => ({
  kind: b.kind,
  amount: b.amount,
  currency: b.currency,
  limit: b.limit,
  usedMonth: b.used_month,
  usedTotal: b.used_total,
  freeRequestsLeft: b.free_requests_left,
  low: b.low,
  ...(b.balance_adapter ? { balanceAdapter: b.balance_adapter } : {}),
})

interface ApiProbe {
  auth: ProbeResult['auth']
  error?: ProbeResult['error']
  models?: {
    id: string
    match?: string
    name?: string
    context_window?: number
    max_output?: number
    price_in?: number
    price_out?: number
    price_currency?: string
    free?: boolean
  }[]
  models_error?: ProbeResult['modelsError']
  balance?: ApiBalance
  balance_adapter?: string
  detected_formats?: string[]
  detected_endpoints?: ProviderEndpoints
}

// A draft's key goes in the body, never the URL.
const probeBody = (t: ProbeTarget) =>
  'providerId' in t
    ? {
        ...(t.channelId ? { channel: t.channelId } : { key: t.providerId }),
        api_key: t.apiKey || undefined,
      }
    : {
        base_url: t.baseUrl,
        formats: t.formats,
        endpoints: t.endpoints,
        api_key: t.apiKey || undefined,
        location: modeToLocation(t.executionMode, t.machineId),
      }

/** Reads a channel through the server: its key, its models and its balance at once. */
export const probeChannel = async (t: ProbeTarget, signal?: AbortSignal): Promise<ProbeResult> => {
  const { data } = await chatApiClient.post<ApiProbe>('/api/channels/probe', probeBody(t), {
    signal,
  })
  return {
    auth: data.auth,
    error: data.error,
    models: (data.models ?? []).map((m) => ({
      id: m.id,
      match: m.match,
      name: m.name,
      contextWindow: m.context_window,
      maxOutput: m.max_output,
      priceIn: m.price_in,
      priceOut: m.price_out,
      priceCurrency: m.price_currency,
      free: m.free,
    })),
    modelsError: data.models_error,
    balance: data.balance ? balanceFromApi(data.balance) : undefined,
    balanceAdapter: data.balance_adapter,
    ...(data.detected_formats?.length ? { detectedFormats: data.detected_formats } : {}),
    ...(data.detected_endpoints && Object.keys(data.detected_endpoints).length
      ? { detectedEndpoints: data.detected_endpoints }
      : {}),
  }
}

export const matchUpstream = async (upstream: string) => {
  const { data } = await chatApiClient.post<{ match: string }>('/api/models/match', { upstream })
  return data.match
}

export const fetchBalance = async (id: string): Promise<ChannelBalance> => {
  const { data } = await chatApiClient.get<ApiBalance>(
    `/api/channels/${encodeURIComponent(id)}/balance`
  )
  return balanceFromApi(data)
}
