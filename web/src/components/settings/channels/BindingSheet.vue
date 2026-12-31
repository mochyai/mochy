<template>
  <!-- One of a channel's model IDs, and the model it stands for. -->
  <BaseDialog
    :is-open="!!binding"
    max-width="md:max-w-md"
    :label="`${id} · ${provider.name}`"
    @close="$emit('close')"
  >
    <div v-if="binding" class="flex max-h-[85vh] flex-col">
      <div class="flex items-center gap-3 px-5 pt-3 pb-3">
        <AgentAvatar :model-id="iconId" size="lg" :mark="false" />
        <div class="min-w-0 flex-1">
          <h3 class="text-base font-medium text-ink">
            <input
              v-if="renaming"
              ref="renameInput"
              v-model="renameDraft"
              class="name name-input"
              type="text"
              autocomplete="off"
              spellcheck="false"
              enterkeyhint="done"
              :aria-label="t('settings.channels.channelIdAria')"
              @keydown.enter.prevent="commitRename"
              @keydown.esc.prevent.stop="renaming = false"
              @blur="commitRename"
            />
            <button
              v-else
              type="button"
              class="name"
              :title="t('settings.channels.editChannelIdTitle')"
              @click="startRename"
            >
              <span class="truncate">{{ id }}</span>
              <PencilLine :size="13" class="shrink-0 text-ink-3" aria-hidden="true" />
            </button>
          </h3>
          <p class="truncate text-xs text-ink-3">
            {{ provider.name }} ·
            <template v-if="target === NEW">{{
              t('settings.channels.newModelNamed', { name: modelName(id) })
            }}</template>
            <template v-else-if="target">{{
              t('settings.channels.linkedModelNamed', { name: modelName(target) })
            }}</template>
            <span v-else class="text-warn-ink">{{ t('settings.channels.unlinkedModel') }}</span>
          </p>
        </div>
      </div>

      <div class="min-h-0 flex-1 overflow-y-auto px-3 pb-2">
        <p v-if="idProblem" class="ms-error mx-2 -mt-1 mb-2">{{ idProblem }}</p>
        <p
          v-if="!target"
          class="mx-2 mb-3 flex items-start gap-2 rounded-lg bg-[color-mix(in_oklch,var(--warn)_10%,transparent)] px-3 py-2 text-xs leading-5 text-warn-ink"
        >
          <AlertCircle :size="14" class="mt-0.5 shrink-0" />{{
            t('settings.channels.unlinkedBanner')
          }}
        </p>
        <div class="ms-group-head">
          <span class="ms-group-title">{{ t('settings.channels.linkedModelGroup') }}</span>
        </div>
        <ModelChoice
          v-model="target"
          :query="query"
          :create="catalog.getModelById(id) ? '' : id"
          :near="id"
          @update:query="query = $event"
        />

        <template v-if="provider.supportedFormats.length > 1">
          <div class="ms-group-head mt-4">
            <span class="ms-group-title">{{ t('settings.channels.apiFormat') }}</span>
          </div>
          <div class="px-2">
            <PillToggle
              :aria-label="t('settings.channels.apiFormat')"
              :model-value="format"
              :options="formatOptions"
              @update:model-value="pickedFormat = String($event)"
            />
          </div>
        </template>
      </div>

      <p v-if="error" role="alert" class="ms-error px-5 pb-2">{{ error }}</p>
      <div class="flex items-center gap-2 border-t border-line px-5 py-3">
        <button type="button" class="ms-btn ms-btn-ghost-danger" :disabled="busy" @click="remove">
          {{ t('settings.channels.removeFromChannel') }}
        </button>
        <span class="flex-1" />
        <button type="button" class="ms-btn ms-btn-ghost" @click="$emit('close')">
          {{ t('settings.ui.cancel') }}
        </button>
        <button
          type="button"
          class="ms-btn ms-btn-primary"
          :disabled="!!idProblem || busy"
          @click="save"
        >
          {{ t('settings.ui.save') }}
        </button>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { AlertCircle, PencilLine } from '@/shared/icons'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import PillToggle from '@/shared/ui/PillToggle.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import {
  bindingKey,
  channelIdProblem,
  formatFor,
  useModelCatalogStore,
  useProviderStore,
  type Provider,
  type ProviderModelBinding,
} from '@/features/provider'
import { confirmAction } from '../ui/confirm'
import { errorText } from '../errorText'
import ModelChoice, { NEW } from './ModelChoice.vue'
import { formatLabel } from '@/features/settings/channels/channelRules'

const props = defineProps<{ provider: Provider; binding: ProviderModelBinding | null }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const providerStore = useProviderStore()
const catalog = useModelCatalogStore()
// A model created under an ID the site knows takes that model's name and fields.
onMounted(() => void catalog.loadPresets())
const modelName = catalog.modelName

const formatOptions = computed(() =>
  props.provider.supportedFormats.map((f) => ({ value: f, label: formatLabel(f) }))
)

/** The ID the channel is called with. */
const id = ref('')
/** The model the ID stands for: '' none yet, NEW one created from the ID. */
const target = ref('')
/** The format chosen in the sheet; '' none, so it stays the binding's. */
const pickedFormat = ref('')
const query = ref('')
const error = ref('')
const busy = ref(false)
/** The ID's title is an input, editing it in place. */
const renaming = ref(false)
watch(
  () => props.binding,
  (b) => {
    if (!b) return
    id.value = bindingKey(b)
    target.value = b.modelId
    pickedFormat.value = ''
    query.value = ''
    error.value = ''
    renaming.value = false
  },
  { immediate: true }
)
// An unlinked ID linked now takes the model's native format, unless one is chosen here.
const format = computed(() => {
  const b = props.binding
  if (pickedFormat.value || !b) return pickedFormat.value
  if (!b.modelId && target.value)
    return formatFor(
      props.provider.supportedFormats,
      target.value === NEW ? id.value : target.value
    )
  return b.supportedFormats[0] ?? props.provider.supportedFormats[0] ?? ''
})

// --- Renaming the ID, in place ---
const renameDraft = ref('')
// The linked model's icon; with none yet, the ID's own, following the ID as it is typed.
const iconId = computed(() =>
  target.value && target.value !== NEW
    ? target.value
    : renaming.value
      ? renameDraft.value.trim()
      : id.value
)
const renameInput = ref<HTMLInputElement>()
const startRename = async () => {
  renameDraft.value = id.value
  renaming.value = true
  await nextTick()
  renameInput.value?.select()
}
const commitRename = () => {
  if (!renaming.value) return
  renaming.value = false
  const next = renameDraft.value.trim()
  if (!next) return
  id.value = next
  // "Create a model" follows the ID; once a model of that ID exists, link it instead.
  if (target.value === NEW && catalog.getModelById(next)) target.value = next
}

const idProblem = computed(() =>
  props.binding ? channelIdProblem(props.provider, id.value, props.binding) : ''
)

const save = async () => {
  const b = props.binding
  if (!b) return
  error.value = ''
  busy.value = true
  try {
    // A new model is created under the ID by attach.
    const modelId = target.value === NEW ? id.value : target.value
    const oldKey = bindingKey(b)
    await providerStore.attach(props.provider.id, id.value, modelId, {
      format: format.value || undefined,
      replaces: oldKey,
    })
    emit('close')
  } catch (err) {
    error.value = errorText(t('settings.channels.saveFailed'), err)
  } finally {
    busy.value = false
  }
}

const remove = async () => {
  const b = props.binding
  if (!b) return
  const key = bindingKey(b)
  const parts = [
    b.modelId
      ? t('settings.channels.removeBindingBodyLinked', {
          model: modelName(b.modelId),
          channel: props.provider.name,
        })
      : t('settings.channels.removeBindingBodyUnlinked', { channel: props.provider.name }),
  ]
  if (b.overrideApiId && b.modelId)
    parts.push(t('settings.channels.removeBindingOverrideNote', { key }))
  const ok = await confirmAction({
    title: t('settings.channels.removeBindingTitle', { key }),
    body: t('settings.channels.removeBindingBody', {
      detail: parts.join(t('common.commaSep')),
    }),
    confirm: t('settings.channels.removeConfirm'),
    danger: true,
  })
  if (!ok || props.binding !== b) return
  error.value = ''
  busy.value = true
  try {
    await providerStore.removeBinding(props.provider.id, key)
    emit('close')
  } catch (err) {
    error.value = errorText(t('settings.channels.removeFailed'), err)
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
/* The ID reads as the title and edits in place, as a thinking level's name does. */
.name {
  display: flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  height: 24px;
  margin-left: -6px;
  padding: 0 6px;
  border-radius: 6px;
  font: inherit;
  color: var(--ink);
}
button.name:hover {
  background: var(--fill-1);
}
button.name:focus-visible {
  outline: 2px solid var(--mark);
}
.name-input {
  width: calc(100% + 6px);
  background: var(--fill-2);
  box-shadow: inset 0 0 0 0.5px var(--line-strong);
  outline: none;
}
</style>
