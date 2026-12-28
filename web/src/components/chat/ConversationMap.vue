<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, useId, watch } from 'vue'
import { locale, t } from '@/shared/i18n'
import { markdownLanguage } from '@/shared/lib/markdownLanguage'
import {
  ArrowLeft,
  ArrowUpRight,
  Check,
  ChevronRight,
  FileText,
  GitBranch,
  Layers,
  Loader2,
  Minus,
  Plus,
  RotateCcw,
  Scan,
} from '@/shared/icons'
import ConversationMinimap from './ConversationMinimap.vue'
import ConversationMapLiveWriting from './ConversationMapLiveWriting.vue'
import ConversationMapPointer from './ConversationMapPointer.vue'
import { MOTION, SPRINGS } from '@/shared/motion/tokens'
import { conversationStackShape, STACK_STEP } from '@/features/chat/utils/conversationStackShape'
import {
  conversationStackLayers,
  conversationStackOffset,
} from '@/features/chat/utils/collapseConversationTools'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import {
  conversationWorkGroups,
  conversationWorkDetail,
} from '@/features/chat/utils/conversationWorkGroups'
import {
  conversationMapAction,
  type ConversationMapAction,
} from '@/features/chat/utils/conversationMapActions'
import { useTheme } from '@/shared/composables/useTheme'
import { createBranchFill, type EdgeCoverage } from '@/features/chat/utils/conversationBranchFill'
import { createReversibleProgress } from '@/features/chat/utils/reversibleProgress'
import { createCameraMotion } from '@/features/chat/utils/conversationMapCameraMotion'
import { sanitizeMarkdownHtml } from '@/shared/lib/markdownSanitizer'
import { formatMapNodeSummary } from '@/features/chat/utils/conversationTree'
import {
  conversationPath,
  isLivePlaceholder,
  layoutConversationMap,
  liveStatusLabel,
  type ConversationMapNode,
} from '@/features/chat/utils/conversationMapLayout'
import {
  createConversationZoomFrame,
  conversationCloseupCamera,
  type ConversationMapCamera,
  type ConversationMapRect as Rect,
} from '@/features/chat/utils/conversationMapZoom'
import {
  buildEdgePath,
  buildNodeMaskPath,
  buildNodeStyle,
  editorIdPart,
  nodeHeight,
  nodeWidth,
  shortText,
} from './conversationMap/mapGeometry'
import {
  capturePlaceholderContents,
  collectCardRects,
  settleMapArrivals,
} from './conversationMap/mapArrivalTransitions'
import { useMapGestures } from './conversationMap/useMapGestures'

const { isDark } = useTheme()
const props = defineProps<{
  nodes: ConversationMapNode[]
  activeId: string
  activeMessageId?: string
  retryDisabled?: boolean
  /** A running branch's reply text as it streams, where this client holds it. */
  liveText?: (sessionId: string) => string | undefined
  /** Optional async preparation hook awaited before zooming back to chat. Returning false cancels close. */
  beforeClose?: (
    id: string,
    action: ConversationMapAction | undefined,
    signal: AbortSignal
  ) => Promise<boolean> | boolean
}>()
const liveNodes = shallowRef(props.nodes)
const overview = computed(() =>
  conversationWorkGroups(liveNodes.value, props.activeMessageId ?? props.activeId)
)
const scopeId = ref<string | null>(null)
const scope = computed(() => overview.value.find((node) => node.id === scopeId.value))
const visibleNodes = computed(() =>
  scope.value ? conversationWorkDetail(scope.value, liveNodes.value) : overview.value
)
const scopeChanging = ref(false)
let overviewView:
  | {
      camera: ConversationMapCamera
      selected: string
      layoutId: string
      coverage: Record<string, number>
    }
  | undefined
const scopeTitle = computed(() =>
  shortText(
    liveNodes.value.find((node) => node.id === scope.value?.work?.entryId)?.message.content ??
      t('chatUi.map.workProcess')
  )
)
const owners = computed(
  () =>
    new Map(
      visibleNodes.value.flatMap((node) =>
        (node.sourceIds ?? [node.id]).map((id) => [id, node.id] as const)
      )
    )
)
const mapOwner = (id: string) => owners.value.get(id) ?? id
const activeId = computed(() => {
  const id = mapOwner(props.activeMessageId ?? props.activeId)
  return visibleNodes.value.some((node) => node.id === id) ? id : (scope.value?.work?.finalId ?? id)
})
const emit = defineEmits<{
  visibility: [open: boolean]
  target: [map: boolean]
  composer: [visible: boolean]
  prepare: [id: string, action?: ConversationMapAction]
  closed: []
  error: [message: string]
}>()
const reducedMotion = () => matchMedia('(prefers-reduced-motion: reduce)').matches
const shown = ref(false),
  busy = ref(false),
  selected = ref(''),
  hovered = ref(''),
  layoutId = ref('')
const stage = ref<HTMLElement>(),
  cloneLayer = ref<HTMLElement>()
const positions = shallowRef<Record<string, Rect>>({}),
  progress = ref(0)
// Markdown previews are expensive to parse and sanitize. Keep transitions on a
// cheap text surface, then hydrate previews after the map has settled.
const previewIds = shallowRef<Set<string>>(new Set())
const plainPreviewText = shallowRef(new Map<string, string>())
let previewTimer: ReturnType<typeof setTimeout> | undefined
let previewResumeTimer: ReturnType<typeof setTimeout> | undefined
let previewPaused = false
// A tree refresh during the zoom between chat and map waits for it to finish.
let pendingNodes: ConversationMapNode[] | undefined
watch(
  () => props.nodes,
  (next) => {
    if (busy.value) pendingNodes = next
    else applyNodes(next)
  }
)
const camera = ref({ x: 0, y: 34, zoom: 1 })
// Zoom buttons, the minimap and centring move the camera on a spring; a released
// pan coasts. Direct moves (a finger, the wheel, a new layout) stop it first.
const cameraMotion = createCameraMotion({
  read: () => camera.value,
  write: (next) => {
    camera.value = next
    positions.value = mapRects()
  },
  reducedMotion,
})
const gridId = `map-grid-${useId()}`
const gridMaskId = `${gridId}-mask`
const edgeCoverage = shallowRef<EdgeCoverage>({})
const edgeOpacity = ref(0)
const nodeLifts = shallowRef<Record<string, number>>({})
let liftFrame = 0
let source: HTMLElement | undefined,
  disposed = false
let sourceRects: Record<string, Rect> = {}
const clones = new Map<string, HTMLElement>()
const chromeClones: Array<{ element: HTMLElement; rect: Rect; nodeId?: string }> = []
const chromeFadeDuration = 140
const zoomDuration = 1000
let targetMap = false
let preparing = false
let prepareController: AbortController | undefined
let prepareSeq = 0
function cancelPrepare() {
  prepareSeq++
  prepareController?.abort()
  prepareController = undefined
}
let zoomScene:
  | {
      departureDuration: number
      chat: Record<string, Rect>
      map: Record<string, Rect>
      chatCamera: ConversationMapCamera
      edgeFill?: ReturnType<typeof createBranchFill>
      mapCamera: ConversationMapCamera
    }
  | undefined
const zoomMotion = createReversibleProgress({
  duration: () => zoomDuration + (zoomScene?.departureDuration ?? 0),
  reducedMotion,
  update: paintZoom,
  complete: (value) => {
    if (disposed) return
    if (value === 1) finishMap()
    else finishChat()
  },
})
const { startDrag, moveDrag, endDrag, guardGestureClick, wheel, clearPointers } = useMapGestures({
  stage,
  busy,
  camera,
  cameraMotion,
  syncPositions: () => {
    positions.value = mapRects()
  },
  zoomBy,
  pausePreviewHydration,
  resumePreviewHydration,
})
let observer: ResizeObserver | undefined
const activePath = computed(() => new Set(conversationPath(visibleNodes.value, activeId.value)))
const previewPath = computed(() => new Set(conversationPath(visibleNodes.value, selected.value)))
const nodeLookup = computed(() => new Map(visibleNodes.value.map((node) => [node.id, node])))
const parentIds = computed(() => new Set(visibleNodes.value.map((node) => node.parentId)))
const isLeaf = (id: string) => !parentIds.value.has(id)
const layout = computed(() => layoutConversationMap(visibleNodes.value, layoutId.value))
// How data changes reach a shown map, without jumps:
// - a node that joins it draws its edge from its parent, then pops from the edge's end;
// - a node the layout moved slides from where it was, its edge redrawn as it goes;
//   a writing card moves on this way, its pointer with it, as its reply's first
//   message is saved;
// - a reply that takes over a placeholder's card, or the spot a writing card left,
//   or that grew by a message, keeps its frame and only fades its content in.
// An edge draws in the layout spring's response; the card pops as it lands.
const EDGE_DRAW_MS = SPRINGS.layout.response
const CARD_DELAY_MS = 200
const ENTER_MS = Math.max(CARD_DELAY_MS + MOTION.pop.duration, MOTION.layout.duration) + 32
const entering = shallowRef<ReadonlySet<string>>(new Set())
const moving = shallowRef<ReadonlySet<string>>(new Set())
const replacing = shallowRef<ReadonlySet<string>>(new Set())
const drawingEdges = computed(() => new Set([...entering.value, ...moving.value]))
const enterTimers = new Set<ReturnType<typeof setTimeout>>()
const slides = new Map<string, Animation>()
// What a placeholder card showed, frozen at this frame, for it to fade out where
// it was if a reply takes its card over: the reply's content fades in across it.
const ghostLayer = ref<HTMLElement>()
const cardRects = () => collectCardRects(stage.value)
const placeholderContents = () => capturePlaceholderContents(stage.value)
const settleArrivals = (
  before: ReadonlyMap<string, ConversationMapNode>,
  from: ReadonlyMap<string, DOMRect>,
  contents: ReadonlyMap<string, { copy: HTMLElement; rect: DOMRect }>
) =>
  settleMapArrivals(
    {
      stage,
      ghostLayer,
      visibleNodes,
      nodeLookup,
      mapOwner,
      slides,
      entering,
      moving,
      replacing,
      enterTimers,
      enterMs: ENTER_MS,
    },
    before,
    from,
    contents
  )
// A card that stops writing (its reply landed, or its run ended) leaves its pointer
// here, where it was, to shrink back into its tip.
const leavingPointers = shallowRef<Array<{ key: number; x: number; y: number }>>([])
let pointerKey = 0
function seePointerOff(tip: DOMRect) {
  const origin = stage.value?.getBoundingClientRect()
  if (!origin || !shown.value || busy.value || reducedMotion()) return
  leavingPointers.value = [
    ...leavingPointers.value,
    { key: pointerKey++, x: tip.left - origin.left, y: tip.top - origin.top },
  ]
}

/** Swap in new data without moving the camera; keep the selection on the node,
 * the reply that replaced its placeholder, or its nearest surviving ancestor. */
function applyNodes(next: ConversationMapNode[]) {
  pendingNodes = undefined
  const before = nodeLookup.value
  const live = before.get(selected.value)?.live
  // Changes only animate on a map in view: data that landed while it was closed or
  // zooming is simply there.
  const animate = shown.value && !busy.value && !reducedMotion()
  const seen = animate && { rects: cardRects(), contents: placeholderContents() }
  liveNodes.value = next
  if (seen)
    void nextTick(() => {
      if (!disposed && shown.value && !busy.value) settleArrivals(before, seen.rects, seen.contents)
    })
  // The current branch grew: its new edges are part of the highlighted path.
  const missing = conversationPath(visibleNodes.value, activeId.value)
    .slice(1)
    .filter((id) => edgeCoverage.value[id] === undefined)
  if (missing.length)
    edgeCoverage.value = {
      ...edgeCoverage.value,
      ...Object.fromEntries(missing.map((id) => [id, 1])),
    }
  if (scopeId.value && !overview.value.some((node) => node.id === scopeId.value))
    scopeId.value = null
  const present = nodeLookup.value
  if (selected.value && !present.has(selected.value)) {
    const replacement =
      live &&
      visibleNodes.value.find(
        (node) => node.live?.sessionId === live.sessionId && node.live.runId === live.runId
      )?.id
    let ancestor = before.get(selected.value)?.parentId
    while (ancestor && !present.has(mapOwner(ancestor))) ancestor = before.get(ancestor)?.parentId
    const fallback = replacement || (ancestor && mapOwner(ancestor)) || activeId.value
    if (present.has(fallback)) setSelected(fallback, false)
  }
  if (shown.value) positions.value = mapRects()
}
const stageSize = ref({ width: 900, height: 650 })
const cameraZoom = computed(() => camera.value.zoom)
const visibleRect = (rect: Rect) =>
  rect.x + rect.width >= -80 &&
  rect.x <= stageSize.value.width + 80 &&
  rect.y + rect.height >= -80 &&
  rect.y <= stageSize.value.height + 80
// A writing card stays mounted off screen: panned back, its pointer is still
// writing rather than popping in again.
const renderedNodes = computed(() =>
  visibleNodes.value.filter((node) => {
    const rect = positions.value[node.id]
    return rect && (visibleRect(rect) || node.live?.status === 'running')
  })
)
const nodeDisplaySummary = (node: ConversationMapNode): string =>
  node.message.errorText || !node.summary ? formatMapNodeSummary(node.message) : node.summary

function cachePlainPreviewText() {
  const cached = plainPreviewText.value
  const next = new Map(cached)
  for (const node of renderedNodes.value) {
    // A placeholder keeps its ID while its run changes state.
    if (next.has(node.id) || isLivePlaceholder(node.id)) continue
    next.set(
      node.id,
      shortText(
        node.message.content ||
          nodeDisplaySummary(node) ||
          (node.work ? t('chatUi.map.viewWorkProcess') : '')
      )
    )
  }
  if (next.size !== cached.size) plainPreviewText.value = next
}
watch(locale, () => {
  plainPreviewText.value = new Map()
  cachePlainPreviewText()
})
const renderedEdges = computed(() =>
  visibleNodes.value.filter((node) => {
    const a = node.parentId ? positions.value[node.parentId] : undefined,
      b = positions.value[node.id]
    if (!a || !b) return false
    return visibleRect({
      x: Math.min(a.x, b.x),
      y: Math.min(a.y, b.y),
      width: Math.max(a.x + a.width, b.x + b.width) - Math.min(a.x, b.x),
      height: Math.max(a.y + a.height, b.y + b.height) - Math.min(a.y, b.y),
    })
  })
)
const nodeActionClass =
  'map-node-action grid h-[22px] w-[22px] shrink-0 place-items-center rounded-md text-ink-3 transition-colors hover:bg-accent-fill-1 hover:text-primary'

const minimapNodes = computed(() => {
  const zoom = zoomScene?.mapCamera.zoom ?? cameraZoom.value
  return visibleNodes.value.flatMap((node) => {
    const point = layout.value.get(node.id)
    return point
      ? [
          {
            ...point,
            x: point.x - nodeWidth(node) / 2,
            width: nodeWidth(node),
            height: nodeHeight(node, zoom),
            id: node.id,
            parentId: node.parentId,
            role: node.message.role,
            stackLayers: conversationStackLayers(node),
            parentLayer: node.parentSourceId
              ? conversationStackOffset(
                  nodeLookup.value.get(node.parentId ?? '') ?? node,
                  node.parentSourceId
                )
              : 0,
            stackStep: STACK_STEP / zoom,
          },
        ]
      : []
  })
})
const minimapViewport = computed(() => {
  const width = stage.value?.clientWidth ?? 900,
    height = stage.value?.clientHeight ?? 650
  const { x, y, zoom } = camera.value
  return { x: (-width / 2 - x) / zoom, y: -y / zoom, width: width / zoom, height: height / zoom }
})
function navigateMinimap(point: { x: number; y: number }, dragging = false) {
  if (busy.value) return
  pausePreviewHydration()
  const zoom = (cameraMotion.target ?? camera.value).zoom
  // A press glides there; dragging keeps the same motion close behind the pointer.
  cameraMotion.to(
    { x: -point.x * zoom, y: (stage.value?.clientHeight ?? 650) / 2 - point.y * zoom, zoom },
    dragging ? 'stream' : 'layout'
  )
  resumePreviewHydration(450)
}

function mapRects(): Record<string, Rect> {
  const { x, y, zoom } = camera.value
  const center = (stage.value?.clientWidth ?? 900) / 2 + x
  return Object.fromEntries(
    visibleNodes.value.flatMap((node) => {
      const point = layout.value.get(node.id)
      if (!point) return []
      return [
        [
          node.id,
          {
            x: center + point.x * zoom - (nodeWidth(node) * zoom) / 2,
            y: y + point.y * zoom,
            width: nodeWidth(node) * zoom,
            height: nodeHeight(node, zoom) * zoom,
          },
        ],
      ]
    })
  )
}

/** Sets the camera to frame the whole tree (`animate`: on its spring). */
function fit(animate = false) {
  const points = [...layout.value.values()]
  const extent = Math.max(0, ...points.map((p) => Math.abs(p.x)))
  const height = Math.max(0, ...points.map((p) => p.y)) + (scope.value ? 100 : 190)
  const target = {
    x: 0,
    y: 118,
    zoom: Math.max(
      0.6,
      Math.min(
        1,
        // Leave room for the 28px action buttons beside the outermost node.
        ((stage.value?.clientWidth ?? 900) - 90) / (extent * 2 + (scope.value ? 180 : 244)),
        ((stage.value?.clientHeight ?? 650) - 190) / height
      )
    ),
  }
  if (animate) return cameraMotion.to(target)
  cameraMotion.stop()
  camera.value = target
}

function capture(withClones: boolean) {
  if (!source || !stage.value) return {}
  const origin = stage.value.getBoundingClientRect()
  const result: Record<string, Rect> = {}
  const intersectsViewport = (rect: DOMRect) =>
    rect.bottom >= origin.top - 64 &&
    rect.top <= origin.bottom + 64 &&
    rect.right >= origin.left - 64 &&
    rect.left <= origin.right + 64
  // Collect geometry before attaching clones: avoid a forced layout per bubble.
  const fragment = document.createDocumentFragment()
  for (const row of source.querySelectorAll<HTMLElement>('[data-message-id]')) {
    const id = row.dataset.messageId
    if (!id) continue
    const bubble = row.querySelector<HTMLElement>('.message-bubble-surface') ?? row
    const rect = bubble.getBoundingClientRect()
    result[id] = {
      x: rect.x - origin.x,
      y: rect.y - origin.y,
      width: rect.width,
      height: rect.height,
    }
    if (withClones && intersectsViewport(rect)) {
      const wrapper = document.createElement('div')
      wrapper.className = 'map-bubble-clone'
      wrapper.style.opacity = '0'
      const copy = bubble.cloneNode(true) as HTMLElement
      copy.removeAttribute('id')
      copy.querySelectorAll('[id]').forEach((el) => el.removeAttribute('id'))
      Object.assign(copy.style, {
        width: rect.width + 'px',
        maxWidth: 'none',
        margin: '0',
        height: rect.height + 'px',
      })
      wrapper.append(copy)
      fragment.append(wrapper)
      clones.set(id, wrapper)
    }
  }
  if (withClones) {
    const chromeSelector = '[data-message-chrome], [data-share-ui], [data-keyboard-bottom-button]'
    for (const element of source.querySelectorAll<HTMLElement>(
      `.chat-main-content > :first-child :is(${chromeSelector})`
    )) {
      // A reasoning block can contain its own controls; clone its outermost
      // surface only so nested controls do not fade twice.
      if (element.parentElement?.closest(chromeSelector)) continue
      const rect = element.getBoundingClientRect()
      if (!rect.width || !rect.height || !intersectsViewport(rect)) continue
      const wrapper = document.createElement('div')
      wrapper.className = 'map-bubble-clone map-chrome-clone'
      const copy = element.cloneNode(true) as HTMLElement
      copy.removeAttribute('id')
      copy.querySelectorAll('[id]').forEach((child) => child.removeAttribute('id'))
      Object.assign(copy.style, {
        width: rect.width + 'px',
        height: rect.height + 'px',
        maxWidth: 'none',
        margin: '0',
        animation: 'none',
        transition: 'none',
        position: 'relative',
        inset: 'auto',
        transform: 'none',
        translate: 'none',
      })
      wrapper.style.opacity = '0'
      wrapper.append(copy)
      fragment.append(wrapper)
      chromeClones.push({
        element: wrapper,
        nodeId: element.closest<HTMLElement>('[data-message-id]')?.dataset.messageId,
        rect: {
          x: rect.x - origin.x,
          y: rect.y - origin.y,
          width: rect.width,
          height: rect.height,
        },
      })
    }
  }
  cloneLayer.value?.append(fragment)
  for (const node of visibleNodes.value) {
    if (result[node.id]) continue
    const captured = [...(node.sourceIds ?? [])].reverse().find((id) => result[id])
    const anchor = captured ? result[captured] : undefined
    if (anchor) result[node.id] = anchor
  }
  return result
}

function clearClones() {
  clones.forEach((el) => el.remove())
  clones.clear()
  chromeClones.forEach(({ element }) => element.remove())
  chromeClones.length = 0
}
function cloneRect(id: string): Rect | undefined {
  const owner = mapOwner(id)
  if (owner === id) return visualRect(id)
  const initial = sourceRects[id]
  const targetRect = zoomScene?.map[owner]
  const ownerNode = nodeLookup.value.get(owner)
  const layer = ownerNode ? conversationStackOffset(ownerNode, id) : 0
  const target = targetRect
    ? { ...targetRect, x: targetRect.x - layer * STACK_STEP, y: targetRect.y + layer * STACK_STEP }
    : undefined
  if (!initial || !target) return undefined
  const t = progress.value
  return {
    x: initial.x + (target.x - initial.x) * t,
    y: initial.y + (target.y - initial.y) * t,
    width: initial.width + (target.width - initial.width) * t,
    height: initial.height + (target.height - initial.height) * t,
  }
}
function updateClones(amount: number) {
  for (const [id, el] of clones) {
    const r = cloneRect(id),
      initial = sourceRects[id]
    if (!r || !initial) continue
    Object.assign(el.style, {
      transform: `translate(${r.x}px,${r.y}px) scale(${r.width / initial.width},${r.height / initial.height})`,
      opacity: String(Math.max(0, 1 - amount * (mapOwner(id) === id ? 3 : 1))),
    })
  }
}

function updateChromeClones(opacity: number) {
  for (const { element, rect, nodeId } of chromeClones) {
    const initial = nodeId ? sourceRects[nodeId] : undefined
    const current = nodeId ? cloneRect(nodeId) : undefined
    const sx = initial && current ? current.width / initial.width : 1
    const sy = initial && current ? current.height / initial.height : 1
    const x = initial && current ? current.x + (rect.x - initial.x) * sx : rect.x
    const y = initial && current ? current.y + (rect.y - initial.y) * sy : rect.y
    Object.assign(element.style, {
      transform: `translate(${x}px,${y}px) scale(${sx},${sy})`,
      opacity: String(opacity),
    })
  }
}

function setTarget(map: boolean) {
  targetMap = map
  emit('target', map)
  if (map) emit('composer', false)
}

function paintZoom(value: number) {
  if (!zoomScene) return
  const duration = zoomDuration + zoomScene.departureDuration
  const remaining = value * duration
  const elapsed = duration - remaining
  // Give the lines a brief head start, then overlap their fade with expansion.
  // Geometry keeps its full duration; reversing uses this same short hold.
  const geometry = Math.min(1, remaining / zoomDuration)
  const t = geometry < 0.5 ? 4 * geometry ** 3 : 1 - (-2 * geometry + 2) ** 3 / 2
  const lerp = (a: number, b: number) => a + (b - a) * t
  positions.value = Object.fromEntries(
    Object.entries(zoomScene.map).map(([id, b]) => {
      const a = zoomScene?.chat[id] ?? b
      return [
        id,
        {
          x: lerp(a.x, b.x),
          y: lerp(a.y, b.y),
          width: lerp(a.width, b.width),
          height: lerp(a.height, b.height),
        },
      ]
    })
  )
  const a = zoomScene.chatCamera,
    b = zoomScene.mapCamera
  camera.value = { x: lerp(a.x, b.x), y: lerp(a.y, b.y), zoom: lerp(a.zoom, b.zoom) }
  progress.value = t
  if (zoomScene.edgeFill) {
    edgeCoverage.value = zoomScene.edgeFill.sample(elapsed)
  }
  const edgeFade = zoomScene.departureDuration
    ? 1 - (elapsed - (zoomScene.edgeFill ? 220 : 0)) / (zoomScene.edgeFill ? 100 : 200)
    : (value - 0.8) / 0.2
  const clampedFade = Math.max(0, Math.min(1, edgeFade))
  edgeOpacity.value = clampedFade * clampedFade * (3 - 2 * clampedFade)
  updateClones(t)
  // Both directions traverse the same geometry and opacity curve. A reversal
  // cannot restart a fade or snap auxiliary UI to a different timeline.
  const fade = Math.min(1, remaining / chromeFadeDuration)
  updateChromeClones(1 - fade ** 3)
  emit('composer', !targetMap && remaining <= 360)
}

function buildZoomScene(
  map: Record<string, Rect>,
  focusId = activeId.value,
  transferHighlight = false
) {
  const viewport = {
    width: stage.value?.clientWidth ?? 900,
    height: stage.value?.clientHeight ?? 650,
  }
  const zoomFrame = createConversationZoomFrame(map, sourceRects, viewport, focusId)
  const mapCamera = { ...camera.value }
  const destinationEdges = new Set(conversationPath(visibleNodes.value, focusId).slice(1))
  const changesBranch =
    [...destinationEdges].some((id) => edgeCoverage.value[id] !== 1) ||
    Object.entries(edgeCoverage.value).some(
      ([id, coverage]) => coverage > 0 && !destinationEdges.has(id)
    )
  const edgeFill = transferHighlight && changesBranch ? branchFillFor(focusId) : undefined
  zoomScene = {
    departureDuration: transferHighlight ? 80 : 0,
    chat: zoomFrame.rects,
    edgeFill,
    map,
    mapCamera,
    chatCamera: conversationCloseupCamera(mapCamera, viewport.width, zoomFrame),
  }
}

function cancelPreviewHydration() {
  clearTimeout(previewTimer)
  clearTimeout(previewResumeTimer)
  previewTimer = undefined
  previewResumeTimer = undefined
}

function pausePreviewHydration() {
  previewPaused = true
  cancelPreviewHydration()
}

function resumePreviewHydration(delay = 160) {
  clearTimeout(previewResumeTimer)
  previewResumeTimer = setTimeout(() => {
    previewResumeTimer = undefined
    previewPaused = false
    queuePreviewHydration()
  }, delay)
}

function queuePreviewHydration() {
  if (previewTimer || previewPaused || disposed || !shown.value || busy.value) return
  previewTimer = setTimeout(
    () => {
      previewTimer = undefined
      if (disposed || !shown.value || busy.value) return
      const hydrated = previewIds.value
      const next = renderedNodes.value.filter((node) => !hydrated.has(node.id)).slice(0, 2)
      if (!next.length) return
      previewIds.value = new Set([...hydrated, ...next.map((node) => node.id)])
      queuePreviewHydration()
    },
    previewIds.value.size ? 50 : 180
  )
}

watch(
  () => renderedNodes.value.map((node) => node.id).join(','),
  () => {
    cachePlainPreviewText()
    queuePreviewHydration()
  }
)

function finishMap() {
  clearClones()
  zoomScene = undefined
  busy.value = false
  preparing = false
  if (pendingNodes) applyNodes(pendingNodes)
  observer?.disconnect()
  let width = stage.value?.clientWidth,
    height = stage.value?.clientHeight
  observer = new ResizeObserver(() => {
    const nextWidth = stage.value?.clientWidth,
      nextHeight = stage.value?.clientHeight
    if (!busy.value && (width !== nextWidth || height !== nextHeight)) {
      width = nextWidth
      height = nextHeight
      stageSize.value = { width: nextWidth ?? 900, height: nextHeight ?? 650 }
      fit()
      positions.value = mapRects()
    }
  })
  if (stage.value) observer.observe(stage.value)
  queuePreviewHydration()
  void nextTick(() => {
    if (!targetMap || busy.value) return
    const target =
      stage.value?.querySelector<HTMLButtonElement>(`[data-map-node="${selected.value}"]`) ??
      stage.value
    target?.focus({ preventScroll: true })
  })
}

function finishChat() {
  leavingPointers.value = []
  ghostLayer.value?.replaceChildren()
  clearClones()
  zoomScene = undefined
  shown.value = false
  previewIds.value = new Set()
  plainPreviewText.value = new Map()
  previewPaused = false
  cancelPreviewHydration()
  busy.value = false
  preparing = false
  if (pendingNodes) applyNodes(pendingNodes)
  observer?.disconnect()
  emit('composer', true)
  emit('visibility', false)
  emit('closed')
}

async function open(element: HTMLElement) {
  if (disposed) return
  cancelPrepare()
  setTarget(true)
  source = element
  if (shown.value) {
    if (zoomScene) zoomMotion.to(1)
    else if (preparing) finishMap()
    return
  }
  scopeId.value = null
  overviewView = undefined
  busy.value = true
  preparing = true
  previewIds.value = new Set()
  plainPreviewText.value = new Map()
  previewPaused = false
  cancelPreviewHydration()
  layoutId.value = activeId.value
  hovered.value = ''
  setSelected(activeId.value, false)
  edgeCoverage.value = Object.fromEntries(
    conversationPath(visibleNodes.value, activeId.value)
      .slice(1)
      .map((id) => [id, 1])
  )
  shown.value = true
  progress.value = 0
  await nextTick()
  if (disposed) return
  stageSize.value = {
    width: stage.value?.clientWidth ?? 900,
    height: stage.value?.clientHeight ?? 650,
  }
  fit()
  clearClones()
  sourceRects = capture(true)
  buildZoomScene(mapRects())
  zoomMotion.set(0)
  emit('visibility', true)
  preparing = false
  zoomMotion.to(targetMap ? 1 : 0)
}

async function close(id = activeId.value, navigate = false, action?: ConversationMapAction) {
  if (!shown.value || disposed) return
  hovered.value = ''
  const focusId = mapOwner(id)
  setSelected(focusId)
  setTarget(false)
  if (zoomScene) {
    zoomMotion.to(0)
    return
  }
  // While initial open() layout is still settling, targetMap=false closes it directly.
  // Otherwise, cancel and replace any in-flight async beforeClose preparation.
  if (preparing && !prepareController) return
  cancelPrepare()
  const controller = new AbortController()
  prepareController = controller
  const seq = ++prepareSeq
  preparing = true
  busy.value = true
  clearPointers()
  cameraMotion.stop()
  // Keep the map's existing layout and camera. Only the destination path
  // changes; the close-up is projected from its current position in this tree.
  if (navigate) {
    if (props.beforeClose) {
      let ok = false
      let rejected = false
      try {
        ok = await props.beforeClose(id, action, controller.signal)
      } catch {
        ok = false
        rejected = true
      }
      if (disposed || seq !== prepareSeq || controller.signal.aborted) return
      if (!ok) {
        prepareController = undefined
        setTarget(true)
        finishMap()
        if (rejected) emit('error', t('chatUi.map.branchLoadFailed'))
        return
      }
    } else {
      emit('prepare', id, action)
    }
  }
  await nextTick()
  await new Promise<void>((resolve) =>
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()))
  )
  if (disposed || seq !== prepareSeq || controller.signal.aborted) return
  prepareController = undefined
  if (targetMap) {
    finishMap()
    return
  }
  clearClones()
  sourceRects = capture(true)
  buildZoomScene(positions.value, focusId, true)
  zoomMotion.set(1)
  preparing = false
  zoomMotion.to(0)
}

function toggle(element: HTMLElement) {
  if (targetMap) void close()
  else void open(element)
}

function branchFillFor(id: string) {
  const lengths: Record<string, number> = {}
  for (const path of stage.value?.querySelectorAll<SVGPathElement>('[data-map-edge-base]') ?? []) {
    const key = path.dataset.mapEdgeBase
    if (key) lengths[key] = path.getTotalLength()
  }
  const depths = Object.fromEntries([...layout.value].map(([id, point]) => [id, point.y]))
  return createBranchFill(
    edgeCoverage.value,
    conversationPath(visibleNodes.value, id),
    lengths,
    depths
  )
}

function setSelected(id: string, animate = true) {
  selected.value = id
  updateLifts(animate)
}
function hoverNode(id: string, event: PointerEvent) {
  if ((busy.value && id) || event.pointerType === 'touch' || hovered.value === id) return
  hovered.value = id
  updateLifts()
}
function updateLifts(animate = true) {
  cancelAnimationFrame(liftFrame)
  const from = { ...nodeLifts.value }
  const target: Record<string, number> = {}
  if (hovered.value) target[hovered.value] = 2
  if (selected.value) target[selected.value] = 4
  if (!animate || matchMedia('(prefers-reduced-motion: reduce)').matches) {
    nodeLifts.value = target
    return
  }
  const ids = new Set([...Object.keys(from), ...Object.keys(target)])
  const start = performance.now()
  const tick = (now: number) => {
    if (disposed) return
    const raw = Math.min(1, (now - start) / 260)
    const t = 1 - (1 - raw) ** 3
    nodeLifts.value = Object.fromEntries(
      [...ids].map((key) => {
        const a = from[key] ?? 0,
          b = target[key] ?? 0
        return [key, a + (b - a) * t]
      })
    )
    if (raw < 1) liftFrame = requestAnimationFrame(tick)
    else nodeLifts.value = target
  }
  liftFrame = requestAnimationFrame(tick)
}
function actOnNode(id: string) {
  if (busy.value) return
  const group = nodeLookup.value.get(id)
  if (group?.work) {
    void close(group.work.finalId, true)
    return
  }
  const action = conversationMapAction(visibleNodes.value, id)
  if (action) void close(action.parentId ?? '', true, action)
}
function select(id: string) {
  if (busy.value) return
  if (selected.value === id) enterNode(id)
  else setSelected(id)
}
function enterNode(id: string) {
  const node = nodeLookup.value.get(id)
  if (node?.work) void enterWork(node)
  else void close(id, true)
}
let scopeGeneration = 0
// The new scope's cards and lines rise into place. Every switch replays it from the
// start, also on cards kept from the scope before; it ends when the cards land.
async function animateScope() {
  const generation = ++scopeGeneration
  scopeChanging.value = true
  await nextTick()
  // Scoped keyframes carry a hash suffix: map-scope-arrive-<id>.
  const arrivals = (stage.value?.getAnimations({ subtree: true }) ?? []).filter((animation) =>
    (animation as CSSAnimation).animationName?.startsWith('map-scope-arrive')
  )
  for (const animation of arrivals) animation.currentTime = 0
  await Promise.all(arrivals.map((animation) => animation.finished.catch(() => undefined)))
  if (generation === scopeGeneration && !disposed) scopeChanging.value = false
}
async function enterWork(node: ConversationMapNode) {
  if (busy.value || !node.work) return
  pausePreviewHydration()
  overviewView = {
    camera: { ...camera.value },
    selected: selected.value,
    layoutId: layoutId.value,
    coverage: { ...edgeCoverage.value },
  }
  scopeId.value = node.id
  hovered.value = ''
  layoutId.value = activeId.value
  setSelected(node.work.finalId, false)
  edgeCoverage.value = Object.fromEntries(
    conversationPath(visibleNodes.value, activeId.value)
      .slice(1)
      .map((id) => [id, 1])
  )
  fit()
  positions.value = mapRects()
  void animateScope().finally(() => resumePreviewHydration())
  await nextTick()
  stage.value?.querySelector<HTMLButtonElement>('[data-map-back]')?.focus({ preventScroll: true })
}
async function leaveWork() {
  if (busy.value || !scopeId.value) return
  pausePreviewHydration()
  scopeId.value = null
  hovered.value = ''
  if (overviewView) {
    cameraMotion.stop()
    camera.value = overviewView.camera
    layoutId.value = overviewView.layoutId
    edgeCoverage.value = overviewView.coverage
    setSelected(overviewView.selected, false)
  } else {
    fit()
  }
  positions.value = mapRects()
  void animateScope().finally(() => resumePreviewHydration())
  await nextTick()
  const target =
    stage.value?.querySelector<HTMLButtonElement>(`[data-map-node="${selected.value}"]`) ??
    stage.value
  target?.focus({ preventScroll: true })
}
// Use one visual position for the card, line anchors, dot-grid mask and morph
// clones, so lifting a translucent node never exposes dots or detaches its line.
function visualRect(id: string): Rect | undefined {
  const r = positions.value[id]
  return r ? { ...r, y: r.y - (nodeLifts.value[id] ?? 0) * progress.value } : undefined
}
const stackShapes = computed(() =>
  Object.fromEntries(
    visibleNodes.value.flatMap((node) => {
      const r = positions.value[node.id]
      return r && node.stack?.length
        ? [
            [
              node.id,
              conversationStackShape(
                r.width,
                r.height,
                conversationStackLayers(node),
                STACK_STEP * progress.value
              ),
            ],
          ]
        : []
    })
  )
)
function recenter() {
  pausePreviewHydration()
  fit(true)
  resumePreviewHydration(450)
}
/** Zoom about the stage centre; `animate` (the buttons) moves there on the camera spring. */
function zoomBy(factor: number, animate = false) {
  if (busy.value) return
  pausePreviewHydration()
  // Repeated presses compound from where the spring is heading, not where it is now.
  const from = (animate && cameraMotion.target) || camera.value
  const old = from.zoom
  const zoom = Math.max(0.6, Math.min(1.7, old * factor))
  const cy = (stage.value?.clientHeight ?? 600) / 2
  const next = { x: (from.x * zoom) / old, y: cy - ((cy - from.y) * zoom) / old, zoom }
  if (animate) {
    cameraMotion.to(next)
    resumePreviewHydration(450)
    return
  }
  cameraMotion.stop()
  camera.value = next
  positions.value = mapRects()
  resumePreviewHydration()
}
const edgePath = (node: ConversationMapNode) =>
  buildEdgePath(node, nodeLookup.value, visualRect, progress.value)
const nodeStyle = (node: ConversationMapNode) =>
  buildNodeStyle(node, visualRect(node.id), activePath.value, progress.value)
const nodeMaskPath = (node: ConversationMapNode) => buildNodeMaskPath(node, visualRect(node.id))
function handleEscape(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    if (scopeId.value) void leaveWork()
    else void close()
  }
}
onBeforeUnmount(() => {
  disposed = true
  cancelPrepare()
  for (const timer of enterTimers) clearTimeout(timer)
  for (const slide of slides.values()) slide.cancel()
  cancelPreviewHydration()
  zoomMotion.stop()
  cameraMotion.stop()
  cancelAnimationFrame(liftFrame)
  observer?.disconnect()
  clearClones()
  emit('visibility', false)
})
defineExpose({ open, close, toggle })
</script>

<template>
  <section
    v-if="shown"
    class="conversation-map"
    :style="{
      '--map-detail-progress': progress,
      '--map-edge-draw': `${EDGE_DRAW_MS}ms`,
      '--map-card-delay': `${CARD_DELAY_MS}ms`,
    }"
    :aria-label="t('chatUi.map.title')"
    @keydown="handleEscape"
  >
    <div
      ref="stage"
      tabindex="-1"
      class="map-stage"
      :class="{ 'is-changing-scope': scopeChanging }"
      :data-map-scope="scopeId ?? 'overview'"
      @pointerdown="startDrag"
      @pointermove="moveDrag"
      @pointerup="endDrag"
      @pointercancel="endDrag"
      @lostpointercapture="endDrag"
      @click.capture="guardGestureClick"
      @wheel="wheel"
    >
      <div class="map-breadcrumb" :style="{ opacity: progress }" @pointerdown.stop>
        <button
          v-if="scope"
          type="button"
          data-map-back
          class="map-back workspace-island"
          :disabled="busy"
          :aria-label="t('chatUi.map.backToOverview')"
          @click="leaveWork"
        >
          <ArrowLeft class="h-3.5 w-3.5" /> {{ t('chatUi.map.overview') }}
        </button>
        <span v-else class="map-overview-label"
          ><Layers class="h-3.5 w-3.5" /> {{ t('chatUi.map.overview') }}</span
        >
        <template v-if="scope"
          ><ChevronRight class="h-3 w-3 shrink-0 text-ink-3" /><span class="map-scope-title">{{
            scopeTitle
          }}</span></template
        >
        <span v-else class="map-overview-count">{{
          t('chatUi.map.workRounds', {
            count: overview.filter((node) => node.message.role === 'assistant').length,
          })
        }}</span>
      </div>
      <svg class="map-grid" aria-hidden="true">
        <defs>
          <!-- Shared by every stack: lower-left edges fade before their rounded
               joins, leaving the upper-right perimeter completely unpainted. -->
          <linearGradient :id="`${gridId}-stack-edge`" x1="0%" y1="100%" x2="100%" y2="0%">
            <stop offset="0%" stop-color="hsl(var(--muted-foreground))" stop-opacity="0.09" />
            <stop offset="28%" stop-color="hsl(var(--muted-foreground))" stop-opacity="0.09" />
            <stop offset="33%" stop-color="hsl(var(--muted-foreground))" stop-opacity="0.075" />
            <stop offset="38%" stop-color="hsl(var(--muted-foreground))" stop-opacity="0.025" />
            <stop offset="42%" stop-color="hsl(var(--muted-foreground))" stop-opacity="0" />
          </linearGradient>
          <pattern
            :id="gridId"
            width="20"
            height="20"
            patternUnits="userSpaceOnUse"
            :patternTransform="`translate(${(stage?.clientWidth ?? 900) / 2 + camera.x}, ${camera.y}) scale(${camera.zoom})`"
          >
            <circle cx="10" cy="10" r="0.8" class="map-grid-dot" />
          </pattern>
          <!-- Mask the grid itself: translucent bubble fills keep their original
               appearance without allowing dots to show through the node body. -->
          <mask :id="gridMaskId" maskUnits="userSpaceOnUse" x="0" y="0" width="100%" height="100%">
            <rect width="100%" height="100%" fill="white" />
            <path
              v-for="node in renderedNodes"
              :key="node.id"
              :d="stackShapes[node.id]?.outline ?? nodeMaskPath(node)"
              :transform="
                stackShapes[node.id]
                  ? `translate(${visualRect(node.id)?.x ?? 0}, ${visualRect(node.id)?.y ?? 0})`
                  : undefined
              "
              fill="black"
            />
          </mask>
        </defs>
        <rect
          width="100%"
          height="100%"
          :fill="`url(#${gridId})`"
          :mask="`url(#${gridMaskId})`"
          :opacity="progress"
        />
      </svg>
      <svg class="map-edges" aria-hidden="true" :style="{ opacity: edgeOpacity }">
        <!-- Preview paths use only purple dashes. Other branches retain their gray
             underlay so withdrawing the accent reveals the original line. -->
        <path
          v-for="node in renderedEdges"
          :key="`base-${node.id}`"
          :data-map-edge-base="node.id"
          :opacity="previewPath.has(node.id) || drawingEdges.has(node.id) ? 0 : 1"
          :d="edgePath(node)"
        />
        <path
          v-for="node in renderedEdges.filter((n) => previewPath.has(n.id))"
          :key="`preview-${node.id}`"
          :data-map-edge-preview="node.id"
          :d="edgePath(node)"
          class="is-preview"
        />
        <path
          v-for="node in renderedEdges"
          :key="`fill-${node.id}`"
          :data-map-edge-fill="node.id"
          :data-coverage="edgeCoverage[node.id] ?? 0"
          :d="edgePath(node)"
          class="is-current"
          pathLength="1"
          :stroke-dasharray="`${edgeCoverage[node.id] ?? 0} 1`"
          :opacity="(edgeCoverage[node.id] ?? 0) > 0 && !drawingEdges.has(node.id) ? 1 : 0"
        />
        <!-- A new node's edge draws from its parent; the lines above take over on
             the same geometry once it lands. -->
        <path
          v-for="node in renderedEdges.filter((n) => drawingEdges.has(n.id))"
          :key="`enter-${node.id}`"
          :data-map-edge-enter="node.id"
          :d="edgePath(node)"
          class="is-entering"
          :class="{
            'is-current': (edgeCoverage[node.id] ?? 0) > 0,
            'is-moving': moving.has(node.id),
          }"
          pathLength="1"
        />
      </svg>
      <div
        v-for="node in renderedNodes"
        :key="node.id"
        class="map-node-group"
        :class="{
          'is-selected': selected === node.id,
          'is-busy': busy,
          'is-entering': entering.has(node.id),
          'is-replacing': replacing.has(node.id),
        }"
        :style="nodeStyle(node)"
        @pointerenter="hoverNode(node.id, $event)"
        @pointerleave="hoverNode('', $event)"
      >
        <button
          type="button"
          :data-map-node="node.id"
          :data-active-path="activePath.has(node.id)"
          class="map-node message-bubble-surface rounded-[14px]"
          :style="{ '--map-stack-offset': `${stackShapes[node.id]?.offset ?? 0}px` }"
          :class="{
            'is-current': activePath.has(node.id),
            'has-stack': !!stackShapes[node.id],
            'is-work': !!node.work,
            'is-selected': selected === node.id,
            'is-user': node.message.role === 'user',
            'message-bubble-surface--user': node.message.role === 'user',
            'message-bubble-surface--assistant': node.message.role !== 'user',
            'rounded-br-[6px]': node.message.role === 'user',
            'rounded-bl-[6px]': node.message.role !== 'user',
          }"
          :disabled="busy"
          :aria-label="node.message.content || nodeDisplaySummary(node)"
          :aria-pressed="selected === node.id"
          aria-keyshortcuts="Enter"
          @keydown.enter.prevent.stop="!$event.repeat && !busy && enterNode(node.id)"
          @click="select(node.id)"
        >
          <svg
            v-if="stackShapes[node.id]"
            class="map-stack-surface message-bubble-surface"
            aria-hidden="true"
            inert
            :data-map-stack="node.id"
            :style="{
              left: `${-stackShapes[node.id]!.offset - 1}px`,
              width: `calc(100% + ${stackShapes[node.id]!.offset + 2}px)`,
              height: `calc(100% + ${stackShapes[node.id]!.offset + 2}px)`,
            }"
            :viewBox="`${-stackShapes[node.id]!.offset} 0 ${(positions[node.id]?.width ?? 0) + stackShapes[node.id]!.offset} ${(positions[node.id]?.height ?? 0) + stackShapes[node.id]!.offset}`"
            preserveAspectRatio="none"
          >
            <path :d="stackShapes[node.id]!.outline" class="stack-fill" />
            <path
              :d="stackShapes[node.id]!.seams"
              class="stack-seams"
              :stroke="`url(#${gridId}-stack-edge)`"
            />
          </svg>
          <template v-if="node.work">
            <div class="map-work-heading">
              <span class="map-work-state" :class="node.work.status">
                <Loader2 v-if="node.work.status === 'running'" class="h-3 w-3 animate-spin" />
                <Check v-else-if="node.work.status === 'done'" class="h-3 w-3" />
                <span v-else class="map-error-dot" />
                {{
                  node.work.status === 'running'
                    ? t('chatUi.map.workRunning')
                    : node.work.status === 'error'
                      ? t('chatUi.map.workError')
                      : t('chatUi.map.workDone')
                }}
              </span>
              <span v-if="node.work.branchCount" class="map-work-branches"
                ><GitBranch class="h-3 w-3" />{{ node.work.branchCount }}</span
              >
            </div>
            <div
              class="map-work-preview map-node-content markdown-content assistant-content"
              aria-hidden="true"
              inert
            >
              <template v-if="previewIds.has(node.id)">
                <MdPreview
                  :editor-id="`${gridId}-work-${editorIdPart(node.id.slice(5))}`"
                  :model-value="
                    node.message.content ||
                    nodeDisplaySummary(node) ||
                    t('chatUi.map.viewWorkProcess')
                  "
                  :sanitize="sanitizeMarkdownHtml"
                  :theme="isDark ? 'dark' : 'light'"
                  :language="markdownLanguage"
                  :show-code-row-number="true"
                  code-theme="github"
                  preview-theme="default"
                  :custom-icon="markdownIcons"
                  :code-foldable="false"
                />
              </template>
              <span v-else class="map-node-text-preview">
                {{ plainPreviewText.get(node.id) ?? nodeDisplaySummary(node) }}
              </span>
            </div>
            <div class="map-work-footer">
              <span
                >{{ t('chatUi.map.messageCount', { count: node.work.messageCount })
                }}<span v-if="node.work.toolCount">
                  {{ ' ' }}{{ t('chatUi.map.toolCount', { count: node.work.toolCount }) }}</span
                ></span
              >
              <ArrowUpRight class="h-3.5 w-3.5 shrink-0" />
            </div>
          </template>
          <div
            v-else
            class="map-node-content markdown-content"
            :class="[
              node.message.role === 'user' ? 'user-content' : 'assistant-content',
              { 'is-writing': node.live?.status === 'running' },
            ]"
            aria-hidden="true"
            inert
          >
            <!-- A running reply is written on the card instead of labelled. -->
            <ConversationMapLiveWriting
              v-if="node.live?.status === 'running'"
              :session-id="node.live.sessionId"
              :live-text="liveText"
              @leave="seePointerOff"
            />
            <template v-else>
              <div v-if="node.live" class="map-work-heading">
                <span class="map-work-state" :class="node.live.status">
                  <Check v-if="node.live.status === 'succeeded'" class="h-3 w-3" />
                  <span v-else class="map-error-dot" />
                  {{ liveStatusLabel[node.live.status] }}
                </span>
              </div>
              <template v-if="previewIds.has(node.id)">
                <MdPreview
                  :editor-id="`${gridId}-message-${editorIdPart(node.id)}`"
                  :model-value="node.message.content || nodeDisplaySummary(node)"
                  :sanitize="sanitizeMarkdownHtml"
                  :theme="isDark ? 'dark' : 'light'"
                  :language="markdownLanguage"
                  :show-code-row-number="true"
                  code-theme="github"
                  preview-theme="default"
                  :custom-icon="markdownIcons"
                  :code-foldable="false"
                />
              </template>
              <span v-else class="map-node-text-preview">
                {{ plainPreviewText.get(node.id) ?? nodeDisplaySummary(node) }}
              </span>
            </template>
          </div>
          <span v-if="isLeaf(node.id) && node.branchName" class="map-branch-name">{{
            node.branchName
          }}</span>
        </button>
        <div
          v-if="node.message.role === 'user' || node.message.role === 'assistant'"
          class="map-node-actions"
          :class="{ 'is-fork': node.message.role === 'user' }"
          :inert="busy"
          @pointerdown.stop
          @dblclick.stop
        >
          <button
            type="button"
            :class="nodeActionClass"
            :data-map-fork="node.message.role === 'user' ? node.id : undefined"
            :data-map-retry="node.message.role === 'assistant' && !node.work ? node.id : undefined"
            :data-map-read="node.work ? node.id : undefined"
            :aria-label="
              node.work
                ? t('chatUi.map.readReply')
                : node.message.role === 'user'
                  ? t('chatUi.map.forkFromEdit')
                  : t('chatUi.map.retry')
            "
            :title="
              node.work
                ? t('chatUi.map.readReply')
                : node.message.role === 'user'
                  ? t('chatUi.map.forkFromEditShort')
                  : t('chatUi.map.retry')
            "
            :disabled="busy || (retryDisabled && node.message.role === 'assistant')"
            @click.stop="actOnNode(node.id)"
          >
            <FileText v-if="node.work" class="h-3 w-3" />
            <RotateCcw v-else-if="node.message.role === 'assistant'" class="h-3 w-3" />
            <svg
              v-else
              class="h-[13px] w-[13px]"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <circle cx="6" cy="4.5" r="2.5" />
              <circle cx="6" cy="19.5" r="2.5" />
              <path d="M6 7v10 M6 7c0 6 6 9 14 9 M16 12l4 4-4 4" />
            </svg>
          </button>
        </div>
      </div>
      <div ref="ghostLayer" class="map-ghosts" aria-hidden="true" inert />
      <div class="map-pointers" aria-hidden="true">
        <ConversationMapPointer
          v-for="pointer in leavingPointers"
          :key="pointer.key"
          class="map-pointer-leave"
          :style="{ left: `${pointer.x}px`, top: `${pointer.y}px` }"
          @animationend="leavingPointers = leavingPointers.filter((p) => p !== pointer)"
        />
      </div>
      <div ref="cloneLayer" class="map-clones" aria-hidden="true" inert />
      <div class="map-controls workspace-popover" :style="{ opacity: progress }">
        <button
          type="button"
          class="map-icon-button"
          :aria-label="t('chatUi.map.zoomOut')"
          :disabled="busy"
          @click="zoomBy(0.85, true)"
        >
          <Minus class="h-4 w-4" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="map-icon-button"
          :aria-label="t('chatUi.map.centerBranch')"
          :disabled="busy"
          @click="recenter"
        >
          <Scan class="h-4 w-4" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="map-icon-button"
          :aria-label="t('chatUi.map.zoomIn')"
          :disabled="busy"
          @click="zoomBy(1.18, true)"
        >
          <Plus class="h-4 w-4" aria-hidden="true" />
        </button>
      </div>
      <ConversationMinimap
        v-if="!busy"
        :nodes="minimapNodes"
        :viewport="minimapViewport"
        :preview="previewPath"
        :coverage="edgeCoverage"
        :disabled="busy"
        @navigate="navigateMinimap"
        @fit="recenter"
      />
      <span class="map-help" :style="{ opacity: progress }">{{
        scope ? t('chatUi.map.hintDetail') : t('chatUi.map.hintOverview')
      }}</span>
    </div>
  </section>
</template>

<style scoped src="./messageBubble/styles/md-editor.css"></style>

<style scoped>
.conversation-map {
  position: absolute;
  inset: 0;
  z-index: 35;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  /* Keep ChatCard's existing material visible throughout the zoom transition. */
  background: transparent;
  border-radius: inherit;
}
.map-stage {
  position: relative;
  flex: 1;
  min-height: 180px;
  overflow: hidden;
  touch-action: none;
  cursor: grab;
}
.map-stage:active {
  cursor: grabbing;
}
.map-grid-dot {
  fill: hsl(var(--muted-foreground) / 0.2);
}
.map-grid,
.map-edges,
.map-clones {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  pointer-events: none;
}
.map-edges path {
  fill: none;
  stroke: hsl(var(--muted-foreground) / 0.22);
  stroke-width: 1.5;
}
.map-edges path.is-current {
  stroke: hsl(var(--primary) / 0.8);
  stroke-width: 2.5;
}
.map-edges path.is-preview {
  stroke: hsl(var(--primary) / 0.5);
  stroke-dasharray: 4 4;
}
.map-node-group {
  position: absolute;
  isolation: isolate;
}
.map-ghosts,
.map-pointers {
  position: absolute;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
}
.map-pointer-leave {
  transform-origin: 0 0;
  animation: map-pointer-leave var(--motion-fade-duration) var(--motion-fade) both;
}
@keyframes map-pointer-leave {
  to {
    opacity: 0;
    transform: scale(0.3);
  }
}
/* A new node: the edge draws from its parent, and as it lands the card pops out
   of the edge's end. */
.map-edges path.is-entering {
  stroke-dasharray: 1 1;
  animation: map-edge-draw var(--map-edge-draw) var(--motion-layout) both;
}
.map-node-group.is-entering {
  transform-origin: 50% 0;
  animation: map-node-arrive var(--motion-pop-duration) var(--motion-pop) var(--map-card-delay) both;
}
/* A moved card's edge draws in step with its slide, landing as it does. */
.map-edges path.is-entering.is-moving {
  animation-duration: var(--motion-layout-duration);
}
/* A reply taking over its placeholder's card: only the content changes. */
.map-node-group.is-replacing .map-node-content {
  animation: map-content-arrive var(--motion-fade-duration) var(--motion-fade) both;
}
@keyframes map-edge-draw {
  from {
    stroke-dashoffset: 1;
  }
  to {
    stroke-dashoffset: 0;
  }
}
@keyframes map-node-arrive {
  from {
    opacity: 0;
    transform: scale(0.6);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
@keyframes map-content-arrive {
  from {
    opacity: 0;
  }
}
@media (prefers-reduced-motion: reduce) {
  .map-edges path.is-entering,
  .map-node-group.is-entering,
  .map-node-group.is-replacing .map-node-content {
    animation: none;
  }
}
/* Keep the lower hover edge reachable while the card lifts. */
.map-node-group::after {
  content: '';
  position: absolute;
  top: 100%;
  left: 0;
  width: 100%;
  height: 4px;
}
.map-node.has-stack {
  background: transparent;
  border-color: transparent;
  box-shadow: none;
}
/* The whole stack rests on its last card; front layers cast no outer shadow. */
.map-node.has-stack::before {
  content: '';
  position: absolute;
  inset: -1px;
  border-radius: inherit;
  transform: translate(calc(-1 * var(--map-stack-offset)), var(--map-stack-offset));
  box-shadow: var(--map-node-shadow);
  transition: inherit;
  pointer-events: none;
  z-index: -2;
}
.map-stack-surface {
  position: absolute;
  /* Match the button's border box, also used by the rear shadow. */
  top: -1px;
  background: none;
  border: 0;
  overflow: visible;
  pointer-events: none;
  z-index: -1;
}
.map-stack-surface .stack-fill {
  /* One denser surface keeps the narrow rear layers visible without extra fills. */
  fill: hsl(from var(--bubble-fill) h s l / min(1, alpha + 0.2));
  stroke: none;
}
.map-stack-surface .stack-seams {
  fill: none;
  stroke-width: 1;
}
.map-node {
  --map-node-shadow: var(--elev-0);
  position: relative;
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  justify-content: flex-start;
  padding: 8px 10px;
  border-radius: 14px;
  border-width: 1px;
  border-style: solid;
  color: var(--ink);
  text-align: left;
  cursor: pointer;
  outline: none;
  box-shadow: var(--map-node-shadow);
  transition: box-shadow var(--motion-fade-duration) var(--motion-fade);
}
.map-node:not(.is-selected):hover:not(:disabled) {
  --map-node-shadow: var(--elev-1);
}
.map-node.is-selected,
.map-node:focus-visible {
  --map-node-shadow: var(--elev-2);
}
.map-node.is-selected:hover:not(:disabled) {
  --map-node-shadow: var(--elev-2), 0 0 18px 2px hsl(var(--primary) / 0.3);
}
@media (prefers-reduced-motion: reduce) {
  .map-node {
    transition: none;
  }
}
.map-node.is-user {
  border-bottom-right-radius: 6px;
}
.map-node:not(.is-user) {
  border-bottom-left-radius: 6px;
}
.map-node-content {
  width: 100%;
  min-height: 0;
  overflow: hidden;
  pointer-events: none;
}
/* A reply being written fills the card; its writer's pointer may hang past it. */
.map-node-content.is-writing {
  flex: 1;
  display: flex;
  flex-direction: column;
  overflow: visible;
}
.map-node-text-preview {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: var(--map-content-lines);
  overflow: hidden;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: calc(14px - 2px * var(--map-detail-progress));
  line-height: 1.6;
}
.map-node-content :deep(.md-editor) {
  width: 100%;
}
.map-node-content :deep(.md-editor-preview) {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: var(--map-content-lines);
  overflow: hidden;
  font-size: calc(14px - 2px * var(--map-detail-progress));
  line-height: 1.6;
}
.map-branch-name {
  position: absolute;
  top: calc(100% + 8px);
  left: 50%;
  transform: translateX(-50%);
  font-size: var(--text-xs);
  white-space: nowrap;
  color: var(--ink-2);
}
.map-branch-name .map-work-state {
  margin-right: 4px;
  vertical-align: middle;
}
.map-node.is-current .map-branch-name {
  color: hsl(var(--primary));
}
.map-clones :deep(.map-bubble-clone) {
  position: absolute;
  left: 0;
  top: 0;
  transform-origin: 0 0;
  pointer-events: none;
}
.map-controls {
  position: absolute;
  left: 16px;
  bottom: 16px;
  display: flex;
  padding: 3px;
  border-radius: 10px;
}
.map-icon-button {
  display: grid;
  place-items: center;
  width: 34px;
  height: 34px;
  border-radius: 8px;
}
.map-icon-button:hover {
  background: hsl(var(--muted));
}
.map-help {
  position: absolute;
  right: 212px;
  bottom: 23px;
  font-size: var(--text-xs);
  color: var(--ink-3);
  pointer-events: none;
}
.map-node-actions {
  position: absolute;
  left: 100%;
  bottom: 0;
  display: flex;
  flex-direction: column;
  padding-left: 0;
  opacity: 0;
  pointer-events: none;
  transition: opacity 140ms ease;
}
.map-node-actions.is-fork {
  top: 0;
  bottom: auto;
}
.map-node-group:hover .map-node-actions {
  opacity: 1;
  pointer-events: auto;
}
.map-node-group.is-busy .map-node-actions {
  opacity: 0;
  pointer-events: none;
}
@media (prefers-reduced-motion: reduce) {
  .map-node-actions {
    transition: none;
  }
}
button:disabled {
  cursor: default;
}
@media (max-width: 600px) {
  .map-help {
    display: none;
  }
}
</style>

<style scoped>
.map-breadcrumb {
  position: absolute;
  z-index: 5;
  top: 62px;
  left: 24px;
  right: 24px;
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12px;
  color: var(--ink-2);
  pointer-events: none;
}
.map-breadcrumb button {
  pointer-events: auto;
}
.map-overview-label,
.map-back {
  display: flex;
  align-items: center;
  gap: 7px;
  white-space: nowrap;
}
.map-back {
  border-radius: 8px;
  padding: 6px 8px;
  margin-left: -8px;
  cursor: pointer;
  transition:
    color 160ms ease,
    background-color 160ms ease;
}
@media (hover: hover) {
  .map-back:not(:disabled):hover {
    color: var(--ink);
    --island-bg: var(--island-hover);
  }
}
.map-overview-count {
  color: var(--ink-3);
  font-size: var(--text-xs);
}
.map-scope-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 440px;
}
.map-node.is-work {
  padding: 12px 15px;
  border-radius: 16px;
  gap: 8px;
  justify-content: space-between;
}
.map-work-heading {
  display: flex;
  width: 100%;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
}
.map-work-state,
.map-work-branches {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--ink-2);
}
.map-work-state.done {
  color: hsl(155 38% 44%);
}
.map-work-state.succeeded {
  color: hsl(155 38% 44%);
}
.map-work-state.running {
  color: hsl(var(--primary));
}
.map-work-state.error,
.map-work-state.failed {
  color: hsl(28 74% 51%);
}
.map-work-state.cancelled,
.map-work-state.interrupted {
  color: var(--ink-2);
}
.map-error-dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: currentColor;
}
.map-work-preview {
  width: 100%;
  flex: 0 0 auto;
  max-height: 54px;
  overflow: hidden;
}
.map-work-preview :deep(.md-editor-preview) {
  -webkit-line-clamp: 3;
  font-size: 12px;
  line-height: 18px;
}
.map-work-preview .map-node-text-preview {
  -webkit-line-clamp: 3;
  font-size: 12px;
  line-height: 18px;
}
/* Keep compact Markdown on whole lines, including wrapped inline code backgrounds. */
.map-work-preview :deep(.md-editor-preview p),
.map-work-preview :deep(.md-editor-preview ul),
.map-work-preview :deep(.md-editor-preview ol) {
  margin-block: 0;
  line-height: 18px;
}
.map-work-preview :deep(.md-editor-preview li) {
  line-height: 18px;
}
.map-work-preview :deep(.md-editor-preview p code),
.map-work-preview :deep(.md-editor-preview li code) {
  line-height: inherit;
  padding-block: 0;
}
.map-work-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 5px;
  width: 100%;
  padding-top: 8px;
  border-top: 1px solid var(--edge);
  font-size: 12px;
  white-space: nowrap;
  color: var(--ink-2);
  flex-shrink: 0;
}
.is-changing-scope .map-node-group,
.is-changing-scope .map-edges {
  animation: map-scope-arrive var(--motion-fade-duration) var(--motion-fade) both;
}
@keyframes map-scope-arrive {
  from {
    opacity: 0;
    translate: 0 8px;
  }
  to {
    opacity: 1;
    translate: 0 0;
  }
}
@media (prefers-reduced-motion: reduce) {
  .is-changing-scope .map-node-group,
  .is-changing-scope .map-edges {
    animation: none;
  }
}
@media (max-width: 600px) {
  .map-breadcrumb {
    left: 16px;
    right: 16px;
  }
  .map-help {
    max-width: 55%;
    text-align: right;
  }
}
</style>
