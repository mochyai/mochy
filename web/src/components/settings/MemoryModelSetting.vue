<template>
  <!-- The model memory is extracted and consolidated with. The caller gives the row's
       layout; this fills it. With memory off the row stays in place, veiled. -->
  <div class="min-w-0">
    <span id="memory-model-label" class="text-sm" :class="veiled ? 'text-ink-3' : 'text-ink'">{{
      t('settings.memoryModel.title')
    }}</span>
    <!-- Both lines share one cell and the hidden one keeps its room: on a phone the
         description wraps, and turning memory on or off must move nothing below. -->
    <p class="mt-1 grid max-w-md text-xs">
      <span class="col-start-1 row-start-1 text-ink-2" :style="veiled ? hidden : undefined">{{
        description
      }}</span>
      <span class="col-start-1 row-start-1 text-ink-3" :style="veiled ? undefined : hidden">{{
        t('settings.memoryModel.needMemory')
      }}</span>
    </p>
    <p v-if="problem" class="mt-1 flex items-center gap-1 text-xs ms-warn">
      <AlertCircle :size="12" class="shrink-0" aria-hidden="true" />
      <span>{{ problem }}</span>
    </p>
    <p v-if="retryClock" class="mt-1 flex items-center gap-1 text-xs ms-warn">
      <AlertCircle :size="12" class="shrink-0" aria-hidden="true" />
      <span>{{ t('settings.memoryModel.retryAt', { time: retryClock }) }}</span>
    </p>
  </div>
  <button
    type="button"
    class="flex min-w-0 max-w-1/2 shrink-0 items-center gap-1 self-stretch text-sm text-ink-2 enabled:hover:text-ink disabled:text-ink-3"
    aria-haspopup="dialog"
    aria-labelledby="memory-model-label memory-model-value"
    :disabled="veiled || saving"
    :aria-busy="saving || undefined"
    :data-veiled="veiled ? 'true' : undefined"
    @click="openPicker"
  >
    <span id="memory-model-value" class="truncate">{{ shown }}</span>
    <ChevronRight :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
  </button>
  <ModelPickerSheet
    :model-value="memoryModel"
    :open="picking"
    :world="world"
    :empty-label="emptyLabel"
    @update:model-value="pick"
    @close="picking = false"
  />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { AlertCircle, ChevronRight } from '@/shared/icons'
import { locale, t } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { modelNameOf } from '@/features/settings/agents/agentRules'
import { useModelWorld } from '@/features/settings/models/useModelWorld'
import { sendProblem } from '@/features/settings/models/modelRules'
import ModelPickerSheet from './agents/ModelPickerSheet.vue'
import { refreshBalancesAndComputers } from './ui/useRefreshOnOpen'

const emit = defineEmits<{ (e: 'save', saving: Promise<void>): void }>()

const preferenceStore = usePreferenceStore()
const { memoryEnabled, memoryModel, memoryDefaultModel, memoryRetryAt } =
  storeToRefs(preferenceStore)
// Names come from the catalog the app keeps; what can send is read again only
// when the picker, which shows it, opens.
const world = useModelWorld()

const veiled = computed(() => !memoryEnabled.value)
// What is wrong with the chosen model, by the agent page's rule; while the list
// is still empty (loading) nothing is said.
const problem = computed(() =>
  memoryEnabled.value && memoryModel.value && world.value.catalog.length
    ? sendProblem(world.value, memoryModel.value)
    : ''
)
const hidden = { visibility: 'hidden' } as const
const defaultName = computed(() =>
  memoryDefaultModel.value ? modelNameOf(world.value, memoryDefaultModel.value) : ''
)
const shown = computed(() =>
  memoryModel.value
    ? modelNameOf(world.value, memoryModel.value)
    : t('settings.memoryModel.default')
)
const description = computed(() =>
  defaultName.value
    ? t('settings.memoryModel.descWithDefault', { name: defaultName.value })
    : t('settings.memoryModel.descFollowChat')
)
const emptyLabel = computed(() =>
  defaultName.value
    ? t('settings.memoryModel.emptyWithDefault', { name: defaultName.value })
    : t('settings.memoryModel.emptyFollowChat')
)
const retryClock = computed(() => {
  if (veiled.value || !memoryRetryAt.value) return ''
  const at = new Date(memoryRetryAt.value)
  if (Number.isNaN(at.getTime())) return ''
  return at.toLocaleTimeString(locale.value, {
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  })
})

const picking = ref(false)
const openPicker = () => {
  picking.value = true
  refreshBalancesAndComputers()
}
// Turned off elsewhere (another tab, another device): nothing is left to pick.
watch(veiled, (off) => {
  if (off) picking.value = false
})

// One save at a time: the entry waits for the server's answer, so a quick
// A→B→A cannot land out of order. The caller says when it fails.
const saving = ref(false)
const pick = (id: string) => {
  if (id === memoryModel.value) return
  saving.value = true
  const save = preferenceStore.setMemoryModel(id)
  // Settled either way; the failure itself is the caller's to show.
  const done = () => (saving.value = false)
  void save.then(done, done)
  emit('save', save)
}
</script>
