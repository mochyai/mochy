<template>
  <!-- Pick a model from the model list, searchable; optionally offer to create one, which
       stays in reach while searching: a search that finds nothing is when it is wanted. -->
  <div>
    <div class="relative mx-2 mb-1">
      <Search
        :size="14"
        class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-ink-3"
      />
      <input
        :value="query"
        class="ms-input surface-input !pl-9"
        type="search"
        :placeholder="t('settings.channels.searchModels')"
        :aria-label="t('settings.channels.searchModels')"
        @input="$emit('update:query', ($event.target as HTMLInputElement).value)"
      />
    </div>
    <div
      ref="list"
      class="ms-rows relative max-h-60 overflow-y-auto"
      role="radiogroup"
      :aria-label="t('settings.channels.linkedModelGroup')"
      @keydown="rovingKey"
    >
      <template v-if="create">
        <button
          type="button"
          role="radio"
          class="ms-row create"
          :aria-checked="model === NEW"
          :tabindex="tabStop === NEW ? 0 : -1"
          @click="model = NEW"
        >
          <span class="create-slot" aria-hidden="true"><Plus :size="14" /></span>
          <span class="ms-row-main">
            <span class="ms-row-title"
              ><span class="create-title">{{ t('settings.channels.createModel') }}</span></span
            >
            <span class="ms-row-sub"
              ><span>{{ t('settings.channels.createModelWithId', { id: create }) }}</span></span
            >
          </span>
          <Check v-if="model === NEW" :size="16" class="text-primary" />
        </button>
        <div v-if="matches.length" class="ms-group-title px-2 pt-2 pb-1">
          {{ t('settings.channels.existingModels') }}
        </div>
      </template>
      <button
        v-for="m in matches"
        :key="m.id"
        type="button"
        role="radio"
        class="ms-row ms-row-single"
        :aria-checked="model === m.id"
        :tabindex="tabStop === m.id ? 0 : -1"
        @click="model = m.id"
      >
        <AgentAvatar :model-id="m.id" size="md" :mark="false" />
        <span class="ms-row-main text-sm">{{ m.name }}</span>
        <Check v-if="model === m.id" :size="16" class="text-primary" />
      </button>
    </div>
  </div>
</template>

<script lang="ts">
/** The choice that creates a model named after the ID. */
export const NEW = '\0new'
</script>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { t } from '@/shared/i18n'
import { Check, Plus, Search } from '@/shared/icons'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import { useModelCatalogStore } from '@/features/provider'
import { closeness, type Named } from '@/features/settings/channels/modelMatch'
import { rovingKey } from '../ui/roving'

/** near: the ID being linked; the models closest to it come first. */
const props = defineProps<{ query: string; create?: string; near?: string }>()
defineEmits<{ (e: 'update:query', q: string): void }>()
const model = defineModel<string>({ required: true })

const catalog = useModelCatalogStore()
// The models the search finds, those closest to the ID first.
const ranked = <T extends Named>(list: T[]) => {
  const q = props.query.trim().toLowerCase()
  const hits = list.filter(
    (m) => !q || m.id.toLowerCase().includes(q) || m.name.toLowerCase().includes(q)
  )
  const near = props.near
  return near ? [...hits].sort((a, b) => closeness(near, b) - closeness(near, a)) : hits
}
const matches = computed(() => ranked(catalog.models))
// One tab stop for the group: the checked choice when it is shown, else the first.
const tabStop = computed(() => {
  const shown = [...(props.create ? [NEW] : []), ...matches.value.map((m) => m.id)]
  return shown.includes(model.value) ? model.value : shown[0]
})

// Open on the current choice, which may sit far down a long list.
const list = ref<HTMLElement>()
onMounted(() => {
  const container = list.value
  const el = container?.querySelector<HTMLElement>('[aria-checked="true"]')
  if (container && el) container.scrollTop = el.offsetTop - 8
})
</script>

<style scoped>
/* Not a model yet: an empty slot where the avatar goes, in the accent. */
.create-slot {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  border: 1px dashed hsl(var(--primary) / 0.6);
  background: var(--accent-fill-1);
  color: hsl(var(--primary));
}
.create-title {
  color: hsl(var(--primary));
  font-weight: 500;
}
</style>
