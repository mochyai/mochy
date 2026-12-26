import type {
  CatalogModel,
  CompactionMode,
  ModelPreset,
  ProviderExecutionMode,
  ProviderPriorityEntry,
  RouteHop,
  RouteHopReason,
} from '@/features/provider/types'
import type { ImageCapabilities, ModelModalities } from '@/shared/models/imageCapabilities'
import { chatApiClient } from '@/shared/api/base'
import { normalizeApiError } from '@/shared/api/errors'

// --- Native API ↔ domain mapping ---

interface ApiPriorityEntry {
  channel: string
  key?: string
  upstream: string
}

interface ApiPriority {
  enabled: boolean
  order?: ApiPriorityEntry[]
}

interface ApiCatalogModel {
  id: string
  key?: string
  scope?: string
  name: string
  description?: string
  context_window?: number
  max_output?: number
  compaction_mode?: CompactionMode
  compaction_threshold?: number
  effective_compaction_threshold?: number
  sweet_compaction_threshold?: number
  full_compaction_threshold?: number
  reference_model?: string
  instructions?: string
  official_instructions_template?: string
  thinking_levels?: string[] | null
  official_thinking_levels?: string[] | null
  modalities?: ModelModalities | null
  supports_tools?: boolean
  official_image_capabilities?: ImageCapabilities | null
  priority?: ApiPriority
  position?: number
  version?: number
  available?: boolean
  official_only?: boolean
}

const priorityFromApi = (entries?: ApiPriorityEntry[]): ProviderPriorityEntry[] | undefined => {
  if (!entries) return undefined
  return entries.map((e) => ({
    providerId: e.key || e.channel,
    apiModelId: e.upstream,
  }))
}

const fromApi = (m: ApiCatalogModel): CatalogModel => ({
  id: m.key || m.id,
  catalogId: m.id,
  version: m.version ?? 1,
  name: m.name,
  description: m.description ?? '',
  providerPriorityEnabled: m.priority?.enabled ?? false,
  providerPriority: priorityFromApi(m.priority?.order),
  contextWindow: m.context_window || undefined,
  ...(m.max_output ? { maxOutput: m.max_output } : {}),
  ...(m.compaction_mode ? { compactionMode: m.compaction_mode } : {}),
  ...(m.compaction_threshold ? { compactionThreshold: m.compaction_threshold } : {}),
  ...(typeof m.effective_compaction_threshold === 'number'
    ? { effectiveCompactionThreshold: m.effective_compaction_threshold }
    : {}),
  ...(typeof m.sweet_compaction_threshold === 'number'
    ? { sweetCompactionThreshold: m.sweet_compaction_threshold }
    : {}),
  ...(typeof m.full_compaction_threshold === 'number'
    ? { fullCompactionThreshold: m.full_compaction_threshold }
    : {}),
  ...(m.reference_model ? { referenceModel: m.reference_model } : {}),
  ...(m.instructions ? { instructions: m.instructions } : {}),
  ...(m.official_instructions_template
    ? { officialInstructionsTemplate: m.official_instructions_template }
    : {}),
  thinkingLevels: m.thinking_levels ?? null,
  officialThinkingLevels: m.official_thinking_levels ?? null,
  ...(m.modalities !== undefined ? { modalities: m.modalities } : {}),
  ...(typeof m.supports_tools === 'boolean' ? { supportsTools: m.supports_tools } : {}),
  ...(m.official_image_capabilities !== undefined
    ? { officialImageCapabilities: m.official_image_capabilities }
    : {}),
  ...(m.official_only ? { officialOnly: true } : {}),
  position: m.position ?? 0,
  createdAt: '',
  updatedAt: '',
})

// --- API functions ---

export const fetchModels = async (): Promise<CatalogModel[]> => {
  const { data } = await chatApiClient.get<ApiCatalogModel[]>('/api/models')
  return data.filter((m) => !m.official_only || Boolean(m.available)).map(fromApi)
}

export const createModel = async (req: {
  id: string
  name: string
  description?: string
  provider_priority_enabled?: boolean
  provider_priority?: { provider_id: string; api_model_id: string }[]
  context_window?: number
  max_output?: number
  compaction_mode?: CompactionMode
  compaction_threshold?: number
  reference_model?: string
  instructions?: string
  /** Unset follows the family's official ladder. */
  thinking_levels?: string[]
}): Promise<CatalogModel> => {
  const body: Record<string, unknown> = {
    key: req.id,
    name: req.name,
  }
  if (req.description !== undefined) body.description = req.description
  if (req.context_window !== undefined) body.context_window = req.context_window
  if (req.max_output !== undefined) body.max_output = req.max_output
  if (req.compaction_mode !== undefined) body.compaction_mode = req.compaction_mode
  if (req.compaction_threshold !== undefined) body.compaction_threshold = req.compaction_threshold
  if (req.reference_model !== undefined) body.reference_model = req.reference_model
  if (req.instructions !== undefined) body.instructions = req.instructions
  if (req.thinking_levels !== undefined) body.thinking_levels = req.thinking_levels
  if (req.provider_priority_enabled !== undefined || req.provider_priority !== undefined) {
    body.priority = {
      enabled: req.provider_priority_enabled ?? false,
      ...(req.provider_priority !== undefined
        ? {
            order: req.provider_priority.map((e) => ({
              channel: e.provider_id,
              upstream: e.api_model_id,
            })),
          }
        : {}),
    }
  }
  const { data } = await chatApiClient.post<ApiCatalogModel>('/api/catalog', body)
  return fromApi(data)
}

export const updateModel = async (
  id: string,
  req: {
    version?: number
    name?: string
    description?: string
    provider_priority_enabled?: boolean
    provider_priority?: ProviderPriorityEntry[]
    /** 0 clears it; undefined leaves it unchanged. */
    context_window?: number
    /** 0 clears it; undefined leaves it unchanged. */
    max_output?: number
    /** Compaction strategy; undefined leaves unchanged. */
    compaction_mode?: CompactionMode
    /** 0 resets to auto, >0 sets custom; undefined leaves unchanged. */
    compaction_threshold?: number
    /** Empty string clears it; undefined leaves unchanged. */
    reference_model?: string
    /** Empty string clears it; undefined leaves unchanged. */
    instructions?: string
    /** null goes back to the official ladder; undefined leaves it unchanged. */
    thinking_levels?: string[] | null
  }
): Promise<CatalogModel> => {
  const body: Record<string, unknown> = {
    version: req.version ?? 1,
  }
  if (req.name !== undefined) body.name = req.name
  if (req.description !== undefined) body.description = req.description
  if (req.context_window !== undefined) body.context_window = req.context_window
  if (req.max_output !== undefined) body.max_output = req.max_output
  if (req.compaction_mode !== undefined) body.compaction_mode = req.compaction_mode
  if (req.compaction_threshold !== undefined) body.compaction_threshold = req.compaction_threshold
  if (req.reference_model !== undefined) body.reference_model = req.reference_model
  if (req.instructions !== undefined) body.instructions = req.instructions
  if (req.thinking_levels !== undefined) body.thinking_levels = req.thinking_levels
  if (req.provider_priority_enabled !== undefined || req.provider_priority !== undefined) {
    const priority: Record<string, unknown> = {}
    if (req.provider_priority_enabled !== undefined) {
      priority.enabled = req.provider_priority_enabled
    }
    if (req.provider_priority !== undefined) {
      priority.order = req.provider_priority.map((e) => ({
        channel: e.providerId,
        upstream: e.apiModelId,
      }))
    }
    body.priority = priority
  }
  const { data } = await chatApiClient.patch<ApiCatalogModel>(
    `/api/catalog/${encodeURIComponent(id)}`,
    body
  )
  return fromApi(data)
}

export const deleteModel = async (id: string, version = 1): Promise<void> => {
  await chatApiClient.delete(`/api/catalog/${encodeURIComponent(id)}`, {
    params: { version },
  })
}

export const reorderModels = async (ids: string[]): Promise<void> => {
  await chatApiClient.post('/api/catalog/reorder', { ids })
}

export const resetModels = async (): Promise<CatalogModel[]> => {
  const { data } = await chatApiClient.post<ApiCatalogModel[]>('/api/catalog/reset')
  return data.filter((m) => !m.official_only || Boolean(m.available)).map(fromApi)
}

interface ApiRouteLocation {
  kind: 'server' | 'browser' | 'machine'
  machine_id?: string
}

interface ApiRouteHop {
  channel: string
  key?: string
  name: string
  upstream?: string
  location?: ApiRouteLocation
  available: boolean
  reason?: string
  sticky?: boolean
  sticky_expires_in_ms?: number
}

const VISIBLE_SKIP_REASONS = new Set<RouteHopReason>([
  'machine_unavailable',
  'client_executor_unavailable',
])

const routeModeOf = (kind?: ApiRouteLocation['kind']): ProviderExecutionMode => {
  if (kind === 'browser') return 'client'
  if (kind === 'machine') return 'machine'
  return 'server'
}

/**
 * The channels the next request for a model would try. Empty means the server's default channel.
 */
export const fetchModelRoute = async (modelId: string, branchId?: string): Promise<RouteHop[]> => {
  try {
    const url = `/api/models/${encodeURIComponent(modelId)}/route-preview`
    const { data } = branchId
      ? await chatApiClient.get<{ hops?: ApiRouteHop[] }>(url, { params: { branch: branchId } })
      : await chatApiClient.get<{ hops?: ApiRouteHop[] }>(url)
    return (data.hops ?? [])
      .filter(
        (h) => h.available || (!!h.reason && VISIBLE_SKIP_REASONS.has(h.reason as RouteHopReason))
      )
      .map((h) => ({
        providerId: h.key || h.channel,
        providerName: h.name,
        executionMode: routeModeOf(h.location?.kind),
        available: h.available,
        reason:
          h.reason && VISIBLE_SKIP_REASONS.has(h.reason as RouteHopReason)
            ? (h.reason as RouteHopReason)
            : undefined,
        ...(h.sticky ? { sticky: true } : {}),
        ...(typeof h.sticky_expires_in_ms === 'number' &&
        Number.isFinite(h.sticky_expires_in_ms) &&
        h.sticky_expires_in_ms > 0
          ? { stickyExpiresInMs: h.sticky_expires_in_ms }
          : {}),
      }))
  } catch (err) {
    const status = normalizeApiError(err).status
    if (status === 404 || status === 409) return []
    throw err
  }
}

interface ApiModelPreset {
  id: string
  name: string
  description: string
  context_window?: number
  sweet_spot?: number
  official_instructions_template?: string
  official_instructions_template_default?: boolean
  official_thinking_levels?: string[] | null
  modalities?: ModelModalities | null
  supports_tools?: boolean
  official_image_capabilities?: ImageCapabilities | null
}

/** The server's built-in catalog, in its order. */
export const fetchModelPresets = async (): Promise<ModelPreset[]> => {
  const { data } = await chatApiClient.get<ApiModelPreset[]>('/api/models/presets')
  return data.map((m) => ({
    id: m.id,
    name: m.name,
    description: m.description,
    contextWindow: m.context_window || undefined,
    ...(typeof m.sweet_spot === 'number' && m.sweet_spot > 0 ? { sweetSpot: m.sweet_spot } : {}),
    ...(m.official_instructions_template
      ? { officialInstructionsTemplate: m.official_instructions_template }
      : {}),
    ...(m.official_instructions_template_default
      ? { officialInstructionsTemplateDefault: true }
      : {}),
    officialThinkingLevels: m.official_thinking_levels ?? null,
    ...(m.modalities !== undefined ? { modalities: m.modalities } : {}),
    ...(typeof m.supports_tools === 'boolean' ? { supportsTools: m.supports_tools } : {}),
    ...(m.official_image_capabilities !== undefined
      ? { officialImageCapabilities: m.official_image_capabilities }
      : {}),
  }))
}
