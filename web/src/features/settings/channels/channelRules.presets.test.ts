import { afterEach, describe, expect, it } from 'vitest'
import { setLocalePreference } from '@/shared/i18n'
import type { ChannelPreset, OfficialChannel, ProbeResult } from '@/features/provider'
import type { UserMachine } from '@/features/machines'
import {
  autoSelect,
  balanceLow,
  balanceNote,
  balanceSegment,
  balanceTitle,
  differsFromPreset,
  draftOf,
  keyHint,
  keyLink,
  matchPreset,
  modelMeta,
  named,
  money,
  officialBalance,
  preferredMachine,
  presetChannelName,
  presetLinks,
  probeLine,
  rowBalance,
  tNamed,
  unreadReason,
} from './channelRules'

const preset = (
  over: Partial<ChannelPreset> & Pick<ChannelPreset, 'id' | 'name'>
): ChannelPreset => ({
  group: 'cn',
  match: [],
  baseUrl: '',
  formats: ['openai'],
  endpoints: {},
  modelList: 'openai',
  keyPrefixes: [],
  keyHints: [],
  links: {},
  ...over,
})
const deepseek = preset({
  id: 'deepseek',
  name: 'DeepSeek',
  match: ['api.deepseek.com'],
  baseUrl: 'https://api.deepseek.com',
  balance: 'deepseek',
  links: { console: 'https://platform.deepseek.com', docs: 'https://api-docs.deepseek.com' },
})
const openrouter = preset({
  id: 'openrouter',
  name: 'OpenRouter',
  group: 'relay',
  match: ['openrouter.ai'],
  baseUrl: 'https://openrouter.ai/api/v1',
  formats: ['openrouter'],
  keyPrefixes: ['sk-or-v1-'],
  links: { apiKey: 'https://openrouter.ai/settings/keys', docs: 'https://openrouter.ai/docs' },
})
const aihubmix = preset({
  id: 'aihubmix',
  name: 'AiHubMix',
  group: 'relay',
  match: ['aihubmix.com', 'api.aihubmix.com', 'api.inferera.com'],
  baseUrl: 'https://aihubmix.com/v1',
  formats: ['openai', 'openairesponses', 'anthropic', 'google'],
  endpoints: {
    anthropic: { mode: 'base', url: 'https://aihubmix.com' },
    google: { mode: 'base', url: 'https://aihubmix.com/gemini' },
  },
})
const bailian = preset({
  id: 'alibaba-cn',
  name: '阿里云百炼',
  match: ['dashscope.aliyuncs.com'],
  keyPrefixes: ['sk-sp-'],
  keyHints: [{ prefix: 'sk-sp-', level: 'warn', text: '这是百炼 Coding Plan 的 Key。' }],
})
const minimax = preset({
  id: 'minimax-cn',
  name: 'MiniMax',
  match: ['api.minimax.cn', 'api.minimaxi.com'],
  keyPrefixes: ['sk-api-', 'sk-cp-'],
  keyHints: [{ prefix: 'sk-cp-', level: 'info', text: '这是 M Plan 订阅 Key，用量计入套餐额度。' }],
})
const zhipu = preset({ id: 'zhipuai', name: '智谱', modelList: 'none' })
const anthropic = preset({ id: 'anthropic', name: 'Anthropic', keyPrefixes: ['sk-ant-'] })
const all = [deepseek, openrouter, aihubmix, bailian, minimax, zhipu, anthropic]

describe('matchPreset: which known channel an address is', () => {
  it('knows a channel by its host, whatever the path', () => {
    expect(matchPreset('https://api.deepseek.com', all)?.id).toBe('deepseek')
    expect(matchPreset('https://api.deepseek.com/v1/', all)?.id).toBe('deepseek')
    expect(matchPreset('https://openrouter.ai', all)?.id).toBe('openrouter')
  })

  it('knows its other and older hosts', () => {
    expect(matchPreset('https://api.minimaxi.com/v1', all)?.id).toBe('minimax-cn')
    expect(matchPreset('https://api.aihubmix.com/v1', all)?.id).toBe('aihubmix')
    expect(matchPreset('https://api.inferera.com/v1', all)?.id).toBe('aihubmix')
  })

  it('reads the host case-insensitively and with spaces around the address', () => {
    expect(matchPreset('  https://API.DeepSeek.com  ', all)?.id).toBe('deepseek')
  })

  it('matches the host whole: a subdomain or a look-alike is any other service', () => {
    expect(matchPreset('https://eu.api.deepseek.com', all)).toBeUndefined()
    expect(matchPreset('https://deepseek.com.evil.example/v1', all)).toBeUndefined()
    expect(matchPreset('https://my-proxy.example.com/openrouter', all)).toBeUndefined()
  })

  it('matches nothing for an address that is not one yet', () => {
    expect(matchPreset('', all)).toBeUndefined()
    expect(matchPreset('api.deepseek.com', all)).toBeUndefined()
    expect(matchPreset('https://api.deepseek.com', [])).toBeUndefined()
  })
})

describe('keyHint: what a typed key says', () => {
  it('says nothing of no key, or of a key no channel has a prefix for', () => {
    expect(keyHint('', deepseek, all)).toBeNull()
    expect(keyHint('   ', deepseek, all)).toBeNull()
    expect(keyHint('sk-0123456789abcdef', deepseek, all)).toBeNull()
  })

  it("names the known channel a key looks like when it is another one's", () => {
    expect(keyHint('sk-or-v1-abc', deepseek, all)).toEqual({ other: openrouter })
    expect(keyHint('sk-ant-api03-x', openrouter, all)).toEqual({ other: anthropic })
  })

  it('says nothing of a key that is the current channel’s own', () => {
    expect(keyHint('sk-or-v1-abc', openrouter, all)).toBeNull()
    expect(keyHint('sk-api-123', minimax, all)).toBeNull()
  })

  it('takes the longest prefix that fits', () => {
    const generic = preset({ id: 'x', name: 'X', keyPrefixes: ['sk-'] })
    expect(keyHint('sk-or-v1-abc', generic, [...all, generic])).toEqual({ other: openrouter })
    expect(keyHint('sk-plain', openrouter, [...all, generic])).toEqual({ other: generic })
  })

  it('gives the current channel’s note on a kind of key, at its level', () => {
    expect(keyHint('sk-sp-123', bailian, all)).toEqual({
      level: 'warn',
      text: '这是百炼 Coding Plan 的 Key。',
    })
    expect(keyHint('sk-cp-123', minimax, all)).toEqual({
      level: 'info',
      text: '这是 M Plan 订阅 Key，用量计入套餐额度。',
    })
  })

  it('with no current channel (any other service), only says whose a key looks like', () => {
    expect(keyHint('sk-or-v1-abc', undefined, all)).toEqual({ other: openrouter })
    expect(keyHint('sk-1234', undefined, all)).toBeNull()
  })

  it('reads the key with spaces around it trimmed', () => {
    expect(keyHint('  sk-or-v1-abc ', deepseek, all)).toEqual({ other: openrouter })
  })
})

const model = (id: string, name: string) => ({ id, name })
const catalog = [
  model('deepseek-flash', 'DeepSeek V4 Flash'),
  model('deepseek-v4-pro', 'DeepSeek V4 Pro'),
  model('claude-opus-5-5', 'Claude Opus 5.5'),
  model('gemini-4-argon', 'Gemini 4 Argon'),
]

describe('autoSelect: the models a new channel starts with checked', () => {
  it('checks each of the user’s models the list names by its own ID', () => {
    expect(
      autoSelect(catalog, [
        { id: 'deepseek-flash', match: 'deepseek-flash' },
        { id: 'deepseek-v4-pro', match: 'deepseek-v4-pro' },
      ])
    ).toEqual([
      { apiId: 'deepseek-flash', modelId: 'deepseek-flash' },
      { apiId: 'deepseek-v4-pro', modelId: 'deepseek-v4-pro' },
    ])
  })

  it('checks a model named under a vendor prefix or another spelling of the same words', () => {
    expect(
      autoSelect(catalog, [
        { id: 'anthropic/claude-opus-5.5', match: 'claude-opus-5-5' },
        { id: 'google/gemini-4-argon', match: 'gemini-4-argon' },
        { id: 'z-ai/glm-5', match: '' },
      ])
    ).toEqual([
      { apiId: 'anthropic/claude-opus-5.5', modelId: 'claude-opus-5-5' },
      { apiId: 'google/gemini-4-argon', modelId: 'gemini-4-argon' },
    ])
  })

  it('prefers the model’s own ID, then the one under a vendor prefix, to other spellings', () => {
    expect(
      autoSelect(catalog, [
        { id: 'claude-opus-5.5', match: 'claude-opus-5-5' },
        { id: 'claude-opus-5-5', match: 'claude-opus-5-5' },
      ])
    ).toEqual([{ apiId: 'claude-opus-5-5', modelId: 'claude-opus-5-5' }])
    expect(
      autoSelect(catalog, [
        { id: 'claude-opus-5.5', match: 'claude-opus-5-5' },
        { id: 'anthropic/claude-opus-5-5', match: 'claude-opus-5-5' },
      ])
    ).toEqual([{ apiId: 'anthropic/claude-opus-5-5', modelId: 'claude-opus-5-5' }])
  })

  it('leaves a tie to the user', () => {
    expect(
      autoSelect(catalog, [
        { id: 'anthropic/claude-opus-5.5', match: 'claude-opus-5-5' },
        { id: 'claude-opus-5.5', match: 'claude-opus-5-5' },
      ])
    ).toEqual([])
    expect(
      autoSelect(catalog, [
        { id: 'anthropic/claude-opus-5-5', match: 'claude-opus-5-5' },
        { id: 'bedrock/claude-opus-5-5', match: 'claude-opus-5-5' },
      ])
    ).toEqual([])
  })

  it('never checks a model with another word in its ID, nor one not in the user’s list', () => {
    expect(
      autoSelect(catalog, [
        { id: 'claude-opus-5.5:batch', match: '' },
        { id: 'deepseek-v4-pro-0813', match: '' },
        { id: 'deepseek/deepseek-v4-pro-mini', match: '' },
        { id: 'glm-5', match: '' },
      ])
    ).toEqual([])
  })

  it('respects a server tie and never preselects an unadopted preset', () => {
    expect(
      autoSelect(catalog, [
        { id: 'deepseek-flash', match: '' },
        { id: 'alias', match: 'gemini-4-argon' },
        { id: 'other', match: 'preset-only' },
        { id: 'deepseek-v4-pro' },
      ])
    ).toEqual([{ apiId: 'alias', modelId: 'gemini-4-argon' }])
  })

  it('checks nothing when nothing is listed, and keeps the user’s order', () => {
    expect(autoSelect(catalog, [])).toEqual([])
    expect(autoSelect([], [{ id: 'deepseek-flash', match: 'deepseek-flash' }])).toEqual([])
    expect(
      autoSelect(catalog, [
        { id: 'gemini-4-argon', match: 'gemini-4-argon' },
        { id: 'deepseek-flash', match: 'deepseek-flash' },
      ]).map((a) => a.modelId)
    ).toEqual(['deepseek-flash', 'gemini-4-argon'])
  })
})

describe('a known channel’s settings on a channel', () => {
  const asPreset = () => draftOf(aihubmix)

  it('draftOf: a new channel takes the known channel’s address, formats and addresses', () => {
    const d = draftOf(aihubmix, 'AiHubMix 2')
    expect(d).toMatchObject({
      name: 'AiHubMix 2',
      baseUrl: 'https://aihubmix.com/v1',
      apiKey: '',
      formats: ['openai', 'openairesponses', 'anthropic', 'google'],
      executionMode: 'server',
      machineId: '',
    })
    expect(d.endpoints).toEqual(aihubmix.endpoints)
    // Edited as a draft, the known channel's own data stays as it was.
    d.formats.push('ollama')
    d.endpoints.anthropic!.url = 'https://x.example'
    expect(aihubmix.formats).toHaveLength(4)
    expect(aihubmix.endpoints.anthropic!.url).toBe('https://aihubmix.com')
  })

  it('differsFromPreset: the same settings, a trailing slash aside, do not differ', () => {
    expect(differsFromPreset(asPreset(), aihubmix)).toBe(false)
    expect(
      differsFromPreset({ ...asPreset(), baseUrl: 'https://aihubmix.com/v1/' }, aihubmix)
    ).toBe(false)
  })

  it('differsFromPreset: an old channel with fewer formats and no addresses differs', () => {
    const old = { baseUrl: 'https://aihubmix.com/v1', formats: ['openai'], endpoints: {} }
    expect(differsFromPreset(old, aihubmix)).toBe(true)
  })

  it('differsFromPreset: another address, format order or request address differs', () => {
    expect(differsFromPreset({ ...asPreset(), baseUrl: 'https://aihubmix.com' }, aihubmix)).toBe(
      true
    )
    const d = asPreset()
    expect(differsFromPreset({ ...d, formats: [...d.formats].reverse() }, aihubmix)).toBe(true)
    expect(
      differsFromPreset(
        {
          ...d,
          endpoints: {
            ...d.endpoints,
            google: { mode: 'full', url: 'https://aihubmix.com/gemini' },
          },
        },
        aihubmix
      )
    ).toBe(true)
  })

  it('differsFromPreset: an address kept for a format no longer offered does not count', () => {
    const d = draftOf(deepseek)
    expect(
      differsFromPreset(
        { ...d, endpoints: { google: { mode: 'base', url: 'https://x.example' } } },
        deepseek
      )
    ).toBe(false)
  })

  it('presetChannelName: the known channel’s name, numbered from 2 when taken', () => {
    expect(presetChannelName(deepseek, [])).toBe('DeepSeek')
    expect(presetChannelName(deepseek, ['DeepSeek'])).toBe('DeepSeek 2')
    expect(presetChannelName(deepseek, ['DeepSeek', 'DeepSeek 2', 'Kimi'])).toBe('DeepSeek 3')
    expect(presetChannelName(deepseek, ['DeepSeek 2'])).toBe('DeepSeek')
  })

  it('keyLink: the key page first, else the console, else none', () => {
    expect(keyLink(openrouter)).toEqual({
      url: 'https://openrouter.ai/settings/keys',
      label: '还没有 Key？去 OpenRouter 获取',
    })
    expect(keyLink(deepseek)).toEqual({
      url: 'https://platform.deepseek.com',
      label: '还没有 Key？去 DeepSeek 控制台',
    })
    expect(keyLink(zhipu)).toBeNull()
  })

  it('presetLinks: only the ones it has, in the order 获取 Key, 账单, 控制台, 文档', () => {
    expect(presetLinks(deepseek).map((l) => l.label)).toEqual(['控制台', '文档'])
    expect(presetLinks(openrouter).map((l) => l.label)).toEqual(['获取 Key', '文档'])
    expect(presetLinks(zhipu)).toEqual([])
    const withBilling = preset({
      id: 'b',
      name: 'B',
      links: {
        apiKey: 'https://b.example/keys',
        billing: 'https://b.example/billing',
        console: 'https://b.example/console',
        docs: 'https://b.example/docs',
      },
    })
    expect(presetLinks(withBilling).map((l) => l.label)).toEqual([
      '获取 Key',
      '账单',
      '控制台',
      '文档',
    ])
    // Duplicate billing URL matching console or apiKey is omitted.
    expect(
      presetLinks(
        preset({
          id: 'dup-console',
          name: 'DupConsole',
          links: {
            apiKey: 'https://b.example/keys',
            billing: 'https://b.example/console',
            console: 'https://b.example/console',
          },
        })
      ).map((l) => l.label)
    ).toEqual(['获取 Key', '控制台'])
    expect(
      presetLinks(
        preset({
          id: 'dup-key',
          name: 'DupKey',
          links: {
            apiKey: 'https://b.example/keys',
            billing: 'https://b.example/keys',
            docs: 'https://b.example/docs',
          },
        })
      ).map((l) => l.label)
    ).toEqual(['获取 Key', '文档'])
  })

  it('unreadReason: a channel that lists no models says so, with no retry', () => {
    expect(unreadReason('https://open.bigmodel.cn/api/paas/v4', null, true)).toEqual({
      title: '此渠道不提供可读的模型列表',
      detail: '',
      retry: false,
    })
  })
})

describe('balances', () => {
  const account = { kind: 'account' as const, amount: '79.37', currency: 'CNY' }
  const remaining = {
    kind: 'key_remaining' as const,
    amount: '7.60',
    currency: 'USD',
    limit: 10,
    usedMonth: 2.4,
  }
  const used = { kind: 'month_used' as const, amount: '12.40', currency: 'USD' }
  const totalUsed = { kind: 'total_used' as const, amount: '18.50', currency: 'USD' }
  const official = (balance: number | null): OfficialChannel => ({
    id: 'official',
    name: '官方渠道',
    label: '',
    models: [],
    balance,
    position: null,
  })

  it('money: an amount the channel gave as text is shown as it is', () => {
    expect(money('79.37', 'CNY')).toBe('¥79.37')
    expect(money('0.5', 'CNY')).toBe('¥0.5')
    expect(money('7.60', 'USD')).toBe('$7.60')
  })

  it('money: a number to two places; whole ones bare when asked', () => {
    expect(money(7.6, 'USD')).toBe('$7.60')
    expect(money(10, 'USD')).toBe('$10.00')
    expect(money(10, 'USD', true)).toBe('$10')
    expect(money(7.42, 'CNY')).toBe('¥7.42')
    expect(money(3, 'EUR')).toBe('EUR 3.00')
  })

  it('balanceLow: as the channel says, or nothing left; spending is never low', () => {
    expect(balanceLow(account)).toBe(false)
    expect(balanceLow({ ...account, low: true })).toBe(true)
    expect(balanceLow({ ...account, amount: '0.00' })).toBe(true)
    expect(balanceLow({ ...account, amount: '-1.20' })).toBe(true)
    expect(balanceLow({ ...remaining, amount: '0.00' })).toBe(true)
    expect(balanceLow({ ...used, amount: '0.00' })).toBe(false)
    expect(balanceLow({ ...totalUsed, amount: '0.00' })).toBe(false)
    expect(balanceLow({ ...totalUsed, low: true })).toBe(true)
  })

  it('balanceSegment: a balance in a few words', () => {
    expect(balanceSegment(account)).toBe('余额 ¥79.37')
    expect(balanceSegment(remaining)).toBe('Key 剩余 $7.60')
    expect(balanceSegment({ ...used, amount: '2.40' })).toBe('本月已用 $2.40')
    expect(balanceSegment(totalUsed)).toBe('累计已用 $18.50')
  })

  it('officialBalance: the server’s channel as an account in CNY, spent when used up', () => {
    expect(officialBalance(official(42.5))).toEqual({
      kind: 'account',
      amount: '42.50',
      currency: 'CNY',
      low: false,
    })
    expect(officialBalance(official(0))).toMatchObject({ amount: '0.00', low: true })
    expect(officialBalance(official(-0.3))).toMatchObject({ amount: '-0.30', low: true })
    expect(officialBalance(official(null))).toBeNull()
  })

  it('rowBalance: the bare amount beside the switch, its hover saying it in full', () => {
    expect(rowBalance(account)).toEqual({ text: '¥79.37', low: false, label: '余额 ¥79.37' })
    expect(rowBalance(remaining)).toEqual({ text: '$7.60', low: false, label: 'Key 剩余 $7.60' })
    expect(rowBalance({ ...account, amount: '0.00', low: true })).toEqual({
      text: '¥0.00',
      low: true,
      label: '余额不足 ¥0.00',
    })
    expect(rowBalance({ ...remaining, amount: '0.00' })?.label).toBe('余额不足 $0.00')
  })

  it('rowBalance: spending is no balance, and the row shows none', () => {
    expect(rowBalance(used)).toBeUndefined()
    expect(rowBalance(totalUsed)).toBeUndefined()
  })

  it('rowBalance: the server’s channel reads as any account, used up as 余额不足', () => {
    expect(rowBalance(officialBalance(official(42.5))!)).toEqual({
      text: '¥42.50',
      low: false,
      label: '余额 ¥42.50',
    })
    expect(rowBalance(officialBalance(official(0))!)).toEqual({
      text: '¥0.00',
      low: true,
      label: '余额不足 ¥0.00',
    })
  })

  it('balanceTitle: known from the kind of balance before it is read', () => {
    expect(balanceTitle('deepseek', null)).toBe('账户余额')
    expect(balanceTitle('moonshot', null)).toBe('账户余额')
    expect(balanceTitle('sub2api_usage', null)).toBe('账户余额')
    expect(balanceTitle(undefined, null)).toBe('账户余额')
    expect(balanceTitle('openrouter_key', null)).toBe('Key 剩余额度')
    expect(balanceTitle('newapi_token', null)).toBe('Key 剩余额度')
    expect(balanceTitle('litellm_key', null)).toBe('Key 剩余额度')
    expect(balanceTitle('crs_stats', null)).toBe('Key 剩余额度')
    expect(balanceTitle('billing_compat', null)).toBe('Key 剩余额度')
    expect(balanceTitle('deepseek', account)).toBe('账户余额')
    expect(balanceTitle('newapi_token', account)).toBe('账户余额')
    expect(balanceTitle('openrouter_key', remaining)).toBe('Key 剩余额度')
    expect(balanceTitle('sub2api_usage', remaining)).toBe('Key 剩余额度')
  })

  it('balanceTitle: a key read to have no limit says what it spent', () => {
    expect(balanceTitle('openrouter_key', used)).toBe('本月已用')
    expect(balanceTitle('newapi_token', totalUsed)).toBe('累计已用')
    expect(balanceTitle(undefined, totalUsed)).toBe('累计已用')
  })

  it('balanceNote: where it is from and when, or what it is out of', () => {
    expect(balanceNote(account, 'DeepSeek', 2 * 60_000 + 5000)).toBe('来自 DeepSeek · 2 分钟前更新')
    expect(balanceNote(account, 'DeepSeek', 10_000)).toBe('来自 DeepSeek · 刚刚更新')
    expect(balanceNote({ ...account, low: true }, 'DeepSeek', 0)).toBe('余额不足')
    expect(balanceNote(remaining, 'OpenRouter', 0)).toBe('上限 $10 · 本月已用 $2.40')
    expect(balanceNote({ ...remaining, usedTotal: 5.6 }, 'OpenRouter', 0)).toBe(
      '上限 $10 · 本月已用 $2.40 · 累计已用 $5.60'
    )
    expect(
      balanceNote(
        { kind: 'key_remaining', amount: '7.60', currency: 'USD', limit: 10, usedTotal: 2.4 },
        'Relay',
        0
      )
    ).toBe('上限 $10 · 累计已用 $2.40')
    expect(
      balanceNote({ kind: 'key_remaining', amount: '7.60', currency: 'USD' }, 'Relay', 2 * 60_000)
    ).toBe('来自 Relay · 2 分钟前更新')
    expect(balanceNote(used, 'OpenRouter', 0)).toBe('这把 Key 没设额度上限')
    expect(balanceNote(totalUsed, 'Relay', 0)).toBe('这把 Key 没设额度上限')
  })
})

describe('modelMeta: what a listed model says of itself', () => {
  it('its window and its price per million tokens', () => {
    expect(modelMeta({ id: 'a', contextWindow: 200_000, priceIn: 3, priceOut: 15 })).toBe(
      '200K 上下文 · $3 / $15 每百万 tokens'
    )
    expect(modelMeta({ id: 'a', contextWindow: 1_048_576, priceIn: 0.37, priceOut: 1.25 })).toBe(
      '1M 上下文 · $0.37 / $1.25 每百万 tokens'
    )
  })

  it('free when both prices are 0 or the channel says so', () => {
    expect(modelMeta({ id: 'a', contextWindow: 128_000, priceIn: 0, priceOut: 0 })).toBe(
      '128K 上下文 · 免费'
    )
    expect(modelMeta({ id: 'a', free: true })).toBe('免费')
  })

  it('only what it has: a window alone, a price alone, or nothing', () => {
    expect(modelMeta({ id: 'a', contextWindow: 1_000_000 })).toBe('1M 上下文')
    expect(modelMeta({ id: 'a', priceIn: 0.075, priceOut: 0.3 })).toBe(
      '$0.075 / $0.3 每百万 tokens'
    )
    expect(modelMeta({ id: 'a', priceIn: 2 })).toBe('')
    expect(modelMeta({ id: 'a' })).toBe('')
  })

  it('respects priceCurrency instead of hardcoding $', () => {
    expect(
      modelMeta({
        id: 'a',
        contextWindow: 128_000,
        priceIn: 2,
        priceOut: 8,
        priceCurrency: 'CNY',
      })
    ).toBe('128K 上下文 · ¥2 / ¥8 每百万 tokens')
    expect(
      modelMeta({
        id: 'a',
        priceIn: 1.5,
        priceOut: 6,
        priceCurrency: 'EUR',
      })
    ).toBe('EUR 1.5 / EUR 6 每百万 tokens')
  })
})

describe('preferredMachine', () => {
  const m = (id: string, online: boolean): UserMachine =>
    ({
      id,
      name: id,
      hostname: id,
      online,
      supports_model_requests: true,
    }) as unknown as UserMachine
  it('a ready computer first, else the first, else none', () => {
    expect(preferredMachine([m('a', false), m('b', true)])).toBe('b')
    expect(preferredMachine([m('a', false)])).toBe('a')
    expect(preferredMachine([])).toBe('')
  })
})

describe('probeLine: the line under a new channel’s key', () => {
  const ok = (over: Partial<ProbeResult> = {}): ProbeResult => ({
    auth: 'ok',
    models: [{ id: 'a' }, { id: 'b' }],
    ...over,
  })
  const state = (over: Partial<Parameters<typeof probeLine>[0]> = {}) => ({
    preset: deepseek,
    host: 'api.deepseek.com',
    hasKey: true,
    executionMode: 'server' as const,
    machineOffline: false,
    canUseMachine: false,
    loading: false,
    result: ok(),
    failed: false,
    ...over,
  })

  it('says nothing before a key is typed', () => {
    expect(probeLine(state({ hasKey: false }))).toBeNull()
  })

  it('while checking: 正在连接 the channel', () => {
    expect(probeLine(state({ loading: true, result: null }))).toEqual({
      tone: 'busy',
      text: '正在连接 DeepSeek…',
    })
  })

  it('passed, with a balance or without one', () => {
    const balance = { kind: 'account' as const, amount: '79.37', currency: 'CNY' }
    expect(probeLine(state({ result: ok({ balance }) }))).toEqual({
      tone: 'ok',
      text: 'Key 可用 · 余额 ¥79.37',
    })
    expect(probeLine(state())).toEqual({ tone: 'ok', text: 'Key 可用 · 渠道有 2 个模型' })
    expect(probeLine(state({ result: ok({ balance: { ...balance, low: true } }) }))?.text).toBe(
      'Key 有效，但余额不足。'
    )
  })

  it('a channel whose key cannot be checked ahead says when it will be', () => {
    expect(
      probeLine(state({ preset: zhipu, result: ok({ auth: 'unknown', models: [] }) }))
    ).toEqual({
      tone: 'ok',
      text: '智谱不提供可读的模型列表，Key 会在第一次对话时验证。',
    })
  })

  it('a rejected key, a spent one', () => {
    expect(
      probeLine(state({ result: ok({ auth: 'invalid', error: { kind: 'auth', status: 401 } }) }))
    ).toEqual({
      tone: 'warn',
      text: 'DeepSeek 拒绝了这个 Key，检查是否复制完整，或去控制台重新创建。',
    })
    expect(probeLine(state({ result: ok({ error: { kind: 'quota', status: 402 } }) }))?.text).toBe(
      'Key 有效，但余额不足。'
    )
  })

  it('unreachable: names the host, and offers the computer when one is paired', () => {
    const down = ok({ auth: 'unknown', models: [], error: { kind: 'network' } })
    const host = 'api.openai.com'
    expect(probeLine(state({ host, result: down }))).toEqual({
      tone: 'warn',
      text: '服务器连不上 api.openai.com。',
      action: 'retry',
    })
    expect(probeLine(state({ host, result: down, canUseMachine: true }))?.action).toBe('machine')
    // Already sending from the computer: only trying again is left.
    expect(
      probeLine(state({ host, result: down, canUseMachine: true, executionMode: 'machine' }))
    ).toEqual({ tone: 'warn', text: '你的电脑连不上 api.openai.com。', action: 'retry' })
  })

  it('refused for the server’s region: the computer is the way out when paired', () => {
    const region = ok({ auth: 'unknown', models: [], error: { kind: 'region', status: 403 } })
    const p = preset({ id: 'anthropic', name: 'Anthropic' })
    expect(probeLine(state({ preset: p, result: region }))).toEqual({
      tone: 'warn',
      text: 'Anthropic 不接受来自服务器所在地区的请求。',
      action: undefined,
    })
    expect(probeLine(state({ preset: p, result: region, canUseMachine: true }))?.action).toBe(
      'machine'
    )
  })

  it('sending from a computer that is not online: waits for it', () => {
    expect(
      probeLine(state({ executionMode: 'machine', machineOffline: true, result: null }))
    ).toEqual({
      tone: 'warn',
      text: '你的电脑不在线，连上后会自动检测。',
    })
  })

  it('the check itself failing, or another error, can be tried again', () => {
    expect(probeLine(state({ failed: true, result: null }))?.action).toBe('retry')
    expect(probeLine(state({ result: ok({ error: { kind: 'http', status: 500 } }) }))).toEqual({
      tone: 'warn',
      text: 'DeepSeek 返回了错误（HTTP 500）。',
      action: 'retry',
    })
  })

  it('reports detected formats cleanly for custom channels, including keyless local services and 404 /models relays', () => {
    expect(
      probeLine(
        state({
          preset: undefined,
          host: 'relay.example.com',
          result: ok({ detectedFormats: ['openai', 'openairesponses'] }),
        })
      )
    ).toEqual({
      tone: 'ok',
      text: 'Key 可用 · 已识别 OpenAI 兼容 / OpenAI Responses · 2 个模型',
    })
    expect(
      probeLine(
        state({
          preset: undefined,
          host: 'relay.example.com',
          result: ok({
            auth: 'unknown',
            models: [],
            error: { kind: 'http', status: 404 },
            detectedFormats: ['openairesponses'],
          }),
        })
      )
    ).toEqual({
      tone: 'ok',
      text: '已识别 OpenAI Responses，Key 会在第一次对话时验证。',
    })
    expect(
      probeLine(
        state({
          preset: undefined,
          host: 'localhost',
          hasKey: false,
          allowKeyless: true,
          result: ok({
            auth: 'unknown',
            models: [{ id: 'llama3' }],
            detectedFormats: ['openai'],
          }),
        })
      )
    ).toEqual({
      tone: 'ok',
      text: '已识别 OpenAI 兼容 · 渠道有 1 个模型',
    })

    try {
      setLocalePreference('en')
      expect(
        probeLine(
          state({
            preset: undefined,
            host: 'relay.example.com',
            result: ok({ detectedFormats: ['openai', 'openairesponses'] }),
          })
        )
      ).toEqual({
        tone: 'ok',
        text: 'Key valid · Detected OpenAI Compatible / OpenAI Responses · 2 models',
      })
      expect(
        probeLine(
          state({
            preset: undefined,
            host: 'localhost',
            hasKey: false,
            allowKeyless: true,
            result: ok({
              auth: 'unknown',
              models: [{ id: 'llama3' }],
              detectedFormats: ['openai'],
            }),
          })
        )
      ).toEqual({
        tone: 'ok',
        text: 'Detected OpenAI Compatible · 1 model available',
      })
    } finally {
      setLocalePreference('zh-CN')
    }
  })
})

describe('named & tNamed: channel names in Chinese and English sentences', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('a space where Latin meets Chinese, none between Chinese or beside punctuation', () => {
    expect(named('正在连接{name}…', 'DeepSeek')).toBe('正在连接 DeepSeek…')
    expect(named('正在连接{name}…', '智谱')).toBe('正在连接智谱…')
    expect(named('{name}已添加', 'OpenRouter')).toBe('OpenRouter 已添加')
    expect(named('{name}已添加', '阿里云百炼')).toBe('阿里云百炼已添加')
    expect(named('粘贴{name}的 API Key', 'Kimi')).toBe('粘贴 Kimi 的 API Key')
    expect(named('还没有 Key？去{name}获取', 'xAI')).toBe('还没有 Key？去 xAI 获取')
    expect(named('这个 Key 看起来是{name}的。', 'Google Gemini')).toBe(
      '这个 Key 看起来是 Google Gemini 的。'
    )
    expect(named('{name}', 'DeepSeek 2')).toBe('DeepSeek 2')
  })

  it('never inserts stray spaces before English punctuation and formats extra params cleanly', () => {
    expect(named('Restore {name}. Your key stays.', 'OpenAI')).toBe(
      'Restore OpenAI. Your key stays.'
    )
    expect(named('Connecting to {name}…', 'OpenAI')).toBe('Connecting to OpenAI…')

    setLocalePreference('zh-CN')
    expect(tNamed('settings.channels.addedWithModels', 'OpenRouter', { count: 3 })).toBe(
      'OpenRouter 已添加，3 个模型现在可以在对话里用了'
    )

    setLocalePreference('en')
    expect(tNamed('settings.channels.restorePresetBody', 'OpenAI')).toBe(
      'Restores API formats and endpoints to recommended values for OpenAI. Your name, API key, and selected models stay unchanged.'
    )
    expect(tNamed('settings.channels.addedWithModels', 'OpenRouter', { count: 3 })).toBe(
      'OpenRouter added; 3 models are now ready to use'
    )
    expect(tNamed('settings.channels.addedWithModels', 'OpenRouter', { count: 1 })).toBe(
      'OpenRouter added; 1 model is now ready to use'
    )
  })
})
