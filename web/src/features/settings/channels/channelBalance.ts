// Balance and model-pricing formatting helpers.
import {
  officialChannelExhausted,
  type ChannelBalance,
  type ChannelModel,
  type OfficialChannel,
} from '@/features/provider/types'
import { tokensLabel } from '@/features/settings/models/modelRules'
import { t } from '@/shared/i18n'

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
  if (b.kind === 'account') return t('settings.channels.balanceAccountSeg', { amount })
  if (b.kind === 'key_remaining') return t('settings.channels.balanceKeyRemSeg', { amount })
  if (b.kind === 'total_used') return t('settings.channels.balanceTotalUsedSeg', { amount })
  return t('settings.channels.balanceMonthUsedSeg', { amount })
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
  return {
    text,
    low,
    label: low ? t('settings.channels.balanceLowLabel', { amount: text }) : balanceSegment(b),
  }
}

/**
 * What a balance card is titled, known before it is read from the channel's kind of
 * balance: a key's limit or an account's; a key read to have none says what it spent.
 */
export const balanceTitle = (adapter: string | undefined, b: ChannelBalance | null) => {
  if (b) {
    if (b.kind === 'month_used') return t('settings.channels.balanceTitleMonth')
    if (b.kind === 'total_used') return t('settings.channels.balanceTitleTotal')
    if (b.kind === 'key_remaining') return t('settings.channels.balanceTitleKey')
    return t('settings.channels.balanceTitleAccount')
  }
  return adapter && KEY_SCOPED_ADAPTERS.has(adapter)
    ? t('settings.channels.balanceTitleKey')
    : t('settings.channels.balanceTitleAccount')
}

/** How long ago a read was, in a few words. */
export const agoText = (ms: number) => {
  const minutes = Math.floor(ms / 60000)
  if (minutes < 1) return t('settings.channels.agoJustNow')
  if (minutes < 60) return t('settings.channels.agoMinutes', { count: minutes })
  return t('settings.channels.agoHours', { count: Math.floor(minutes / 60) })
}

const price = (n: number, currency = 'USD') => `${currencySymbol(currency)}${+n.toPrecision(3)}`

/** What a listed model says of itself, in one line: its window and its price; '' for nothing. */
export const modelMeta = (m: ChannelModel) => {
  const parts: string[] = []
  if (m.contextWindow)
    parts.push(t('settings.channels.modelMetaContext', { window: tokensLabel(m.contextWindow) }))
  if (m.free || (m.priceIn === 0 && m.priceOut === 0))
    parts.push(t('settings.channels.modelMetaFree'))
  else if (m.priceIn !== undefined && m.priceOut !== undefined) {
    const currency = m.priceCurrency || 'USD'
    parts.push(
      t('settings.channels.modelMetaPrice', {
        inPrice: price(m.priceIn, currency),
        outPrice: price(m.priceOut, currency),
      })
    )
  }
  return parts.join(' · ')
}
