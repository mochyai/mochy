// The rules the model pages follow, kept apart from them so they can be tested: which
// channels a request for a model tries and in what order, which of them can send now,
// what keeps a model from being sent, and how its own channel order follows an ID.
import {
  officialChannelExhausted,
  type CatalogModel,
  type ChannelEntry,
  type CompactionMode,
  type ModelPreset,
  type Provider,
  type ProviderPriorityEntry,
} from '@/features/provider'
import { bindingKey, heldBy } from '@/features/provider/bindings'
import type { UserMachine } from '@/features/machines/types'
import { channelBlocked } from '@/features/settings/channels/channelRules'
import { closeness, sureMatch, type Named } from '@/features/settings/channels/modelMatch'
import { t } from '@/shared/i18n'

/** What the rules read: the channels in the order tried, the model list, the computers. */
export interface ModelWorld {
  entries: ChannelEntry[]
  catalog: CatalogModel[]
  machines: UserMachine[]
  /** Until the computers have loaded, none is said to be offline. */
  machinesLoaded: boolean
}

/** One channel a request for the model tries: under which ID, in which format. */
export interface Route {
  channelId: string
  channelName: string
  official: boolean
  /** The ID the channel is called with. */
  apiModelId: string
  format?: string
  /** Why the request skips it now; '' when it can send. */
  blocked: string
}

const routeKey = (channelId: string, apiModelId: string) => `${channelId}::${apiModelId}`
export const keyOfRoute = (r: Pick<Route, 'channelId' | 'apiModelId'>) =>
  routeKey(r.channelId, r.apiModelId)
const keyOfEntry = (p: ProviderPriorityEntry) => routeKey(p.providerId, p.apiModelId)

/**
 * The enabled channels a request for the model tries, in order, as the backend resolves
 * them: the channel list's order, or the model's own once it has one (a channel it does
 * not name goes after those it does). A channel that is configured but cannot send now
 * (its computer offline, its balance used up) is listed, marked blocked.
 */
export const routesFor = (world: ModelWorld, modelId: string): Route[] => {
  const all: Route[] = []
  for (const e of world.entries) {
    if (e.official) {
      if (e.official.models.includes(modelId))
        all.push({
          channelId: e.id,
          channelName: e.official.name,
          official: true,
          apiModelId: modelId,
          blocked: officialChannelExhausted(e.official)
            ? t('settings.models.channelBalanceExhausted')
            : '',
        })
      continue
    }
    const p = e.provider
    if (!p.enabled) continue
    const blocked = channelBlocked(p, world.machines, world.machinesLoaded)
    for (const b of p.bindings.filter((x) => x.modelId === modelId))
      all.push({
        channelId: p.id,
        channelName: p.name,
        official: false,
        apiModelId: bindingKey(b),
        format: b.supportedFormats[0] ?? p.supportedFormats[0],
        blocked,
      })
  }
  const model = world.catalog.find((m) => m.id === modelId)
  if (!model?.providerPriorityEnabled || !model.providerPriority?.length) return all
  const rank = new Map(model.providerPriority.map((p, i) => [keyOfEntry(p), i]))
  // Unnamed ones keep their order after the named: a finite rank, so the sort stays stable.
  const at = (r: Route) => rank.get(keyOfRoute(r)) ?? rank.size
  return [...all].sort((a, b) => at(a) - at(b))
}

/** The routes a request can take now: those configured, less the ones it would skip. */
export const sendableRoutes = (world: ModelWorld, modelId: string) =>
  routesFor(world, modelId).filter((r) => !r.blocked)

/** Why a request for the model cannot be sent now; '' when it can. */
export const sendProblem = (world: ModelWorld, modelId: string): string => {
  if (!world.catalog.some((m) => m.id === modelId)) return t('settings.models.deletedReselect')
  const routes = routesFor(world, modelId)
  const first = routes[0]
  if (!first) return t('settings.models.noAvailableChannel')
  if (routes.some((r) => !r.blocked)) return ''
  const channels = new Set(routes.map((r) => r.channelId))
  return channels.size > 1
    ? t('settings.models.allChannelsUnavailable', { count: channels.size })
    : t('settings.models.channelUnavailable', { name: first.channelName })
}

/** What a new agent starts on: the first model in the list that can be sent now. */
export const firstUsableModel = (world: ModelWorld) =>
  (world.catalog.find((m) => !sendProblem(world, m.id)) ?? world.catalog[0])?.id ?? ''

/** The channels a model is sent through now, by name, in order: "A · B 等 4 个". */
export const viaLabel = (routes: Route[]) => {
  const names = [...new Set(routes.map((r) => r.channelName))]
  return names.length > 3
    ? t('settings.models.viaMore', { names: names.slice(0, 3).join(' · '), count: names.length })
    : names.join(' · ')
}

// --- The model's own channel order ------------------------------------------------

/** The model's own order, as saved: the routes as they stand after a drag. */
export const priorityOf = (routes: Route[]): ProviderPriorityEntry[] =>
  routes.map((r) => ({ providerId: r.channelId, apiModelId: r.apiModelId }))

// --- A model's IDs on its channels -------------------------------------------------

/** The channel's IDs no model holds yet: those it lists, and those it holds unlinked. */
export const freeIds = (p: Provider, listed: string[]) => {
  const unlinked = p.bindings.filter((b) => !b.modelId).map(bindingKey)
  return [...new Set([...listed, ...unlinked])].filter((id) => !heldBy(p, id))
}

/**
 * The ID a channel takes for a new model, untouched: one of its own verbatim, else one
 * surely naming the model, else the model's ID.
 */
export const suggestedId = (free: string[], model: Named) =>
  free.find((id) => id === model.id) ?? free.find((id) => sureMatch(id, [model])) ?? model.id

/** An ID the channel offers a new model, and the model already holding it ('' none). */
export interface ChannelIdOption {
  id: string
  heldBy: string
}
export const channelIdOption = (p: Pick<Provider, 'bindings'>, id: string): ChannelIdOption => ({
  id,
  heldBy: heldBy(p, id)?.modelId ?? '',
})

/**
 * The IDs to choose a new model's from: what the channel lists, the IDs it already holds,
 * and the current choice, those closest to the model first (else in that order).
 */
export const channelIdOptions = (
  p: Pick<Provider, 'bindings'>,
  listed: string[],
  model: Named,
  current: string
): ChannelIdOption[] =>
  [...new Set([...listed, ...p.bindings.map(bindingKey), ...(current ? [current] : [])])]
    .map((id) => ({ option: channelIdOption(p, id), n: closeness(id, model) }))
    .sort((a, b) => b.n - a.n)
    .map((o) => o.option)

// --- The model's fields ----------------------------------------------------------

/** "128000", "128k", "1.5M" → tokens; '' → unknown (undefined); unreadable → null. */
export const parseWindow = (text: string): number | undefined | null => {
  if (!text.trim()) return undefined
  const m = /^(\d+(?:\.\d+)?)\s*([km])?$/i.exec(text.replace(/[,_\s]/g, ''))
  if (!m) return null
  const unit = m[2]?.toLowerCase() === 'm' ? 1e6 : m[2] ? 1e3 : 1
  return Math.round(Number(m[1]) * unit) || null
}

/** A window in a few characters: 128K, 1M, 1.05M, 1.5M; '' when unknown. */
export const tokensLabel = (n?: number) => {
  if (!n) return ''
  if (n >= 1_000_000) {
    if (n === 1_048_576) return '1M'
    return `${+(n / 1_000_000).toFixed(2)}M`
  }
  if (n >= 1_000) return `${Math.round(n / 1000)}K`
  return String(n)
}

/**
 * Lossless input formatting for editable token fields: uses M/K shorthand only
 * when exact so arbitrary positive integers (e.g. 123456, 1048576) round-trip
 * without silent rounding.
 */
export const tokensInputValue = (n?: number) => {
  if (!n) return ''
  if (n >= 1_000_000 && n % 100_000 === 0) return `${n / 1_000_000}M`
  if (n >= 1_000 && n % 1_000 === 0) return `${n / 1_000}K`
  return String(n)
}

const COMPACTION_PROMPT_TOKENS = 2_000
const COMPACTION_OUTPUT_RESERVE_MAX = 24_000
const COMPACTION_CEILING = 820_000

const roundCompactionThreshold = (raw: number): number => {
  if (raw <= 0) return 0
  if (raw >= 300_000) return Math.floor(raw / 5_000) * 5_000
  if (raw >= 1_000) return Math.floor(raw / 1_000) * 1_000
  return raw
}

const compactionHeadroom = (w: number, maxOutput?: number): number => {
  let reserve = Math.min(COMPACTION_OUTPUT_RESERVE_MAX, Math.floor(w / 4))
  if (maxOutput && maxOutput > 0 && maxOutput < reserve) {
    reserve = Math.floor(maxOutput)
  }
  return w - COMPACTION_PROMPT_TOKENS - reserve
}

/**
 * Automatic proactive compaction threshold matching the backend formula:
 * T_auto(W) = min(floor(0.85*W), W - 2K - O_reserve, floor(W*820K/(W+820K)))
 * where O_reserve = min(maxOutput, 24K, floor(0.25*W)) (skipping maxOutput when unknown).
 * Rounded down to 1K (or 5K when >= 300K). Returns 0 when window is unknown.
 */
export const autoCompactionThreshold = (window?: number, maxOutput?: number): number => {
  if (!window || window <= 0) return 0
  const w = Math.floor(window)
  const ratio = Math.floor((w * 85) / 100)
  const headroom = compactionHeadroom(w, maxOutput)
  const harmonic = Math.floor((w * COMPACTION_CEILING) / (w + COMPACTION_CEILING))
  return roundCompactionThreshold(Math.min(ratio, headroom, harmonic))
}

/**
 * Full-window proactive compaction threshold matching backend FullCompactionThreshold:
 * min(floor(0.85*W), W - 2K - min(24K, floor(0.25*W), maxOutput)), rounded down to 5K (>=300K)
 * or 1K (>=1K). Returns 0 when window is unknown.
 */
export const fullCompactionThreshold = (window?: number, maxOutput?: number): number => {
  if (!window || window <= 0) return 0
  const w = Math.floor(window)
  const ratio = Math.floor((w * 85) / 100)
  const headroom = compactionHeadroom(w, maxOutput)
  return roundCompactionThreshold(Math.min(ratio, headroom))
}

/**
 * Sweet-spot proactive compaction threshold matching backend SweetCompactionThreshold:
 * uses the preset's verified sweet spot (capped at full window) when the window matches,
 * otherwise falls back to autoCompactionThreshold.
 */
export const sweetCompactionThreshold = (
  window?: number,
  maxOutput?: number,
  presetWindow?: number,
  presetSweet?: number
): number => {
  if (!window || window <= 0) return 0
  const w = Math.floor(window)
  if (
    presetSweet &&
    presetSweet > 0 &&
    (!presetWindow || presetWindow <= 0 || w === Math.floor(presetWindow))
  ) {
    return Math.min(Math.floor(presetSweet), fullCompactionThreshold(w, maxOutput))
  }
  return autoCompactionThreshold(w, maxOutput)
}

/** Summary text for a built-in preset's context window and sweet-spot threshold. */
export const presetSummary = (p: Pick<ModelPreset, 'contextWindow' | 'sweetSpot'>): string => {
  if (!p.contextWindow) return ''
  const sweet = sweetCompactionThreshold(p.contextWindow, undefined, p.contextWindow, p.sweetSpot)
  return sweet
    ? t('settings.models.presetSweetSummary', {
        window: tokensLabel(p.contextWindow),
        sweet: tokensLabel(sweet),
      })
    : tokensLabel(p.contextWindow)
}

/**
 * Validates a custom compaction threshold against an optional known model window.
 * Ignored when mode is not `'custom'`.
 */
export const compactionThresholdProblem = (
  mode: CompactionMode,
  threshold: number,
  windowTokens?: number | null
): string => {
  if (mode !== 'custom') return ''
  if (!Number.isFinite(threshold) || threshold <= 0) return t('settings.models.compactionGtZero')
  if (windowTokens && windowTokens > 0 && threshold > windowTokens) {
    return t('settings.models.compactionExceedsWindow', { window: tokensLabel(windowTokens) })
  }
  return ''
}

/** Why a model ID cannot be created; '' when it can. */
export const modelIdProblem = (id: string, catalog: Pick<CatalogModel, 'id'>[]) => {
  if (!id) return t('settings.models.idRequired')
  if (/\s/.test(id)) return t('settings.models.idNoSpace')
  return catalog.some((m) => m.id === id) ? t('settings.models.idExists') : ''
}
