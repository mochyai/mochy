<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { MOTION } from '@/shared/motion/tokens'
import { ChevronRight } from '@/shared/icons'
import type { ToolCallIndicatorStatus } from '@/features/chat/utils/toolCallDisplayStatus'
import BackgroundLayersIcon from './BackgroundLayersIcon.vue'

const props = withDefaults(
  defineProps<{
    status: ToolCallIndicatorStatus
    canToggleDetails?: boolean
    expanded?: boolean
    detailsId?: string
    background?: boolean
    // Ended without a result: the run stopped before the tool reported back.
    aborted?: boolean
    unexecutedLabel?: string
  }>(),
  { background: false, aborted: false }
)
const emit = defineEmits<{ toggleDetails: [] }>()
// A failure already explains itself.
const showAborted = computed(
  () => !!props.unexecutedLabel || (props.aborted && props.status !== 'error')
)
const statusLabel = computed(
  () =>
    props.unexecutedLabel ??
    (showAborted.value
      ? t('tools.header.aborted')
      : {
          done: t('tools.header.done'),
          running: t('tools.header.running'),
          error: t('tools.header.error'),
          waiting: t('tools.header.waiting'),
        }[props.status])
)

// A running tick's glow breathes; when the call ends the breath stops wherever it is. Ease
// from that frame, and from the tick's own opacity, to the tick at rest instead of jumping.
const tick = ref<HTMLElement>()
const media = window.matchMedia('(prefers-reduced-motion: reduce)')
watch(
  () => (showAborted.value ? 'aborted' : props.status),
  async (now, before) => {
    const el = tick.value
    if (before !== 'running' || now === 'running' || !el || media.matches || !el.animate) return
    const from = getComputedStyle(el).opacity
    const glow = getComputedStyle(el, '::after').opacity
    await nextTick()
    if (tick.value !== el) return
    const timing = { duration: MOTION.fade.duration, easing: MOTION.fade.easing }
    el.animate([{ opacity: from }, { opacity: getComputedStyle(el).opacity }], timing)
    // Where an animation cannot target a pseudo-element the glow just goes out.
    if (typeof KeyframeEffect !== 'undefined' && 'pseudoElement' in KeyframeEffect.prototype)
      el.animate([{ opacity: glow }, { opacity: 0 }], { ...timing, pseudoElement: '::after' })
  },
  { flush: 'pre' }
)
</script>

<template>
  <div
    class="tool-header"
    :data-status="showAborted ? 'aborted' : status"
    :data-background="background || undefined"
  >
    <div class="tool-header-main">
      <span
        class="tool-status-slot"
        :class="{ 'tool-status-slot--background': background }"
        :aria-label="
          background ? t('tools.header.backgroundStatus', { status: statusLabel }) : undefined
        "
        :role="background ? 'img' : undefined"
      >
        <Transition name="tool-status-mode">
          <BackgroundLayersIcon
            v-if="background"
            key="background"
            class="tool-background-icon"
            :animated="status === 'running' && !showAborted"
          />
          <span
            v-else
            key="foreground"
            ref="tick"
            class="tool-status-tick"
            :title="statusLabel"
            role="img"
            :aria-label="statusLabel"
          />
        </Transition>
      </span>
      <div class="tool-header-summary"><slot /></div>
    </div>
    <div v-if="showAborted || canToggleDetails" class="tool-header-actions">
      <span v-if="showAborted" class="tool-header-time">{{ statusLabel }}</span>
      <button
        v-if="canToggleDetails"
        type="button"
        class="tool-header-action tool-disclosure"
        data-share-ui="true"
        :aria-label="expanded ? t('tools.header.collapseDetails') : t('tools.header.expandDetails')"
        :title="expanded ? t('tools.header.collapseDetails') : t('tools.header.expandDetails')"
        :aria-expanded="!!expanded"
        :aria-controls="detailsId"
        @click="emit('toggleDetails')"
      >
        <ChevronRight
          class="h-3 w-3 transition-transform duration-(--motion-layout-duration) ease-layout"
          :class="expanded && 'rotate-90'"
        />
      </button>
    </div>
  </div>
</template>
