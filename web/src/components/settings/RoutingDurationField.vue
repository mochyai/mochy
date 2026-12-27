<template>
  <div class="space-y-2">
    <template v-if="label">
      <div class="flex items-baseline justify-between gap-2">
        <span class="text-sm text-ink">{{ label }}</span>
        <span v-if="valueText" class="text-xs text-ink-3 tabular-nums">{{ valueText }}</span>
      </div>
      <p v-if="description" class="text-xs text-ink-2">{{ description }}</p>
    </template>

    <div role="radiogroup" :aria-label="groupLabel" class="flex flex-wrap items-center gap-2">
      <button
        v-for="opt in presets"
        :key="opt.value"
        type="button"
        role="radio"
        :aria-checked="!customOpen && modelValue === opt.value"
        :disabled="busy"
        class="duration-chip"
        :class="!customOpen && modelValue === opt.value && 'is-active'"
        @click="pickPreset(opt.value)"
      >
        {{ compactLabels && opt.shortLabel ? opt.shortLabel : opt.label }}
      </button>
      <button
        type="button"
        role="radio"
        :aria-checked="customOpen"
        :disabled="busy"
        class="duration-chip"
        :class="customOpen && 'is-active'"
        @click="openCustom"
      >
        {{ t('settings.routing.custom') }}
      </button>
    </div>

    <div v-if="customOpen" class="flex flex-wrap items-center gap-2" :class="applyMode && 'pt-1'">
      <input
        :value="inputText"
        type="number"
        inputmode="numeric"
        :min="inputMin"
        :max="inputMax"
        :aria-label="inputLabel"
        :aria-invalid="isInvalid || undefined"
        class="duration-input surface-input"
        :disabled="busy"
        @input="onInput(($event.target as HTMLInputElement).value)"
        @keydown.enter.prevent="applyMode && applyCustom()"
      />
      <PillToggle
        v-if="allowMinutes"
        :aria-label="resolvedUnitLabel"
        :model-value="unit"
        :options="unitChoices"
        :disabled="busy"
        @update:model-value="changeUnit($event as DurationUnit)"
      />
      <span v-else class="text-xs text-ink-2">{{ t('settings.routing.unitSec') }}</span>
      <button
        v-if="applyMode"
        type="button"
        class="duration-apply"
        :disabled="busy"
        @click="applyCustom"
      >
        {{ t('settings.routing.apply') }}
      </button>
      <span class="text-xs text-ink-3">{{
        t('settings.routing.rangeSeconds', { min: bounds.min, max: bounds.max })
      }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import {
  isRawDurationDraft,
  parseStrictInt,
  sameDurationDraft,
  toDurationDraft,
  type DurationBounds,
  type DurationDraftValue,
  type DurationUnit,
} from '@/features/provider/routingPolicy'

export interface DurationPreset {
  readonly value: number
  readonly label: string
  readonly shortLabel?: string
}

const props = withDefaults(
  defineProps<{
    modelValue: DurationDraftValue
    presets: readonly DurationPreset[]
    bounds: DurationBounds
    label?: string
    valueText?: string
    description?: string
    compactLabels?: boolean
    allowMinutes?: boolean
    applyMode?: boolean
    customFallback?: number
    groupLabel: string
    inputLabel: string
    unitLabel?: string
    busy?: boolean
  }>(),
  {
    label: '',
    valueText: '',
    description: '',
    compactLabels: false,
    allowMinutes: false,
    applyMode: false,
    customFallback: undefined,
    unitLabel: undefined,
    busy: false,
  }
)

const resolvedUnitLabel = computed(() => props.unitLabel ?? t('settings.routing.unitLabel'))

const emit = defineEmits<{
  (e: 'update:modelValue', value: DurationDraftValue): void
}>()

const fallbackSeconds = computed(() => props.customFallback ?? props.bounds.min)

const customOpen = ref(false)
const unit = ref<DurationUnit>('sec')
const inputText = ref('')
const applyInvalid = ref(false)
// Minutes hold positive whole numbers only, so nonempty seconds inputs that
// cannot convert cleanly to positive whole minutes stay in sec.
const minutesUnavailable = computed(() => {
  if (unit.value !== 'sec') return false
  const raw = inputText.value.trim()
  if (!raw) return false
  const sec = parseStrictInt(raw)
  return Number.isNaN(sec) || sec <= 0 || sec % 60 !== 0
})
const unitChoices = computed<PillOption[]>(() => [
  { value: 'sec', label: t('settings.routing.unitSec') },
  { value: 'min', label: t('settings.routing.unitMin'), disabled: minutesUnavailable.value },
])

const isPreset = (value: DurationDraftValue): value is number =>
  typeof value === 'number' && props.presets.some((p) => p.value === value)

const inputMin = computed(() =>
  props.allowMinutes && unit.value === 'min'
    ? Math.max(1, Math.ceil(props.bounds.min / 60))
    : props.bounds.min
)
const inputMax = computed(() =>
  props.allowMinutes && unit.value === 'min' ? Math.floor(props.bounds.max / 60) : props.bounds.max
)

const currentDraft = (): DurationDraftValue =>
  toDurationDraft(inputText.value, unit.value, props.allowMinutes, props.bounds)

const isInvalid = computed(() =>
  props.applyMode ? applyInvalid.value : typeof currentDraft() !== 'number'
)

const populateFromSeconds = (sec: number) => {
  if (props.allowMinutes && sec > 0 && sec % 60 === 0) {
    unit.value = 'min'
    inputText.value = String(sec / 60)
  } else {
    unit.value = 'sec'
    inputText.value = String(sec)
  }
}

const syncFromModel = (value: DurationDraftValue) => {
  applyInvalid.value = false
  if (isRawDurationDraft(value)) {
    customOpen.value = true
    unit.value = props.allowMinutes && value.unit === 'min' ? 'min' : 'sec'
    inputText.value = value.raw
    return
  }
  if (isPreset(value)) {
    customOpen.value = false
    return
  }
  customOpen.value = true
  populateFromSeconds(Number.isInteger(value) && value > 0 ? value : fallbackSeconds.value)
}

watch(
  () => props.modelValue,
  (next, prev) => {
    // Keep the custom editor open and preserve typed text/unit when live edits echo back.
    if (
      prev !== undefined &&
      !props.applyMode &&
      customOpen.value &&
      sameDurationDraft(next, currentDraft())
    ) {
      return
    }
    syncFromModel(next)
  },
  { immediate: true }
)

const emitLive = (next: DurationDraftValue) => {
  if (!sameDurationDraft(next, props.modelValue)) {
    emit('update:modelValue', next)
  }
}

const pickPreset = (sec: number) => {
  if (props.busy) return
  applyInvalid.value = false
  if (props.applyMode) {
    if (sec === props.modelValue) customOpen.value = false
    emit('update:modelValue', sec)
    return
  }
  customOpen.value = false
  emitLive(sec)
}

const openCustom = () => {
  if (props.busy || customOpen.value) return
  applyInvalid.value = false
  customOpen.value = true
  const seed =
    typeof props.modelValue === 'number' &&
    Number.isInteger(props.modelValue) &&
    props.modelValue > 0
      ? props.modelValue
      : fallbackSeconds.value
  populateFromSeconds(seed)
  if (!props.applyMode) emitLive(seed)
}

const onInput = (raw: string) => {
  inputText.value = raw
  if (props.applyMode) {
    applyInvalid.value = false
  } else {
    emitLive(currentDraft())
  }
}

const changeUnit = (nextUnit: DurationUnit) => {
  if (!props.allowMinutes || props.busy || nextUnit === unit.value) return
  if (nextUnit === 'min' && minutesUnavailable.value) return
  const parsed = parseStrictInt(inputText.value)
  unit.value = nextUnit
  if (!Number.isNaN(parsed) && parsed > 0) {
    inputText.value = nextUnit === 'min' ? String(parsed / 60) : String(parsed * 60)
  }
  if (props.applyMode) {
    applyInvalid.value = false
  } else {
    emitLive(currentDraft())
  }
}

const applyCustom = () => {
  if (props.busy) return
  const next = currentDraft()
  if (typeof next !== 'number') {
    applyInvalid.value = true
    emit('update:modelValue', next)
    return
  }
  applyInvalid.value = false
  if (next === props.modelValue && isPreset(next)) {
    customOpen.value = false
  }
  emit('update:modelValue', next)
}
</script>

<style scoped>
.duration-chip {
  min-height: 28px;
  padding: 4px 12px;
  border-radius: var(--radius-md);
  font-size: var(--text-xs);
  line-height: 16px;
  color: var(--ink-2);
  background: var(--fill-1);
  transition:
    background-color 150ms,
    color 150ms;
}
.duration-chip:hover:not(:disabled) {
  background: var(--fill-2);
  color: var(--ink);
}
.duration-chip.is-active {
  background: var(--accent-fill-1);
  color: hsl(var(--primary));
  font-weight: 500;
}
.duration-chip.is-active:hover:not(:disabled) {
  background: var(--accent-fill-2);
  color: hsl(var(--primary));
}
.duration-chip:focus-visible,
.duration-apply:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
.duration-chip:disabled,
.duration-apply:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.duration-input {
  width: 96px;
  min-height: 32px;
  padding: 4px 12px;
  border-radius: var(--radius-md);
  font-size: var(--text-sm);
  font-variant-numeric: tabular-nums;
  color: var(--ink);
}
.duration-apply {
  min-height: 32px;
  padding: 4px 12px;
  border-radius: var(--radius-md);
  font-size: var(--text-xs);
  font-weight: 500;
  color: var(--ink);
  background: var(--fill-1);
  transition: background-color 150ms;
}
.duration-apply:hover:not(:disabled) {
  background: var(--fill-2);
}
</style>
