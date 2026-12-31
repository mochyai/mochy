// The rules the channel pages follow, kept apart from them so they can be tested:
// what a format is called, where a format's requests go, and whether a channel can send
// now. Who a binding is and which format it starts on are the provider's (bindings.ts).
import {
  executionModeLabel,
  type ChannelBalance,
  type ChannelModel,
  type ChannelPreset,
  type ProbeResult,
  type Provider,
  type ProviderEndpoint,
  type ProviderEndpoints,
  type ProviderExecutionMode,
} from '@/features/provider/types'
import {
  cloneRoutingOverride,
  keptRoutingPolicy,
  routingPolicyProblem,
  type RoutingPolicyDraft,
} from '@/features/provider/routingPolicy'
import type { BindingRef } from '@/features/provider/bindings'
import type { UserMachine } from '@/features/machines/types'
import { modelRequestState } from '@/features/machines/utils/modelRequests'
import {
  t,
  type NamedMessageKey,
  type PlainMessageKey,
  type TranslationParams,
  type ZhMessages,
} from '@/shared/i18n'
import type { ExtractParams } from '@/shared/i18n/types'
import type { Named } from './modelMatch'
import { agoText, balanceLow, balanceSegment, money } from './channelBalance'
import { localizePresetKeyHint, presetDisplayName } from './presetDisplay'

/** Every format the server speaks today, as GET /request-formats lists them. */
export const KNOWN_FORMATS = [
  'openai',
  'openairesponses',
  'anthropic',
  'google',
  'ollama',
  'newapi',
  'openrouter',
]

const FORMAT_LABEL_KEYS: Record<string, PlainMessageKey> = {
  openai: 'settings.channels.format.openai',
}
const FORMAT_STATIC_LABELS: Record<string, string> = {
  openairesponses: 'OpenAI Responses',
  anthropic: 'Anthropic',
  google: 'Gemini',
  ollama: 'Ollama',
  newapi: 'New API',
  openrouter: 'OpenRouter',
}
const FORMAT_HINT_KEYS: Record<string, PlainMessageKey> = {
  openai: 'settings.channels.formatHint.openai',
  openairesponses: 'settings.channels.formatHint.openairesponses',
  anthropic: 'settings.channels.formatHint.anthropic',
  google: 'settings.channels.formatHint.google',
  ollama: 'settings.channels.formatHint.ollama',
  newapi: 'settings.channels.formatHint.newapi',
  openrouter: 'settings.channels.formatHint.openrouter',
}

/** A format's name; one the server adds later shows as it is sent. */
export const formatLabel = (f: string) => {
  const key = FORMAT_LABEL_KEYS[f]
  return key ? t(key) : (FORMAT_STATIC_LABELS[f] ?? f)
}
export const formatHint = (f: string) => {
  const key = FORMAT_HINT_KEYS[f]
  return key ? t(key) : ''
}

/** An ID on a channel and the model it stands for ('' none). */
export interface Attachment {
  apiId: string
  modelId: string
  /** Optional limits reported by channel probe for catalog backfill when adopting a model. */
  probed?: { contextWindow?: number; maxOutput?: number }
}

/** The host an address names, whole and in lower case; '' when it is not a URL. */
export const urlHost = (url: string) => {
  try {
    return new URL(url.trim()).hostname
  } catch {
    return ''
  }
}
/** The host as a channel is called by it, without a leading api. or www. */
export const hostName = (url: string) => urlHost(url).replace(/^(api|www)\./, '')

/**
 * Why a channel's model list cannot be read, and whether trying again may help; null when
 * it can (or is being read). fetchError: what the last read said, null when it did not fail.
 */
export const unreadReason = (baseUrl: string, fetchError: string | null, listsNone = false) => {
  if (listsNone) return { title: t('settings.channels.unreadNone'), detail: '', retry: false }
  if (!baseUrl) return { title: t('settings.channels.unreadNoUrl'), detail: '', retry: false }
  if (!hostName(baseUrl))
    return { title: t('settings.channels.unreadBadUrl'), detail: '', retry: false }
  if (fetchError)
    return { title: t('settings.channels.unreadFailed'), detail: fetchError, retry: true }
  return null
}

// --- Request addresses ---------------------------------------------------------
// The path each format's SDK appends to a Base URL (Gemini names the model and the method).
export const FORMAT_PATHS: Record<string, string> = {
  openai: '/chat/completions',
  openairesponses: '/responses',
  anthropic: '/v1/messages',
  google: '/v1beta/models/{model}:{method}',
  ollama: '/chat/completions',
  newapi: '/chat/completions',
  openrouter: '/chat/completions',
}
export const formatPath = (f: string) => FORMAT_PATHS[f] ?? '/chat/completions'
/** The model a Gemini address is previewed with when the channel serves none over it. */
export const SAMPLE_GEMINI_MODEL = 'gemini-3-pro'
const GEMINI_CALLS = [
  {
    labelKey: 'settings.channels.geminiPlain' as PlainMessageKey,
    method: 'generateContent',
    query: '',
  },
  {
    labelKey: 'settings.channels.geminiStream' as PlainMessageKey,
    method: 'streamGenerateContent',
    query: 'alt=sse',
  },
]
const trimSlash = (u: string) => u.trim().replace(/\/+$/, '')

// Go's url.Values.Encode: keys sorted, values in order, spaces as "+".
const goEncode = (q: URLSearchParams) =>
  [...new Set(q.keys())]
    .sort()
    .flatMap((k) => q.getAll(k).map((v) => `${goEscape(k)}=${goEscape(v)}`))
    .join('&')
const goEscape = (s: string) =>
  encodeURIComponent(s)
    .replace(/%20/g, '+')
    .replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`)

/**
 * A full endpoint as the server sends it: the SDK's own query parameters (Gemini's
 * streaming alt=sse) are kept unless the template sets the same name, and then the
 * whole query is written anew.
 */
const withSdkQuery = (url: string, sdkQuery: string) => {
  if (!sdkQuery) return url
  const at = url.indexOf('?')
  if (at < 0) return `${url}?${sdkQuery}`
  const hash = url.indexOf('#', at)
  const end = hash < 0 ? url.length : hash
  const query = new URLSearchParams(url.slice(at + 1, end))
  for (const [k, v] of new URLSearchParams(sdkQuery)) if (!query.has(k)) query.append(k, v)
  return `${url.slice(0, at)}?${goEncode(query)}${url.slice(end)}`
}

/** The addresses a format's requests go to: one, or Gemini's plain and streaming pair. */
export const requestUrls = (
  base: string,
  f: string,
  ep: ProviderEndpoint | undefined,
  model: string
) => {
  const full = ep?.mode === 'full'
  const template = full ? ep.url.trim() : `${trimSlash(ep?.url || base)}${formatPath(f)}`
  const filled = template.replaceAll('{model}', model)
  if (f !== 'google') return [{ label: '', url: filled }]
  return GEMINI_CALLS.map((c) => {
    const url = filled.replaceAll('{method}', c.method)
    return {
      label: t(c.labelKey),
      url: full ? withSdkQuery(url, c.query) : c.query ? `${url}?${c.query}` : url,
    }
  })
}

const ENDPOINT_TAIL = /\/chat\/completions|\/responses$|\/v1\/messages|:(stream)?generateContent/i
const REPEATED_VERSION = /(\/v\d+[a-z]*)\1\//i

/** What is wrong with a format's address: an error blocks saving, a warning only asks. */
export const endpointCheck = (
  base: string,
  f: string,
  ep: ProviderEndpoint | undefined
): { error?: string; warning?: string } => {
  const own = ep?.url.trim() ?? ''
  if (ep && !own)
    return {
      error:
        ep.mode === 'full'
          ? t('settings.channels.epFullRequired')
          : t('settings.channels.epBaseRequired'),
    }
  if (ep && !hostName(own.replaceAll('{model}', 'm').replaceAll('{method}', 'm')))
    return { error: t('settings.channels.epInvalidUrl') }
  // The server's rules (422): a Base URL takes no placeholders, {method} is Gemini's.
  if (ep?.mode === 'base' && /\{(model|method)\}/.test(own))
    return {
      error: t('settings.channels.epNoPlaceholdersInBase', {
        model: '{model}',
        method: '{method}',
      }),
    }
  if (ep?.mode === 'full' && f !== 'google' && own.includes('{method}'))
    return { error: t('settings.channels.epMethodGeminiOnly', { method: '{method}' }) }
  if (
    ep?.mode === 'full' &&
    f === 'google' &&
    !(own.includes('{model}') && own.includes('{method}'))
  )
    return {
      error: t('settings.channels.epGeminiNeedsBoth', {
        model: '{model}',
        method: '{method}',
      }),
    }
  const usedBase = ep?.mode === 'base' ? own : ep ? '' : base
  if (usedBase && ENDPOINT_TAIL.test(usedBase))
    return {
      warning: t('settings.channels.epLooksLikeFull'),
    }
  const url = requestUrls(base, f, ep, 'model')[0]?.url ?? ''
  const repeated = url.match(REPEATED_VERSION)
  if (repeated?.[1])
    return { warning: t('settings.channels.epRepeatedVersion', { segment: repeated[1] }) }
  return {}
}

/** The addresses of the formats still offered; one no longer offered is dropped. */
export const keptEndpoints = (formats: string[], endpoints: ProviderEndpoints) =>
  Object.fromEntries(
    Object.entries(endpoints).filter(([f, ep]) => ep && formats.includes(f))
  ) as ProviderEndpoints

export { keptRoutingPolicy }

// --- The channel form ------------------------------------------------------------

/** A channel's own fields as the connection form edits them. */
export interface ChannelDraft {
  name: string
  baseUrl: string
  apiKey: string
  formats: string[]
  endpoints: ProviderEndpoints
  executionMode: ProviderExecutionMode
  machineId: string
  routingPolicy: RoutingPolicyDraft
}

const copyEndpoints = (e: ProviderEndpoints): ProviderEndpoints =>
  Object.fromEntries(Object.entries(e).map(([f, ep]) => [f, ep && { ...ep }]))

/** A channel's form as saved, or a new one from a known channel's settings. */
export const draftOf = (p: Provider | ChannelPreset, name = p.name): ChannelDraft =>
  'supportedFormats' in p
    ? {
        name,
        baseUrl: p.baseUrl,
        apiKey: '',
        formats: [...p.supportedFormats],
        endpoints: copyEndpoints(p.endpoints),
        executionMode: p.executionMode,
        machineId: p.machineId,
        routingPolicy: cloneRoutingOverride(p.routingPolicy),
      }
    : {
        name,
        baseUrl: p.baseUrl,
        apiKey: '',
        formats: [...p.formats],
        endpoints: copyEndpoints(p.endpoints),
        executionMode: 'server',
        machineId: '',
        routingPolicy: {},
      }

/** The name a channel is saved with: as typed, else its address's host. */
export const channelName = (d: ChannelDraft, fallback = '') =>
  d.name.trim() || hostName(d.baseUrl) || fallback

/** Why the form cannot be saved; '' when it can. */
export const draftProblem = (d: ChannelDraft): string => {
  if (!d.baseUrl.trim() && !d.name.trim()) return t('settings.channels.draftNeedUrlOrName')
  if (d.baseUrl && !hostName(d.baseUrl)) return t('settings.channels.draftInvalidUrl')
  if (!d.formats.length) return t('settings.channels.draftNeedFormat')
  if (d.executionMode === 'machine' && !d.machineId) return t('settings.channels.draftNeedMachine')
  const bad = d.formats.find((f) => endpointCheck(d.baseUrl, f, d.endpoints[f]).error)
  if (bad)
    return t('settings.channels.draftEndpointError', {
      format: formatLabel(bad),
      error: endpointCheck(d.baseUrl, bad, d.endpoints[bad]).error ?? '',
    })
  const policyProblem = routingPolicyProblem(d.routingPolicy)
  if (policyProblem) return policyProblem
  return ''
}

// --- Whether a channel can send now ---------------------------------------------

/** The computer a channel sends from, by its name; '' when none is bound. */
export const machineName = (m: UserMachine) => m.name || m.hostname

/** Where a channel sends from: the bound computer by name, else the mode's name. */
export const executionLabel = (
  p: Pick<Provider, 'executionMode' | 'machineId'>,
  machines: UserMachine[]
) => {
  const m = p.executionMode === 'machine' && machines.find((x) => x.id === p.machineId)
  return m ? machineName(m) : executionModeLabel[p.executionMode]
}

/** The computer a channel moved to sending from one starts on: a ready one, else the first. */
export const preferredMachine = (machines: UserMachine[]) =>
  (machines.find((m) => modelRequestState(m) === 'ready') ?? machines[0])?.id ?? ''

/**
 * Why a channel's requests are skipped right now; '' when they are not. Only a channel
 * that sends from a computer can be stopped by it; before the machines have loaded
 * nothing is said.
 */
export const channelBlocked = (
  p: Pick<Provider, 'executionMode' | 'machineId'>,
  machines: UserMachine[],
  machinesLoaded: boolean
): string => {
  if (p.executionMode !== 'machine' || !machinesLoaded) return ''
  const m = machines.find((x) => x.id === p.machineId)
  if (!m) return t('settings.channels.blockedMachineRemoved')
  const state = modelRequestState(m)
  if (state === 'offline')
    return t('settings.channels.blockedMachineOffline', { name: machineName(m) })
  if (state === 'upgrade')
    return t('settings.channels.blockedMachineUpgrade', { name: machineName(m) })
  return ''
}

/**
 * Whether the channel already sends the model, under any ID. An unlinked ID that happens to
 * be the model's does not count: adding the model links it.
 */
export const hasModel = (channel: { bindings: readonly BindingRef[] }, modelId: string) =>
  channel.bindings.some((b) => b.modelId === modelId)

// --- Known channels --------------------------------------------------------------

const CJK = /[\u4e00-\u9fff]/
const LATIN = /[A-Za-z0-9]/
const gap = (a = '', b = '') =>
  (CJK.test(a) && LATIN.test(b)) || (LATIN.test(a) && CJK.test(b)) ? ' ' : ''
/**
 * Words with a channel's name put in at {name}: a space where Latin meets Chinese
 * ("连接 DeepSeek"), none between Chinese ("连接智谱") or beside English punctuation.
 */
export const named = (text: string, name: string) =>
  text
    .split('{name}')
    .reduce(
      (out, part) => `${out}${gap(out.at(-1), name[0])}${name}${gap(name.at(-1), part[0])}${part}`
    )

type ExtraNamedParams<K extends NamedMessageKey> = Exclude<ExtractParams<ZhMessages[K]>, 'name'>

/** Formats a localized message containing `{name}`, applying CJK/Latin spacing around the name. */
export function tNamed<K extends NamedMessageKey>(
  key: K,
  name: string,
  ...rest: [ExtraNamedParams<K>] extends [never]
    ? []
    : [params: { [P in ExtraNamedParams<K>]: string | number }]
): string {
  const params: TranslationParams = { ...(rest[0] ?? {}), name: '{name}' }
  return named((t as (k: NamedMessageKey, p: TranslationParams) => string)(key, params), name)
}
// The server says which known channel a saved one is (presetId); a draft is matched
// here, by the same rule: its address's host, whole.

/** The known channel an address is; undefined for any other. */
export const matchPreset = <T extends Pick<ChannelPreset, 'match'>>(
  baseUrl: string,
  presets: readonly T[]
): T | undefined => {
  const host = urlHost(baseUrl)
  return host ? presets.find((p) => p.match.includes(host)) : undefined
}

/**
 * What a key typed for a channel says: the known channel it looks like when that is
 * another one, else a note on this kind of key; null for neither. Of the prefixes that
 * fit, the longest decides.
 */
export const keyHint = (
  key: string,
  current: ChannelPreset | undefined,
  presets: readonly ChannelPreset[]
): { other: ChannelPreset } | { level: 'info' | 'warn'; text: string } | null => {
  const k = key.trim()
  if (!k) return null
  let best: { preset: ChannelPreset; length: number } | undefined
  for (const p of presets)
    for (const prefix of p.keyPrefixes)
      if (k.startsWith(prefix) && prefix.length > (best?.length ?? 0))
        best = { preset: p, length: prefix.length }
  if (best && best.preset.id !== current?.id) return { other: best.preset }
  const note = current?.keyHints.find((h) => k.startsWith(h.prefix))
  return note ? { level: note.level, text: localizePresetKeyHint(current?.id, note) } : null
}

/**
 * The models a new channel starts with checked, once its list is first read: each of the
 * user's models one listed ID surely stands for. Of several, the ID that is the model's
 * own wins, then the one that is it under a vendor/ prefix; any other tie is left to the
 * user. An ID no model of theirs stands for is never checked.
 */
export const autoSelect = (catalog: Named[], listed: readonly ChannelModel[]): Attachment[] => {
  const hits = new Map<string, string[]>()
  for (const { id, match } of listed) {
    if (match) hits.set(match, [...(hits.get(match) ?? []), id])
  }
  const bare = (id: string) => id.slice(id.lastIndexOf('/') + 1)
  return catalog.flatMap((m) => {
    const ids = hits.get(m.id) ?? []
    const [one, ...more] =
      [ids.filter((id) => id === m.id), ids.filter((id) => bare(id) === m.id), ids].find(
        (tier) => tier.length
      ) ?? []
    return one && !more.length ? [{ apiId: one, modelId: m.id }] : []
  })
}

const sameEndpoints = (a: ProviderEndpoints, b: ProviderEndpoints) => {
  const keys = new Set([...Object.keys(a), ...Object.keys(b)].filter((f) => a[f] || b[f]))
  return [...keys].every(
    (f) => a[f]?.mode === b[f]?.mode && trimSlash(a[f]?.url ?? '') === trimSlash(b[f]?.url ?? '')
  )
}

/** Whether a channel's address, formats (in order) or request addresses are not the known channel's. */
export const differsFromPreset = (
  d: Pick<ChannelDraft, 'baseUrl' | 'formats' | 'endpoints'>,
  p: ChannelPreset
) =>
  trimSlash(d.baseUrl) !== trimSlash(p.baseUrl) ||
  d.formats.join() !== p.formats.join() ||
  !sameEndpoints(keptEndpoints(d.formats, d.endpoints), p.endpoints)

/** A new channel's default name: the known channel's, numbered from 2 when it is taken. */
export const presetChannelName = (p: ChannelPreset, taken: readonly string[]) => {
  const baseName = presetDisplayName(p)
  if (!taken.includes(baseName)) return baseName
  let n = 2
  while (taken.includes(`${baseName} ${n}`)) n++
  return `${baseName} ${n}`
}

/** Where a channel's key is got: its key page, else its console. */
export const keyLink = (p: ChannelPreset) => {
  const displayName = presetDisplayName(p)
  return p.links.apiKey
    ? {
        url: p.links.apiKey,
        label: tNamed('settings.channels.keyLinkGet', displayName),
      }
    : p.links.console
      ? {
          url: p.links.console,
          label: tNamed('settings.channels.keyLinkConsole', displayName),
        }
      : null
}

/** A known channel's links, in a fixed order; at most these four. */
export const presetLinks = (p: ChannelPreset) => {
  const billing =
    p.links.billing && p.links.billing !== p.links.console && p.links.billing !== p.links.apiKey
      ? p.links.billing
      : undefined
  return [
    { label: t('settings.channels.linkApiKey'), url: p.links.apiKey },
    { label: t('settings.channels.linkBilling'), url: billing },
    { label: t('settings.channels.linkConsole'), url: p.links.console },
    { label: t('settings.channels.linkDocs'), url: p.links.docs },
  ].filter((l): l is { label: string; url: string } => !!l.url)
}

/** The line under a balance: where it is from and when, or what it is out of. */
export const balanceNote = (b: ChannelBalance, channel: string, agoMs: number) => {
  const updated = `${tNamed('settings.channels.balanceUpdatedFrom', channel)} · ${t('settings.channels.balanceUpdatedAgo', { ago: agoText(agoMs) })}`
  if (b.kind === 'account') return balanceLow(b) ? t('settings.channels.balanceLow') : updated
  if (b.kind === 'key_remaining') {
    const parts: string[] = []
    if (b.limit !== undefined)
      parts.push(t('settings.channels.balanceLimit', { amount: money(b.limit, b.currency, true) }))
    if (b.usedMonth !== undefined)
      parts.push(
        t('settings.channels.balanceMonthUsedSeg', { amount: money(b.usedMonth, b.currency) })
      )
    if (b.usedTotal !== undefined)
      parts.push(
        t('settings.channels.balanceTotalUsedSeg', { amount: money(b.usedTotal, b.currency) })
      )
    return parts.length ? parts.join(' · ') : updated
  }
  return t('settings.channels.balanceUnlimited')
}

// --- The key check on 添加渠道 ------------------------------------------------------

/** What the check line under the key does when tapped. */
export type ProbeAction = 'retry' | 'machine'

export interface ProbeLine {
  tone: 'busy' | 'ok' | 'warn'
  text: string
  action?: ProbeAction
}

const detectedSummary = (formats: readonly string[]) =>
  t('settings.channels.probeDetected', { formats: formats.map(formatLabel).join(' / ') })

/**
 * The line under a new channel's key: what checking it found. Works for both known
 * presets and custom channels (with allowKeyless for local loopback services).
 */
export const probeLine = (s: {
  preset?: ChannelPreset
  host: string
  hasKey: boolean
  allowKeyless?: boolean
  executionMode: ProviderExecutionMode
  machineOffline: boolean
  canUseMachine: boolean
  loading: boolean
  result: ProbeResult | null
  failed: boolean
}): ProbeLine | null => {
  const { preset, result } = s
  if (!s.hasKey && !s.allowKeyless) return null
  const displayName = preset
    ? presetDisplayName(preset)
    : s.host || t('settings.channels.channelFallback')
  if (s.executionMode === 'machine' && s.machineOffline)
    return { tone: 'warn', text: t('settings.channels.probeMachineOffline') }
  if (s.loading)
    return {
      tone: 'busy',
      text: tNamed('settings.channels.probeConnecting', displayName),
    }
  if (s.failed || !result)
    return {
      tone: 'warn',
      text: s.hasKey
        ? t('settings.channels.probeFailed')
        : t('settings.channels.probeConnectFailed'),
      action: 'retry',
    }
  const toMachine: ProbeAction | undefined =
    s.canUseMachine && s.executionMode !== 'machine' ? 'machine' : undefined
  const detected = !preset && result.detectedFormats?.length ? result.detectedFormats : null
  switch (result.error?.kind) {
    case 'auth':
      return {
        tone: 'warn',
        text: preset
          ? tNamed('settings.channels.probeRejected', displayName)
          : tNamed('settings.channels.probeRejectedCustom', displayName),
      }
    case 'quota':
      return { tone: 'warn', text: t('settings.channels.probeQuotaLow') }
    case 'network': {
      const from =
        s.executionMode === 'machine'
          ? t('settings.channels.probeFromMachine')
          : s.executionMode === 'client'
            ? t('settings.channels.probeFromClient')
            : t('settings.channels.probeFromServer')
      return {
        tone: 'warn',
        text: t('settings.channels.probeCannotReach', { from, host: s.host }),
        action: s.executionMode === 'machine' ? 'retry' : (toMachine ?? 'retry'),
      }
    }
    case 'region':
      return {
        tone: 'warn',
        text: tNamed('settings.channels.probeRegionBlocked', displayName),
        action: toMachine,
      }
    case 'http': {
      if (detected) break
      const base = tNamed('settings.channels.probeHttpError', displayName)
      return {
        tone: 'warn',
        text: result.error.status
          ? t('settings.channels.probeHttpErrorWithStatus', { base, status: result.error.status })
          : t('settings.channels.probeHttpErrorNoStatus', { base }),
        action: 'retry',
      }
    }
  }
  if (result.auth === 'ok') {
    if (result.balance)
      return balanceLow(result.balance)
        ? { tone: 'warn', text: t('settings.channels.probeQuotaLow') }
        : {
            tone: 'ok',
            text: detected
              ? `${t('settings.channels.probeOkBalance', { balance: balanceSegment(result.balance) })} · ${detectedSummary(detected)}`
              : t('settings.channels.probeOkBalance', {
                  balance: balanceSegment(result.balance),
                }),
          }
    if (detected) {
      return {
        tone: 'ok',
        text: result.models.length
          ? t('settings.channels.probeOkDetectedModels', {
              detected: detectedSummary(detected),
              count: result.models.length,
            })
          : t('settings.channels.probeOkDetected', { detected: detectedSummary(detected) }),
      }
    }
    return {
      tone: 'ok',
      text: t('settings.channels.probeOkModels', { count: result.models.length }),
    }
  }
  if (detected) {
    if (result.models.length) {
      return {
        tone: 'ok',
        text: t('settings.channels.probeDetectedModels', {
          detected: detectedSummary(detected),
          count: result.models.length,
        }),
      }
    }
    return {
      tone: 'ok',
      text: s.hasKey
        ? t('settings.channels.probeDetectedUnverified', { detected: detectedSummary(detected) })
        : detectedSummary(detected),
    }
  }
  if (preset?.modelList === 'none')
    return {
      tone: 'ok',
      text: tNamed('settings.channels.probeNoList', displayName),
    }
  if (!s.hasKey) {
    return {
      tone: 'ok',
      text: t('settings.channels.probeConnectedModels', { count: result.models.length }),
    }
  }
  return {
    tone: 'ok',
    text: t('settings.channels.probeModelsUnverified', { count: result.models.length }),
  }
}

export {
  agoText,
  balanceLow,
  balanceSegment,
  balanceTitle,
  modelMeta,
  money,
  officialBalance,
  rowBalance,
  type RowBalance,
} from './channelBalance'
export {
  inferKeyFormat,
  isLoopbackUrl,
  normalizeCustomBaseUrl,
  type NormalizedCustomUrl,
} from './channelFormatDetect'
