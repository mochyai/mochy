<template>
  <!-- One choice of several: a radio group, one tab stop, arrows move the choice. -->
  <div
    ref="rootRef"
    role="radiogroup"
    :aria-disabled="disabled || undefined"
    class="relative flex bg-fill-1 rounded-md p-0.5"
    :class="disabled && 'opacity-50 cursor-not-allowed'"
    @keydown="onKey"
  >
    <!-- A tight contact shadow: a long drop shadow makes the thumb read as sitting low. The
         thumb is the opaque raised tier, so in dark it stands clear of the fill-1 track. -->
    <div
      class="absolute top-0.5 bottom-0.5 rounded-[6px] bg-(--raised-solid) shadow-0 motion-safe:transition-[transform,width] ease-layout duration-(--motion-layout-duration)"
      :style="pillStyle"
    ></div>
    <button
      v-for="option in options"
      :key="String(option.value)"
      :ref="(el) => setRef(String(option.value), el as HTMLElement | null)"
      :class="[
        'relative z-10 px-2.5 py-1 text-xs font-medium rounded-[6px] transition-colors duration-150',
        modelValue === option.value
          ? 'text-ink'
          : disabled || option.disabled
            ? 'text-ink-2'
            : 'text-ink-2 hover:text-ink',
        !disabled && option.disabled && 'opacity-50 cursor-not-allowed',
      ]"
      type="button"
      role="radio"
      :disabled="disabled || option.disabled"
      :aria-checked="modelValue === option.value"
      :tabindex="disabled ? -1 : isStop(option) ? 0 : -1"
      @click="!disabled && !option.disabled && emit('update:modelValue', option.value)"
    >
      <slot name="option" :option="option">
        {{ option.label }}
      </slot>
    </button>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, nextTick, onMounted, onUnmounted } from 'vue'

type PillValue = string | number | boolean

export interface PillOption {
  value: PillValue
  label: string
  /** Shown in place but not choosable; arrow keys pass over it. */
  disabled?: boolean
}

const props = defineProps<{
  modelValue: PillValue
  options: PillOption[]
  disabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: PillValue): void
}>()

const rootRef = ref<HTMLElement | null>(null)
const pillRefs = ref<Record<string, HTMLElement | null>>({})

const setRef = (key: string, el: HTMLElement | null) => {
  pillRefs.value[key] = el
}

const pillStyle = computed(() => {
  const el = pillRefs.value[String(props.modelValue)]
  if (!el) {
    const idx = props.options.findIndex((o) => String(o.value) === String(props.modelValue))
    return { width: `${100 / props.options.length}%`, transform: `translateX(${idx * 100}%)` }
  }
  return {
    width: `${el.offsetWidth}px`,
    transform: `translateX(${el.offsetLeft - 2}px)`,
  }
})

// The chosen enabled option takes the group's one tab stop; otherwise the first enabled option.
const tabStopValue = computed(
  () =>
    props.options.find((o) => !o.disabled && o.value === props.modelValue)?.value ??
    props.options.find((o) => !o.disabled)?.value
)
const isStop = (option: PillOption) => !option.disabled && option.value === tabStopValue.value
const onKey = (e: KeyboardEvent) => {
  if (props.disabled) return
  const n = props.options.length
  const from = props.options.findIndex((o) => o.value === props.modelValue)
  const step: Record<string, [number, number]> = {
    ArrowRight: [from + 1, 1],
    ArrowDown: [from + 1, 1],
    ArrowLeft: [from - 1, -1],
    ArrowUp: [from - 1, -1],
    Home: [0, 1],
    End: [n - 1, -1],
  }
  const move = step[e.key]
  if (move === undefined || !n) return
  e.preventDefault()
  const [start, dir] = move
  const option = Array.from(
    { length: n },
    (_, i) => props.options[(((start + i * dir) % n) + n) % n]
  ).find((o) => o && !o.disabled)
  if (!option || option.value === props.modelValue) return
  emit('update:modelValue', option.value)
  nextTick(() => pillRefs.value[String(option.value)]?.focus())
}

const refreshRefs = () => {
  pillRefs.value = { ...pillRefs.value }
}

defineExpose({ refreshRefs })

watch(
  () => props.modelValue,
  () => refreshRefs()
)
watch(
  () => props.options.map((o) => o.label).join('\u0000'),
  () => nextTick(refreshRefs)
)

// When this toggle mounts inside a hidden (display:none) tab, the option buttons
// measure offsetWidth=0, so the sliding pill collapses to zero width. A
// ResizeObserver on the root re-measures the moment the tab becomes visible (the
// root resizes from 0 to its real width), without depending on parent timing.
let ro: ResizeObserver | null = null
onMounted(() => {
  if (!rootRef.value) return
  ro = new ResizeObserver(() => refreshRefs())
  ro.observe(rootRef.value)
})
onUnmounted(() => {
  ro?.disconnect()
  ro = null
})
</script>

<style scoped>
/* Forced colours drop the thumb's fill, which alone marks the chosen option. As in a chosen radio
 * row, the chosen option is outlined inside in the system's selection colour and keeps its
 * CanvasText words; the outline gives way to the focus ring. */
@media (forced-colors: active) {
  [role='radio'][aria-checked='true']:not(:focus-visible) {
    outline: 2px solid Highlight;
    outline-offset: -2px;
  }
}
</style>
