<template>
  <!-- A new model's ID on one channel: one of the IDs the channel lists, closest first, or
       any ID typed into the search. Choosing a row is the answer; the sheet then closes. -->
  <BaseDialog :is-open="open" max-width="md:max-w-md" :labelledby="titleId" @close="close">
    <div class="flex max-h-[80vh] flex-col">
      <div class="px-5 pt-3 pb-3">
        <h3 :id="titleId" class="text-base font-medium text-ink">
          {{ t('settings.models.channelIdSheetTitle', { name: channel.name }) }}
        </h3>
        <!-- Search and free entry in one: led by the glass while empty, then by the typed ID's icon,
             outside the field as other model ID fields are. -->
        <div class="mt-3 flex items-center gap-2">
          <span class="grid h-6 w-6 shrink-0 place-items-center" aria-hidden="true">
            <AgentAvatar v-if="query.trim()" :model-id="query.trim()" size="md" :mark="false" />
            <Search v-else :size="14" class="text-ink-3" />
          </span>
          <input
            v-model="query"
            class="ms-input surface-input"
            :class="query && 'font-mono !text-code'"
            type="search"
            autocomplete="off"
            spellcheck="false"
            enterkeyhint="done"
            :placeholder="
              unread
                ? t('settings.models.channelIdInputPlaceholder')
                : t('settings.models.channelIdSearchPlaceholder')
            "
            :aria-label="t('settings.models.channelIdSearchPlaceholder')"
            @keydown.enter.prevent="typed && !typed.heldBy && pick(typed.id)"
            @keydown.down.prevent="focusList"
          />
        </div>
      </div>

      <div class="min-h-0 flex-1 overflow-y-auto px-3 pb-4">
        <div v-if="unread" class="ms-unread !py-4" role="status">
          <span class="ms-unread-icon" aria-hidden="true"><AlertCircle :size="18" /></span>
          <p class="text-sm font-medium text-ink">{{ unread.title }}</p>
          <p v-if="unread.detail" class="ms-hint">{{ unread.detail }}</p>
          <p class="ms-hint">{{ t('settings.models.channelIdDirectHint') }}</p>
          <button
            v-if="unread.retry"
            type="button"
            class="ms-btn ms-btn-quiet mt-2"
            @click="$emit('retry')"
          >
            <RefreshCw :size="14" />{{ t('settings.models.retry') }}
          </button>
        </div>
        <p v-else-if="list?.loading" class="ms-group-title px-2 pb-1" aria-live="polite">
          {{ t('settings.models.loadingChannelModels', { host: hostName(channel.baseUrl) }) }}
        </p>

        <div
          ref="listEl"
          class="ms-rows"
          role="listbox"
          :aria-label="t('settings.models.channelIdSheetTitle', { name: channel.name })"
          @keydown="rovingKey"
        >
          <button
            v-for="o in shown"
            :key="o.typed ? '\0typed' : o.id"
            type="button"
            role="option"
            class="ms-row ms-row-single"
            :class="o.heldBy && 'ms-row-dim'"
            :aria-selected="!o.typed && o.id === modelValue"
            :aria-disabled="!!o.heldBy || undefined"
            :data-unavailable="!!o.heldBy || undefined"
            :tabindex="o === tabStop ? 0 : -1"
            @click="!o.heldBy && pick(o.id)"
          >
            <AgentAvatar :model-id="o.id" size="md" :mark="false" />
            <span class="ms-row-main">
              <span class="ms-row-title">
                <span v-if="o.typed"
                  >{{ t('settings.models.useTypedIdPrefix')
                  }}<span class="font-mono">{{ o.id }}</span
                  >{{ t('settings.models.useTypedIdSuffix') }}</span
                >
                <span v-else class="font-mono !text-code">{{ o.id }}</span>
              </span>
              <span v-if="o.heldBy" class="ms-row-sub"
                ><span>{{
                  t('settings.models.usedByModel', { name: modelName(o.heldBy) })
                }}</span></span
              >
            </span>
            <Check v-if="!o.typed && o.id === modelValue" :size="16" class="text-primary" />
          </button>
        </div>
        <p
          v-if="!shown.length && !unread && !list?.loading"
          class="px-3 py-8 text-center text-xs text-ink-3"
        >
          {{ t('settings.models.channelListedNone') }}
        </p>
      </div>
    </div>
  </BaseDialog>
</template>

<script lang="ts">
/** What the page has read of the channel's model list. */
export interface ChannelList {
  ids: string[]
  loading: boolean
  /** Why the last read failed; null when it did not. */
  error: string | null
}
</script>

<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from 'vue'
import { AlertCircle, Check, RefreshCw, Search } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import { useModelCatalogStore, type Provider } from '@/features/provider'
import { hostName, unreadReason } from '@/features/settings/channels/channelRules'
import type { Named } from '@/features/settings/channels/modelMatch'
import { channelIdOption, channelIdOptions } from '@/features/settings/models/modelRules'
import { rovingKey } from '../ui/roving'

const props = defineProps<{
  open: boolean
  channel: Pick<Provider, 'name' | 'baseUrl' | 'bindings'>
  /** The model being added: the IDs closest to it come first. */
  model: Named
  /** The ID chosen now. */
  modelValue: string
  list?: ChannelList
}>()
const emit = defineEmits<{
  (e: 'close'): void
  (e: 'update:modelValue', id: string): void
  (e: 'retry'): void
}>()

const { t } = useI18n()
const titleId = useId()
const modelName = useModelCatalogStore().modelName
const query = ref('')
watch(
  () => props.open,
  (open) => {
    if (open) query.value = ''
  }
)

const unread = computed(() =>
  props.list?.loading ? null : unreadReason(props.channel.baseUrl, props.list?.error ?? null)
)
// Unread, only the current choice is listed: anything else is typed.
const options = computed(() =>
  unread.value
    ? props.modelValue
      ? [channelIdOption(props.channel, props.modelValue)]
      : []
    : channelIdOptions(props.channel, props.list?.ids ?? [], props.model, props.modelValue)
)
const matches = computed(() => {
  const q = query.value.trim().toLowerCase()
  return options.value.filter((o) => !q || o.id.toLowerCase().includes(q))
})
// What is typed, as an ID of its own, unless it is one listed.
const typed = computed(() => {
  const id = query.value.trim()
  if (!id || options.value.some((o) => o.id === id)) return null
  return { ...channelIdOption(props.channel, id), typed: true }
})
const shown = computed(() => [
  ...(typed.value ? [typed.value] : []),
  ...matches.value.map((o) => ({ ...o, typed: false })),
])
// One tab stop for the list: the chosen ID when it is shown, else the first row.
const tabStop = computed(
  () => shown.value.find((o) => !o.typed && o.id === props.modelValue) ?? shown.value[0]
)

const listEl = ref<HTMLElement>()
const focusList = () =>
  listEl.value?.querySelector<HTMLElement>('[role=option][tabindex="0"]')?.focus()
// Open on the current choice, which may sit far down a long list.
watch(
  () => props.open && listEl.value,
  (el) => {
    if (!el) return
    void nextTick(() => {
      const row = el.querySelector<HTMLElement>('[aria-selected="true"]')
      const scroller = el.parentElement
      if (row && scroller) scroller.scrollTop = row.offsetTop - scroller.offsetTop - 8
    })
  }
)

const close = () => emit('close')
const pick = (id: string) => {
  emit('update:modelValue', id)
  close()
}
</script>
