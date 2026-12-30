<template>
  <!-- Model business card: negative-area surface on panel material, 48px BrandMark avatar,
       persistent Name & Description inputs with interruptible springDriver width motion, and
       ID chip (read-only on registered models, editable-in-tag when creating). -->
  <section class="model-card" :aria-label="t('settings.models.cardAria')">
    <AgentAvatar :model-id="avatarModelId" size="lg" :mark="false" class="ms-avatar-hero" />
    <div class="card-main min-w-0 flex-1">
      <div ref="row1LeftRef" class="card-row1-left" :class="{ 'is-creating': creating }">
        <div
          ref="nameSlotRef"
          class="card-name-slot"
          :class="{ 'is-expanded': editing && !creating }"
        >
          <span ref="nameMirrorRef" class="card-name-mirror" aria-hidden="true">{{
            nameMirrorText
          }}</span>
          <input
            ref="nameInputRef"
            :value="displayedName"
            type="text"
            size="1"
            class="card-inline-input card-name-input"
            :aria-label="t('settings.models.namePlaceholder')"
            :placeholder="t('settings.models.namePlaceholder')"
            :readonly="!inPlaceEdit"
            @click="onFieldClick('name')"
            @input="onNameInput"
            @keydown="onFieldKeydown"
          />
        </div>

        <!-- Read-only ID chip on registered models; editable-in-tag on new models. -->
        <span
          v-if="!creating"
          ref="idElRef"
          class="ms-chip card-id-tag"
          :title="t('settings.models.idImmutableTitle')"
          >{{ id }}</span
        >
        <div v-else ref="idElRef" class="ms-chip card-id-tag is-editable">
          <span class="card-id-mirror" aria-hidden="true">{{
            id || t('settings.models.idRequiredPlaceholder')
          }}</span>
          <input
            :value="id"
            type="text"
            size="1"
            class="card-id-input"
            :aria-label="t('settings.models.idLabel')"
            :placeholder="t('settings.models.idRequiredPlaceholder')"
            autocomplete="off"
            spellcheck="false"
            :readonly="idLocked"
            :aria-invalid="(!!id && !!idProblem) || undefined"
            @input="onIdInput"
          />
        </div>
      </div>

      <div class="card-desc-wrap">
        <input
          ref="descInputRef"
          :value="displayedDescription"
          type="text"
          class="card-inline-input card-desc-input"
          :aria-label="t('settings.models.descAria')"
          :placeholder="t('settings.models.descPlaceholder')"
          :readonly="!inPlaceEdit"
          @click="onFieldClick('desc')"
          @input="onDescInput"
          @keydown="onFieldKeydown"
        />
      </div>

      <!-- Overlaid 1x1 grid so [Edit] <-> [Cancel Save] cross-fades with zero width shift. -->
      <div v-if="!creating" class="card-actions-wrap">
        <button
          type="button"
          class="card-action-layer ms-btn ms-btn-sm ms-btn-quiet"
          :class="{ 'is-out': editing }"
          :inert="editing || undefined"
          @click="startEdit('name')"
        >
          <PencilLine :size="14" />
          {{ t('settings.models.edit') }}
        </button>
        <div
          class="card-action-layer"
          :class="{ 'is-out': !editing }"
          :inert="!editing || undefined"
        >
          <button
            type="button"
            class="ms-btn ms-btn-sm ms-btn-ghost"
            :disabled="saving"
            @click="cancelEdit"
          >
            {{ t('settings.models.cancel') }}
          </button>
          <button
            type="button"
            class="ms-btn ms-btn-sm ms-btn-primary"
            :disabled="saving"
            @click="commitEdit"
          >
            {{ t('settings.models.save') }}
          </button>
        </div>
      </div>

      <p v-if="creating && id && idProblem" class="card-span ms-error mt-1.5" role="alert">
        {{ idProblem }}
      </p>
      <p v-if="!creating && saveError" class="card-span ms-error mt-1.5" role="alert">
        {{ saveError }}
      </p>
      <div v-if="!creating && problem" class="card-span card-problem ms-warn">
        <AlertCircle :size="12" class="shrink-0" />
        <span>{{ t('settings.models.cannotSendSuffix', { problem }) }}</span>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { AlertCircle, PencilLine } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { springDriver, type SpringDriver } from '@/shared/motion/springAnimate'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'

const props = defineProps<{
  creating: boolean
  id: string
  idLocked?: boolean
  idProblem?: string
  name: string
  description: string
  avatarModelId: string
  problem?: string
  saving?: boolean
  saveError?: string
}>()

const emit = defineEmits<{
  (e: 'update:id', value: string): void
  (e: 'update:name', value: string): void
  (e: 'update:description', value: string): void
  (e: 'saveCard', payload: { name: string; description: string }): void
  (e: 'clearSaveError'): void
}>()

const { t } = useI18n()
const editing = ref(false)
const editName = ref('')
const editDesc = ref('')

const row1LeftRef = ref<HTMLElement | null>(null)
const nameSlotRef = ref<HTMLElement | null>(null)
const nameMirrorRef = ref<HTMLElement | null>(null)
const nameInputRef = ref<HTMLInputElement | null>(null)
const descInputRef = ref<HTMLInputElement | null>(null)
const idElRef = ref<HTMLElement | null>(null)

const inPlaceEdit = computed(() => props.creating || editing.value)
const displayedName = computed(() => {
  if (props.creating) return props.name
  return editing.value ? editName.value : props.name || props.id
})
const displayedDescription = computed(() => {
  if (props.creating) return props.description
  return editing.value ? editDesc.value : props.description
})
const nameMirrorText = computed(() => displayedName.value || t('settings.models.namePlaceholder'))

// Interruptible layout spring for the Name slot: carries velocity on rapid mid-flight toggles,
// releases inline width to min-width once expanded so longer typed names grow naturally, and
// clears both inline width and min-width on cancel/finish so the ID chip never drifts.
let driver: SpringDriver | null = null
let targetExpanding = false
let expandedMinW = 0
let animSeq = 0

const clearSlotSizing = () => {
  driver?.stop()
  const slot = nameSlotRef.value
  if (slot) {
    slot.style.width = ''
    slot.style.removeProperty('--slot-min-w')
  }
}

const currentSlotWidth = () => {
  if (driver?.running) return driver.state().at.width ?? 0
  const slot = nameSlotRef.value
  return slot ? Math.ceil(slot.getBoundingClientRect().width) : 0
}

const driveNameSlotWidth = (expanding: boolean, measuredFromW: number) => {
  const slot = nameSlotRef.value
  const mirror = nameMirrorRef.value
  const leftGroup = row1LeftRef.value
  if (!slot || !mirror || !leftGroup) return

  targetExpanding = expanding
  const naturalW = Math.max(72, Math.ceil(mirror.scrollWidth))
  const stacked =
    typeof window !== 'undefined' && getComputedStyle(leftGroup).flexDirection === 'column'
  const idW = !stacked && idElRef.value ? Math.ceil(idElRef.value.getBoundingClientRect().width) : 0
  const maxSlotW = stacked
    ? Math.max(72, leftGroup.clientWidth + 16)
    : Math.max(72, leftGroup.clientWidth - idW)
  const restW = Math.min(naturalW, maxSlotW)
  expandedMinW = stacked ? 0 : Math.min(Math.max(naturalW + 56, 200), maxSlotW)
  const targetW = stacked ? maxSlotW : Math.max(restW, expandedMinW)

  const reduced =
    typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
  if (reduced) {
    driver?.stop()
    slot.style.width = ''
    if (expanding && !stacked) {
      slot.style.setProperty('--slot-min-w', `${expandedMinW}px`)
    } else {
      slot.style.removeProperty('--slot-min-w')
    }
    return
  }

  const fromW = driver?.running ? (driver.state().at.width ?? measuredFromW) : measuredFromW
  const toW = expanding ? targetW : restW

  // Lock current pixel width on this frame before clearing expanded sizing so collapsing
  // never flashes to restW before driver.to's first rAF tick.
  slot.style.width = `${fromW}px`
  slot.style.removeProperty('--slot-min-w')
  if (!driver) {
    driver = springDriver(
      (v) => {
        const el = nameSlotRef.value
        if (el && v.width !== undefined) el.style.width = `${v.width}px`
      },
      {
        motion: 'layout',
        from: { width: fromW },
        onRest: () => {
          const el = nameSlotRef.value
          if (!el) return
          el.style.width = ''
          if (targetExpanding && editing.value && !props.creating && expandedMinW > 0) {
            el.style.setProperty('--slot-min-w', `${expandedMinW}px`)
          } else {
            el.style.removeProperty('--slot-min-w')
          }
        },
      }
    )
  }
  driver.to({ width: toW }, { width: fromW })
}

const startEdit = (focusField: 'name' | 'desc') => {
  if (props.creating || editing.value) return
  const fromW = currentSlotWidth()
  editing.value = true
  editName.value = props.name
  editDesc.value = props.description
  emit('clearSaveError')
  const seq = ++animSeq
  void nextTick(() => {
    if (seq !== animSeq || !editing.value) return
    driveNameSlotWidth(true, fromW)
    const target = focusField === 'desc' ? descInputRef.value : nameInputRef.value
    target?.focus()
  })
}

const finishEdit = () => {
  if (!editing.value) return
  const fromW = currentSlotWidth()
  editing.value = false
  const seq = ++animSeq
  void nextTick(() => {
    if (seq !== animSeq || editing.value) return
    driveNameSlotWidth(false, fromW)
  })
}

const cancelEdit = () => {
  emit('clearSaveError')
  finishEdit()
}

const commitEdit = () => {
  if (props.creating || !editing.value || props.saving) return
  const nextName = editName.value.trim() || props.id
  const nextDesc = editDesc.value.trim()
  if (nextName === props.name && nextDesc === props.description) {
    finishEdit()
    return
  }
  emit('saveCard', { name: nextName, description: nextDesc })
}

const onFieldClick = (field: 'name' | 'desc') => {
  if (!props.creating && !editing.value) startEdit(field)
}

const onNameInput = (e: Event) => {
  const val = (e.target as HTMLInputElement).value
  if (props.creating) {
    emit('update:name', val)
    return
  }
  editName.value = val
  emit('clearSaveError')
}

const onDescInput = (e: Event) => {
  const val = (e.target as HTMLInputElement).value
  if (props.creating) {
    emit('update:description', val)
    return
  }
  editDesc.value = val
  emit('clearSaveError')
}

const onIdInput = (e: Event) => {
  if (!props.creating || props.idLocked) return
  emit('update:id', (e.target as HTMLInputElement).value.trim())
}

const onFieldKeydown = (e: KeyboardEvent) => {
  if (props.creating || !editing.value) return
  if (e.key === 'Enter') {
    e.preventDefault()
    commitEdit()
  } else if (e.key === 'Escape') {
    e.preventDefault()
    cancelEdit()
  }
}

watch(
  () => [props.id, props.creating] as const,
  () => {
    if (!props.creating) {
      editing.value = false
      clearSlotSizing()
    }
  }
)

onBeforeUnmount(clearSlotSizing)

defineExpose({ finishEdit })
</script>

<style scoped>
.model-card {
  margin: 4px 8px 28px;
  padding: 16px;
  border-radius: 12px;
  background: var(--fill-1);
  display: flex;
  align-items: flex-start;
  gap: 12px;
}
.card-main {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  min-width: 0;
  flex: 1;
}
.card-row1-left {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
  min-width: 0;
}
.card-name-slot {
  position: relative;
  display: inline-grid;
  grid-template-columns: minmax(0, 1fr);
  align-items: center;
  min-width: 72px;
  max-width: calc(100% + 16px);
  margin: -3px -8px;
}
.card-row1-left.is-creating .card-name-slot,
.card-name-slot.is-expanded {
  width: calc(100% + 16px);
}
.card-name-mirror {
  grid-area: 1 / 1;
  justify-self: start;
  max-width: 100%;
  visibility: hidden;
  white-space: pre;
  overflow: hidden;
  box-sizing: border-box;
  font-size: var(--text-base);
  line-height: var(--text-base--line-height);
  font-weight: 500;
  padding: 4px 13px 4px 9px;
  pointer-events: none;
}
.card-inline-input {
  background-color: transparent;
  border: 1px solid transparent;
  border-radius: 8px;
  color: var(--ink);
  outline: none;
  box-sizing: border-box;
  box-shadow:
    inset 0 0 0 1px transparent,
    0 0 0 0 transparent;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    box-shadow var(--motion-fade-duration) var(--motion-fade),
    color var(--motion-fade-duration) var(--motion-fade);
}
.card-inline-input::placeholder {
  color: var(--ink-3);
}
.card-inline-input[readonly] {
  cursor: text;
}
.card-inline-input:not([readonly]) {
  background-color: var(--fill-1);
}
.card-inline-input:not([readonly]):hover {
  background-color: var(--fill-2);
}
.card-inline-input:not([readonly]):focus-visible {
  background-color: var(--fill-2);
  box-shadow: inset 0 0 0 0.5px var(--line-strong);
}
.card-name-input {
  grid-area: 1 / 1;
  width: 100%;
  min-width: 0;
  font-size: var(--text-base);
  line-height: var(--text-base--line-height);
  font-weight: 500;
  padding: 3px 8px;
}
.card-name-input[readonly] {
  text-overflow: ellipsis;
}
.card-desc-wrap {
  margin-top: 8px;
}
.card-desc-input {
  display: block;
  width: calc(100% + 16px);
  margin: -3px -8px;
  padding: 3px 8px;
  font-size: var(--text-xs);
  line-height: 18px;
  color: var(--ink-2);
}
.card-desc-input[readonly] {
  text-overflow: ellipsis;
}
.card-desc-input:not([readonly]) {
  color: var(--ink);
}
.card-id-tag {
  display: block;
  color: var(--ink-3);
  font-family: var(--font-mono);
  min-height: 20px;
  line-height: 20px;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    box-shadow var(--motion-fade-duration) var(--motion-fade);
}
.card-id-tag.is-editable {
  display: inline-grid;
  grid-template-columns: minmax(0, 1fr);
  align-items: center;
  padding: 0;
  overflow: hidden;
}
.card-id-tag.is-editable:hover {
  background: var(--fill-2);
}
.card-id-tag.is-editable:focus-within {
  background: var(--fill-2);
  box-shadow: inset 0 0 0 0.5px var(--line-strong);
}
.card-id-tag:has(.card-id-input[aria-invalid='true']),
.card-id-tag.is-editable:focus-within:has(.card-id-input[aria-invalid='true']) {
  box-shadow: inset 0 0 0 1px var(--danger);
}
.card-id-mirror {
  grid-area: 1 / 1;
  visibility: hidden;
  white-space: pre;
  overflow: hidden;
  box-sizing: border-box;
  padding: 0 8px;
  min-width: 120px;
  font-family: var(--font-mono);
  font-size: var(--text-meta);
  line-height: 18px;
}
.card-id-input {
  grid-area: 1 / 1;
  width: 100%;
  min-width: 0;
  background: transparent;
  border: 0;
  outline: none;
  padding: 0 8px;
  font-family: var(--font-mono);
  font-size: var(--text-meta);
  line-height: 18px;
  color: var(--ink);
}
.card-id-input::placeholder {
  color: var(--ink-3);
}
.card-actions-wrap {
  margin-top: 8px;
  justify-self: end;
  min-height: 28px;
  display: grid;
  align-items: center;
}
.card-action-layer {
  grid-area: 1 / 1;
  justify-self: end;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  opacity: 1;
  transform: scale(1);
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-fade-duration) var(--motion-fade);
}
.card-action-layer.is-out {
  opacity: 0;
  transform: scale(0.96);
  pointer-events: none;
}
.card-problem {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 8px;
  font-size: var(--text-xs);
  line-height: 16px;
}
@container (min-width: 520px) {
  .model-card {
    padding: 16px 20px;
    gap: 16px;
  }
  .card-main {
    grid-template-columns: minmax(0, 1fr) auto;
    column-gap: 12px;
  }
  .card-row1-left {
    grid-column: 1;
    grid-row: 1;
    flex-direction: row;
    align-items: center;
    gap: 8px;
    min-height: 28px;
  }
  .card-row1-left.is-creating {
    grid-column: 1 / -1;
  }
  .card-actions-wrap {
    grid-column: 2;
    grid-row: 1;
    margin-top: 0;
    align-self: center;
  }
  .card-desc-wrap {
    grid-column: 1 / -1;
    margin-top: 6px;
  }
  .card-span {
    grid-column: 1 / -1;
  }
  .card-name-slot {
    margin: -3px 0 -3px -8px;
    max-width: calc(100% + 8px);
    flex-shrink: 1;
  }
  .card-row1-left.is-creating .card-name-slot {
    width: auto;
  }
  .card-name-slot.is-expanded {
    width: auto;
  }
  .card-name-slot.is-expanded::after {
    content: '';
    grid-area: 1 / 1;
    width: var(--slot-min-w, 0px);
    max-width: 100%;
    pointer-events: none;
  }
  .card-id-tag {
    flex-shrink: 0;
    max-width: calc(100% - 72px);
  }
}
@media (forced-colors: active) {
  .card-inline-input:not([readonly]):focus-visible,
  .card-id-tag.is-editable:focus-within {
    outline: 2px solid Highlight;
    outline-offset: 2px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .card-inline-input,
  .card-id-tag,
  .card-action-layer {
    transition: none;
  }
}
</style>
