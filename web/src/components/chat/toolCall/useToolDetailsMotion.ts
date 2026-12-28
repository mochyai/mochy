import { inject, nextTick, onUnmounted } from 'vue'
import { onViewportResize } from '@/shared/composables/useViewportWidth'
import { toolBubbleMotionKey, toolDetailsTargetWidths } from '../useToolBubbleMotion'
import { captureBottomAnchorKey } from '../messageBubble/useStickToBottom'
import {
  springDriver,
  writeLengths,
  type Lengths,
  type SpringDriver,
} from '@/shared/motion/springAnimate'
import { layoutSize } from '@/shared/motion/sharedSpring'
import { layoutSpring } from '@/shared/motion/tokens'

/**
 * When a disclosure reads as open or closed: the layout spring is 98.6% of the way
 * there over LAYOUT_REACH or less. The display sequencer starts the next step on this
 * beat; the spring's tail, longer for a taller pane, runs on under it.
 */
export const TOOL_DETAILS_DURATION = 260
// Only height moves; full-bleed children (negative side margins) must keep their sides.
const clipHeight = { overflowX: 'visible', overflowY: 'clip' }
const ZERO: Lengths = { height: 0, paddingTop: 0, paddingBottom: 0, marginTop: 0, marginBottom: 0 }

/**
 * A disclosure stays in flow and moves its height on the layout spring. Content that
 * changes while it opens, or while it stands open (a result landing in it), bends
 * the motion toward the new height; a reversal carries on from its frame and speed.
 * `flow` says whether the pane is this motion's at all (ToolCallDetailsTransition).
 */
export function useToolDetailsMotion(options: { flow?: () => boolean } = {}) {
  type Motion = {
    driver: SpringDriver
    restore: () => void
    done: () => void
    observer?: ResizeObserver
    mutations?: MutationObserver
    raf?: number
  }
  const beginBubbleMotion = inject(toolBubbleMotionKey, () => () => {})
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  const releaseBubble = new Map<HTMLElement, () => void>()
  const active = new Map<HTMLElement, Motion>()
  // Where the next motion of a pane starts: a frame, or the running spring itself
  // (a reversal or a retarget carries its position and speed on).
  const interrupted = new Map<HTMLElement, Lengths | 'carry'>()
  const drivers = new WeakMap<HTMLElement, SpringDriver>()
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const frame = (el: HTMLElement): Lengths => {
    const style = getComputedStyle(el)
    // A pane v-show already hid keeps its last height inline.
    const height = parseFloat(style.height)
    return {
      height: Number.isFinite(height) ? height : el.getBoundingClientRect().height,
      paddingTop: parseFloat(style.paddingTop) || 0,
      paddingBottom: parseFloat(style.paddingBottom) || 0,
      marginTop: parseFloat(style.marginTop) || 0,
      marginBottom: parseFloat(style.marginBottom) || 0,
    }
  }
  // Leave hooks run after Vue patched the outgoing content, which a tool result may
  // already have made taller; collapse from the height that was on screen.
  const paintedHeights = new WeakMap<Element, number>()
  const heights =
    typeof ResizeObserver === 'function'
      ? new ResizeObserver((entries) => {
          for (const entry of entries) {
            const el = entry.target as HTMLElement
            const size = entry.borderBoxSize?.[0]?.blockSize
            const painted = paintedHeights.get(el)
            if (size) paintedHeights.set(el, size)
            else paintedHeights.delete(el)
            // An open pane's content changed at rest: move to it from the height on
            // screen, held before this frame paints. A pane or fold inside it moving
            // on its own spring already is the motion; this pane follows it in layout.
            if (
              size &&
              painted &&
              Math.abs(size - painted) >= 0.5 &&
              !active.has(el) &&
              options.flow?.() &&
              !media.matches &&
              !el.querySelector('[data-tool-fold], [data-tool-details-motion]')
            ) {
              interrupted.set(el, { ...frame(el), height: painted })
              animate(el, () => {}, true)
            }
          }
        })
      : undefined
  const track = (el: HTMLElement) => heights?.observe(el)
  const prepare = (element: Element) => {
    const el = element as HTMLElement
    track(el)
    if (!releaseBubble.has(el)) releaseBubble.set(el, beginBubbleMotion(el))
  }
  const finish = (el: HTMLElement, carry = false) => {
    const state = active.get(el)
    if (!state) return
    active.delete(el)
    state.observer?.disconnect()
    state.mutations?.disconnect()
    if (state.raf) cancelAnimationFrame(state.raf)
    // A reversal keeps the spring going; the opposite hook bends it right away.
    if (!carry) state.driver.stop()
    state.restore()
    toolDetailsTargetWidths.delete(el)
    state.done()
    releaseBubble.get(el)?.()
    releaseBubble.delete(el)
  }
  const cancel = (element: Element) => {
    const el = element as HTMLElement
    // Vue calls cancellation before the opposite enter/leave hook.
    const state = active.get(el)
    if (state) interrupted.set(el, state.driver.running ? 'carry' : frame(el))
    finish(el, true)
  }
  const driverOf = (el: HTMLElement) => {
    let driver = drivers.get(el)
    if (!driver) {
      driver = springDriver(writeLengths(el), {
        motion: layoutSpring,
        from: ZERO,
        onRest: () => finish(el),
      })
      drivers.set(el, driver)
    }
    return driver
  }
  const animate = (element: Element, done: () => void, opening: boolean) => {
    const el = element as HTMLElement
    const driver = driverOf(el)
    const outgoing = () => {
      const start = frame(el)
      const painted = paintedHeights.get(el)
      if (painted) start.height = painted
      return start
    }
    const from = interrupted.get(el)
    interrupted.delete(el)
    const carried = from === 'carry' && driver.running
    const start = carried
      ? driver.state().at
      : ((from as Lengths | undefined) ?? (opening ? ZERO : outgoing()))
    finish(el, carried)
    prepare(el)
    if (media.matches) {
      driver.stop()
      done()
      releaseBubble.get(el)?.()
      releaseBubble.delete(el)
      return
    }
    const saved = {
      height: el.style.height,
      width: el.style.width,
      minHeight: el.style.minHeight,
      overflowX: el.style.overflowX,
      overflowY: el.style.overflowY,
      boxSizing: el.style.boxSizing,
      paddingTop: el.style.paddingTop,
      paddingBottom: el.style.paddingBottom,
      marginTop: el.style.marginTop,
      marginBottom: el.style.marginBottom,
    }
    const contentWidth = layoutSize(el).width
    const inert = el.inert
    const state: Motion = {
      driver,
      restore: () => {
        Object.assign(el.style, saved)
        el.inert = inert
        delete el.dataset.toolDetailsMotion
      },
      done,
    }
    active.set(el, state)
    // Measure the destination, then put the pane back where it is on screen; the
    // next frame carries on toward it at the speed it has.
    let lastTarget: number | undefined
    const run = () => {
      if (active.get(el) !== state) return
      const restoreAnchor = captureBottomAnchor()
      const at = driver.running ? driver.state().at : start
      Object.assign(el.style, saved)
      const targetWidth = toolDetailsTargetWidths.get(el)
      if (opening && targetWidth !== undefined) el.style.width = `${targetWidth}px`
      const target = opening ? frame(el) : ZERO
      Object.assign(el.style, { minHeight: '0px', ...clipHeight, boxSizing: 'border-box' })
      if (!opening) el.style.width = `${contentWidth}px`
      el.inert = opening ? inert : true
      el.dataset.toolDetailsMotion = opening ? 'enter' : 'leave'
      writeLengths(el)(at)
      driver.to(target, start)
      // Streaming retargets mostly land on the same height. The pane was measured no
      // shorter than it is painted, so the scroll was not clamped and nothing moved:
      // skip re-pinning, which would lay the transcript out once more.
      const height = target.height ?? 0
      const unchanged = lastTarget !== undefined && Math.abs(height - lastTarget) < 0.5
      lastTarget = height
      if (!(unchanged && height >= (at.height ?? 0))) restoreAnchor()
    }
    el.dataset.toolDetailsMotion = opening ? 'enter' : 'leave'
    if (opening) {
      writeLengths(el)(start)
      Object.assign(el.style, { minHeight: '0px', ...clipHeight })
      // The shared shell measures its destination width first, before text wraps.
      void nextTick(run)
      const retarget = () => {
        if (state.raf) return
        state.raf = requestAnimationFrame(() => {
          state.raf = undefined
          run()
        })
      }
      state.observer = new ResizeObserver(retarget)
      for (const child of el.children) state.observer.observe(child)
      state.mutations = new MutationObserver(retarget)
      state.mutations.observe(el, { childList: true, characterData: true, subtree: true })
    } else run()
  }
  const settleAll = () => {
    for (const el of active.keys()) finish(el)
    interrupted.clear()
  }
  media.addEventListener?.('change', settleAll)
  onViewportResize(settleAll)
  onUnmounted(() => {
    heights?.disconnect()
    settleAll()
    for (const release of releaseBubble.values()) release()
    releaseBubble.clear()
    media.removeEventListener?.('change', settleAll)
  })
  return {
    track,
    beforeEnter: prepare,
    beforeLeave: prepare,
    enter: (el: Element, done: () => void) => animate(el, done, true),
    leave: (el: Element, done: () => void) => animate(el, done, false),
    cancel,
  }
}
