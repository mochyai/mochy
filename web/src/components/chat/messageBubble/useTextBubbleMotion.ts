import { inject, onUnmounted, watch, type Ref } from 'vue'
import { captureBottomAnchorKey } from './useStickToBottom'
import { followCritically } from '@/shared/motion/spring'
import { MOTION } from '@/shared/motion/tokens'
import { subscribeViewportResize } from '@/shared/composables/useViewportWidth'
import type { FirstTextReveal } from './firstTextReveal'

// The stream spring (src/shared/motion/tokens.ts), integrated per frame here; the
// loader morph before it runs the same spring, so the handover keeps its course.
export const TEXT_LEAD_SPACE = 14
const SETTLE = MOTION.stream.duration + 320
// Boxes the hold line must never cut through; their text is not walked.
const ATOMIC = 'tr, img, svg, math, .katex, .MathJax, .md-editor-code-head, video, iframe'
// The hold clip must not trim anything sideways or above, e.g. a code block's shadow.
const OUTSET = 9999
// Direct owned preview elements inside `.markdown-content` (or unit-test containers),
// excluding any `.md-editor-preview` nested inside raw markdown HTML or tool-call cards.
const OWNED_PREVIEWS = [
  ':scope > .md-editor-preview',
  ':scope > .md-editor > .md-editor-preview',
  ':scope > .md-editor > .md-editor-preview-wrapper > .md-editor-preview',
  ':scope > .smooth-stream-text > .md-editor > .md-editor-preview',
  ':scope > .smooth-stream-text > .md-editor > .md-editor-preview-wrapper > .md-editor-preview',
  ':scope > .smooth-stream-text > .streaming-md-blocks > .md-editor > .md-editor-preview',
  ':scope > .smooth-stream-text > .streaming-md-blocks > .md-editor > .md-editor-preview-wrapper > .md-editor-preview',
].join(', ')

// Keep velocity when the stream advances; repeated DOM/resize notifications
// must not restart an easing curve or make the shell jump to a new width.
const follow = (position: number, velocity: number, target: number, dt: number) =>
  followCritically(MOTION.stream.spring.response, position, velocity, target, dt, 0.1)

/** The rendered units of `block` the hold line may stop below: text nodes and atomic boxes. */
function units(block: Element) {
  const found: Array<Element | Text> = []
  if (block.matches(ATOMIC)) return found
  const walker = document.createTreeWalker(
    block,
    NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT,
    (node) => {
      if (!(node instanceof Element))
        return (node as Text).data.trim() ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_SKIP
      if (!node.matches(ATOMIC)) return NodeFilter.FILTER_SKIP
      found.push(node)
      return NodeFilter.FILTER_REJECT
    }
  )
  while (walker.nextNode()) found.push(walker.currentNode as Text)
  return found
}

/**
 * Measure natural Markdown independently of the continuously moving shell. The shell
 * always leads: content below the last whole line, row or atomic box that fits inside
 * it is held back, and once shown it stays shown.
 */
export function useTextBubbleMotion(options: {
  bubble: Ref<HTMLElement | null>
  content: Ref<HTMLElement | null>
  enabled: Ref<boolean>
  streaming: Ref<boolean>
  /** Where the loader morph left the shell, and how fast it was moving (px/ms). */
  initialShape?: Ref<
    | {
        width: string
        height: string
        paddingRight: string
        vx?: number
        vy?: number
        firstText?: FirstTextReveal
      }
    | undefined
  >
}) {
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  // Each frame's growth is re-pinned in that frame (see useReasoningHeightMotion).
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  let observer: MutationObserver | undefined
  let resizeObserver: ResizeObserver | undefined
  let stopViewportResize: (() => void) | undefined
  let frame: number | undefined
  let restore: (() => void) | undefined
  let measure: (() => void) | undefined
  let firstText: FirstTextReveal | undefined
  let settling = false
  let releaseTimer: ReturnType<typeof setTimeout> | undefined
  let generation = 0
  // The shell's speed at the last painted frame (px/ms).
  const speed = { x: 0, y: 0 }
  const scheduleRelease = () => {
    clearTimeout(releaseTimer)
    releaseTimer = setTimeout(() => {
      settling = false
      clear()
    }, SETTLE)
  }

  const clear = () => {
    generation++
    document.fonts?.removeEventListener('loadingdone', fontsLoaded)
    clearTimeout(releaseTimer)
    stopViewportResize?.()
    stopViewportResize = undefined
    media.removeEventListener('change', start)
    observer?.disconnect()
    resizeObserver?.disconnect()
    if (frame !== undefined) cancelAnimationFrame(frame)
    frame = undefined
    restore?.()
    speed.x = speed.y = 0
    observer = resizeObserver = undefined
    restore = measure = undefined
    firstText?.dispose()
    firstText = undefined
  }

  function start() {
    // A restart while the shell is held (its row changed width) carries on from the
    // painted shell and its speed instead of jumping to the new natural size.
    const held = restore && options.bubble.value ? getComputedStyle(options.bubble.value) : null
    const carried = held && {
      width: held.width,
      height: held.height,
      paddingRight: held.paddingRight,
      vx: speed.x,
      vy: speed.y,
      firstText,
    }
    // Transfer the hold across resize before clearing the old motion owner.
    if (carried) firstText = undefined
    clear()
    const handed = options.initialShape?.value ?? carried ?? undefined
    if (options.initialShape) options.initialShape.value = undefined
    // A completed burst may hand its still-moving shell over after display drains.
    // It still needs one settling motion; resting history never has an initial shape.
    if (options.enabled.value && handed && !options.streaming.value) settling = true
    if (!options.enabled.value || (!options.streaming.value && !settling)) {
      handed?.firstText?.dispose()
      return
    }
    stopViewportResize = subscribeViewportResize(start)
    media.addEventListener('change', start)
    if (settling) scheduleRelease()
    const bubble = options.bubble.value
    const content = options.content.value
    if (!bubble || !content || media.matches) {
      handed?.firstText?.dispose()
      return
    }
    const saved = {
      width: bubble.style.width,
      height: bubble.style.height,
      paddingRight: bubble.style.paddingRight,
      transition: bubble.style.transition,
      overflow: bubble.style.overflow,
    }
    const contentStyle = { width: content.style.width, clipPath: content.style.clipPath }
    let clip: string | undefined
    restore = () => {
      Object.assign(bubble.style, saved)
      Object.assign(content.style, contentStyle)
      clip = undefined
    }
    const initial = handed ?? getComputedStyle(bubble)
    let width = parseFloat(initial.width)
    let height = parseFloat(initial.height)
    let targetWidth = width
    let targetHeight = height
    let contentWidth = ''
    let paddingRight = initial.paddingRight
    // Carries on at the morph's speed: no stop where one motion hands over to the other.
    let vx = handed?.vx ?? 0
    let vy = handed?.vy ?? 0
    let last = performance.now()
    let bottomInset = 0
    let borderBottom = 0
    let paddingTop = 0
    let paddingBottom = 0
    firstText = handed?.firstText
    if (firstText) document.fonts?.addEventListener('loadingdone', fontsLoaded)
    let naturalContentHeight = 0
    // Largest natural size reached while streaming; the shell does not shrink before the end.
    let heldWidth = 0
    let heldHeight = 0

    // Offsets from the bubble's top edge, unscaled. Content above `shown` has been
    // visible; each stop is a unit below it, ascending by bottom.
    type Stop = { top: number; bottom: number }
    let shown = 0
    let stops: Stop[] = []
    let contentTop = 0
    const range = document.createRange()
    const rectsOf = (unit: Element | Text) => {
      if (unit instanceof Element) return [unit.getBoundingClientRect()]
      range.selectNodeContents(unit)
      // jsdom has no layout for ranges.
      return typeof range.getClientRects === 'function' ? [...range.getClientRects()] : []
    }
    // Geometry is read in the painted layout, where the hold applies, once per content
    // change or post-layout resize; never in the animation loop. Markdown blocks are in
    // flow, so the walk runs backwards and ends at the shown content.
    const readStops = () => {
      const box = bubble.getBoundingClientRect()
      const scale = box.width / width || 1
      const offset = (value: number) => (value - box.top) / scale
      contentTop = offset(content.getBoundingClientRect().top)
      // Everything fits once the shell reaches its target height; nothing exists below.
      const end = targetHeight - bottomInset
      shown = Math.min(shown, end)
      const found: Stop[] = [{ top: end, bottom: end }]
      const previews = content.querySelectorAll(OWNED_PREVIEWS)
      outer: for (let i = previews.length - 1; i >= 0; i--) {
        const preview = previews[i]
        if (!preview) continue
        const children = preview.children
        for (let j = children.length - 1; j >= 0; j--) {
          const block = children[j]
          if (!block) continue
          const bottom = offset(block.getBoundingClientRect().bottom)
          if (bottom <= shown) break outer
          // A block edge is a fallback stop only, so it never counts as partly shown.
          found.push({ top: bottom, bottom })
          for (const unit of units(block).reverse()) {
            const rects = rectsOf(unit).filter((rect) => rect.height)
            if (rects.length && rects.every((rect) => offset(rect.bottom) <= shown)) break
            for (const rect of rects) {
              const stop = { top: offset(rect.top), bottom: offset(rect.bottom) }
              if (stop.bottom > shown) found.push(stop)
            }
          }
        }
      }
      stops = found
        .map((stop) => ({ top: Math.min(stop.top, end), bottom: Math.min(stop.bottom, end) }))
        .sort((x, y) => x.bottom - y.bottom)
    }
    const paint = () => {
      Object.assign(bubble.style, {
        transition: 'none',
        width: `${width}px`,
        height: `${height}px`,
        paddingRight,
        overflow: 'clip',
      })
      content.style.width = contentWidth
      // Padding is inside the clip edge, so a unit resting on it is already whole.
      const inside = height - borderBottom + 0.5
      let first = stops[0]
      while (first && first.bottom <= inside) {
        shown = Math.max(shown, first.bottom)
        stops.shift()
        first = stops[0]
      }
      // A unit already partly on screen (a paragraph re-parsed into a table row or a
      // code header) keeps following the shell edge instead of freezing mid-glyph.
      let line = shown
      for (const stop of stops)
        if (stop.top < shown - 0.5) line = Math.max(line, Math.min(inside, stop.bottom))
      let next = stops.length
        ? `inset(${-OUTSET}px ${-OUTSET}px calc(100% - ${line - contentTop}px) ${-OUTSET}px)`
        : contentStyle.clipPath
      if (firstText) {
        const held = firstText.clip({
          width,
          height,
          paddingTop,
          paddingBottom,
          paddingRight: parseFloat(paddingRight),
        })
        if (held === undefined) {
          document.fonts?.removeEventListener('loadingdone', fontsLoaded)
          firstText.dispose()
          firstText = undefined
        } else next = held
      }
      if (next !== clip) content.style.clipPath = clip = next
    }
    const tick = (now: number) => {
      frame = undefined
      const dt = Math.max(0, now - last)
      last = now
      ;[width, vx] = follow(width, vx, targetWidth, dt)
      ;[height, vy] = follow(height, vy, targetHeight, dt)
      speed.x = vx
      speed.y = vy
      const anchor = captureBottomAnchor()
      paint()
      anchor()
      if (Math.abs(width - targetWidth) > 0.1 || Math.abs(height - targetHeight) > 0.5) {
        frame = requestAnimationFrame(tick)
      } else if (!options.streaming.value) {
        restore?.()
      }
    }
    const schedule = () => {
      if (frame !== undefined) return
      last = performance.now()
      frame = requestAnimationFrame(tick)
    }
    measure = () => {
      if (!bubble.isConnected) return
      if (settling) scheduleRelease()
      restore?.()
      bubble.style.transition = 'none'
      if (options.streaming.value) {
        bubble.style.width = `${parseFloat(getComputedStyle(bubble).width) + TEXT_LEAD_SPACE}px`
      }
      const to = getComputedStyle(bubble)
      targetWidth = parseFloat(to.width)
      targetHeight = parseFloat(to.height)
      // Natural size can dip mid-stream (a wrapped table rebalances its columns as later
      // cells arrive); the shell only grows until the stream ends, then settles once.
      if (options.streaming.value) {
        targetWidth = heldWidth = Math.max(heldWidth, targetWidth)
        targetHeight = heldHeight = Math.max(heldHeight, targetHeight)
      } else heldWidth = heldHeight = 0
      paddingRight = to.paddingRight
      borderBottom = parseFloat(to.borderBottomWidth) || 0
      paddingTop = parseFloat(to.paddingTop) || 0
      paddingBottom = parseFloat(to.paddingBottom) || 0
      bottomInset = paddingBottom + borderBottom
      const contentSize = getComputedStyle(content)
      contentWidth = contentSize.width
      naturalContentHeight = parseFloat(contentSize.height)
      firstText?.measure({
        width: targetWidth,
        height: targetHeight,
        paddingTop,
        paddingBottom,
        paddingRight: parseFloat(paddingRight),
      })
      // Lay out at the painted shape first; stale stops would reveal by old geometry.
      stops = []
      paint()
      readStops()
      paint()
      schedule()
    }
    let queued = false
    const version = generation
    const invalidate = () => {
      if (queued) return
      queued = true
      queueMicrotask(() => {
        queued = false
        if (version === generation) measure?.()
      })
    }
    observer = new MutationObserver((records) => {
      // Cursor classes do not change Markdown geometry.
      if (
        records.every(
          (record) =>
            record.type === 'attributes' &&
            (record.target === bubble || (record.target as Element).closest('.stream-cursor'))
        )
      )
        return
      invalidate()
    })
    observer.observe(bubble, {
      childList: true,
      characterData: true,
      subtree: true,
      attributes: true,
      attributeFilter: ['class'],
    })
    const row = bubble.parentElement
    let rowWidth: number | undefined
    let observedWidth: number | undefined
    let observedHeight: number | undefined
    resizeObserver = new ResizeObserver((entries) => {
      const rowSize = entries.find((entry) => entry.target === row)?.contentRect
      if (rowSize) {
        const changed = rowWidth !== undefined && Math.abs(rowSize.width - rowWidth) > 0.5
        rowWidth = rowSize.width
        // A sidebar/split-view change alters the width cap independently of
        // this shell. Restart from the new natural layout, not stale dimensions.
        if (changed) {
          start()
          return
        }
      }
      const size = entries.find((entry) => entry.target === content)?.contentRect
      if (!size || queued) return
      const widthChanged = observedWidth === undefined || Math.abs(size.width - observedWidth) > 0.5
      const heightChanged =
        observedHeight === undefined || Math.abs(size.height - observedHeight) > 0.5
      observedWidth = size.width
      observedHeight = size.height
      // Shell-driven width changes are not new content. Remeasure intrinsic
      // size only for independent height changes (e.g. an image finishing).
      if (!widthChanged && heightChanged && Math.abs(size.height - naturalContentHeight) > 0.5)
        invalidate()
      else if (heightChanged) {
        readStops()
        paint()
        schedule()
      }
    })
    resizeObserver.observe(content)
    if (row) resizeObserver.observe(row)
    measure()
  }

  watch([options.bubble, options.content, options.enabled], start, { flush: 'post' })
  watch(
    options.streaming,
    (streaming) => {
      clearTimeout(releaseTimer)
      settling = !streaming && !!measure
      if (streaming && !measure) start()
      else if (measure) measure()
      else clear()
    },
    { flush: 'post' }
  )
  const fontsLoaded = () => {
    if (firstText) measure?.()
  }
  onUnmounted(() => {
    settling = false
    clear()
  })
}
