import type { Ref } from 'vue'
import { releaseSpeed, type PanSample } from '@/features/chat/utils/conversationMapCameraMotion'
import type { ConversationMapCamera } from '@/features/chat/utils/conversationMapZoom'

type MapPointer = { x: number; y: number }

export interface MapGesturesOptions {
  stage: Ref<HTMLElement | undefined>
  busy: Ref<boolean>
  camera: Ref<ConversationMapCamera>
  cameraMotion: {
    readonly gliding: boolean
    stop: () => void
    glide: (speed: { x: number; y: number }, since?: number) => void
  }
  syncPositions: () => void
  zoomBy: (factor: number, animate?: boolean) => void
  pausePreviewHydration: () => void
  resumePreviewHydration: (delay?: number) => void
}

/**
 * Pointer pan, two-finger pinch-zoom, coast release, and wheel navigation
 * controller for ConversationMap.
 */
export function useMapGestures(options: MapGesturesOptions) {
  const pointers = new Map<number, MapPointer>()
  let gesture: { center: MapPointer; distance: number; camera: ConversationMapCamera } | undefined
  // Where the camera was during the current pan, for its speed when the finger lifts.
  let panSamples: PanSample[] = []
  let suppressPointerClick = false

  function pointerFrame() {
    const [a, b] = [...pointers.values()]
    if (!a) return undefined
    return {
      center: b ? { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 } : a,
      distance: b ? Math.hypot(b.x - a.x, b.y - a.y) : 0,
    }
  }

  function rebaseGesture() {
    const frame = pointerFrame()
    gesture = frame ? { ...frame, camera: { ...options.camera.value } } : undefined
    panSamples = []
  }

  function clearPointers() {
    pointers.clear()
    gesture = undefined
    panSamples = []
    suppressPointerClick = false
  }

  function startDrag(event: PointerEvent) {
    if (options.busy.value || event.button !== 0) return
    if (!pointers.size) suppressPointerClick = false
    // A press on a coasting map stops it, as on a scroll view, and selects nothing.
    if (options.cameraMotion.gliding) {
      options.cameraMotion.stop()
      suppressPointerClick = true
    }
    const target = event.target as HTMLElement
    const button = target.closest('button')
    // Touch gestures can begin on message cards; toolbar buttons retain their actions.
    if (button && (event.pointerType !== 'touch' || !button.matches('[data-map-node]'))) return
    options.pausePreviewHydration()
    options.cameraMotion.stop()
    pointers.set(event.pointerId, { x: event.clientX, y: event.clientY })
    if (pointers.size > 1) suppressPointerClick = true
    rebaseGesture()
    ;(button ?? options.stage.value)?.setPointerCapture(event.pointerId)
  }

  function moveDrag(event: PointerEvent) {
    if (!gesture || !pointers.has(event.pointerId) || options.busy.value) return
    pointers.set(event.pointerId, { x: event.clientX, y: event.clientY })
    const frame = pointerFrame()
    const bounds = options.stage.value?.getBoundingClientRect()
    if (!frame || !bounds) return
    const dx = frame.center.x - gesture.center.x
    const dy = frame.center.y - gesture.center.y
    if (!suppressPointerClick && Math.hypot(dx, dy) < 4) return
    suppressPointerClick = true
    // Capture on the stable canvas once moving; cards may leave the rendered viewport.
    for (const id of pointers.keys()) options.stage.value?.setPointerCapture(id)
    const initial = gesture.camera
    const zoom = Math.max(
      0.6,
      Math.min(1.7, initial.zoom * (gesture.distance ? frame.distance / gesture.distance : 1))
    )
    const ratio = zoom / initial.zoom
    const anchorX = gesture.center.x - bounds.left - bounds.width / 2
    const anchorY = gesture.center.y - bounds.top
    options.camera.value = {
      x: anchorX + dx - (anchorX - initial.x) * ratio,
      y: anchorY + dy - (anchorY - initial.y) * ratio,
      zoom,
    }
    options.syncPositions()
    const now = performance.now()
    panSamples = panSamples.filter((sample) => sample.time >= now - 100)
    panSamples.push({ time: now, x: options.camera.value.x, y: options.camera.value.y })
  }

  function endDrag(event: PointerEvent) {
    if (event.type === 'lostpointercapture' && event.target !== options.stage.value) return
    if (!pointers.delete(event.pointerId)) return
    // The last finger off a moving pan lets the map coast on at the pan's speed.
    const released =
      !pointers.size && event.type !== 'pointercancel' && suppressPointerClick
        ? releaseSpeed(panSamples, performance.now())
        : undefined
    // Rebase when either finger lifts, keeping the remaining finger's drag continuous.
    rebaseGesture()
    if (released) options.cameraMotion.glide(released, released.since)
    if (!pointers.size) options.resumePreviewHydration(450)
  }

  function guardGestureClick(event: MouseEvent) {
    if (!suppressPointerClick || event.detail === 0) return
    if (!(event.target as Element).closest('[data-map-node]')) return
    event.preventDefault()
    event.stopPropagation()
  }

  function wheel(event: WheelEvent) {
    event.preventDefault()
    if (options.busy.value) return
    options.pausePreviewHydration()
    if (event.ctrlKey || event.metaKey) options.zoomBy(Math.exp(-event.deltaY * 0.008))
    else {
      // The system's own scroll momentum arrives as wheel events: follow them directly.
      options.cameraMotion.stop()
      options.camera.value.x -= event.deltaX
      options.camera.value.y -= event.deltaY
      options.syncPositions()
    }
    options.resumePreviewHydration(220)
  }

  return {
    startDrag,
    moveDrag,
    endDrag,
    guardGestureClick,
    wheel,
    clearPointers,
  }
}
