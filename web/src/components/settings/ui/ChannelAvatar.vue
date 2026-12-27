<template>
  <!-- A channel's mark: the site's own for the official channel; a known channel's own;
       a vendor's when its name or address names one; else its first letter on the
       neutral fill. -->
  <span class="ms-avatar" :class="sizeClass" aria-hidden="true">
    <BrandMark v-if="art" :art="art" context="tile" />
    <template v-else>{{ name.slice(0, 1).toUpperCase() }}</template>
  </span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import BrandMark, { type BrandArt } from '@/shared/ui/BrandMark.vue'
import { getModelIcon } from '@/shared/utils/modelIcons'
import logoMochy from '@/assets/logo_mochy.svg?raw'
import logoOpenRouter from '@/assets/logo_channel_openrouter.svg?raw'
import logoAiHubMix from '@/assets/logo_channel_aihubmix.svg?raw'
import logoSiliconFlow from '@/assets/logo_channel_siliconflow.svg?raw'
import logoBailian from '@/assets/logo_channel_bailian.svg?raw'
import logoXai from '@/assets/logo_channel_xai.svg?raw'

const props = withDefaults(
  defineProps<{
    name: string
    baseUrl?: string
    /** The known channel it is (Provider.presetId, or the preset's own id). */
    presetId?: string
    official?: boolean
    /** sm 24px (a row's inline mark), md 32px (a list row), lg 48px (a detail page's head). */
    size?: 'sm' | 'md' | 'lg'
  }>(),
  { size: 'md' }
)

const sizeClass = computed(
  () => ({ sm: 'ms-avatar-sm', md: undefined, lg: 'ms-avatar-lg' })[props.size]
)

const siteMark: BrandArt = {
  svg: logoMochy,
  ground: 'var(--brand-mochy-ground)',
  ink: 'var(--brand-mochy-fg)',
}

// The known channels' marks, by their id: the platform's own where its mark is not its
// models' (Bailian is not Qwen, xAI not Grok), else the vendor's model mark.
// A channel the server adds without one here falls back to the rules below.
const presetMarks: Record<string, BrandArt | null> = {
  openrouter: {
    svg: logoOpenRouter,
    ground: 'var(--brand-openrouter-ground)',
    ink: 'var(--brand-openrouter-fg)',
  },
  aihubmix: {
    svg: logoAiHubMix,
    ground: 'var(--brand-aihubmix-ground)',
    ink: 'var(--brand-aihubmix-fg)',
  },
  'siliconflow-cn': { svg: logoSiliconFlow, ink: 'var(--brand-siliconflow-fg)' },
  deepseek: getModelIcon('deepseek'),
  'moonshotai-cn': getModelIcon('kimi'),
  zhipuai: getModelIcon('glm'),
  'alibaba-cn': { svg: logoBailian },
  'minimax-cn': getModelIcon('minimax'),
  openai: getModelIcon('gpt'),
  anthropic: getModelIcon('claude'),
  google: getModelIcon('gemini'),
  xai: { svg: logoXai },
}

// Vendors a channel's name or address can name, mapped to their model mark. A channel
// is a vendor or a gateway, so model-family keywords ("llama" in "Ollama") do not count.
const vendors: [RegExp, string][] = [
  [/deepseek/, 'deepseek'],
  [/anthropic|claude/, 'claude'],
  [/openai|chatgpt/, 'gpt'],
  [/gemini|googleapis|google/, 'gemini'],
  [/moonshot|kimi/, 'kimi'],
  [/minimax/, 'minimax'],
  [/dashscope|aliyun|qwen|通义|百炼/, 'qwen'], // i18n-match
  [/bigmodel|zhipu|智谱/, 'glm'], // i18n-match
  [/x\.ai|grok/, 'grok'],
]
const art = computed(() => {
  if (props.official) return siteMark
  const own = props.presetId && presetMarks[props.presetId]
  if (own) return own
  const text = `${props.name} ${props.baseUrl ?? ''}`.toLowerCase()
  const hit = vendors.find(([re]) => re.test(text))
  return hit ? getModelIcon(hit[1]) : null
})
</script>
