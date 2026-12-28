import { inject, onUnmounted, watch, type Ref } from 'vue'
import { captureBottomAnchorKey } from './messageBubble/useStickToBottom'
import { layoutSize, sharedSpring, type SpringOwner } from '@/shared/motion/sharedSpring'

/** Last width each tool shell was painted at, before the current patch laid out. */
export const paintedToolWidths = new WeakMap<HTMLElement, number>()

/**
 * Last painted width of each tool header's summary column, by header position in its
 * shell: a status change may replace the header element in the same patch.
 */
const paintedSummaryWidths = new WeakMap<HTMLElement, number[]>()
const SUMMARY = '.tool-header > .tool-header-main'
const summaries = (bubble: HTMLElement) => [...bubble.querySelectorAll<HTMLElement>(SUMMARY)]

/**
 * Header actions that appear as a shell grows (a timestamp, the disclosure chevron)
 * would squeeze the summary, which then re-expands as the shell catches up. Keep each
 * summary at least as wide as it was painted, up to its destination; the new actions
 * are revealed by the clipping shell edge. Call with the shell at its destination;
 * the release ends the hold.
 */
export function holdToolSummaries(bubble: HTMLElement) {
  const painted = paintedSummaryWidths.get(bubble) ?? []
  const held = summaries(bubble).flatMap((main, index) => {
    const header = main.parentElement
    const floor = painted[index]
    if (!header || !floor) return []
    // Never past the destination; layout width is unaffected by an entry scale.
    const width = Math.min(floor, parseFloat(getComputedStyle(main).width))
    return [
      { header, hold: `minmax(${width}px, 1fr) auto`, columns: header.style.gridTemplateColumns },
    ]
  })
  // Text that fits at the destination is cut by the moving edge, not ellipsized: an
  // ellipsis only goes once the box fits exactly, which the spring's tail takes a while
  // to reach, so the last letters would stay hidden after the shell looks settled.
  const fitting = [...bubble.querySelectorAll<HTMLElement>('.tool-header .truncate')].filter(
    (text) => text.scrollWidth <= text.clientWidth
  )
  const clipped = fitting.map((text) => ({ text, overflow: text.style.textOverflow }))
  for (const entry of held) {
    entry.header.style.gridTemplateColumns = entry.hold
    // Compare as the browser serializes it: fractional px read back rounded.
    entry.hold = entry.header.style.gridTemplateColumns
  }
  for (const { text } of clipped) text.style.textOverflow = 'clip'
  // Owners hand over in either order: let go only of a hold that is still this one.
  return () => {
    for (const { header, hold, columns } of held)
      if (header.style.gridTemplateColumns === hold) header.style.gridTemplateColumns = columns
    for (const { text, overflow } of clipped)
      if (text.style.textOverflow === 'clip') text.style.textOverflow = overflow
  }
}

/**
 * Lay elements out at their destination width while a shell moves, so wrapped text
 * does not rewrap on every frame. Returns the release, which leaves an element alone
 * once another owner has pinned it differently.
 */
export function pinWidths(elements: HTMLElement[]) {
  const pinned = elements.map((element) => ({
    element,
    width: element.style.width,
    boxSizing: element.style.boxSizing,
    target: `${layoutSize(element).width}px`,
  }))
  for (const pin of pinned) {
    pin.element.style.boxSizing = 'border-box'
    pin.element.style.width = pin.target
    // Compare as the browser serializes it: fractional px read back rounded.
    pin.target = pin.element.style.width
  }
  return () => {
    for (const { element, width, boxSizing, target } of pinned) {
      if (element.style.width !== target) continue
      element.style.width = width
      element.style.boxSizing = boxSizing
    }
  }
}

/**
 * The springs moving a tool shell's lengths, shared by every owner of them (width
 * follow, the disclosure, a resize, the streaming height): a handoff keeps speed,
 * and `running` says whether anyone is moving them.
 */
export const shellSpring = (bubble: HTMLElement, group: 'width' | 'height') =>
  sharedSpring(bubble, group)

/**
 * Tool bubbles size to their header. Streamed args, a status change or an inline
 * timestamp change that width without a layout transition, so the shell would jump
 * in one frame. Follow it from the last painted width instead; a change mid-flight
 * bends the motion toward the new width.
 */
export function useToolBubbleWidthMotion(options: {
  bubble: Ref<HTMLElement | null>
  enabled: Ref<boolean>
  /** Another owner (details disclosure, handoff) is animating this shell. */
  busy: Ref<boolean>
}) {
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  let mutations: MutationObserver | undefined
  let sizes: ResizeObserver | undefined
  let unpin: (() => void) | undefined
  // The shell whose width this follows now (inline, frame by frame).
  let moving: HTMLElement | undefined

  const release = () => {
    unpin?.()
    unpin = undefined
  }
  // At rest auto sizing resumes; the width it rests at is the natural one.
  const settle = () => {
    release()
    if (!moving) return
    shellSpring(moving, 'width').release(self)
    moving.style.width = ''
    moving = undefined
  }
  const self: SpringOwner = {
    onRest: settle,
    // The new owner holds the shell where it is from here on; the inline width was
    // only this motion's frame.
    onLost: () => {
      release()
      if (moving) moving.style.width = ''
      moving = undefined
    },
  }
  const clear = () => {
    if (options.bubble.value) {
      paintedToolWidths.delete(options.bubble.value)
      paintedSummaryWidths.delete(options.bubble.value)
    }
    mutations?.disconnect()
    sizes?.disconnect()
    mutations = sizes = undefined
    settle()
  }

  const start = () => {
    clear()
    const bubble = options.bubble.value
    if (!options.enabled.value || !bubble) return
    // Last painted border-box width, including frames of our own motion.
    const width = () => parseFloat(getComputedStyle(bubble).width)
    paintedToolWidths.set(bubble, width())
    const observer = new ResizeObserver((entries) => {
      const mains = summaries(bubble)
      const widths = paintedSummaryWidths.get(bubble) ?? []
      for (const entry of entries) {
        const size = entry.borderBoxSize?.[0]?.inlineSize
        if (size === undefined) continue
        if (entry.target === bubble) paintedToolWidths.set(bubble, size)
        else if (size && mains.includes(entry.target as HTMLElement))
          widths[mains.indexOf(entry.target as HTMLElement)] = size
        else observer.unobserve(entry.target)
      }
      paintedSummaryWidths.set(bubble, widths)
    })
    sizes = observer
    const observe = () => {
      observer.observe(bubble)
      for (const main of summaries(bubble)) observer.observe(main)
    }
    observe()
    let queued = false
    let pinned: Set<HTMLElement> | undefined
    const insidePinned = (record: MutationRecord) => {
      const node = record.target
      const element = node instanceof Element ? node : node.parentElement
      const details = element?.closest<HTMLElement>('.tool-details')
      return !!details && !!pinned?.has(details)
    }
    const follow = () => {
      queued = false
      measure()
    }
    const measure = () => {
      observe()
      const spring = shellSpring(bubble, 'width')
      const mine = moving === bubble
      // Mid-flight the spring's frame is on screen; at rest, the last size the
      // observer saw before this patch laid out.
      const from =
        mine && spring.running
          ? (spring.state().at.width ?? paintedToolWidths.get(bubble) ?? width())
          : (paintedToolWidths.get(bubble) ?? width())
      release()
      // Another owner takes over from here; a running motion carries on until it does.
      if (options.busy.value || media.matches || !bubble.isConnected) return
      // Another owner holds the width, or is already carrying this change.
      if (!mine && (bubble.style.width || spring.running)) return
      // Laying the shell out at its natural width can briefly shorten the transcript
      // and clamp its scroll: hold the anchor from before that. At rest nothing is
      // written before the read, so the anchor waits until the width really moves.
      const heldAnchor = mine ? captureBottomAnchor() : undefined
      if (mine) bubble.style.width = ''
      const to = width()
      if (!mine && Math.abs(to - from) < 0.5) return
      const restoreAnchor = heldAnchor ?? captureBottomAnchor()
      // Details are laid out at their destination width so command output does not
      // rewrap on every frame; the header stays fluid so its actions ride the edge.
      const details = [...bubble.querySelectorAll<HTMLElement>('.tool-details')].filter(
        (element) => element.getClientRects().length && !element.dataset.toolDetailsLeaving
      )
      const unpinDetails = pinWidths(details)
      pinned = new Set(details)
      const overflow = bubble.style.overflow
      const releaseSummaries = holdToolSummaries(bubble)
      bubble.style.overflow = 'clip'
      unpin = () => {
        pinned = undefined
        bubble.style.overflow = overflow
        releaseSummaries()
        unpinDetails()
      }
      // Back where it is on screen; the next frame carries on toward the new width.
      bubble.style.width = `${from}px`
      moving = bubble
      spring.to({ width: to }, self, { width: from })
      restoreAnchor()
    }
    // Vue patches in one microtask; measure once after the whole patch. While the
    // shell moves, its open details are pinned at the destination width, so text
    // streaming into them cannot change the width: no need to lay out to find out.
    mutations = new MutationObserver((records) => {
      if (queued || records.every(insidePinned)) return
      queued = true
      queueMicrotask(follow)
    })
    mutations.observe(bubble, { childList: true, characterData: true, subtree: true })
  }

  watch([options.bubble, options.enabled], start, { flush: 'post', immediate: true })
  media.addEventListener('change', settle)
  onUnmounted(() => {
    clear()
    media.removeEventListener('change', settle)
  })
}
