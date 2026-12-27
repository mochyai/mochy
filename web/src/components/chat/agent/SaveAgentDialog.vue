<script setup lang="ts">
import { computed, nextTick, ref, useId } from 'vue'
import { t } from '@/shared/i18n'
import { X } from '@/shared/icons'
import type { SaveTargetSnapshot, ToolOption } from '@/features/agent/sessionTypes'
import { isOverrideEmpty } from '@/features/agent/overrideSchema'
import ModelAvatar from '../ModelAvatar.vue'
import { thinkingSummary } from '@/features/agent/thinking'

const props = defineProps<{
  models: { id: string; name: string }[]
  tools: ToolOption[]
  targetDeleted?: boolean
  saving: boolean
  error: string
}>()
const emit = defineEmits<{ save: [name: string, update: boolean]; close: [] }>()
const dialog = ref<HTMLDialogElement>()
const titleId = useId()
const nameInputId = useId()
const actionRadioName = useId()
const name = ref('')
const action = ref<'update' | 'new'>('new')
const locked = ref<SaveTargetSnapshot | null>(null)

const activeConfig = computed(() => locked.value?.draftSnapshot)
const isSaved = computed(() => !!locked.value?.targetId)
const isUpdate = computed(() => isSaved.value && action.value === 'update')
const updateBlockedByDelete = computed(() => isUpdate.value && !!props.targetDeleted)
const updateHasNoChanges = computed(
  () =>
    isUpdate.value &&
    !!locked.value &&
    name.value.trim() === locked.value.initialName &&
    isOverrideEmpty(locked.value.overrideSnapshot)
)
const submitDisabled = computed(
  () =>
    !locked.value ||
    props.saving ||
    !name.value.trim() ||
    updateBlockedByDelete.value ||
    updateHasNoChanges.value
)
const subtitle = computed(() =>
  !isSaved.value
    ? t('chatUi.saveAgent.tempSubtitle')
    : isUpdate.value
      ? t('chatUi.saveAgent.updateSubtitle')
      : t('chatUi.saveAgent.newSubtitle')
)
const displayError = computed(() =>
  updateBlockedByDelete.value ? t('chatUi.saveAgent.deletedNotice') : props.error
)
const modelName = computed(() => {
  const id = activeConfig.value?.model ?? ''
  return props.models.find((m) => m.id === id)?.name || id
})

async function open(snapshot: SaveTargetSnapshot) {
  locked.value = snapshot
  name.value = snapshot.initialName
  action.value = snapshot.initialAction
  // Flush reactive heading text before showModal() so screen readers announce the updated title.
  await nextTick()
  if (locked.value && dialog.value && !dialog.value.open) {
    dialog.value.showModal()
  }
}
function handleClosed() {
  if (!locked.value) return
  locked.value = null
  emit('close')
}
function close() {
  handleClosed()
  dialog.value?.close()
}
function dismiss() {
  if (!props.saving) close()
}
function submit() {
  if (!submitDisabled.value) emit('save', name.value.trim(), isUpdate.value)
}
defineExpose({ open, close })
</script>
<template>
  <dialog
    ref="dialog"
    class="save-agent-dialog workspace-popover"
    :aria-labelledby="titleId"
    @click="$event.target === dialog && dismiss()"
    @cancel="props.saving && $event.preventDefault()"
    @close="handleClosed"
  >
    <form @submit.prevent="submit">
      <div class="dialog-title">
        <h2 :id="titleId">
          {{ isSaved ? t('chatUi.saveAgent.titleSaved') : t('chatUi.saveAgent.titleTemp') }}
        </h2>
        <button
          type="button"
          :aria-label="t('chatUi.saveAgent.closeAria')"
          :disabled="saving"
          @click="dismiss"
        >
          <X :size="17" aria-hidden="true" />
        </button>
      </div>
      <p class="dialog-subtitle">{{ subtitle }}</p>
      <label :for="nameInputId">{{ t('chatUi.saveAgent.nameLabel') }}</label
      ><input
        :id="nameInputId"
        v-model="name"
        class="agent-name-input surface-input"
        autofocus
        required
        maxlength="40"
        :placeholder="t('chatUi.saveAgent.namePlaceholder')"
      />
      <div v-if="activeConfig" class="config-summary">
        <div>
          <ModelAvatar
            :avatars="activeConfig.model ? [{ type: 'model', id: activeConfig.model }] : []"
            size="message"
            class="shrink-0"
          /><strong>{{ modelName }}</strong
          ><span class="config-thinking">{{ thinkingSummary(activeConfig.thinking) }}</span>
        </div>
        <p>
          {{
            props.tools
              .filter((t) => activeConfig!.tools.includes(t.id))
              .map((tool) => tool.name)
              .join(' · ') || t('chatUi.saveAgent.noTools')
          }}
        </p>
        <p v-if="locked?.instructionPreview">{{ locked.instructionPreview }}</p>
      </div>
      <div v-if="isSaved" class="save-actions">
        <label
          ><input v-model="action" type="radio" :name="actionRadioName" value="update" />{{
            t('chatUi.saveAgent.actionUpdate')
          }}
          Agent</label
        ><label
          ><input v-model="action" type="radio" :name="actionRadioName" value="new" />{{
            t('chatUi.saveAgent.actionNew')
          }}
          Agent</label
        >
      </div>
      <p v-if="displayError" role="alert" class="text-xs text-destructive mt-3">
        {{ displayError }}
      </p>
      <div class="dialog-footer">
        <button type="button" :disabled="saving" @click="dismiss">
          {{ t('chatUi.saveAgent.cancel') }}</button
        ><button
          type="submit"
          class="save-confirm"
          data-testid="confirm-save"
          :disabled="submitDisabled"
        >
          {{
            saving
              ? t('chatUi.saveAgent.saving')
              : action === 'update'
                ? t('chatUi.saveAgent.submitUpdate')
                : t('chatUi.saveAgent.submitNew')
          }}
        </button>
      </div>
    </form>
  </dialog>
</template>
<style scoped>
.save-agent-dialog {
  --popover-bg: var(--raised);
  -webkit-backdrop-filter: none;
  backdrop-filter: none;
  border-radius: 16px;
  padding: 23px;
  margin: auto;
  width: min(400px, calc(100vw - 32px));
  max-height: 85dvh;
  color: var(--ink);
}
.save-agent-dialog[open] {
  animation: agent-popover-reveal var(--motion-fade-duration) var(--motion-fade);
}
.save-agent-dialog::backdrop {
  background: hsl(var(--dialog-backdrop) / var(--dialog-backdrop-op));
  animation: agent-popover-reveal var(--motion-fade-duration) var(--motion-fade);
}
.dialog-title {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
}
.dialog-title h2 {
  font-size: var(--text-base);
  line-height: var(--text-base--line-height);
  font-weight: 500;
}
.dialog-title button {
  padding: 5px;
  border-radius: 50%;
  cursor: pointer;
}
.dialog-subtitle {
  font-size: var(--text-meta);
  line-height: 1.25rem;
  color: var(--ink-2);
  margin: 10px 0 22px;
}
form > label {
  display: block;
  font-size: var(--text-meta);
  margin-bottom: 8px;
  color: var(--ink-2);
  line-height: var(--text-meta--line-height);
}
.agent-name-input {
  width: 100%;
  padding: 10px 12px;
  border-radius: 8px;
  font-size: var(--text-xs);
}
.config-summary {
  padding: 13px;
  border: 1px solid var(--edge);
  border-radius: 9px;
  background: var(--fill-1);
  margin-top: 18px;
}
.config-summary > div {
  display: flex;
  align-items: center;
  gap: 8px;
}
.config-summary strong {
  font-size: var(--text-xs);
  font-weight: 500;
  line-height: var(--text-xs--line-height);
}
.config-thinking {
  margin-left: auto;
  font-size: var(--text-meta);
  color: var(--ink-2);
  line-height: var(--text-meta--line-height);
}
.config-summary p {
  font-size: var(--text-xs);
  line-height: 1.25rem;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--ink-3);
  margin-top: 10px;
}
.save-actions {
  display: flex;
  gap: 18px;
  font-size: var(--text-xs);
  margin-top: 20px;
  line-height: var(--text-xs--line-height);
}
.save-actions label {
  display: flex;
  gap: 6px;
  align-items: center;
}
.save-actions input {
  accent-color: hsl(var(--primary));
}
.dialog-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 23px;
}
.dialog-footer button {
  padding: 9px 14px;
  font-size: var(--text-xs);
  border-radius: 8px;
  cursor: pointer;
  background: var(--fill-1);
  transition:
    background-color 120ms ease,
    transform 120ms ease;
  line-height: var(--text-xs--line-height);
}
.dialog-footer button:hover {
  background: var(--fill-2);
}
.dialog-footer button:not(:disabled):active {
  transform: scale(0.98);
}
.dialog-footer .save-confirm {
  background: var(--accent-color);
  color: var(--on-accent);
}
.dialog-footer .save-confirm:hover {
  background: var(--accent-hover);
}
.dialog-footer .save-confirm:disabled {
  background: var(--fill-2);
  color: var(--ink-3);
  cursor: default;
}
@media (prefers-reduced-motion: reduce) {
  .save-agent-dialog[open],
  .save-agent-dialog::backdrop {
    animation: none;
  }
}
</style>
