<template>
  <!-- Built-in model spec picker: choosing a row adopts its context window, sweet spot, and
       default thinking ladder, then closes the sheet. Aligned with ChannelIdSheet / ModelPickerSheet. -->
  <BaseDialog :is-open="open" max-width="md:max-w-sm" :labelledby="titleId" @close="emit('close')">
    <div class="flex max-h-[80vh] flex-col">
      <div class="px-5 pt-3 pb-3">
        <h3 :id="titleId" class="text-base font-medium text-ink">
          {{ t('settings.models.referenceSheetTitle') }}
        </h3>
        <p class="mt-1 text-xs leading-5 text-ink-3">
          {{ t('settings.models.referenceSheetDesc') }}
        </p>
      </div>

      <div class="min-h-0 flex-1 overflow-y-auto px-3 pb-4">
        <div
          ref="listEl"
          class="ms-rows"
          role="listbox"
          :aria-label="t('settings.models.referenceListAria')"
          @keydown="rovingKey"
        >
          <button
            type="button"
            role="option"
            class="ms-row"
            :aria-selected="!modelValue"
            :tabindex="tabStop === '' ? 0 : -1"
            @click="pick('')"
          >
            <span class="ref-empty-avatar" aria-hidden="true">—</span>
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ t('settings.models.referenceNoneTitle') }}</span></span
              >
              <span class="ms-row-sub"
                ><span>{{ t('settings.models.referenceNoneSub') }}</span></span
              >
            </span>
            <Check v-if="!modelValue" :size="16" class="text-primary" />
          </button>

          <button
            v-for="p in presets"
            :key="p.id"
            type="button"
            role="option"
            class="ms-row"
            :aria-selected="modelValue === p.id"
            :tabindex="tabStop === p.id ? 0 : -1"
            @click="pick(p.id)"
          >
            <AgentAvatar :model-id="p.id" size="md" :mark="false" aria-hidden="true" />
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ p.name }}</span></span
              >
              <span class="ms-row-sub">
                <span class="font-mono tabular-nums">{{ presetSummary(p) }}</span>
              </span>
            </span>
            <Check v-if="modelValue === p.id" :size="16" class="text-primary" />
          </button>
        </div>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from 'vue'
import { Check } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import type { ModelPreset } from '@/features/provider'
import { presetSummary } from '@/features/settings/models/modelRules'
import { rovingKey } from '../ui/roving'

const props = defineProps<{
  open: boolean
  presets: ModelPreset[]
  modelValue: string
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'select', presetId: string): void
}>()

const { t } = useI18n()
const titleId = useId()
const listEl = ref<HTMLElement>()

const tabStop = computed(() =>
  props.presets.some((p) => p.id === props.modelValue) ? props.modelValue : ''
)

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

const pick = (presetId: string) => {
  emit('select', presetId)
  emit('close')
}
</script>

<style scoped>
.ref-empty-avatar {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 24px;
  height: 24px;
  border-radius: 9999px;
  background: var(--fill-1);
  color: var(--ink-2);
  font-size: var(--text-xs);
  font-weight: 500;
  line-height: 1;
}
</style>
