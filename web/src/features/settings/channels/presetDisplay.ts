import { locale, t, type PlainMessageKey } from '@/shared/i18n'
import type { ChannelPreset, KeyHintRule } from '@/features/provider/types'

const PRESET_NAME_KEYS: Record<string, PlainMessageKey> = {
  'siliconflow-cn': 'settings.channels.preset.siliconflow-cn',
  zhipuai: 'settings.channels.preset.zhipuai',
  'alibaba-cn': 'settings.channels.preset.alibaba-cn',
}

const PRESET_KEY_HINT_KEYS: Record<string, PlainMessageKey> = {
  'alibaba-cn:sk-sp-': 'settings.channels.keyHint.alibaba-cn.sk-sp-',
  'minimax-cn:sk-cp-': 'settings.channels.keyHint.minimax-cn.sk-cp-',
}

/** Localizes built-in channel preset display names while preserving backend preset IDs. */
export function presetDisplayName(preset: Pick<ChannelPreset, 'id' | 'name'>): string {
  if (locale.value === 'zh-CN') return preset.name
  const key = PRESET_NAME_KEYS[preset.id]
  return key ? t(key) : preset.name
}

/** Localizes known channel preset API key hints by preset ID and prefix. */
export function localizePresetKeyHint(
  presetId: string | undefined,
  rule: Pick<KeyHintRule, 'prefix' | 'text'>
): string {
  if (!presetId || locale.value === 'zh-CN') return rule.text
  const key = PRESET_KEY_HINT_KEYS[`${presetId}:${rule.prefix}`]
  return key ? t(key) : rule.text
}
