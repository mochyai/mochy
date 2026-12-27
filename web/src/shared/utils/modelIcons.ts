// 模型图标匹配工具
import { t, type PlainMessageKey } from '@/shared/i18n'
import type { BrandArt } from '@/shared/ui/BrandMark.vue'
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

// 图标类型：厂商的品牌图形，由 BrandMark 内联绘制
export type ModelIcon = BrandArt

// 模型关键词与图标的映射关系。纯小写字母的关键词是家族名，与 ID 的单个 token 整词相等才算命中；
// 其余（中文名，没有分隔符）按子串匹配原串。键是厂商的稳定标识，label 只用于显示。
const iconKeywords = {
  gpt: {
    label: 'GPT',
    keywords: ['gpt', 'openai', 'chatgpt', 'davinci', 'o'],
    icon: { svg: logoGPT },
  },
  claude: {
    label: 'Claude',
    keywords: ['claude', 'anthropic', 'opus', 'sonnet', 'haiku'],
    icon: { svg: logoClaude, ink: 'var(--brand-claude-fg)' },
  },
  gemini: {
    label: 'Gemini',
    keywords: ['gemini', 'bard', 'palm'],
    icon: { svg: logoGemini },
  },
  meta: {
    label: 'Meta',
    keywords: ['llama', 'meta', 'facebook', 'codellama', 'muse'],
    icon: { svg: logoMeta },
  },
  grok: {
    label: 'Grok',
    keywords: ['grok', 'xai'],
    icon: { svg: logoGrok },
  },
  deepseek: {
    label: 'DeepSeek',
    keywords: ['deepseek'],
    icon: { svg: logoDeepseek, ink: 'var(--brand-deepseek-fg)' },
  },
  doubao: {
    labelKey: 'common.vendor.doubao',
    keywords: ['doubao', '豆包', 'bytedance', '字节', 'skylark', '云雀'], // i18n-match
    icon: { svg: logoDoubao },
  },
  kimi: {
    label: 'Kimi',
    keywords: ['kimi', 'moonshot', '月之暗面', 'mooncake'], // i18n-match
    icon: { svg: logoKimi, ground: 'var(--brand-kimi-ground)', ink: 'var(--brand-kimi-fg)' },
  },
  xiaomi: {
    label: 'MiMo',
    keywords: ['mimo', 'xiaomi', '小米'], // i18n-match
    icon: { svg: logoXiaomi, ground: 'var(--brand-xiaomi-ground)', ink: 'var(--brand-xiaomi-fg)' },
  },
  minimax: {
    label: 'MiniMax',
    keywords: ['minimax', 'abab'],
    icon: { svg: logoMinimax },
  },
  qwen: {
    label: 'Qwen',
    keywords: ['qwen', '千问', '通义', 'alibaba', '阿里', 'tongyi'], // i18n-match
    icon: { svg: logoQwen, ink: 'var(--brand-qwen-fg)' },
  },
  zhipu: {
    label: 'GLM',
    keywords: ['zhipu', 'zai', 'glm', 'chatglm', '智谱', 'cogview', 'codegeex'], // i18n-match
    icon: { svg: logoZhipu, ground: 'var(--brand-zhipu-ground)', ink: 'var(--brand-zhipu-fg)' },
  },
} satisfies Record<
  string,
  { keywords: string[]; icon: ModelIcon; label?: string; labelKey?: PlainMessageKey }
>

/** 厂商的稳定标识（claude、gpt、gemini…），规则按它取值，不按显示名。 */
export type ModelVendor = keyof typeof iconKeywords

const familyKeyword = /^[a-z]+$/
const vendors = (Object.keys(iconKeywords) as ModelVendor[]).map((key) => ({
  key,
  ...iconKeywords[key],
}))
const keywordVendors = vendors.flatMap((vendor) =>
  vendor.keywords.map((keyword) => ({ keyword, vendor }))
)
const vendorByFamily = new Map(
  keywordVendors.filter((k) => familyKeyword.test(k.keyword)).map((k) => [k.keyword, k.vendor])
)
const substringVendors = keywordVendors.filter((k) => !familyKeyword.test(k.keyword))

// token 的家族名：开头的字母段，去掉其后的版本号与后缀（qwen3→qwen、gpt4o→gpt、o3→o）。
function tokenFamily(token: string): string {
  return token.replace(/[^a-z].*$/, '')
}

/**
 * 根据模型名称或 ID 匹配对应的图标
 * 按非字母数字字符切成 token，最早一个家族名命中的 token 决定图标；再按中文名子串匹配；
 * 都不命中时返回 null，由头像画首字母。
 * @param modelNameOrId - 模型的名称或 ID
 */
export function getModelIcon(modelNameOrId: string): ModelIcon | null {
  return vendorOf(modelNameOrId)?.icon ?? null
}

/** 模型所属厂商的名称（Claude、DeepSeek…），与图标同一套匹配；未识别时返回 null。 */
export function getModelVendor(modelNameOrId: string): string | null {
  const vendor = vendorOf(modelNameOrId)
  if (!vendor) return null
  if ('labelKey' in vendor && vendor.labelKey) return t(vendor.labelKey)
  return 'label' in vendor ? (vendor.label ?? null) : null
}

/** 模型所属厂商的稳定标识（claude、deepseek…），与图标同一套匹配；未识别时返回 null。 */
export function getModelVendorKey(modelNameOrId: string): ModelVendor | null {
  return vendorOf(modelNameOrId)?.key ?? null
}

function vendorOf(modelNameOrId: string) {
  const lowerModel = modelNameOrId.toLowerCase()

  for (const token of lowerModel.split(/[^a-z0-9]+/)) {
    const vendor = vendorByFamily.get(tokenFamily(token))
    if (vendor) return vendor
  }

  return substringVendors.find((k) => lowerModel.includes(k.keyword))?.vendor
}

/**
 * 获取所有可用的图标及其关键词
 */
export function getAvailableIcons(): Array<{ name: string; icon: ModelIcon; keywords: string[] }> {
  return Object.entries(iconKeywords).map(([name, config]) => ({
    name,
    icon: config.icon,
    keywords: config.keywords,
  }))
}

/**
 * 根据关键词建议图标
 * @param text - 输入的文本（模型名称或描述）
 * @returns 建议的品牌图形
 */
export function suggestIcon(text: string): ModelIcon | null {
  return getModelIcon(text)
}
