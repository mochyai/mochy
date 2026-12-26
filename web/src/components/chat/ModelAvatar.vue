<script setup lang="ts">
import { computed } from 'vue'
import { MessageSquare } from '@/shared/icons'
import type { AvatarItem } from '@/features/chat/types'
import AgentIcon from './AgentIcon.vue'
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import type { AgentState } from './agentState'

const props = withDefaults(
  defineProps<{
    avatars?: AvatarItem[]
    /** sm: list 32px, md: compact list 24px, title: conversation title 28px, message: 20px. */
    size?: 'sm' | 'md' | 'title' | 'message'
    /** A single Agent avatar shows the run's state; grid cells are too small and stay at rest. */
    state?: AgentState
  }>(),
  {
    avatars: undefined,
    size: 'sm',
    state: 'rest',
  }
)

const validItems = computed(() => props.avatars?.filter((m) => m && m.id) ?? [])

const dims = {
  // the conversation list's avatar: the prototype's 32px
  sm: { px: 32, bubble: 'w-4 h-4', agent: 'lg' },
  md: { px: 24, bubble: 'w-3.5 h-3.5', agent: 'md' },
  title: { px: 28, bubble: 'w-4 h-4', agent: 'title' },
  // The assistant message label: one sender, the composer pill's 20px circle.
  message: { px: 20, bubble: 'w-3.5 h-3.5', agent: 'sm' },
} as const
const dim = computed(() => dims[props.size])

// The group's geometry scales with the box (32px: 20px cells, 2px shift, 10px corners). A cell
// is 5/8 of the box and shifts box/16 towards the centre, so the cells reach the box edge with
// no gap and each covers the centre; the box's corners take the cells' radius, so no cell is cut.
const cells = computed(() => validItems.value.slice(0, 4))
const cellPx = computed(() => (dim.value.px * 5) / 8)
const boxSize = computed(() => ({ width: `${dim.value.px}px`, height: `${dim.value.px}px` }))
const boxStyle = computed(() => ({ ...boxSize.value, borderRadius: `${cellPx.value / 2}px` }))

// Grid cells are at most 20px (on the 32px list avatar), where a 7-8px corner mark becomes
// illegible noise; each cell shows the model logo (or fallback initial / bare Agent symbol) cleanly.
type CellKind = 'image' | 'symbol'
function cellKind(item: AvatarItem): CellKind {
  if (item.type !== 'agent') return 'image'
  return item.modelId ? 'image' : 'symbol'
}
const cellModelId = (item: AvatarItem) => (item.type === 'agent' ? item.modelId : item.id)

function cellStyle(idx: number): Record<string, string> {
  const d = dim.value.px / 16
  // Two members share one centred row and close in sideways only.
  const dy = cells.value.length === 2 ? 0 : d
  // Each icon shifts diagonally towards center; z-index ascending clockwise for pinwheel layering
  const styles: Record<number, { transform: string; zIndex: string }> = {
    0: { transform: `translate(${d}px, ${dy}px)`, zIndex: '1' },
    1: { transform: `translate(-${d}px, ${dy}px)`, zIndex: '2' },
    2: { transform: `translate(${d}px, -${dy}px)`, zIndex: '4' },
    3: { transform: `translate(-${d}px, -${dy}px)`, zIndex: '3' },
  }
  const size = `${cellPx.value}px`
  return { width: size, height: size, ...styles[idx] }
}
</script>

<template>
  <!-- Fallback: no items -->
  <div
    v-if="validItems.length === 0"
    class="flex items-center justify-center rounded-full bg-accent-fill-1 text-accent-ink"
    :style="boxSize"
  >
    <MessageSquare :class="dim.bubble" />
  </div>

  <!-- Single item: one circle for both; only an Agent carries the corner mark. -->
  <AgentIcon
    v-else-if="validItems.length === 1"
    :model-id="validItems[0]!.type === 'agent' ? validItems[0]!.modelId : validItems[0]!.id"
    :size="dim.agent"
    :mark="validItems[0]!.type === 'agent'"
    :state="state"
  />

  <!-- 2-4 items: 2x2 grid -->
  <div
    v-else
    :class="[
      cells.length === 2 ? 'grid-rows-1' : 'grid-rows-2',
      'grid grid-cols-2 items-center justify-items-center overflow-hidden bg-fill-1',
    ]"
    :style="boxStyle"
  >
    <div
      v-for="(item, idx) in cells"
      :key="idx"
      :class="[
        'relative flex items-center justify-center rounded-full',
        cellKind(item) === 'symbol' ? 'bg-fill-1 text-accent-ink' : 'overflow-hidden bg-fill-1',
      ]"
      :style="cellStyle(idx)"
    >
      <AgentSymbol v-if="cellKind(item) === 'symbol'" :size="10" />
      <AgentAvatar
        v-else
        :model-id="cellModelId(item)"
        size="fill"
        :mark="false"
        class="h-full w-full"
      />
    </div>
  </div>
</template>
