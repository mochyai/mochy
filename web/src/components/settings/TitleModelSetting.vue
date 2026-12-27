<template>
  <!-- The model used for background session title summarization. With title
       summarization off the row stays in place, veiled. -->
  <div class="min-w-0">
    <span id="title-model-label" class="text-sm" :class="veiled ? 'text-ink-3' : 'text-ink'">{{
      t('settings.titleModel.title')
    }}</span>
    <!-- Both lines share one cell so toggling the switch never shifts rows below. -->
    <p class="mt-1 grid max-w-md text-xs">
      <span class="col-start-1 row-start-1 text-ink-2" :style="veiled ? hidden : undefined">{{
        t('settings.titleModel.desc')
      }}</span>
      <span class="col-start-1 row-start-1 text-ink-3" :style="veiled ? undefined : hidden">{{
        t('settings.titleModel.needEnabled')
      }}</span>
    </p>
    <p v-if="problem" class="mt-1 flex items-center gap-1 text-xs ms-warn">
      <AlertCircle :size="12" class="shrink-0" aria-hidden="true" />
      <span>{{ problem }}</span>
    </p>
  </div>
  <button
    type="button"
    class="flex min-w-0 max-w-1/2 shrink-0 items-center gap-1 self-stretch text-sm text-ink-2 enabled:hover:text-ink disabled:text-ink-3"
    aria-haspopup="dialog"
    aria-labelledby="title-model-label title-model-value"
    :disabled="veiled || saving"
    :aria-busy="saving || undefined"
    :data-veiled="veiled ? 'true' : undefined"
    @click="openPicker"
  >
    <span id="title-model-value" class="truncate">{{ shown }}</span>
    <ChevronRight :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
  </button>
  <ModelPickerSheet
    :model-value="titleSummaryModel"
    :open="picking"
    :world="world"
    :title="t('settings.titleModel.pickerTitle')"
    :empty-label="t('settings.memoryModel.emptyFollowChat')"
    :filter="outputsText"
    @update:model-value="pick"
    @close="picking = false"
  />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { AlertCircle, ChevronRight } from '@/shared/icons'
import { t } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { modelNameOf } from '@/features/settings/agents/agentRules'
import { useModelWorld } from '@/features/settings/models/useModelWorld'
import { sendProblem } from '@/features/settings/models/modelRules'
import { outputsText } from '@/shared/models/imageCapabilities'
import ModelPickerSheet from './agents/ModelPickerSheet.vue'
import { refreshBalancesAndComputers } from './ui/useRefreshOnOpen'

const emit = defineEmits<{ (e: 'save', saving: Promise<void>): void }>()

const preferenceStore = usePreferenceStore()
const { titleSummaryEnabled, titleSummaryModel } = storeToRefs(preferenceStore)
const world = useModelWorld()

const veiled = computed(() => !titleSummaryEnabled.value)
const hidden = { visibility: 'hidden' } as const
const problem = computed(() => {
  if (!titleSummaryEnabled.value || !titleSummaryModel.value || !world.value.catalog.length) {
    return ''
  }
  const entry = world.value.catalog.find((m) => m.id === titleSummaryModel.value)
  if (entry && !outputsText(entry)) return t('settings.titleModel.notSupported')
  return sendProblem(world.value, titleSummaryModel.value)
})
const shown = computed(() =>
  titleSummaryModel.value
    ? modelNameOf(world.value, titleSummaryModel.value)
    : t('settings.memoryModel.default')
)

const picking = ref(false)
const openPicker = () => {
  picking.value = true
  refreshBalancesAndComputers()
}
watch(veiled, (off) => {
  if (off) picking.value = false
})

const saving = ref(false)
const pick = (id: string) => {
  if (id === titleSummaryModel.value) return
  saving.value = true
  const save = preferenceStore.setTitleSummaryModel(id)
  const done = () => (saving.value = false)
  void save.then(done, done)
  emit('save', save)
}
</script>
