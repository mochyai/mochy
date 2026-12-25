import { describe, expect, it } from 'vitest'
import logoGPT from '../../assets/logo_GPT.svg?raw'
import logoClaude from '../../assets/logo_claude2.svg?raw'
import logoGemini from '../../assets/logo_gemini.svg?raw'
import logoMeta from '../../assets/logo_meta.svg?raw'
import logoGrok from '../../assets/logo_grok.svg?raw'
import logoDeepseek from '../../assets/logo_deepseek.svg?raw'
import logoDoubao from '../../assets/logo_doubao.svg?raw'
import logoKimi from '../../assets/logo_kimi.svg?raw'
import logoMinimax from '../../assets/logo_minimax.svg?raw'
import logoQwen from '../../assets/logo_qwen.svg?raw'
import logoZhipu from '../../assets/logo_zhipuai.svg?raw'
import logoXiaomi from '../../assets/logo_xiaomi.svg?raw'
import { getModelIcon, getModelVendor, getModelVendorKey } from './modelIcons'

// An unrecognized model has no icon; the avatar draws its initial instead.
const FALLBACK = null

function expectIcon(model: string, expected: string | null) {
  expect(getModelIcon(model)?.svg ?? null).toBe(expected)
}

describe('getModelIcon', () => {
  it.each([
    ['claude-fable-5-1', logoClaude],
    ['claude-haiku-5-5', logoClaude],
    ['claude-opus-5-5', logoClaude],
    ['claude-sonnet-5-5', logoClaude],
    ['deepseek-flash', logoDeepseek],
    ['deepseek-v4-pro', logoDeepseek],
    ['deepseek-v4.1-flash', logoDeepseek],
    ['doubao-seed-2-1-pro', logoDoubao],
    ['gemini-3-pro-image', logoGemini],
    ['gemini-3.8-flash', logoGemini],
    ['gemini-4-argon', logoGemini],
    ['gemini-nano-banana-2.1', logoGemini],
    ['glm-5.3', logoZhipu],
    ['gpt-5.6-terra', logoGPT],
    ['gpt-6-astra', logoGPT],
    ['gpt-6-luna', logoGPT],
    ['gpt-6.1-sol', logoGPT],
    ['grok-4.7', logoGrok],
    ['kimi-k3', logoKimi],
    ['mimo-v2.6-flash', logoXiaomi],
    ['mimo-v2.6-pro', logoXiaomi],
    ['minimax-m3', logoMinimax],
    ['muse-spark-1.3', logoMeta],
    ['muse-wonder', logoMeta],
    ['qwen3.8-max', logoQwen],
  ])('production model %s keeps its icon', (model, expected) => {
    expectIcon(model, expected)
  })

  it.each(['Muse Wonder', 'Muse Spark 1.3'])('display name %s -> Meta', (model) => {
    expectIcon(model, logoMeta)
  })

  it.each([
    // a family name only matches a whole token, not a substring
    ['ollama', FALLBACK],
    ['musepose', FALLBACK],
    ['paligemma-3b', FALLBACK],
    // turbo is not a family; the earliest family token decides
    ['deepseek-v3-0324-turbo', logoDeepseek],
    ['ernie-4.5-turbo', FALLBACK],
    ['turbo-lite', FALLBACK],
    // Gemma is not the Gemini mark
    ['gemma3:27b', FALLBACK],
    ['google/gemma-3', FALLBACK],
    // unknown families are not shown as GPT
    ['mistral-large-latest', FALLBACK],
    ['ep-20250101123456-abcde', FALLBACK],
    ['text-embedding-3-large', FALLBACK],
    // trailing version digits are dropped from a token
    ['o4-mini', logoGPT],
    ['o3-pro', logoGPT],
    ['emotion-o1', logoGPT],
    ['gpt-4o', logoGPT],
    ['gpt-oss:120b', logoGPT],
    ['llama3.3:70b', logoMeta],
    ['qwen3-coder:30b', logoQwen],
    // vendor prefixes and provider path forms
    ['Qwen/Qwen3-235B-A22B', logoQwen],
    ['Pro/deepseek-ai/DeepSeek-V3.2', logoDeepseek],
    ['us.anthropic.claude-sonnet-4-5-v1:0', logoClaude],
    ['claude-sonnet-4-5@20250929', logoClaude],
    ['accounts/fireworks/models/llama-v3p1-405b-instruct', logoMeta],
    ['x-ai/grok-5', logoGrok],
    ['zai/glm-5', logoZhipu],
    ['meta-ai-proxy', logoMeta],
    // vendor-specific family names
    ['moonshot-v1-8k', logoKimi],
    ['abab6.5s-chat', logoMinimax],
    ['glm-4.5-air', logoZhipu],
    ['cogview-4', logoZhipu],
  ])('%s', (model, expected) => {
    expectIcon(model, expected)
  })

  it.each([
    ['豆包 Pro', logoDoubao],
    ['字节跳动', logoDoubao],
    ['云雀', logoDoubao],
    ['通义千问', logoQwen],
    ['千问 Max', logoQwen],
    ['阿里模型', logoQwen],
    ['智谱清言', logoZhipu],
    ['月之暗面', logoKimi],
    ['小米大模型', logoXiaomi],
  ])('Chinese name %s', (model, expected) => {
    expectIcon(model, expected)
  })

  it.each([
    // separator-written aliases are not family tokens
    ['deep-seek-v3', FALLBACK],
    ['deep_seek', FALLBACK],
    ['mini-max-m1', FALLBACK],
    ['x.ai', FALLBACK],
    ['x.ai/grok-beta', logoGrok],
    // google is not a family: its non-Gemini models keep no icon
    ['google/imagen-4', FALLBACK],
    ['google/veo-3', FALLBACK],
    ['google/gemini-3-pro', logoGemini],
  ])('removed keyword: %s', (model, expected) => {
    expectIcon(model, expected)
  })

  it.each(['', '文心一言', 'ernie-4.5'])('unrecognized %s has no icon', (model) => {
    expect(getModelIcon(model)).toBeNull()
  })
})

describe('getModelVendor', () => {
  it.each([
    ['claude-opus-5-5', 'Claude'],
    ['anthropic/claude-haiku-5-5', 'Claude'],
    ['gpt-5.5', 'GPT'],
    ['deepseek-v4.1-flash', 'DeepSeek'],
    ['glm-5', 'GLM'],
    ['通义千问', 'Qwen'],
    ['acme-reasoner-2', null],
    ['', null],
  ])('%s is by %s, as its icon is', (model, vendor) => {
    expect(getModelVendor(model)).toBe(vendor)
  })
})

describe('getModelVendorKey', () => {
  it.each([
    ['claude-opus-5-5', 'claude'],
    ['anthropic/claude-haiku-5-5', 'claude'],
    ['gpt-5.5', 'gpt'],
    ['o3-mini', 'gpt'],
    ['gemini-3-pro', 'gemini'],
    ['glm-5', 'zhipu'],
    ['mimo-v2', 'xiaomi'],
    ['通义千问', 'qwen'],
    ['acme-reasoner-2', null],
    ['', null],
  ])('%s is by %s, whatever its name reads', (model, vendor) => {
    expect(getModelVendorKey(model)).toBe(vendor)
  })
})
