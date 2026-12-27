<template>
  <!-- A channel's models to check, as the page read them (through the server); shared by a
       channel's 选择模型 page and the models step of 添加渠道, where the channel is a draft. -->
  <p v-if="error" role="alert" class="ms-error mx-2 mb-3">{{ error }}</p>

  <!-- The list's place when the channel cannot list its models: why, and what to do. -->
  <div v-if="unread" class="ms-unread" role="status">
    <span class="ms-unread-icon" aria-hidden="true"><AlertCircle :size="18" /></span>
    <p class="text-sm font-medium text-ink">{{ unread.title }}</p>
    <p v-if="unread.detail" class="ms-hint">{{ unread.detail }}</p>
    <div class="mt-3 flex flex-wrap justify-center gap-2">
      <button type="button" class="ms-btn ms-btn-primary" @click="picking = true">
        {{ t('settings.channels.pickFromMyModels') }}
      </button>
      <button v-if="unread.retry" type="button" class="ms-btn ms-btn-quiet" @click="load()">
        <RefreshCw :size="14" />{{ t('settings.channels.retry') }}
      </button>
      <slot name="unread" />
    </div>
  </div>

  <div v-if="!unread || rows.length" class="mb-2 flex items-center gap-2 px-2">
    <div class="relative flex-1">
      <Search
        :size="14"
        class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-ink-3"
      />
      <input
        v-model="query"
        class="ms-input surface-input !pl-9"
        type="search"
        :placeholder="t('settings.channels.searchModels')"
        :aria-label="t('settings.channels.searchModels')"
      />
    </div>
    <button
      v-if="!unread"
      type="button"
      class="ms-btn ms-btn-quiet shrink-0 !min-h-9 !px-2.5"
      :disabled="loading"
      :aria-label="loading ? t('settings.ui.reading') : t('settings.channels.reloadModels')"
      :title="loading ? t('settings.ui.reading') : t('settings.channels.reloadModels')"
      @click="load()"
    >
      <Loader2 v-if="loading" :size="16" class="animate-spin" />
      <RefreshCw v-else :size="16" />
    </button>
  </div>

  <!-- Unread, only the IDs already on the channel are listed. -->
  <div v-if="!unread || rows.length" class="ms-group-head !mb-1">
    <span class="ms-group-title tabular-nums" aria-live="polite">
      <template v-if="loading">{{
        t('settings.channels.loadingHostModels', { host: hostName(baseUrl) })
      }}</template>
      <template v-else-if="unread">{{
        t('settings.channels.addedCount', { count: rows.length })
      }}</template>
      <template v-else>{{
        t('settings.channels.selectedRatio', {
          selected: channel.bindings.length,
          total: rows.length,
        })
      }}</template>
    </span>
  </div>

  <div v-if="loading" class="ms-rows" aria-hidden="true">
    <div v-for="n in 6" :key="n" class="ms-row">
      <span class="ms-skeleton h-[18px] w-[18px] rounded" />
      <span class="ms-skeleton h-6 w-6 rounded-md" />
      <span class="flex-1 space-y-1.5">
        <span class="ms-skeleton h-3 rounded" :style="{ width: `${40 + ((n * 17) % 35)}%` }" />
        <span class="ms-skeleton h-2.5 w-1/4 rounded" />
      </span>
    </div>
  </div>
  <MotionList v-else class="ms-rows" role="group" :aria-label="t('settings.channels.modelsAria')">
    <button
      v-for="row in shown"
      :key="row.apiId"
      type="button"
      role="checkbox"
      class="ms-row"
      :aria-checked="row.bound"
      :aria-busy="pending.has(row.apiId) || undefined"
      @click="toggle(row)"
    >
      <span class="ms-check" :data-on="row.bound" aria-hidden="true"
        ><Check v-if="row.bound" :size="12"
      /></span>
      <AgentAvatar :model-id="row.modelId || row.apiId" size="md" :mark="false" />
      <span class="ms-row-main">
        <span class="ms-row-title"
          ><span>{{ row.apiId }}</span></span
        >
        <LinkedModel v-if="row.modelId" :name="row.name" />
        <span v-else class="ms-row-sub"
          ><span>{{ t('settings.channels.unlinkedModel') }}</span></span
        >
        <span v-if="row.meta" class="ms-row-sub tabular-nums"
          ><span>{{ row.meta }}</span></span
        >
      </span>
    </button>
  </MotionList>
  <p v-if="!loading && !unread && !shown.length" class="px-3 py-8 text-center text-xs text-ink-3">
    {{ t('settings.channels.noMatchingModels') }}
  </p>

  <div v-if="!unread" class="ms-rows mt-2">
    <button type="button" class="ms-row ms-action ms-action-add" @click="picking = true">
      <ListChecks :size="16" />{{ t('settings.channels.pickFromMyModels') }}
    </button>
  </div>
  <OwnModelsSheet :open="picking" :channel="channel" @close="picking = false" @add="addOwn" />

  <section class="ms-group" aria-labelledby="manual-add">
    <div class="ms-group-head">
      <h3 id="manual-add" class="ms-group-title">{{ t('settings.channels.addByChannelId') }}</h3>
    </div>
    <form class="flex items-center gap-2 px-2" @submit.prevent="addManual">
      <ModelIdInput
        v-model="manual"
        :placeholder="t('settings.channels.channelIdPlaceholder')"
        :aria-label="t('settings.channels.channelIdAria')"
      />
      <button type="submit" class="ms-btn ms-btn-quiet shrink-0 !min-h-9" :disabled="!manual">
        {{ t('settings.channels.add') }}
      </button>
    </form>
    <p v-if="manualProblem" class="ms-error mx-2 mt-1">{{ manualProblem }}</p>
    <p v-else class="ms-group-note">{{ t('settings.channels.manualAddNote') }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import type { ChannelModel } from '@/features/provider'
import { t } from '@/shared/i18n'
import { AlertCircle, Check, ListChecks, Loader2, RefreshCw, Search } from '@/shared/icons'
import MotionList from '@/shared/ui/MotionList.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import ModelIdInput from '../ui/ModelIdInput.vue'
import {
  bindingKey,
  channelIdProblem,
  useModelCatalogStore,
  type BindingRef,
} from '@/features/provider'
import { matchUpstream } from '@/features/provider/api/providerApi'
import { errorText } from '../errorText'
import LinkedModel from './LinkedModel.vue'
import OwnModelsSheet from './OwnModelsSheet.vue'
import {
  hostName,
  modelMeta,
  unreadReason,
  type Attachment,
} from '@/features/settings/channels/channelRules'

const props = defineProps<{
  /** The channel, or the draft of one on 添加渠道: its name and the IDs it holds. */
  channel: { name: string; bindings: readonly BindingRef[] }
  baseUrl: string
  /** What the page read of the channel's list: its models, whether it is reading, why it failed. */
  list: { models: ChannelModel[]; loading: boolean; error: string | null }
  /** The channel lists no models a key can read. */
  listsNone?: boolean
  /** Puts an ID on the channel: at once on a channel, in the draft on 添加渠道. */
  add: (a: Attachment) => Promise<void> | void
  remove: (key: string) => Promise<void> | void
}>()

const emit = defineEmits<{ (e: 'reload'): void }>()

const catalog = useModelCatalogStore()
const loading = computed(() => props.list.loading)
const load = () => emit('reload')
onMounted(() => void catalog.loadPresets())
// Why the channel's list cannot be read; null when it can.
const unread = computed(() =>
  unreadReason(props.baseUrl, loading.value ? null : props.list.error, props.listsNone)
)

interface Row {
  apiId: string
  modelId: string
  name: string
  bound: boolean
  meta: string
}
const modelName = catalog.modelName
const rows = computed<Row[]>(() => {
  const bound = new Map(props.channel.bindings.map((b) => [bindingKey(b), b]))
  const listed = unread.value ? [] : props.list.models
  const byId = new Map(listed.map((m) => [m.id, m]))
  const ids = listed.map((m) => m.id)
  // Models already on the channel stay listed even when the channel stops naming them.
  const all = [...new Set([...ids, ...bound.keys()])]
  return all.map((apiId) => {
    const b = bound.get(apiId)
    const m = byId.get(apiId)
    const modelId = b?.modelId ?? m?.match ?? ''
    return { apiId, modelId, name: modelName(modelId), bound: !!b, meta: m ? modelMeta(m) : '' }
  })
})
const query = ref('')
const shown = computed(() => {
  const q = query.value.trim().toLowerCase()
  return rows.value.filter(
    (r) => !q || r.apiId.toLowerCase().includes(q) || r.name.toLowerCase().includes(q)
  )
})

// One request per row at a time; a failed one says so and leaves the row as it was.
const pending = reactive(new Set<string>())
const error = ref('')
const run = async (apiId: string, kind: 'add' | 'remove', action: () => Promise<void> | void) => {
  if (pending.has(apiId)) return
  error.value = ''
  pending.add(apiId)
  try {
    await action()
  } catch (err) {
    error.value = errorText(
      kind === 'add'
        ? t('settings.channels.actionAddFailed', { apiId })
        : t('settings.channels.actionRemoveFailed', { apiId }),
      err
    )
  } finally {
    pending.delete(apiId)
  }
}

// An ID no model surely stands for joins unlinked, so the model list never grows by guesswork.
const toggle = (row: Row) => {
  if (row.bound) return run(row.apiId, 'remove', () => props.remove(row.apiId))
  const listed = props.list.models.find((m) => m.id === row.apiId)
  const probed =
    listed && (listed.contextWindow || listed.maxOutput)
      ? { contextWindow: listed.contextWindow, maxOutput: listed.maxOutput }
      : undefined
  return run(row.apiId, 'add', () =>
    props.add({ apiId: row.apiId, modelId: row.modelId, ...(probed ? { probed } : {}) })
  )
}

// The user's own models, each under its model ID; added one at a time, in the list's order.
const picking = ref(false)
// The page's own way into the user's models (添加渠道's summary line).
defineExpose({ pickOwn: () => (picking.value = true) })
const addOwn = async (modelIds: string[]) => {
  for (const id of modelIds) await run(id, 'add', () => props.add({ apiId: id, modelId: id }))
}

const manual = ref('')
const manualProblem = ref('')
watch(manual, () => (manualProblem.value = ''))
const addManual = () => {
  const apiId = manual.value
  manualProblem.value = channelIdProblem(props.channel, apiId)
  if (manualProblem.value) return
  manual.value = ''
  return run(apiId, 'add', async () => props.add({ apiId, modelId: await matchUpstream(apiId) }))
}
</script>
