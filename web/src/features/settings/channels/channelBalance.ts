// Balance and model-pricing formatting helpers.
import {
  officialChannelExhausted,
  type ChannelBalance,
  type ChannelModel,
  type OfficialChannel,
} from '@/features/provider/types'
import { tokensLabel } from '@/features/settings/models/modelRules'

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

/** The server's own channel's balance as any channel's: an account in its display currency (default CNY), spent when used up. */
export const officialBalance = (ch: OfficialChannel): ChannelBalance | null =>
  ch.balance === null
    ? null
    : {
        kind: 'account',
        amount: ch.balance.toFixed(2),
        currency: ch.currency || 'CNY',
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
