<script setup lang="ts">
// A long input or output inside a tool's details, folded like a long command: two lines
// and the top half of the third show (a list: four rows and half the fifth), the top
// stays put and the bottom edge fades. A line cut through says there is more, where a
// fold on a whole line reads as the end. Only the reader opens it: its caller keeps the
// state with useInnerFold.
//
// Text keeps its toggle in the corner, its width kept clear of the text
// (--fold-reserve); a list has it below, as the long-content toggle.
import { computed, ref } from 'vue'
import { ChevronDown, ChevronUp } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { useHeightFold } from '../useHeightFold'
import { useToolInnerFoldForceOpen } from '../useToolAutoDisclosure'
import { foldMaskStyle, foldPocketStyle } from './foldVisual'

const { t } = useI18n()

const props = withDefaults(
  defineProps<{
    collapsible: boolean
    /** The folded height, cutting through the last line shown. */
    foldedHeight: string
    toggle?: 'corner' | 'below'
    pin?: 'top' | 'bottom'
    expandLabel?: string
    collapseLabel?: string
    expandText?: string
    collapseText?: string
    toggleClass?: string
  }>(),
  {
    toggle: 'corner',
    pin: 'top',
    toggleClass: '',
  }
)

const resolvedExpandLabel = computed(() => props.expandLabel ?? t('tools.fold.expandAll'))
const resolvedCollapseLabel = computed(() => props.collapseLabel ?? t('tools.fold.collapse'))
const resolvedExpandText = computed(() => props.expandText ?? t('tools.cmd.expand'))
const resolvedCollapseText = computed(() => props.collapseText ?? t('tools.bubble.collapse'))

const open = defineModel<boolean>('open', { required: true })
const forceOpen = useToolInnerFoldForceOpen()
const content = ref<HTMLElement>()
const fold = useHeightFold(content)
const effectiveCollapsible = computed(() => props.collapsible && !forceOpen.value)
const folded = computed(() => effectiveCollapsible.value && !open.value)
const clipped = computed(() => folded.value || fold.moving.value)
const corner = computed(() => effectiveCollapsible.value && props.toggle === 'corner')
const edge = computed(() => {
  if (!effectiveCollapsible.value) return 1
  const openness = fold.openness.value
  return openness === undefined ? (folded.value ? 0 : 1) : openness
})
const showPocket = computed(() => effectiveCollapsible.value && edge.value < 1)
const pocketStyle = computed(() => foldPocketStyle(edge.value))
const mask = computed(() =>
  effectiveCollapsible.value ? foldMaskStyle(edge.value, { pin: props.pin }) : {}
)
const toggleFold = () => fold.toggle(() => (open.value = !open.value))
</script>

<template>
  <div class="relative">
    <!-- The folded height is a class: the fold's motion writes and clears inline heights. -->
    <div
      ref="content"
      :data-fold-pin="pin"
      :class="[
        folded ? 'max-h-(--fold-height)' : '',
        clipped ? 'overflow-hidden' : '',
        clipped && pin === 'bottom' ? 'flex flex-col justify-end [&>*]:shrink-0' : '',
      ]"
      :style="[{ '--fold-height': foldedHeight }, corner ? { '--fold-reserve': '4rem' } : {}, mask]"
    >
      <!-- Folded and at rest, a list need only mount what shows. -->
      <slot :resting-folded="folded && !fold.moving.value" />
    </div>
    <span
      v-if="showPocket"
      aria-hidden="true"
      :class="[
        'pointer-events-none z-10 block h-0',
        pin === 'bottom' ? 'absolute inset-x-0 top-0' : 'relative',
      ]"
    >
      <span
        :class="[
          'tool-fold-pocket',
          pin === 'bottom' ? 'tool-fold-pocket--top' : 'tool-fold-pocket--bottom',
        ]"
        :style="pocketStyle"
      />
    </span>
    <button
      v-if="effectiveCollapsible"
      type="button"
      data-share-ui="true"
      class="flex cursor-pointer items-center gap-1 text-xs transition-colors"
      :class="
        corner
          ? [
              'absolute right-0 z-20 h-5 px-1.5 leading-none',
              open
                ? 'rounded-sm bg-fill-1 text-ink-3 hover:bg-fill-2 hover:text-ink-soft'
                : 'tool-fold-pill rounded-md text-ink-2 hover:text-ink',
              pin === 'bottom' ? (open ? 'top-0' : 'top-0.5') : open ? 'bottom-0' : 'bottom-0.5',
            ]
          : [
              'mt-1 rounded-sm py-0.5 text-left hover:bg-fill-1',
              toggleClass ? ['w-full', toggleClass] : '-mx-1.5 w-[calc(100%+0.75rem)] px-1.5',
              open ? 'text-ink-3 hover:text-ink-soft' : 'text-ink-2 hover:text-ink',
            ]
      "
      :aria-expanded="open"
      :aria-label="open ? resolvedCollapseLabel : resolvedExpandLabel"
      :title="open ? resolvedCollapseLabel : resolvedExpandLabel"
      @click="toggleFold"
    >
      <template v-if="corner && pin === 'bottom'">
        <ChevronUp v-if="!open" class="h-3.5 w-3.5" />
        <ChevronDown v-else class="h-3.5 w-3.5" />
      </template>
      <template v-else>
        <ChevronDown v-if="!open" class="h-3.5 w-3.5" />
        <ChevronUp v-else class="h-3.5 w-3.5" />
      </template>
      {{ open ? resolvedCollapseText : resolvedExpandText }}
    </button>
  </div>
</template>
