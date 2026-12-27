<template>
  <!-- Which request formats the channel speaks, and where each one's requests go. The
       first chosen is what newly added models use. A chosen format shows its address;
       tapping it opens that format's address settings in place. -->
  <BaseDialog :is-open="open" max-width="md:max-w-lg" @close="$emit('close')">
    <div class="flex max-h-[85vh] flex-col">
      <div class="px-5 pt-3 pb-2">
        <h3 class="text-base font-medium text-ink">{{ t('settings.channels.apiFormat') }}</h3>
        <p class="mt-1 text-xs leading-5 text-ink-3">
          选择渠道支持的请求格式。新增自定义渠道会自动探测并勾选可用格式；多格式并存时，各模型会优先按原生协议匹配，也可按模型单独指定。若中转站某格式的路径与官方不同，点击其地址单独设置。
        </p>
      </div>
      <div
        class="min-h-0 flex-1 overflow-y-auto px-3 pb-2"
        role="group"
        :aria-label="t('settings.channels.apiFormat')"
      >
        <div v-for="f in choices" :key="f" class="format" :class="model.includes(f) && 'is-on'">
          <div class="ms-row">
            <button
              type="button"
              role="checkbox"
              class="ms-row-hit"
              :aria-checked="model.includes(f)"
              @click="toggle(f)"
            >
              <span class="ms-check" :data-on="model.includes(f)" aria-hidden="true"
                ><Check v-if="model.includes(f)" :size="12"
              /></span>
              <span class="ms-row-main">
                <span class="ms-row-title"
                  ><span>{{ formatLabel(f) }}</span></span
                >
                <span v-if="formatHint(f)" class="ms-row-sub"
                  ><span>{{ formatHint(f) }}</span></span
                >
              </span>
            </button>
            <span v-if="model[0] === f" class="ms-chip">{{
              t('settings.channels.defaultChip')
            }}</span>
            <button
              v-else-if="model.includes(f)"
              type="button"
              class="ms-link shrink-0 px-1"
              @click="makeDefault(f)"
            >
              {{ t('settings.channels.setAsDefault') }}
            </button>
          </div>

          <!-- A chosen format's address: tap to set where it goes -->
          <template v-if="model.includes(f)">
            <button
              type="button"
              class="format-url"
              :class="statusOf(f)"
              :aria-expanded="expanded === f"
              :aria-label="t('settings.channels.formatRequestUrlAria', { format: formatLabel(f) })"
              @click="expanded = expanded === f ? null : f"
            >
              <AlertCircle v-if="statusOf(f)" :size="12" class="shrink-0" />
              <span class="format-url-text">{{
                addressOf(f) || t('settings.channels.epFillBaseFirst')
              }}</span>
              <span v-if="endpoints[f]" class="ms-chip !text-label-sm">{{
                endpoints[f]!.mode === 'full'
                  ? t('settings.channels.epModeFull')
                  : t('settings.channels.epModeBase')
              }}</span>
              <ChevronDown
                :size="14"
                class="format-url-chevron"
                :class="{ 'rotate-180': expanded === f }"
              />
            </button>
            <Collapse :open="expanded === f">
              <div class="format-endpoint">
                <EndpointEditor
                  :model-value="endpoints[f]"
                  :format="f"
                  :base-url="baseUrl"
                  :model="sampleModel"
                  @update:model-value="setEndpoint(f, $event)"
                />
              </div>
            </Collapse>
          </template>
        </div>
      </div>
      <div class="flex justify-end border-t border-line px-5 py-3">
        <button type="button" class="ms-btn ms-btn-primary" @click="$emit('close')">
          {{ t('settings.channels.done') }}
        </button>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { AlertCircle, Check, ChevronDown } from '@/shared/icons'
import Collapse from '@/shared/ui/Collapse.vue'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import type { ProviderEndpoint, ProviderEndpoints } from '@/features/provider'
import {
  endpointCheck,
  formatHint,
  formatLabel,
  requestUrls,
} from '@/features/settings/channels/channelRules'
import EndpointEditor from './EndpointEditor.vue'

const props = defineProps<{
  open: boolean
  /** The formats to choose from. */
  choices: string[]
  baseUrl: string
  sampleModel: string
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'userChange'): void }>()
const model = defineModel<string[]>({ required: true })
const endpoints = defineModel<ProviderEndpoints>('endpoints', { required: true })

const expanded = ref<string | null>(null)
watch(
  () => props.open,
  (open) => {
    if (open) expanded.value = null
  }
)

// At least one stays chosen: the last one cannot be cleared. A format left drops its address.
const toggle = (f: string) => {
  const at = model.value.indexOf(f)
  if (at < 0) {
    model.value.push(f)
    emit('userChange')
    return
  }
  if (model.value.length <= 1) return
  model.value.splice(at, 1)
  setEndpoint(f, undefined)
  if (expanded.value === f) expanded.value = null
}
const makeDefault = (f: string) => {
  model.value.splice(model.value.indexOf(f), 1)
  model.value.unshift(f)
  emit('userChange')
}
const setEndpoint = (f: string, ep: ProviderEndpoint | undefined) => {
  const next = { ...endpoints.value }
  if (ep) next[f] = ep
  else delete next[f]
  endpoints.value = next
  emit('userChange')
}

/** The address a chat request takes: Gemini's streaming one. */
const addressOf = (f: string) => {
  const rows = requestUrls(props.baseUrl, f, endpoints.value[f], props.sampleModel)
  return rows.at(-1)?.url ?? ''
}
const statusOf = (f: string) => {
  const c = endpointCheck(props.baseUrl, f, endpoints.value[f])
  return c.error ? 'is-error' : c.warning ? 'is-warn' : ''
}
</script>

<style scoped>
.format + .format {
  margin-top: 2px;
}
/* The address line sits under the format's name, aligned with it. */
.format-url {
  display: flex;
  align-items: center;
  gap: 6px;
  width: calc(100% - 38px);
  min-height: 28px;
  margin: -6px 0 4px 38px;
  padding: 2px 8px;
  border-radius: 6px;
  text-align: left;
  color: var(--ink-2);
  transition: background-color 150ms;
}
.format-url:hover {
  background: var(--fill-1);
}
.format-url:focus-visible {
  outline: 2px solid var(--mark);
}
.format-url.is-warn {
  color: var(--warn-ink);
}
.format-url.is-error {
  color: var(--danger-ink);
}
.format-url-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
  font-size: 11px;
  line-height: 16px;
}
.format-url-chevron {
  flex-shrink: 0;
  color: var(--ink-2);
  transition: rotate var(--motion-fade-duration) var(--motion-fade);
}
.format-endpoint {
  margin: 0 0 8px 38px;
  padding: 10px 10px 12px;
  border-radius: 10px;
  background: var(--fill-1);
}
</style>
