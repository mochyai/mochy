import { t } from '@/shared/i18n'
import type { ImageCapabilities, ModelModalities } from '@/shared/models/imageCapabilities'

export interface ProviderPriorityEntry {
  providerId: string
  apiModelId: string
}

export type CompactionMode = 'sweet' | 'full' | 'custom'

export interface CatalogModel {
  id: string
  /** Server-assigned catalog ID (mdl_...), used for catalog mutations; absent in legacy/test fixtures. */
  catalogId?: string
  /** Optimistic concurrency version from the server. */
  version?: number
  name: string
  description: string
  providerPriorityEnabled: boolean
  providerPriority?: ProviderPriorityEntry[]
  /** Context window in tokens; unset when unknown. */
  contextWindow?: number
  /** Silent probed max output tokens; never exposed as a manual input. */
  maxOutput?: number
  /** Proactive compaction strategy: sweet spot, full window, or custom threshold. */
  compactionMode?: CompactionMode
  /** Custom proactive compaction threshold in tokens; unset/0 uses the selected preset mode. */
  compactionThreshold?: number
  /** Effective proactive compaction threshold (0 when window is unknown and no custom value is set). */
  effectiveCompactionThreshold?: number
  /** Resolved sweet-spot compaction threshold in tokens (0 when window is unknown). */
  sweetCompactionThreshold?: number
  /** Resolved full-window compaction threshold in tokens (0 when window is unknown). */
  fullCompactionThreshold?: number
  /** Optional built-in model ID referenced for specs (window, sweet spot, thinking ladder, template). */
  referenceModel?: string
  /** Model-specific developer instructions appended at runtime. */
  instructions?: string
  /** Official recommended developer instructions template from the server, read-only. */
  officialInstructionsTemplate?: string
  /** The user's thinking ladder, least first; null follows the official one. */
  thinkingLevels: string[] | null
  /** The family's official ladder, read-only; null for a family the server does not know. */
  officialThinkingLevels: string[] | null
  /** Input/output modalities declared by the server; omitted means legacy text/vision LLM. */
  modalities?: ModelModalities | null
  /** Whether the model supports Agent tool calling; undefined defaults by modality. */
  supportsTools?: boolean
  /** Official image generation capabilities when output includes image; null otherwise. */
  officialImageCapabilities?: ImageCapabilities | null
  /** True when introduced solely by deployment channels (not user-created or in base catalog). */
  officialOnly?: boolean
  position: number
  createdAt: string
  updatedAt: string
}

/** A model the server knows out of the box; it joins the model list when a channel uses it. */
export interface ModelPreset {
  id: string
  name: string
  description: string
  contextWindow?: number
  /** Recommended proactive compaction sweet spot in tokens. */
  sweetSpot?: number
  /** Official recommended developer instructions template. */
  officialInstructionsTemplate?: string
  /** True when the preset's template is the server's universal default fallback. */
  officialInstructionsTemplateDefault?: boolean
  officialThinkingLevels: string[] | null
  modalities?: ModelModalities | null
  supportsTools?: boolean
  officialImageCapabilities?: ImageCapabilities | null
}

export interface ProviderModelBinding {
  modelId: string
  overrideApiId?: string
  supportedFormats: string[]
}

// Where a provider's requests are sent from: the server, the current browser,
// or one of the user's paired computers (machineId, '' outside that mode).
export type ProviderExecutionMode = 'server' | 'client' | 'machine'

export const executionModeLabel: Record<ProviderExecutionMode, string> = {
  get server() {
    return t('settings.provider.execServer')
  },
  get client() {
    return t('settings.provider.execClient')
  },
  get machine() {
    return t('settings.provider.execMachine')
  },
}

// How a provider's requests are sent: from where, and whether stored images
// go as base64 instead of links (for gateways that drop image links).
export interface ProviderExecution {
  mode: ProviderExecutionMode
  machineId: string
  inlineImages: boolean
}

/**
 * Where one request format's calls go when not at the channel's Base URL plus the
 * format's own path. base: a Base URL of its own, the path still appended; full: the
 * whole address (Gemini's with {model} and {method}).
 */
export interface ProviderEndpoint {
  mode: 'base' | 'full'
  url: string
}
export type ProviderEndpoints = Partial<Record<string, ProviderEndpoint>>

/** Effective routing policy; duration fields of 0 mean explicitly disabled. */
export interface RoutingPolicy {
  stickyTtlSec: number
  slowTtftSec: number
  slowTtftAuto: boolean
  firstFrameTimeoutSec: number
}

/** Partial routing policy override; omitted fields inherit from the lower layer. */
export interface RoutingPolicyOverride {
  stickyTtlSec?: number
  slowTtftSec?: number
  slowTtftAuto?: boolean
  firstFrameTimeoutSec?: number
}

export const DEFAULT_ROUTING_POLICY: RoutingPolicy = {
  stickyTtlSec: 300,
  slowTtftSec: 60,
  slowTtftAuto: false,
  firstFrameTimeoutSec: 300,
}

export interface Provider {
  id: string
  /** Server-assigned channel ID (ch_...), used for channel mutations; absent in legacy/test fixtures. */
  channelId?: string
  /** Optimistic concurrency version from the server. */
  version?: number
  name: string
  enabled: boolean
  executionMode: ProviderExecutionMode
  machineId: string
  inlineImages: boolean
  baseUrl: string
  hasApiKey: boolean
  supportedFormats: string[]
  /** Per-format request addresses; a format not named goes to the Base URL. */
  endpoints: ProviderEndpoints
  bindings: ProviderModelBinding[]
  position: number
  createdAt: string
  updatedAt: string
  /** The known channel its address is, worked out by the server; unset for any other. */
  presetId?: string
  /** Balance adapter resolved by the server; 'none' when confirmed unsupported. */
  balanceAdapter?: string
  /** Per-channel routing policy overrides; absent when inheriting user defaults. */
  routingPolicy?: RoutingPolicyOverride
}

export interface OfficialModelPriceTier {
  aboveTokens: number
  input: number
  cached: number
  cacheWrite?: number
  output: number
}

export interface OfficialChannelModelPrice {
  input: number
  cached: number
  cacheWrite?: number
  output: number
  search?: number
  tiers?: OfficialModelPriceTier[]
}

export type OfficialHealthStatus = 'idle' | 'healthy' | 'degraded' | 'unavailable'

export interface OfficialChannelModelHealthBucket {
  status: OfficialHealthStatus
  total: number
  succeeded: number
  failed: number
}

export interface OfficialChannelModelHealth {
  status: OfficialHealthStatus
  total: number
  succeeded: number
  failed: number
  medianTtftMs?: number
  /** Optional chronological hourly buckets covering the past 24 hours (oldest first). */
  buckets?: OfficialChannelModelHealthBucket[]
}

export interface OfficialChannelModel {
  id: string
  price: OfficialChannelModelPrice
  health: OfficialChannelModelHealth
}

// A channel the deployment runs with its own key (`managed:` + config id). The user
// cannot edit, delete or disable it, only move it among their own providers.
export interface OfficialChannel {
  id: string
  name: string
  /** Badge text next to the name (e.g. 官方); empty = no badge. */
  label: string
  /** Optional ISO 4217 display currency code reported by the server (e.g. CNY, USD). */
  currency?: string
  /** Catalog model ids it opens. */
  models: string[]
  /** Optional per-model pricing and rolling health reported by the server. */
  modelDetails?: OfficialChannelModel[]
  /** This user's balance on it in credits; null when it has no credits. */
  balance: number | null
  /** Shares the providers' position space; null = after all of the user's own. */
  position: number | null
}

export const officialChannelExhausted = (ch: OfficialChannel): boolean =>
  ch.balance !== null && ch.balance <= 0

// Why a channel cannot carry the next request right now.
export type RouteHopReason = 'machine_unavailable' | 'client_executor_unavailable'

export const routeHopReasonLabel: Record<RouteHopReason, string> = {
  get machine_unavailable() {
    return t('settings.provider.hopMachineUnavailable')
  },
  get client_executor_unavailable() {
    return t('settings.provider.hopClientUnavailable')
  },
}

/** One channel the next request for a model would try, in order. */
export interface RouteHop {
  providerId: string
  providerName: string
  executionMode: ProviderExecutionMode
  available: boolean
  reason?: RouteHopReason
  /** True when the branch stays on a recently served fallback channel within its cache TTL. */
  sticky?: boolean
  /** Remaining milliseconds before stickiness expires and routing reverts to primary order. */
  stickyExpiresInMs?: number
}

// --- Known channels: GET /channels/presets, POST /channels/probe ------------------

export type ChannelPresetGroup = 'relay' | 'cn' | 'intl'

/** Something said of one kind of key: what it is, or a risk of using it here. */
export interface KeyHintRule {
  prefix: string
  level: 'info' | 'warn'
  text: string
}

/**
 * A channel the server knows: where it is, the formats its models need, and what it
 * offers beyond that. Its address, formats and endpoints are copied into a new channel.
 */
export interface ChannelPreset {
  id: string
  name: string
  group: ChannelPresetGroup
  /** The hosts its channels are known by, matched whole. */
  match: string[]
  baseUrl: string
  /** The first is the default. */
  formats: string[]
  endpoints: ProviderEndpoints
  /** 'none': it lists no models a key can read. */
  modelList: string
  /** Which balance it reports; unset for none. */
  balance?: string
  keyPrefixes: string[]
  keyHints: KeyHintRule[]
  links: { apiKey?: string; console?: string; docs?: string; models?: string; billing?: string }
}

/** Why a read of a channel failed. */
export interface ProbeError {
  kind: 'auth' | 'network' | 'region' | 'quota' | 'http'
  status?: number
}

/** One model a channel lists, with what it says of it. Prices are per million tokens. */
export interface ChannelModel {
  /** Empty means no unique candidate. Older servers omit the field. */
  match?: string
  id: string
  name?: string
  contextWindow?: number
  maxOutput?: number
  priceIn?: number
  priceOut?: number
  priceCurrency?: string
  free?: boolean
}

/**
 * What a channel's balance endpoint says. account: the account's balance; key_remaining:
 * what is left of the key's limit; month_used / total_used: the key has no limit, its
 * monthly or cumulative spend. The amount is text, shown as it is.
 */
export interface ChannelBalance {
  kind: 'account' | 'key_remaining' | 'month_used' | 'total_used'
  amount: string
  currency: string
  limit?: number
  usedMonth?: number
  usedTotal?: number
  freeRequestsLeft?: number
  low?: boolean
  balanceAdapter?: string
}

/** One read of a channel: whether its key works, its models, its balance, and any detected protocols. */
export interface ProbeResult {
  auth: 'ok' | 'invalid' | 'unknown'
  error?: ProbeError
  models: ChannelModel[]
  modelsError?: ProbeError
  balance?: ChannelBalance
  balanceAdapter?: string
  detectedFormats?: string[]
  detectedEndpoints?: ProviderEndpoints
}

/** What is read: a saved channel (with its stored key unless one is given), or a draft. */
export type ProbeTarget =
  | { providerId: string; channelId?: string; apiKey?: string }
  | {
      baseUrl: string
      formats: string[]
      endpoints: ProviderEndpoints
      apiKey?: string
      executionMode: ProviderExecutionMode
      machineId?: string
    }
