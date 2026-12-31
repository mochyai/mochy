<script setup lang="ts">
import { computed, useId } from 'vue'
import { t } from '@/shared/i18n'
import { conversationStackShape, STACK_STEP } from '@/features/chat/utils/conversationStackShape'
import { minimapProjection } from '@/features/chat/utils/conversationMinimap'
import type { ConversationMapRect } from '@/features/chat/utils/conversationMapZoom'

const props = defineProps<{
  nodes: Array<
    ConversationMapRect & {
      id: string
      parentId: string | null
      role: string
      stackLayers?: number
      parentLayer?: number
      stackStep?: number
    }
  >
  viewport: ConversationMapRect
  preview: Set<string>
  coverage: Record<string, number>
  disabled: boolean
}>()
// `dragging`: the pointer is moving with the button down (the map follows it closely).
const emit = defineEmits<{
  navigate: [point: { x: number; y: number }, dragging: boolean]
  fit: []
}>()
const gridId = `minimap-${useId()}`
const projection = computed(() => minimapProjection(props.nodes))
const nodes = computed(() =>
  props.nodes.map((node) => ({
    ...node,
    ...projection.value.project(node),
    width: node.width * projection.value.scale,
    height: node.height * projection.value.scale,
  }))
)
const shapes = computed(() =>
  Object.fromEntries(
    nodes.value.map((node) => [
      node.id,
      conversationStackShape(
        node.width,
        node.height,
        node.stackLayers ?? 0,
        (node.stackStep ?? STACK_STEP) * projection.value.scale,
        2
      ),
    ])
  )
)
const viewport = computed(() => ({
  ...projection.value.project(props.viewport),
  width: props.viewport.width * projection.value.scale,
  height: props.viewport.height * projection.value.scale,
}))
const nodeLookup = computed(() => new Map(nodes.value.map((node) => [node.id, node])))
const edges = computed(() =>
  nodes.value.flatMap((node) => {
    const parent = nodeLookup.value.get(node.parentId ?? '')
    if (!parent) return []
    const offset = (node.parentLayer ?? 0) * (node.stackStep ?? STACK_STEP) * projection.value.scale
    const x1 = parent.x + parent.width / 2 - offset,
      y1 = parent.y + parent.height + offset
    const x2 = node.x + node.width / 2,
      y2 = node.y
    return [
      {
        id: node.id,
        path: `M${x1} ${y1} C${x1} ${(y1 + y2) / 2} ${x2} ${(y1 + y2) / 2} ${x2} ${y2}`,
      },
    ]
  })
)
let pointer: number | undefined
function navigate(event: PointerEvent, dragging = false) {
  const matrix = (event.currentTarget as SVGSVGElement).getScreenCTM()
  if (!matrix) return
  const point = new DOMPoint(event.clientX, event.clientY).matrixTransform(matrix.inverse())
  emit(
    'navigate',
    projection.value.unproject({
      x: Math.max(0, Math.min(180, point.x)),
      y: Math.max(0, Math.min(120, point.y)),
    }),
    dragging
  )
}
function start(event: PointerEvent) {
  if (props.disabled || event.button !== 0) return
  pointer = event.pointerId
  const element = event.currentTarget as SVGSVGElement
  element.focus({ preventScroll: true })
  element.setPointerCapture(event.pointerId)
  navigate(event)
}
function move(event: PointerEvent) {
  if (!props.disabled && pointer === event.pointerId) navigate(event, true)
}
function keydown(event: KeyboardEvent) {
  if (props.disabled) return
  const directions: Record<string, [number, number]> = {
    ArrowLeft: [-1, 0],
    ArrowRight: [1, 0],
    ArrowUp: [0, -1],
    ArrowDown: [0, 1],
  }
  const direction = directions[event.key]
  if (event.key === 'Home') {
    event.preventDefault()
    emit('fit')
  }
  if (!direction) return
  event.preventDefault()
  emit(
    'navigate',
    {
      x: props.viewport.x + props.viewport.width * (0.5 + direction[0] * 0.2),
      y: props.viewport.y + props.viewport.height * (0.5 + direction[1] * 0.2),
    },
    false
  )
}
</script>

<template>
  <svg
    class="conversation-minimap workspace-popover shadow-0"
    viewBox="0 0 180 120"
    role="group"
    :aria-label="t('chatUi.map.minimapAria')"
    :tabindex="disabled ? -1 : 0"
    :aria-disabled="disabled"
    @pointerdown.stop.prevent="start"
    @pointermove.stop="move"
    @pointerup.stop="pointer = undefined"
    @pointercancel.stop="pointer = undefined"
    @lostpointercapture="pointer = undefined"
    @wheel.stop.prevent
    @keydown="keydown"
  >
    <defs>
      <pattern :id="gridId" width="8" height="8" patternUnits="userSpaceOnUse">
        <circle cx="4" cy="4" r="0.55" class="minimap-dot" />
      </pattern>
      <mask :id="`${gridId}-mask`">
        <rect width="180" height="120" fill="white" />
        <path
          v-for="node in nodes"
          :key="node.id"
          :d="shapes[node.id]?.outline"
          :transform="`translate(${node.x}, ${node.y})`"
          fill="black"
        />
      </mask>
    </defs>
    <rect width="180" height="120" :fill="`url(#${gridId})`" :mask="`url(#${gridId}-mask)`" />
    <g v-for="edge in edges" :key="edge.id" class="minimap-edge">
      <path :d="edge.path" :class="preview.has(edge.id) ? 'is-preview' : ''" />
      <path
        v-if="coverage[edge.id]"
        :d="edge.path"
        class="is-current"
        pathLength="1"
        :stroke-dasharray="`${coverage[edge.id]} 1`"
      />
    </g>
    <rect
      class="minimap-viewport"
      :x="viewport.x"
      :y="viewport.y"
      :width="viewport.width"
      :height="viewport.height"
      rx="3"
    />
    <path
      v-for="node in nodes"
      :key="node.id"
      :data-minimap-node="node.id"
      class="minimap-node message-bubble-surface"
      :class="
        node.role === 'user' ? 'message-bubble-surface--user' : 'message-bubble-surface--assistant'
      "
      :d="shapes[node.id]?.outline"
      :transform="`translate(${node.x}, ${node.y})`"
    />
  </svg>
</template>

<style scoped>
.conversation-minimap {
  position: absolute;
  right: 16px;
  bottom: 16px;
  width: 180px;
  height: 120px;
  border: 1px solid var(--line);
  border-radius: 12px;
  overflow: hidden;
  cursor: crosshair;
  touch-action: none;
  transition: opacity 140ms ease;
}
.conversation-minimap[aria-disabled='true'] {
  opacity: 0;
  pointer-events: none;
}
.minimap-dot {
  fill: hsl(var(--muted-foreground) / 0.2);
}
.minimap-edge path {
  fill: none;
  stroke: hsl(var(--muted-foreground) / 0.25);
  stroke-width: 0.8;
}
.minimap-edge .is-preview {
  stroke: hsl(var(--primary) / 0.5);
  stroke-dasharray: 2 2;
}
.minimap-edge .is-current {
  stroke: hsl(var(--primary) / 0.8);
  stroke-width: 1.2;
}
.minimap-viewport {
  fill: hsl(var(--primary) / 0.04);
  stroke: hsl(var(--primary) / 0.4);
  stroke-width: 1;
}
.minimap-node {
  fill: var(--bubble-fill);
}
/* Tiny neutral nodes need more contrast than full-size message surfaces. */
.minimap-node.message-bubble-surface--assistant {
  fill: hsl(var(--muted-foreground) / 0.18);
}
@media (max-width: 600px) {
  .conversation-minimap {
    width: 144px;
    height: 96px;
    right: 12px;
    bottom: 12px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .conversation-minimap {
    transition: none;
  }
}
</style>
