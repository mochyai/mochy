<template>
  <!-- Context & proactive compaction strategy: optional reference spec picker (when model ID is
       not a built-in preset), promoted required window on unknown new models, and sweet / full /
       custom threshold controls with sunken groove slider and magnetic sweet-spot snap. -->
  <section class="ms-group" aria-labelledby="model-compaction">
    <div class="ms-group-head">
      <h3 id="model-compaction" class="ms-group-title">
        {{ t('settings.models.compactionSectionTitle') }}
      </h3>
    </div>
    <div class="ms-fields">
      <div v-if="!directPreset" class="ms-field">
        <span class="ms-label">{{ t('settings.models.referenceSpec') }}</span>
        <div>
          <button
            type="button"
            class="ms-input surface-input ms-picker-btn"
            aria-haspopup="dialog"
            @click="refDialogOpen = true"
          >
            <AgentAvatar
              v-if="selectedPreset"
              :model-id="selectedPreset.id"
              size="sm"
              :mark="false"
              aria-hidden="true"
            />
            <span v-else class="ref-empty-avatar" aria-hidden="true">—</span>
            <span class="min-w-0 flex-1 truncate">{{
              selectedPreset ? selectedPreset.name : t('settings.models.referenceUnspecified')
            }}</span>
            <span
              v-if="selectedPreset?.contextWindow"
              class="shrink-0 font-mono text-xs tabular-nums text-ink-3"
              >{{ presetSummary(selectedPreset) }}</span
            >
            <ChevronRight :size="16" class="ms-chevron" aria-hidden="true" />
          </button>
          <p class="ms-hint mt-1.5">
            {{ t('settings.models.referenceHint') }}
          </p>
        </div>
      </div>

      <ContextWindowField
        v-if="windowPromoted"
        v-model="windowText"
        :window-tokens="windowTokens"
        :invalid="windowInvalid"
        required
        :can-probe="canProbe"
        :probing="probingLimits"
        :probe-status="probeStatus"
        :probe-label="t('settings.models.probeFromSelectedFill')"
        @probe="emit('probe')"
      />

      <div class="ms-field">
        <span class="ms-label">{{ t('settings.models.compactionThreshold') }}</span>
        <div>
          <PillToggle
            class="w-fit"
            :model-value="compactionMode"
            :options="modeOptions"
            :aria-label="t('settings.models.compactionModeAria')"
            @update:model-value="onModeChange"
          />

          <Collapse :open="compactionMode === 'custom'">
            <div class="pt-3">
              <div class="compact-slider-card">
                <div class="flex items-center justify-between gap-2">
                  <div class="flex items-center gap-1.5">
                    <button
                      v-if="!editingVal"
                      type="button"
                      class="compact-val-btn"
                      :title="t('settings.models.customThresholdTitle')"
                      :aria-label="t('settings.models.customThresholdEditAria')"
                      @click="startValEdit"
                    >
                      <span>{{ customDisplayLabel }}</span>
                      <PencilLine :size="14" class="text-ink-3" />
                    </button>
                    <input
                      v-else
                      ref="valInputRef"
                      v-model="valDraft"
                      type="text"
                      class="compact-val-input surface-input"
                      :aria-label="t('settings.models.customThresholdInputAria')"
                      autocomplete="off"
                      @keydown.enter.prevent="commitValEdit"
                      @keydown.esc.prevent="cancelValEdit"
                      @blur="commitValEdit"
                    />
                  </div>
                  <div class="flex shrink-0 items-center gap-2">
                    <span
                      class="ms-badge compact-sweet-tag"
                      :class="{ 'is-shown': isSnappedSweet }"
                      :aria-hidden="!isSnappedSweet || undefined"
                      >{{ t('settings.models.compactionSweet') }}</span
                    >
                    <span v-if="sliderMeta" class="ms-hint font-mono tabular-nums">{{
                      sliderMeta
                    }}</span>
                  </div>
                </div>

                <div
                  ref="trackRef"
                  class="compact-track"
                  role="slider"
                  tabindex="0"
                  :aria-label="t('settings.models.customThresholdSliderAria')"
                  :aria-valuemin="sliderMin"
                  :aria-valuemax="sliderMax"
                  :aria-valuenow="effectiveCustom"
                  :aria-valuetext="customDisplayLabel"
                  @pointerdown="onTrackPointerDown"
                  @pointermove="onTrackPointerMove"
                  @pointerup="onTrackPointerUp"
                  @pointercancel="onTrackPointerUp"
                  @lostpointercapture="onTrackPointerUp"
                  @keydown="onTrackKeydown"
                >
                  <div class="compact-fill" :style="{ width: fillWidth }" />
                  <div
                    v-if="sweetTokens > 0"
                    class="compact-tick"
                    :class="{ 'is-snapped': isSnappedSweet }"
                    :style="{ left: tickLeft }"
                    :title="t('settings.models.compactionSweet')"
                  />
                  <div class="compact-thumb glass-thumb" :style="{ left: thumbLeft }" />
                </div>

                <div class="compact-scale tabular-nums">
                  <span class="compact-scale-min">{{ tokensLabel(sliderMin) }}</span>
                  <button
                    v-if="sweetTokens > 0"
                    type="button"
                    class="ms-link compact-snap-btn"
                    :style="{ left: snapBtnLeft }"
                    @click="snapToSweet"
                  >
                    {{ t('settings.models.sweetSpotLabel', { tokens: tokensLabel(sweetTokens) }) }}
                  </button>
                  <span class="compact-scale-max">{{ tokensLabel(sliderMax) }}</span>
                </div>

                <p v-if="customProblem" class="ms-error mt-2">{{ customProblem }}</p>
              </div>
            </div>
          </Collapse>

          <p v-if="compressHint" class="ms-hint mt-1.5">{{ compressHint }}</p>
        </div>
      </div>
    </div>

    <ReferenceSpecSheet
      :open="refDialogOpen"
      :presets="selectablePresets"
      :model-value="referenceModel"
      @select="emit('selectReference', $event)"
      @close="refDialogOpen = false"
    />
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { ChevronRight, PencilLine } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import Collapse from '@/shared/ui/Collapse.vue'
import { isPureImageModel } from '@/shared/models/imageCapabilities'
import type { CompactionMode, ModelPreset } from '@/features/provider'
import {
  parseWindow,
  presetSummary,
  tokensInputValue,
  tokensLabel,
} from '@/features/settings/models/modelRules'
import ContextWindowField from './ContextWindowField.vue'
import ReferenceSpecSheet from './ReferenceSpecSheet.vue'

const props = defineProps<{
  directPreset: ModelPreset | null
  presets: ModelPreset[]
  referenceModel: string
  windowPromoted: boolean
  windowTokens?: number
  windowInvalid: boolean
  canProbe: boolean
  probingLimits: boolean
  probeStatus: string
  compactionMode: CompactionMode
  customThreshold: number
  sweetTokens: number
  fullTokens: number
  customProblem: string
}>()

const emit = defineEmits<{
  (e: 'selectReference', presetId: string): void
  (e: 'probe'): void
  (e: 'update:compactionMode', value: CompactionMode): void
  (e: 'update:customThreshold', value: number): void
}>()

const { t } = useI18n()
const windowText = defineModel<string>('windowText', { required: true })
const refDialogOpen = ref(false)

const selectablePresets = computed(() =>
  props.presets.filter((p) => !isPureImageModel(p) && (p.contextWindow ?? 0) > 0)
)
const selectedPreset = computed(
  () => selectablePresets.value.find((p) => p.id === props.referenceModel) ?? null
)

// --- Compaction mode & custom slider ---
const modeOptions = computed<PillOption[]>(() => [
  { value: 'sweet', label: t('settings.models.compactionSweet') },
  { value: 'full', label: t('settings.models.compactionFull') },
  { value: 'custom', label: t('settings.models.compactionCustom') },
])

const onModeChange = (value: string | number | boolean) => {
  emit('update:compactionMode', value as CompactionMode)
}

const DEFAULT_MIN = 32_000
const DEFAULT_MAX = 890_000

const sliderMin = computed(() => {
  if (props.fullTokens > 0 && props.fullTokens < 40_000) {
    return Math.max(4_000, Math.floor(props.fullTokens / 4 / 1000) * 1000)
  }
  return DEFAULT_MIN
})

const sliderMax = computed(() => {
  if (props.fullTokens > 0) return Math.max(sliderMin.value + 4_000, props.fullTokens)
  return DEFAULT_MAX
})

const effectiveCustom = computed(() => {
  if (props.customThreshold > 0) return props.customThreshold
  return props.sweetTokens || 160_000
})

const frac = computed(() => {
  const span = sliderMax.value - sliderMin.value
  if (span <= 0) return 0
  return Math.max(0, Math.min(1, (effectiveCustom.value - sliderMin.value) / span))
})

const sweetFrac = computed(() => {
  const span = sliderMax.value - sliderMin.value
  if (span <= 0 || props.sweetTokens <= 0) return 0
  return Math.max(0, Math.min(1, (props.sweetTokens - sliderMin.value) / span))
})

const isSnappedSweet = computed(
  () => props.sweetTokens > 0 && effectiveCustom.value === props.sweetTokens
)

const customDisplayLabel = computed(() => tokensLabel(effectiveCustom.value) || '—')
const sliderMeta = computed(() => {
  if (!props.windowTokens || props.windowTokens <= 0) return ''
  const pct = Math.round((effectiveCustom.value / props.windowTokens) * 100)
  return `${pct}% / ${tokensLabel(props.windowTokens)}`
})

const fillWidth = computed(() => `calc(28px + ${frac.value} * (100% - 28px))`)
const thumbLeft = computed(() => `calc(2px + ${frac.value} * (100% - 28px))`)
const tickLeft = computed(() => `calc(14px + ${sweetFrac.value} * (100% - 28px))`)
const snapBtnLeft = computed(
  () => `clamp(58px, calc(14px + ${sweetFrac.value} * (100% - 28px)), calc(100% - 62px))`
)

const compressHint = computed(() => {
  if (props.compactionMode === 'custom') return ''
  if (!props.windowTokens) return t('settings.models.compactionNeedWindow')
  if (props.compactionMode === 'sweet') {
    return t('settings.models.compactionSweetHint', {
      sweet: tokensLabel(props.sweetTokens),
      window: tokensLabel(props.windowTokens),
    })
  }
  return t('settings.models.compactionFullHint', {
    window: tokensLabel(props.windowTokens),
    full: tokensLabel(props.fullTokens),
  })
})

// Pointer & keyboard slider interaction with ±3% magnetic snap to sweet spot.
const trackRef = ref<HTMLElement | null>(null)
const dragging = ref(false)

const stepSize = computed(() => (sliderMax.value - sliderMin.value < 64_000 ? 1_000 : 4_000))

const updateSliderFromX = (clientX: number) => {
  const el = trackRef.value
  if (!el) return
  const rect = el.getBoundingClientRect()
  const usable = rect.width - 28
  if (usable <= 0) return
  const rawFrac = Math.max(0, Math.min(1, (clientX - rect.left - 14) / usable))
  if (props.sweetTokens > 0 && Math.abs(rawFrac - sweetFrac.value) <= 0.03) {
    emit('update:customThreshold', props.sweetTokens)
    return
  }
  const raw = sliderMin.value + rawFrac * (sliderMax.value - sliderMin.value)
  const step = stepSize.value
  const snapped = Math.max(
    sliderMin.value,
    Math.min(sliderMax.value, Math.round(raw / step) * step)
  )
  emit('update:customThreshold', snapped)
}

const onTrackPointerDown = (e: PointerEvent) => {
  if (e.button > 0) return
  dragging.value = true
  ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
  updateSliderFromX(e.clientX)
}

const onTrackPointerMove = (e: PointerEvent) => {
  if (dragging.value) updateSliderFromX(e.clientX)
}

const onTrackPointerUp = () => {
  dragging.value = false
}

const onTrackKeydown = (e: KeyboardEvent) => {
  const smallStep = stepSize.value * 2
  const bigStep = smallStep * 4
  let next: number | null = null
  if (e.key === 'ArrowLeft' || e.key === 'ArrowDown') next = effectiveCustom.value - smallStep
  else if (e.key === 'ArrowRight' || e.key === 'ArrowUp') next = effectiveCustom.value + smallStep
  else if (e.key === 'PageDown') next = effectiveCustom.value - bigStep
  else if (e.key === 'PageUp') next = effectiveCustom.value + bigStep
  else if (e.key === 'Home') next = sliderMin.value
  else if (e.key === 'End') next = sliderMax.value
  if (next === null) return
  e.preventDefault()
  const clamped = Math.max(sliderMin.value, Math.min(sliderMax.value, next))
  emit('update:customThreshold', clamped)
}

const snapToSweet = () => {
  if (props.sweetTokens > 0) emit('update:customThreshold', props.sweetTokens)
}

// Click-to-type exact value input.
const editingVal = ref(false)
const valDraft = ref('')
const valInputRef = ref<HTMLInputElement | null>(null)

const startValEdit = () => {
  valDraft.value = tokensInputValue(effectiveCustom.value)
  editingVal.value = true
  void nextTick(() => {
    valInputRef.value?.focus()
    valInputRef.value?.select()
  })
}

const commitValEdit = () => {
  if (!editingVal.value) return
  const parsed = parseWindow(valDraft.value)
  editingVal.value = false
  if (parsed && parsed > 0) {
    const limit = props.windowTokens && props.windowTokens > 0 ? props.windowTokens : parsed
    emit('update:customThreshold', Math.min(parsed, limit))
  }
}

const cancelValEdit = () => {
  editingVal.value = false
}
</script>

<style scoped>
.ms-picker-btn {
  display: flex;
  align-items: center;
  gap: 8px;
  text-align: left;
  cursor: pointer;
}
.ms-picker-btn:hover {
  background-color: var(--fill-2);
}
.ref-empty-avatar {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 20px;
  height: 20px;
  border-radius: 9999px;
  background: var(--fill-1);
  color: var(--ink-2);
  font-size: var(--text-label-sm);
  font-weight: 500;
  line-height: 1;
}
.compact-slider-card {
  padding: 12px;
  border-radius: 12px;
  background: var(--fill-1);
}
.compact-val-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 8px;
  margin-left: -8px;
  border-radius: 8px;
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  font-weight: 500;
  color: var(--ink);
  cursor: text;
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.compact-val-btn:hover {
  background: var(--fill-2);
}
.compact-val-input {
  width: 96px;
  padding: 2px 8px;
  border-radius: 8px;
  font-family: var(--font-mono);
  font-size: var(--text-sm);
  font-weight: 500;
  color: var(--ink);
}
.compact-sweet-tag {
  opacity: 0;
  transform: scale(0.92);
  pointer-events: none;
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-pop-duration) var(--motion-pop);
}
.compact-sweet-tag.is-shown {
  opacity: 1;
  transform: scale(1);
}
.compact-track {
  position: relative;
  height: 28px;
  border-radius: 9999px;
  margin-top: 12px;
  background: var(--track);
  box-shadow: var(--elev-well);
  cursor: pointer;
  touch-action: none;
  user-select: none;
  outline: none;
}
.compact-track:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
.compact-fill {
  position: absolute;
  inset: 0 auto 0 0;
  border-radius: inherit;
  background: var(--accent-fill-2);
  pointer-events: none;
}
.compact-tick {
  position: absolute;
  top: 50%;
  width: 4px;
  height: 4px;
  border-radius: 9999px;
  margin: -2px 0 0 -2px;
  background: var(--ink-3);
  pointer-events: none;
  transition:
    transform var(--motion-fade-duration) var(--motion-fade),
    background-color var(--motion-fade-duration) var(--motion-fade);
}
.compact-tick.is-snapped {
  background: var(--mark);
  transform: scale(1.35);
}
.compact-thumb {
  position: absolute;
  top: 2px;
  width: 24px;
  height: 24px;
  border-radius: 9999px;
  pointer-events: none;
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
@media (hover: hover) {
  .compact-track:hover .compact-thumb {
    background: var(--thumb-hover);
  }
}
.compact-scale {
  position: relative;
  height: 18px;
  margin-top: 8px;
  font-family: var(--font-mono);
  font-size: var(--text-meta);
  line-height: 18px;
  color: var(--ink-3);
}
.compact-scale-min {
  position: absolute;
  left: 0;
  top: 0;
}
.compact-scale-max {
  position: absolute;
  right: 0;
  top: 0;
}
.compact-snap-btn {
  position: absolute;
  top: 0;
  transform: translateX(-50%);
  white-space: nowrap;
  font-size: var(--text-meta);
  line-height: 18px;
  font-weight: 400;
  transition: left var(--motion-layout-duration) var(--motion-layout);
}
@media (prefers-reduced-motion: reduce) {
  .compact-val-btn,
  .compact-sweet-tag,
  .compact-tick,
  .compact-thumb,
  .compact-snap-btn {
    transition: none;
  }
}
</style>
