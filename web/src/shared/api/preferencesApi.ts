import { chatApiClient } from '@/shared/api/base'

export interface UserPreferences {
  memory_enabled: boolean
  // The catalog model id that extracts and consolidates memories; '' takes
  // memory_default_model.
  memory_model: string
  // The deployment's memory model for an empty choice; '' follows each
  // conversation's own model.
  memory_default_model: string
  // RFC3339: memory upkeep is paused after failures until then; '' when not.
  memory_retry_at: string
  // Off: once a channel's retries are spent the run moves on by itself.
  manual_channel_switch: boolean
  // Owner-wide fallback image model key for generate_image; '' auto-selects.
  default_image_model: string
  // Auto-summarize and progressively update session titles in the background.
  title_summary_enabled: boolean
  // Owner-wide model key for background session title summarization; '' follows each conversation's model.
  title_summary_model: string
}

export type PreferenceTopic = 'memory' | 'model' | '*'

const MEMORY_SETTINGS_PATH = '/api/memory/settings'
const MODEL_SETTINGS_PATH = '/api/model/settings'

const requireBoolean = (value: unknown, field: string): boolean => {
  if (typeof value !== 'boolean') {
    throw new Error(`Invalid preference response: ${field} must be a boolean`)
  }
  return value
}

type MemoryPreferences = Pick<
  UserPreferences,
  'memory_enabled' | 'memory_model' | 'memory_default_model' | 'memory_retry_at'
>
interface MemorySettingsBody {
  enabled?: unknown
  model?: unknown
  default_model?: unknown
  retry_at?: unknown
}
// A server older than the model setting answers without the model fields: they
// stay unconfirmed and the switch still works. retry_at is left out whenever
// upkeep is not paused, so its absence is an answer.
const memoryPreferences = (data: MemorySettingsBody | undefined): Partial<MemoryPreferences> => {
  const prefs: Partial<MemoryPreferences> = {
    memory_enabled: requireBoolean(data?.enabled, 'enabled'),
    memory_retry_at: typeof data?.retry_at === 'string' ? data.retry_at : '',
  }
  if (typeof data?.model === 'string') prefs.memory_model = data.model
  if (typeof data?.default_model === 'string') prefs.memory_default_model = data.default_model
  return prefs
}

// Failures propagate: a defaulted value is not a server confirmation, and
// consent must never be inferred from a failed request.
export const getMemorySettings = async (): Promise<Partial<MemoryPreferences>> => {
  const response = await chatApiClient.get<MemorySettingsBody>(MEMORY_SETTINGS_PATH)
  return memoryPreferences(response.data)
}

// Sends only the fields given; the server applies them together and answers with
// the whole setting.
export const updateMemorySettings = async (
  patch: Partial<Pick<MemoryPreferences, 'memory_enabled' | 'memory_model'>>
): Promise<Partial<MemoryPreferences>> => {
  const body: { enabled?: boolean; model?: string } = {}
  if (patch.memory_enabled !== undefined) body.enabled = patch.memory_enabled
  if (patch.memory_model !== undefined) body.model = patch.memory_model
  const response = await chatApiClient.put<MemorySettingsBody>(MEMORY_SETTINGS_PATH, body)
  return memoryPreferences(response.data)
}

type ModelPreferences = Pick<
  UserPreferences,
  'manual_channel_switch' | 'default_image_model' | 'title_summary_enabled' | 'title_summary_model'
>
interface ModelSettingsBody {
  manual_channel_switch?: unknown
  default_image_model?: unknown
  title_summary_enabled?: unknown
  title_summary_model?: unknown
}
const modelPreferences = (data: ModelSettingsBody | undefined): Partial<ModelPreferences> => {
  const prefs: Partial<ModelPreferences> = {
    manual_channel_switch: requireBoolean(data?.manual_channel_switch, 'manual_channel_switch'),
  }
  if (typeof data?.default_image_model === 'string') {
    prefs.default_image_model = data.default_image_model
  }
  if (typeof data?.title_summary_enabled === 'boolean') {
    prefs.title_summary_enabled = data.title_summary_enabled
  }
  if (typeof data?.title_summary_model === 'string') {
    prefs.title_summary_model = data.title_summary_model
  }
  return prefs
}

export const getModelSettings = async (): Promise<Partial<ModelPreferences>> => {
  const response = await chatApiClient.get<ModelSettingsBody>(MODEL_SETTINGS_PATH)
  return modelPreferences(response.data)
}

export const updateModelSettings = async (
  patch: Partial<ModelPreferences>
): Promise<Partial<ModelPreferences>> => {
  const body: {
    manual_channel_switch?: boolean
    default_image_model?: string
    title_summary_enabled?: boolean
    title_summary_model?: string
  } = {}
  if (patch.manual_channel_switch !== undefined) {
    body.manual_channel_switch = patch.manual_channel_switch
  }
  if (patch.default_image_model !== undefined) {
    body.default_image_model = patch.default_image_model
  }
  if (patch.title_summary_enabled !== undefined) {
    body.title_summary_enabled = patch.title_summary_enabled
  }
  if (patch.title_summary_model !== undefined) {
    body.title_summary_model = patch.title_summary_model
  }
  const response = await chatApiClient.put<ModelSettingsBody>(MODEL_SETTINGS_PATH, body)
  return modelPreferences(response.data)
}

// Reads either one domain endpoint or both in parallel via Promise.allSettled.
// For '*', partial failures return only the fulfilled domains so callers never
// fabricate unconfirmed values; total failure rejects.
export const getPreferences = async (
  topic: PreferenceTopic = '*'
): Promise<Partial<UserPreferences>> => {
  if (topic === 'memory') {
    return getMemorySettings()
  }
  if (topic === 'model') {
    return getModelSettings()
  }
  const [memory, model] = await Promise.allSettled([getMemorySettings(), getModelSettings()])
  const confirmed: Partial<UserPreferences> = {}
  if (memory.status === 'fulfilled') Object.assign(confirmed, memory.value)
  if (model.status === 'fulfilled') Object.assign(confirmed, model.value)
  if (Object.keys(confirmed).length === 0) {
    const firstRejection = [memory, model].find((r) => r.status === 'rejected')
    throw firstRejection?.status === 'rejected'
      ? firstRejection.reason
      : new Error('Failed to load preferences')
  }
  return confirmed
}

export const updatePreferences = async (
  prefs: Partial<UserPreferences>
): Promise<Partial<UserPreferences>> => {
  const writes: Array<Promise<Partial<UserPreferences>>> = []
  if (prefs.memory_enabled !== undefined || prefs.memory_model !== undefined) {
    const { memory_enabled, memory_model } = prefs
    writes.push(updateMemorySettings({ memory_enabled, memory_model }))
  }
  if (
    prefs.manual_channel_switch !== undefined ||
    prefs.default_image_model !== undefined ||
    prefs.title_summary_enabled !== undefined ||
    prefs.title_summary_model !== undefined
  ) {
    const {
      manual_channel_switch,
      default_image_model,
      title_summary_enabled,
      title_summary_model,
    } = prefs
    writes.push(
      updateModelSettings({
        manual_channel_switch,
        default_image_model,
        title_summary_enabled,
        title_summary_model,
      })
    )
  }
  if (writes.length === 0) {
    throw new Error('No preference field set')
  }
  const settled = await Promise.all(writes)
  return Object.assign({}, ...settled) as Partial<UserPreferences>
}
