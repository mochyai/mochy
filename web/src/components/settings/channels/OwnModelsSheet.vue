<template>
  <!-- The user's own models, to put on a channel under their model IDs: for a model the
       channel does not list, or a channel whose list cannot be read. -->
  <BaseDialog :is-open="open" max-width="md:max-w-md" :labelledby="titleId" @close="close">
    <div class="flex max-h-[80vh] flex-col">
      <div class="px-5 pt-3 pb-3">
        <h3 :id="titleId" class="text-base font-medium text-ink">
          {{ t('settings.channels.pickFromMyModels') }}
        </h3>
        <p class="mt-1 text-xs text-ink-3">
          {{ t('settings.channels.ownModelsDesc', { name: channel.name }) }}
        </p>
        <div class="relative mt-3">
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
      </div>
      <div class="min-h-0 flex-1 overflow-y-auto px-3 pb-2">
        <div class="ms-rows" role="group" :aria-label="t('settings.channels.myModelsAria')">
          <button
            v-for="m in matches"
            :key="m.id"
            type="button"
            role="checkbox"
            class="ms-row"
            :aria-checked="m.added || picked.has(m.id)"
            :aria-disabled="m.added || undefined"
            :data-unavailable="m.added || undefined"
            @click="toggle(m)"
          >
            <span class="ms-check" :data-on="m.added || picked.has(m.id)" aria-hidden="true"
              ><Check v-if="m.added || picked.has(m.id)" :size="12"
            /></span>
            <AgentAvatar :model-id="m.id" size="md" :mark="false" />
            <span class="ms-row-main">
              <span class="ms-row-title"
                ><span>{{ m.name }}</span></span
              >
              <span class="ms-row-sub"
                ><span class="font-mono">{{ m.id }}</span></span
              >
            </span>
            <span v-if="m.added" class="ms-chip">{{ t('settings.channels.addedBadge') }}</span>
          </button>
        </div>
        <p v-if="!matches.length" class="px-3 py-8 text-center text-xs text-ink-3">
          {{
            query.trim()
              ? t('settings.channels.noMatchingModels')
              : t('settings.channels.noModelsYet')
          }}
        </p>
      </div>
      <div class="flex items-center gap-2 border-t border-line px-5 py-3">
        <span class="text-xs tabular-nums text-ink-3" aria-live="polite">
          <template v-if="picked.size">{{
            t('settings.channels.pickedCount', { count: picked.size })
          }}</template>
        </span>
        <span class="flex-1" />
        <button type="button" class="ms-btn ms-btn-ghost" @click="close">
          {{ t('settings.ui.cancel') }}
        </button>
        <button type="button" class="ms-btn ms-btn-primary" :disabled="!picked.size" @click="add">
          {{ t('settings.channels.add') }}
        </button>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, useId, watch } from 'vue'
import { t } from '@/shared/i18n'
import { Check, Search } from '@/shared/icons'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import { useModelCatalogStore, type BindingRef } from '@/features/provider'
import { hasModel } from '@/features/settings/channels/channelRules'

const props = defineProps<{
  open: boolean
  channel: { name: string; bindings: readonly BindingRef[] }
}>()
const emit = defineEmits<{ (e: 'close'): void; (e: 'add', modelIds: string[]): void }>()

const titleId = useId()
const catalog = useModelCatalogStore()
const query = ref('')
const picked = reactive(new Set<string>())
watch(
  () => props.open,
  (open) => {
    if (!open) return
    query.value = ''
    picked.clear()
  }
)

// A model the channel already sends is shown checked and cannot be picked again.
const matches = computed(() => {
  const q = query.value.trim().toLowerCase()
  return catalog.models
    .filter((m) => !q || m.id.toLowerCase().includes(q) || m.name.toLowerCase().includes(q))
    .map((m) => ({ id: m.id, name: m.name, added: hasModel(props.channel, m.id) }))
})
const toggle = (m: { id: string; added: boolean }) => {
  if (m.added) return
  if (picked.has(m.id)) picked.delete(m.id)
  else picked.add(m.id)
}

const close = () => emit('close')
// In the model list's order, whatever order they were checked in.
const add = () => {
  emit(
    'add',
    catalog.models.map((m) => m.id).filter((id) => picked.has(id))
  )
  close()
}
</script>
