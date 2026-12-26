// The rules the channel pages follow, kept apart from them so they can be tested:
// what a format is called, where a format's requests go, and whether a channel can send
// now. Who a binding is and which format it starts on are the provider's (bindings.ts).
import {
  executionModeLabel,
  officialChannelExhausted,
  type ChannelBalance,
  type ChannelModel,
  type ChannelPreset,
  type OfficialChannel,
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
import { tokensLabel } from '@/features/settings/models/modelRules'
import type { Named } from './modelMatch'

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

const FORMAT_LABELS: Record<string, string> = {
  openai: 'OpenAI 兼容',
  openairesponses: 'OpenAI Responses',
  anthropic: 'Anthropic',
  google: 'Gemini',
  ollama: 'Ollama',
  newapi: 'New API',
  openrouter: 'OpenRouter',
}
const FORMAT_HINTS: Record<string, string> = {
  openai: 'Chat Completions，适用于多数中转站与官方 API',
  openairesponses: 'OpenAI 的 Responses 接口',
  anthropic: 'Claude 的 Messages 接口',
  google: 'Gemini 的 generateContent 接口',
  ollama: '本地 Ollama 服务',
  newapi: 'New API / One API 网关',
  openrouter: 'OpenRouter',
}
/** A format's name; one the server adds later shows as it is sent. */
export const formatLabel = (f: string) => FORMAT_LABELS[f] ?? f
export const formatHint = (f: string) => FORMAT_HINTS[f] ?? ''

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
  if (listsNone) return { title: '此渠道不提供可读的模型列表', detail: '', retry: false }
  if (!baseUrl) return { title: '填写 Base URL 后可读取此渠道的模型', detail: '', retry: false }
  if (!hostName(baseUrl))
    return { title: 'Base URL 格式无效，修正后可读取此渠道的模型', detail: '', retry: false }
  if (fetchError) return { title: '未能读取此渠道的模型列表', detail: fetchError, retry: true }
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
  { label: '普通', method: 'generateContent', query: '' },
  { label: '流式', method: 'streamGenerateContent', query: 'alt=sse' },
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
      label: c.label,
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
    return { error: ep.mode === 'full' ? '请填写完整请求地址' : '请填写此格式的 Base URL' }
  if (ep && !hostName(own.replaceAll('{model}', 'm').replaceAll('{method}', 'm')))
    return { error: '地址格式无效' }
  // The server's rules (422): a Base URL takes no placeholders, {method} is Gemini's.
  if (ep?.mode === 'base' && /\{(model|method)\}/.test(own))
    return { error: 'Base URL 不能包含 {model} 或 {method}；需要占位符时请选择「完整端点」' }
  if (ep?.mode === 'full' && f !== 'google' && own.includes('{method}'))
    return { error: '{method} 仅用于 Gemini 格式' }
  if (
    ep?.mode === 'full' &&
    f === 'google' &&
    !(own.includes('{model}') && own.includes('{method}'))
  )
    return { error: 'Gemini 的完整端点需包含 {model} 与 {method}：普通请求与流式请求地址不同' }
  const usedBase = ep?.mode === 'base' ? own : ep ? '' : base
  if (usedBase && ENDPOINT_TAIL.test(usedBase))
    return {
      warning: 'Base URL 疑似完整端点，系统仍会拼接路径；如需填写完整地址，请选择「完整端点」',
    }
  const url = requestUrls(base, f, ep, 'model')[0]?.url ?? ''
  const repeated = url.match(REPEATED_VERSION)
  if (repeated) return { warning: `地址中 ${repeated[1]} 重复出现，请确认中转站确需如此` }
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
  if (!d.baseUrl.trim() && !d.name.trim()) return '填写 Base URL 或名称'
  if (d.baseUrl && !hostName(d.baseUrl)) return 'Base URL 格式无效'
  if (!d.formats.length) return '请至少选择一种接口格式'
  if (d.executionMode === 'machine' && !d.machineId) return '请选择发送请求的电脑'
  const bad = d.formats.find((f) => endpointCheck(d.baseUrl, f, d.endpoints[f]).error)
  if (bad)
    return `${formatLabel(bad)} 的请求地址：${endpointCheck(d.baseUrl, bad, d.endpoints[bad]).error}`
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
  if (!m) return '绑定的电脑已移除'
  const state = modelRequestState(m)
  if (state === 'offline') return `${machineName(m)} 离线`
  if (state === 'upgrade') return `${machineName(m)} 需升级客户端`
  return ''
}

/**
 * Whether the channel already sends the model, under any ID. An unlinked ID that happens to
 * be the model's does not count: adding the model links it.
 */
export const hasModel = (channel: { bindings: readonly BindingRef[] }, modelId: string) =>
  channel.bindings.some((b) => b.modelId === modelId)

// --- Known channels --------------------------------------------------------------

const LATIN = /[A-Za-z0-9]/
const TIGHT = /[\s，。、：；？！…（）·“”]/
const gap = (a = '', b = '') =>
  a && b && !TIGHT.test(a) && !TIGHT.test(b) && LATIN.test(a) !== LATIN.test(b) ? ' ' : ''
/**
 * Words with a channel's name put in at {name}: a space where Latin meets Chinese
 * ("连接 DeepSeek"), none between Chinese ("连接智谱").
 */
export const named = (text: string, name: string) =>
  text
    .split('{name}')
    .reduce(
      (out, part) => `${out}${gap(out.at(-1), name[0])}${name}${gap(name.at(-1), part[0])}${part}`
    )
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
  return note ? { level: note.level, text: note.text } : null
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
  if (!taken.includes(p.name)) return p.name
  let n = 2
  while (taken.includes(`${p.name} ${n}`)) n++
  return `${p.name} ${n}`
}

/** Where a channel's key is got: its key page, else its console. */
export const keyLink = (p: ChannelPreset) =>
  p.links.apiKey
    ? { url: p.links.apiKey, label: named('还没有 Key？去{name}获取', p.name) }
    : p.links.console
      ? { url: p.links.console, label: named('还没有 Key？去{name}控制台', p.name) }
      : null

/** A known channel's links, in a fixed order; at most these four. */
export const presetLinks = (p: ChannelPreset) => {
  const billing =
    p.links.billing && p.links.billing !== p.links.console && p.links.billing !== p.links.apiKey
      ? p.links.billing
      : undefined
  return [
    { label: '获取 Key', url: p.links.apiKey },
    { label: '账单', url: billing },
    { label: '控制台', url: p.links.console },
    { label: '文档', url: p.links.docs },
  ].filter((l): l is { label: string; url: string } => !!l.url)
}

// --- What a channel's balance and models say ---------------------------------------

const SYMBOLS: Record<string, string> = { CNY: '¥', USD: '$' }
const isSpendKind = (k: ChannelBalance['kind']) => k === 'month_used' || k === 'total_used'
const KEY_SCOPED_ADAPTERS = new Set([
  'openrouter_key',
  'newapi_token',
  'litellm_key',
  'crs_stats',
  'billing_compat',
])

const currencySymbol = (currency: string) => SYMBOLS[currency] ?? `${currency} `

/** An amount in its currency: ¥79.37, $7.60; one the channel gave as text is kept as it is. */
export const money = (amount: number | string, currency: string, whole = false) => {
  const symbol = currencySymbol(currency)
  if (typeof amount === 'string') return `${symbol}${amount}`
  return `${symbol}${whole && Number.isInteger(amount) ? amount : amount.toFixed(2)}`
}

/** Whether a balance is spent: as the channel says, or nothing left. */
export const balanceLow = (b: ChannelBalance) =>
  !!b.low || (!isSpendKind(b.kind) && Number(b.amount) <= 0)

/** A balance in a few words: 余额 ¥79.37, Key 剩余 $7.60, 本月已用 $2.40, 累计已用 $12.40. */
export const balanceSegment = (b: ChannelBalance) => {
  const amount = money(b.amount, b.currency)
  if (b.kind === 'account') return `余额 ${amount}`
  if (b.kind === 'key_remaining') return `Key 剩余 ${amount}`
  if (b.kind === 'total_used') return `累计已用 ${amount}`
  return `本月已用 ${amount}`
}

/** The server's own channel's balance as any channel's: an account in CNY, spent when used up. */
export const officialBalance = (ch: OfficialChannel): ChannelBalance | null =>
  ch.balance === null
    ? null
    : {
        kind: 'account',
        amount: ch.balance.toFixed(2),
        currency: 'CNY',
        low: officialChannelExhausted(ch),
      }

/** What a channel row shows beside its switch, and what its hover and screen reader say. */
export interface RowBalance {
  text: string
  low: boolean
  label: string
}
/**
 * What is left to spend, as a bare amount, the same for every channel. Spending (a key
 * without a limit) is no balance and is not shown there; the channel's card says it.
 */
export const rowBalance = (b: ChannelBalance): RowBalance | undefined => {
  if (isSpendKind(b.kind)) return undefined
  const text = money(b.amount, b.currency)
  const low = balanceLow(b)
  return { text, low, label: low ? `余额不足 ${text}` : balanceSegment(b) }
}

/**
 * What a balance card is titled, known before it is read from the channel's kind of
 * balance: a key's limit or an account's; a key read to have none says what it spent.
 */
export const balanceTitle = (adapter: string | undefined, b: ChannelBalance | null) => {
  if (b) {
    if (b.kind === 'month_used') return '本月已用'
    if (b.kind === 'total_used') return '累计已用'
    if (b.kind === 'key_remaining') return 'Key 剩余额度'
    return '账户余额'
  }
  return adapter && KEY_SCOPED_ADAPTERS.has(adapter) ? 'Key 剩余额度' : '账户余额'
}

/** How long ago a read was, in a few words. */
export const agoText = (ms: number) => {
  const minutes = Math.floor(ms / 60000)
  if (minutes < 1) return '刚刚'
  if (minutes < 60) return `${minutes} 分钟前`
  return `${Math.floor(minutes / 60)} 小时前`
}

/** The line under a balance: where it is from and when, or what it is out of. */
export const balanceNote = (b: ChannelBalance, channel: string, agoMs: number) => {
  const updated = `${named('来自{name}', channel)} · ${agoText(agoMs)}更新`
  if (b.kind === 'account') return balanceLow(b) ? '余额不足' : updated
  if (b.kind === 'key_remaining') {
    const parts: string[] = []
    if (b.limit !== undefined) parts.push(`上限 ${money(b.limit, b.currency, true)}`)
    if (b.usedMonth !== undefined) parts.push(`本月已用 ${money(b.usedMonth, b.currency)}`)
    if (b.usedTotal !== undefined) parts.push(`累计已用 ${money(b.usedTotal, b.currency)}`)
    return parts.length ? parts.join(' · ') : updated
  }
  return '这把 Key 没设额度上限'
}

const price = (n: number, currency = 'USD') => `${currencySymbol(currency)}${+n.toPrecision(3)}`

/** What a listed model says of itself, in one line: its window and its price; '' for nothing. */
export const modelMeta = (m: ChannelModel) => {
  const parts: string[] = []
  if (m.contextWindow) parts.push(`${tokensLabel(m.contextWindow)} 上下文`)
  if (m.free || (m.priceIn === 0 && m.priceOut === 0)) parts.push('免费')
  else if (m.priceIn !== undefined && m.priceOut !== undefined) {
    const currency = m.priceCurrency || 'USD'
    parts.push(`${price(m.priceIn, currency)} / ${price(m.priceOut, currency)} 每百万 tokens`)
  }
  return parts.join(' · ')
}

// --- The key check on 添加渠道 ------------------------------------------------------

/** What the check line under the key does when tapped. */
export type ProbeAction = 'retry' | 'machine'

export interface ProbeLine {
  tone: 'busy' | 'ok' | 'warn'
  text: string
  action?: ProbeAction
}

/**
 * The line under a new channel's key: what checking it found. machine: whether a
 * computer is paired (it can send instead); machineOffline: the draft sends from one
 * that is not online now. null: nothing to say (no key yet).
 */
export const probeLine = (s: {
  preset: ChannelPreset
  host: string
  hasKey: boolean
  executionMode: ProviderExecutionMode
  machineOffline: boolean
  canUseMachine: boolean
  loading: boolean
  result: ProbeResult | null
  failed: boolean
}): ProbeLine | null => {
  const { preset, result } = s
  if (!s.hasKey) return null
  if (s.executionMode === 'machine' && s.machineOffline)
    return { tone: 'warn', text: '你的电脑不在线，连上后会自动检测。' }
  if (s.loading) return { tone: 'busy', text: named('正在连接{name}…', preset.name) }
  if (s.failed || !result) return { tone: 'warn', text: '未能检测这个 Key。', action: 'retry' }
  const toMachine: ProbeAction | undefined =
    s.canUseMachine && s.executionMode !== 'machine' ? 'machine' : undefined
  switch (result.error?.kind) {
    case 'auth':
      return {
        tone: 'warn',
        text: named('{name}拒绝了这个 Key，检查是否复制完整，或去控制台重新创建。', preset.name),
      }
    case 'quota':
      return { tone: 'warn', text: 'Key 有效，但余额不足。' }
    case 'network': {
      const from =
        s.executionMode === 'machine'
          ? '你的电脑'
          : s.executionMode === 'client'
            ? '浏览器'
            : '服务器'
      return {
        tone: 'warn',
        text: `${from}连不上 ${s.host}。`,
        action: s.executionMode === 'machine' ? 'retry' : (toMachine ?? 'retry'),
      }
    }
    case 'region':
      return {
        tone: 'warn',
        text: named('{name}不接受来自服务器所在地区的请求。', preset.name),
        action: toMachine,
      }
    case 'http':
      return {
        tone: 'warn',
        text: `${named('{name}返回了错误', preset.name)}${result.error.status ? `（HTTP ${result.error.status}）` : ''}。`,
        action: 'retry',
      }
  }
  if (result.auth === 'ok') {
    if (result.balance)
      return balanceLow(result.balance)
        ? { tone: 'warn', text: 'Key 有效，但余额不足。' }
        : { tone: 'ok', text: `Key 可用 · ${balanceSegment(result.balance)}` }
    return { tone: 'ok', text: `Key 可用 · 渠道有 ${result.models.length} 个模型` }
  }
  if (preset.modelList === 'none')
    return {
      tone: 'ok',
      text: named('{name}不提供可读的模型列表，Key 会在第一次对话时验证。', preset.name),
    }
  return { tone: 'ok', text: `渠道有 ${result.models.length} 个模型，Key 会在第一次对话时验证。` }
}
