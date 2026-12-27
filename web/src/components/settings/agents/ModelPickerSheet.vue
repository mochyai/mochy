<template>
  <!-- Pick a model by name; a model that cannot send now says why. Given an
       empty-label, a first row under that label picks ''. -->
  <BaseDialog :is-open="open" max-width="md:max-w-sm" :labelledby="titleId" @close="$emit('close')">
    <div class="flex max-h-[80vh] flex-col">
      <div class="px-5 pt-3 pb-3">
        <h3 :id="titleId" class="text-base font-medium text-ink">
          {{ title || t('settings.agents.pickModelTitle') }}
        </h3>
        <div class="relative mt-3">
          <Search
            :size="14"
            class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-ink-3"
          />
          <input
            v-model="query"
            class="ms-input surface-input !pl-9"
            type="search"
            :placeholder="t('settings.agents.searchModelsPlaceholder')"
            :aria-label="t('settings.agents.searchModelsPlaceholder')"
          />
        </div>
      </div>
      <div
        class="min-h-0 flex-1 overflow-y-auto px-3 pb-4"
        role="listbox"
        :aria-label="t('settings.agents.modelsListAria')"
        @keydown="rovingKey"
      >
        <div class="ms-rows">
          <button
            v-if="showEmpty"
            type="button"
            role="option"
            class="ms-row"
            :aria-selected="modelValue === ''"
            :tabindex="tabStop === '' ? 0 : -1"
            @click="pick('')"
          >
            <AgentAvatar size="lg" :mark="false" />
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ emptyLabel }}</span></span
              >
              <span v-if="emptyHint" class="ms-row-sub"
                ><span>{{ emptyHint }}</span></span
              >
            </span>
            <Check v-if="modelValue === ''" :size="16" class="text-primary" />
          </button>
          <button
            v-for="m in matches"
            :key="m.id"
            type="button"
            role="option"
            class="ms-row"
            :aria-selected="modelValue === m.id"
            :tabindex="tabStop === m.id ? 0 : -1"
            @click="pick(m.id)"
          >
            <AgentAvatar :model-id="m.id" size="lg" :mark="false" />
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ m.name }}</span></span
              >
              <span v-if="problemOf(m.id)" class="ms-row-sub ms-warn">
                <AlertCircle :size="12" class="shrink-0" /><span>{{ problemOf(m.id) }}</span>
              </span>
            </span>
            <Check v-if="modelValue === m.id" :size="16" class="text-primary" />
          </button>
        </div>
        <p v-if="!matches.length && !showEmpty" class="px-3 py-8 text-center text-xs text-ink-3">
          {{ query.trim() ? t('settings.agents.noMatchingModels') : t('settings.agents.noModels') }}
        </p>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { AlertCircle, Check, Search } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import type { CatalogModel } from '@/features/provider'
import { sendProblem, type ModelWorld } from '@/features/settings/models/modelRules'
import { rovingKey } from '../ui/roving'
import '../ui/settings.css'

const props = defineProps<{
  open: boolean
  modelValue: string
  world: ModelWorld
  title?: string
  /** Offers a first row picking '' (no model chosen), named by this. */
  emptyLabel?: string
  /** A line under the empty row saying what '' does. */
  emptyHint?: string
  filter?: (model: CatalogModel) => boolean
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'update:modelValue', id: string): void }>()

const { t } = useI18n()
const titleId = useId()
const query = ref('')
watch(
  () => props.open,
  () => (query.value = '')
)
const problemOf = (id: string) => sendProblem(props.world, id)
const matches = computed(() => {
  const q = query.value.trim().toLowerCase()
  const base = props.filter ? props.world.catalog.filter(props.filter) : props.world.catalog
  return base.filter(
    (m) => !q || m.id.toLowerCase().includes(q) || m.name.toLowerCase().includes(q)
  )
})
// One tab stop for the list: the chosen row when it is shown, else the first.
// The empty choice is not a model: a search lists models only.
const showEmpty = computed(() => props.emptyLabel !== undefined && !query.value.trim())
const tabStop = computed(() => {
  const ids = [...(showEmpty.value ? [''] : []), ...matches.value.map((m) => m.id)]
  return ids.includes(props.modelValue) ? props.modelValue : ids[0]
})
const pick = (id: string) => {
  emit('update:modelValue', id)
  emit('close')
}
</script>
