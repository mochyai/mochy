<template>
  <!-- Where one format's requests go: the channel's Base URL, a Base URL of its own, or a
       whole address; and the address the next request would be sent to. -->
  <div class="endpoint">
    <PillToggle
      :aria-label="t('settings.channels.epAddressAria', { format: formatLabel(format) })"
      :model-value="mode"
      :options="modeOptions"
      @update:model-value="setMode($event as Mode)"
    />
    <p v-if="mode === 'inherit'" class="ms-hint mt-2">
      {{ t('settings.channels.epInheritPrefix') }}
      <code class="font-mono">{{ formatPath(format) }}</code>
    </p>
    <template v-else>
      <input
        ref="input"
        :value="endpoint?.url"
        class="ms-input surface-input mt-2 font-mono !text-code"
        type="url"
        inputmode="url"
        autocomplete="off"
        spellcheck="false"
        :placeholder="placeholder"
        :aria-label="
          mode === 'full'
            ? t('settings.channels.epFullUrlAria', { format: formatLabel(format) })
            : t('settings.channels.epBaseUrlAria', { format: formatLabel(format) })
        "
        :aria-invalid="!!check.error || undefined"
        @input="setUrl(($event.target as HTMLInputElement).value)"
      />
      <p v-if="mode === 'base'" class="ms-hint mt-2">
        {{ t('settings.channels.epBaseHintPrefix') }}
        <code class="font-mono">{{ formatPath(format) }}</code>
      </p>
      <p v-else-if="format === 'google'" class="ms-hint mt-2">
        {{ t('settings.channels.epGeminiHintBefore') }}
        <code class="font-mono">{model}</code> {{ t('settings.channels.epGeminiHintMid') }}
        <code class="font-mono">{method}</code> {{ t('settings.channels.epGeminiHintAfter') }}
      </p>
      <p v-else class="ms-hint mt-2">{{ t('settings.channels.epFullHint') }}</p>
    </template>
    <div class="preview" :aria-label="t('settings.channels.epPreviewTitle')">
      <span class="preview-title">{{ t('settings.channels.epPreviewTitle') }}</span>
      <div v-for="row in urls" :key="row.label" class="preview-row">
        <span v-if="row.label" class="preview-label">{{ row.label }}</span>
        <code class="preview-url" :class="check.error && 'is-bad'">{{
          row.url || t('settings.channels.epFillBaseFirst')
        }}</code>
      </div>
    </div>
    <p v-if="check.error" class="ms-error mt-2">{{ check.error }}</p>
    <p v-else-if="check.warning" class="mt-2 flex gap-1.5 text-xs leading-5 text-warn-ink">
      <AlertCircle :size="14" class="mt-0.5 shrink-0" />{{ check.warning }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { t } from '@/shared/i18n'
import { AlertCircle } from '@/shared/icons'
import PillToggle from '@/shared/ui/PillToggle.vue'
import type { ProviderEndpoint } from '@/features/provider'
import {
  endpointCheck,
  formatLabel,
  formatPath,
  requestUrls,
} from '@/features/settings/channels/channelRules'

type Mode = 'inherit' | 'base' | 'full'
const props = defineProps<{ format: string; baseUrl: string; model: string }>()
/** This format's own address; unset follows the channel. */
const endpoint = defineModel<ProviderEndpoint | undefined>()

const modeOptions = computed(() => [
  { value: 'inherit', label: t('settings.channels.epModeInherit') },
  { value: 'base', label: t('settings.channels.epModeBase') },
  { value: 'full', label: t('settings.channels.epModeFull') },
])
const mode = computed<Mode>(() => endpoint.value?.mode ?? 'inherit')
const input = ref<HTMLInputElement | null>(null)

// Switching starts from the address in use, so the host need not be typed again: a full
// endpoint from the whole address (Gemini's with its placeholders), a Base URL from the base.
const setMode = (m: Mode) => {
  if (m === mode.value) return
  if (m === 'inherit') {
    endpoint.value = undefined
    return
  }
  const url =
    m === 'full'
      ? (requestUrls(props.baseUrl, props.format, endpoint.value, '{model}')[0]?.url.replace(
          /generateContent$/,
          '{method}'
        ) ?? '')
      : endpoint.value?.mode === 'base'
        ? endpoint.value.url
        : props.baseUrl
  endpoint.value = { mode: m, url }
  nextTick(() => input.value?.focus())
}
const setUrl = (value: string) => {
  endpoint.value = { mode: mode.value as 'base' | 'full', url: value.trim() }
}

const urls = computed(() => requestUrls(props.baseUrl, props.format, endpoint.value, props.model))
const check = computed(() => endpointCheck(props.baseUrl, props.format, endpoint.value))
const placeholder = computed(() =>
  mode.value === 'base'
    ? 'https://relay.example.com/v1'
    : props.format === 'google'
      ? 'https://relay.example.com/gemini/v1beta/models/{model}:{method}'
      : `https://relay.example.com${formatPath(props.format)}`
)
</script>

<style scoped>
.preview {
  display: grid;
  gap: 4px;
  margin-top: 10px;
  padding: 8px 10px;
  border-radius: 8px;
  background: var(--fill-1);
}
.preview-title {
  font-size: var(--text-xs);
  line-height: 16px;
  color: var(--ink-2);
}
.preview-row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
}
.preview-label {
  flex-shrink: 0;
  font-size: var(--text-xs);
  color: var(--ink-2);
}
.preview-url {
  min-width: 0;
  overflow-wrap: anywhere;
  font-family: var(--font-mono);
  font-size: 12px;
  line-height: 18px;
  color: var(--ink);
}
.preview-url.is-bad {
  color: var(--danger-ink);
}
</style>
