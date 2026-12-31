<template>
  <div class="ms-body">
    <p class="ms-lead">
      {{ t('settings.models.lead') }}
    </p>
    <p v-if="error" role="alert" class="ms-error mx-2 -mt-2 mb-4">{{ error }}</p>

    <div v-if="hasBothBuckets" class="mb-3 px-2">
      <div
        role="tablist"
        :aria-label="t('settings.models.categoryLabel')"
        class="inline-flex items-center gap-1 rounded-md bg-fill-1 p-1"
        :class="q && 'opacity-50'"
        @keydown="onTabKey"
      >
        <button
          v-for="tab in tabs"
          :id="`models-tab-${tab.id}`"
          :key="tab.id"
          :ref="(el) => setTabRef(tab.id, el as HTMLButtonElement | null)"
          type="button"
          role="tab"
          :data-testid="`models-tab-${tab.id}`"
          :aria-selected="activeTab === tab.id"
          :aria-controls="!q && activeTab === tab.id ? `models-panel-${tab.id}` : undefined"
          :tabindex="q ? -1 : activeTab === tab.id ? 0 : -1"
          :disabled="!!q"
          class="inline-flex items-center gap-1 rounded-sm px-3 py-1 text-xs font-medium transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-mark disabled:cursor-not-allowed"
          :class="
            !q && activeTab === tab.id
              ? 'bg-raised text-ink shadow-0'
              : q
                ? 'text-ink-2'
                : 'text-ink-2 hover:text-ink'
          "
          @click="selectTab(tab.id)"
        >
          <span>{{ tab.label }}</span>
          <span class="text-meta tabular-nums text-ink-3">{{ tabCount(tab.id) }}</span>
        </button>
      </div>
    </div>

    <div v-if="searchable" class="relative mb-3 px-2">
      <Search
        :size="14"
        class="pointer-events-none absolute left-5 top-1/2 -translate-y-1/2 text-ink-3"
      />
      <input
        v-model="query"
        class="ms-input surface-input !pl-9"
        type="search"
        :placeholder="t('settings.models.searchPlaceholder')"
        :aria-label="t('settings.models.searchPlaceholder')"
      />
    </div>

    <div
      :id="hasBothBuckets && !q ? `models-panel-${activeTab}` : undefined"
      :role="hasBothBuckets && !q ? 'tabpanel' : undefined"
      :aria-labelledby="hasBothBuckets && !q ? `models-tab-${activeTab}` : undefined"
      class="ms-group"
    >
      <!-- Dragging is off while filtered: positions would be of the filtered list. -->
      <MotionList
        :key="q ? 'search' : hasBothBuckets ? activeTab : 'all'"
        class="ms-rows"
        data-reorder-list
      >
        <div
          v-for="(model, index) in shown"
          :key="model.id"
          :data-model-id="model.id"
          :data-just-created="model.id === fresh || undefined"
          data-drag-item
          class="ms-row ms-row-link"
          :class="!q && reorder.itemClass(index)"
        >
          <button
            v-if="!q"
            type="button"
            class="ms-handle"
            data-reorder-handle
            :aria-label="
              t('settings.models.reorderAria', { name: model.name, position: index + 1 })
            "
            @pointerdown="reorder.onPointerDown($event, index)"
            @keydown="reorder.onHandleKey($event, index)"
          >
            <GripVertical :size="14" />
          </button>
          <button type="button" class="ms-row-hit" @click="nav.open([model.id])">
            <AgentAvatar :model-id="model.id" size="lg" :mark="false" />
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ model.name }}</span></span
              >
              <span v-if="problemOf(model.id)" class="ms-row-sub ms-warn">
                <AlertCircle :size="12" class="shrink-0" /><span>{{ problemOf(model.id) }}</span>
              </span>
              <span v-else class="ms-row-sub">
                <span>{{ viaLabel(sendableRoutes(world, model.id)) }}</span>
              </span>
            </span>
            <span
              v-if="chipOf(model)"
              class="ms-chip"
              :class="!outputsImage(model) && 'tabular-nums'"
              data-testid="model-row-chip"
              >{{ chipOf(model) }}</span
            >
            <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
          </button>
        </div>
      </MotionList>
      <p v-if="!shown.length" class="px-3 py-8 text-center text-xs text-ink-3">
        {{ q ? t('settings.models.noMatchingModels') : t('settings.models.emptyModels') }}
      </p>
    </div>

    <section class="ms-group">
      <button type="button" class="ms-btn ms-btn-lg ms-btn-danger" @click="restore">
        <RotateCcw :size="16" />{{ t('settings.models.resetButton') }}
      </button>
      <p class="ms-group-note">
        {{ t('settings.models.resetNote') }}
      </p>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { AlertCircle, ChevronRight, GripVertical, RotateCcw, Search } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { outputsImage } from '@/shared/models/imageCapabilities'
import MotionList from '@/shared/ui/MotionList.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import { useModelCatalogStore, useProviderStore, type CatalogModel } from '@/features/provider'
import {
  sendProblem,
  sendableRoutes,
  tokensLabel,
  viaLabel,
} from '@/features/settings/models/modelRules'
import { useReorder } from '../ui/useReorder'
import { useJustCreated } from '../ui/useJustCreated'
import { confirmAction } from '../ui/confirm'
import { useSettingsNav } from '../useSettingsNav'
import { errorText } from '../errorText'
import { useFreshModelWorld } from './useFreshModelWorld'

type ModelTab = 'chat' | 'image'
const { t } = useI18n()
const tabs = computed<readonly { id: ModelTab; label: string }[]>(() => [
  { id: 'chat', label: t('settings.models.tabChat') },
  { id: 'image', label: t('settings.models.tabImage') },
])

const nav = useSettingsNav()
const catalog = useModelCatalogStore()
const { models } = storeToRefs(catalog)
const providerStore = useProviderStore()
const world = useFreshModelWorld()
// The defaults a reset brings back, to say what it drops.
onMounted(() => void catalog.loadPresets())

const problemOf = (id: string) => sendProblem(world.value, id)

const chatModels = computed(() => models.value.filter((m) => !outputsImage(m)))
const imageModels = computed(() => models.value.filter((m) => outputsImage(m)))
const hasBothBuckets = computed(() => chatModels.value.length > 0 && imageModels.value.length > 0)

// Pick the initial tab synchronously so useJustCreated's onMounted reveal finds the new row.
const fresh = useJustCreated()
const activeTab = ref<ModelTab>(
  fresh.value && outputsImage(catalog.getModelById(fresh.value)) ? 'image' : 'chat'
)

const tabRefs = ref<Partial<Record<ModelTab, HTMLButtonElement | null>>>({})
const setTabRef = (id: ModelTab, el: HTMLButtonElement | null) => {
  tabRefs.value[id] = el
}
const tabCount = (id: ModelTab) =>
  id === 'image' ? imageModels.value.length : chatModels.value.length

// Searchable past 8 models, as the channel list.
const searchable = computed(() => models.value.length > 8)
const query = ref('')
const q = computed(() => (searchable.value ? query.value.trim().toLowerCase() : ''))

const selectTab = (id: ModelTab) => {
  if (q.value || activeTab.value === id) return
  activeTab.value = id
}
const onTabKey = (e: KeyboardEvent) => {
  if (q.value) return
  const list = tabs.value
  const idx = list.findIndex((t) => t.id === activeTab.value)
  let nextIdx: number | undefined
  if (e.key === 'ArrowRight') nextIdx = (idx + 1) % list.length
  else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + list.length) % list.length
  else if (e.key === 'Home') nextIdx = 0
  else if (e.key === 'End') nextIdx = list.length - 1
  if (nextIdx === undefined) return
  const next = list[nextIdx]
  if (!next) return
  e.preventDefault()
  activeTab.value = next.id
  void nextTick(() => tabRefs.value[next.id]?.focus())
}

const shown = computed(() => {
  if (q.value) {
    return models.value.filter((m) =>
      [m.id, m.name, m.description].some((t) => t.toLowerCase().includes(q.value))
    )
  }
  if (hasBothBuckets.value) {
    return activeTab.value === 'image' ? imageModels.value : chatModels.value
  }
  return models.value
})

const chipOf = (model: CatalogModel): string => {
  if (outputsImage(model)) {
    return q.value ? t('settings.models.tabImage') : ''
  }
  return model.contextWindow ? tokensLabel(model.contextWindow) : ''
}

// Reorder within the active bucket by mapping visible positions back to the single catalog array.
const reorder = useReorder(
  (from, to) => {
    const fromItem = shown.value[from]
    const toItem = shown.value[to]
    if (!fromItem || !toItem) return
    const realFrom = models.value.findIndex((m) => m.id === fromItem.id)
    const realTo = models.value.findIndex((m) => m.id === toItem.id)
    if (realFrom === -1 || realTo === -1) return
    catalog.reorderModel(realFrom, realTo)
  },
  () => shown.value.length
)

const error = ref('')

// As the server resets: the built-in models come back as shipped, in their order; any
// other model survives after them only while it is routed (bound to a channel, or with an
// order of its own).
const routed = (id: string) =>
  providerStore.providers.some((p) => p.bindings.some((b) => b.modelId === id)) ||
  !!catalog.getModelById(id)?.providerPriority?.length ||
  !!catalog.getModelById(id)?.providerPriorityEnabled
const restore = async () => {
  const builtIn = new Set(catalog.presets.map((p) => p.id))
  const dropped = models.value.filter((m) => !m.officialOnly && !builtIn.has(m.id) && !routed(m.id))
  const ok = await confirmAction({
    title: t('settings.models.resetConfirmTitle'),
    body: dropped.length
      ? t('settings.models.resetConfirmBodyDrop', {
          count: dropped.length,
          names: dropped.map((m) => m.name).join(t('common.listSep')),
        })
      : t('settings.models.resetConfirmBodyKeep'),
    confirm: dropped.length
      ? t('settings.models.resetConfirmActionDrop', { count: dropped.length })
      : t('settings.models.resetConfirmAction'),
    danger: dropped.length > 0,
  })
  if (!ok) return
  error.value = ''
  try {
    await catalog.resetToDefaults()
  } catch (err) {
    error.value = errorText(t('settings.models.resetFailed'), err)
  }
}
</script>
