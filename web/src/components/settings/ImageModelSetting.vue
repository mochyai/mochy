<template>
  <!-- Global fallback image model for Agent generate_image calls when the tool call
       does not specify one. -->
  <div class="min-w-0">
    <span id="image-model-label" class="text-sm text-ink">{{
      t('settings.imageModel.title')
    }}</span>
    <p class="mt-1 max-w-md text-xs text-ink-2">
      {{ t('settings.imageModel.desc') }}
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
    aria-labelledby="image-model-label image-model-value"
    :disabled="saving"
    :aria-busy="saving || undefined"
    @click="openPicker"
  >
    <span id="image-model-value" class="truncate">{{ shown }}</span>
    <ChevronRight :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
  </button>
  <ModelPickerSheet
    :model-value="defaultImageModel"
    :open="picking"
    :world="world"
    :title="t('settings.imageModel.pickerTitle')"
    :empty-label="t('settings.imageModel.auto')"
    :empty-hint="t('settings.imageModel.autoHint')"
    :filter="outputsImage"
    @update:model-value="pick"
    @close="picking = false"
  />
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { AlertCircle, ChevronRight } from '@/shared/icons'
import { t } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { modelNameOf } from '@/features/settings/agents/agentRules'
import { useModelWorld } from '@/features/settings/models/useModelWorld'
import { sendProblem } from '@/features/settings/models/modelRules'
import { outputsImage } from '@/shared/models/imageCapabilities'
import ModelPickerSheet from './agents/ModelPickerSheet.vue'
import { refreshBalancesAndComputers } from './ui/useRefreshOnOpen'

const emit = defineEmits<{ (e: 'save', saving: Promise<void>): void }>()

const preferenceStore = usePreferenceStore()
const { defaultImageModel } = storeToRefs(preferenceStore)
const world = useModelWorld()

const problem = computed(() => {
  if (!defaultImageModel.value || !world.value.catalog.length) return ''
  const entry = world.value.catalog.find((m) => m.id === defaultImageModel.value)
  if (entry && !outputsImage(entry)) return t('settings.imageModel.notSupported')
  return sendProblem(world.value, defaultImageModel.value)
})
const shown = computed(() =>
  defaultImageModel.value
    ? modelNameOf(world.value, defaultImageModel.value)
    : t('settings.imageModel.auto')
)

const picking = ref(false)
const openPicker = () => {
  picking.value = true
  refreshBalancesAndComputers()
}

const saving = ref(false)
const pick = (id: string) => {
  if (id === defaultImageModel.value) return
  saving.value = true
  const save = preferenceStore.setDefaultImageModel(id)
  const done = () => (saving.value = false)
  void save.then(done, done)
  emit('save', save)
}
</script>
