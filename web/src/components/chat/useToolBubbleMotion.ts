import { inject, nextTick, onUnmounted, provide, ref, type InjectionKey } from 'vue'
import { captureBottomAnchorKey } from './messageBubble/useStickToBottom'
import { holdToolSummaries, paintedToolWidths, shellSpring } from './useToolBubbleWidthMotion'
import { layoutSize, type SpringOwner } from '@/shared/motion/sharedSpring'

export const toolDetailsTargetWidths = new WeakMap<HTMLElement, number>()

/** Measure the shell at rest: details collapsing now are on screen, but gone once it settles. */
export function withoutLeavingDetails<T>(owner: HTMLElement, measure: () => T): T {
  const leaving = [
    ...owner.querySelectorAll<HTMLElement>('[data-tool-details-motion="leave"]'),
  ].map((el) => ({ el, display: el.style.display }))
  for (const { el } of leaving) el.style.display = 'none'
  const result = measure()
  for (const { el, display } of leaving) el.style.display = display
  return result
}

export const toolBubbleMotionKey: InjectionKey<(element: HTMLElement) => () => void> =
  Symbol('toolBubbleMotion')

/**
 * One width owner per bubble; individual disclosures animate their own height in flow.
 * The width rides the shell's shared spring: a width follow running when a disclosure
 * starts hands over its speed, and a disclosure starting mid-flight bends it.
 */
export function useToolBubbleMotion() {
  const active = ref(false)
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  let participants = 0
  let bubble: HTMLElement | null = null
  let originalWidth = ''
  let originalTransition = ''
  let originalOverflow = ''
  let releaseSummaries: (() => void) | undefined
  let contentChanges: MutationObserver | undefined
  let generation = 0
  // The last disclosure ended while the width was still moving: let go at rest.
  let cleanupAtRest = false
  const self: SpringOwner = {
    onRest: () => {
      if (cleanupAtRest) letGo()
    },
  }
  const cleanup = () => {
    cleanupAtRest = false
    releaseSummaries?.()
    releaseSummaries = undefined
    contentChanges?.disconnect()
    contentChanges = undefined
    if (bubble) {
      shellSpring(bubble, 'width').release(self)
      shellSpring(bubble, 'height').release(self)
      bubble.style.width = originalWidth
      bubble.style.transition = originalTransition
      bubble.style.overflow = originalOverflow
    }
    bubble = null
    active.value = false
  }
  const settle = () => {
    const anchor = captureBottomAnchor()
    cleanup()
    anchor()
  }
  // The last disclosure ended and the width is at rest. Content that changed while
  // the shell was held (a new row, a header label) moved its natural width: go
  // there, then let go.
  const letGo = () => {
    if (!bubble) return
    const spring = shellSpring(bubble, 'width')
    releaseSummaries?.()
    releaseSummaries = undefined
    const held = bubble.style.width
    bubble.style.width = originalWidth
    const natural = layoutSize(bubble).width
    bubble.style.width = held
    const from = parseFloat(held)
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    if (spring.owner === self && !reduced && Math.abs(natural - from) >= 0.5) {
      cleanupAtRest = true
      spring.to({ width: natural }, self, { width: from })
    } else settle()
  }
  // Head for the shell's natural width now, from where it is on screen.
  const retarget = (owner: HTMLElement, restoreAnchor = captureBottomAnchor()) => {
    const spring = shellSpring(owner, 'width')
    const current = spring.running
      ? (spring.state().at.width ?? parseFloat(owner.style.width))
      : parseFloat(owner.style.width)
    releaseSummaries?.()
    owner.style.width = originalWidth
    const targetWidth = withoutLeavingDetails(owner, () => {
      // A pane inside a collapsing one has no destination of its own. An opening pane
      // is laid out at the width it was last measured at; measured so, content landing
      // in it (a tool's result) could never widen the shell. Measure it free.
      for (const el of owner.querySelectorAll<HTMLElement>('[data-tool-details-motion="enter"]')) {
        el.style.width = ''
        if (el.getClientRects().length) toolDetailsTargetWidths.set(el, layoutSize(el).width)
      }
      releaseSummaries = holdToolSummaries(owner)
      return layoutSize(owner).width
    })
    // Back where it is on screen; the next frame carries on toward the target.
    owner.style.width = `${current}px`
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    // Reduced motion: at the target at once (the spring writes it and rests).
    spring.to({ width: targetWidth }, self, { width: reduced ? targetWidth : current })
    restoreAnchor()
  }
  provide(toolBubbleMotionKey, (element) => {
    const owner = element.closest<HTMLElement>('.ai-bubble')
    if (!owner) return () => {}
    const restoreAnchor = captureBottomAnchor()
    const spring = shellSpring(owner, 'width')
    // Transition hooks run after Vue patched the header, which may already have
    // resized the shell; start from what was on screen. A running width motion
    // is on screen as its current frame, and keeps its speed when this one bends it.
    const from = spring.running
      ? (spring.state().at.width ?? paintedToolWidths.get(owner) ?? layoutSize(owner).width)
      : (paintedToolWidths.get(owner) ?? layoutSize(owner).width)
    // Other owners let go first, so what is recorded below is the shell's own style.
    spring.claim(self)
    shellSpring(owner, 'height').takeOver(self)
    if (!bubble) {
      bubble = owner
      originalWidth = owner.style.width
      originalTransition = owner.style.transition
      originalOverflow = owner.style.overflow
      // Content changing while the shell is held (a header label going, a row
      // arriving) moves its natural width: bend the motion toward it right away.
      // Vue patches in one microtask; measure once after the whole patch.
      let queued = false
      contentChanges = new MutationObserver(() => {
        if (queued) return
        queued = true
        queueMicrotask(() => {
          queued = false
          if (bubble === owner && shellSpring(owner, 'width').owner === self) retarget(owner)
        })
      })
      contentChanges.observe(owner, { childList: true, characterData: true, subtree: true })
    }
    participants++
    cleanupAtRest = false
    active.value = true
    // The streaming ResizeObserver must not tween a second height over the disclosure.
    owner.style.height = ''
    owner.style.transition = 'none'
    owner.style.overflow = 'clip'
    owner.style.width = `${from}px`
    const version = ++generation
    void nextTick(() => {
      if (version === generation && bubble === owner) retarget(owner, restoreAnchor)
    })
    let released = false
    return () => {
      if (released) return
      released = true
      if (--participants === 0) {
        // Cancellation can immediately start the opposite transition in this tick.
        void nextTick(() => {
          if (participants || !bubble) return
          const spring = shellSpring(bubble, 'width')
          // Still moving: arrive first, then measure again.
          if (spring.running && spring.owner === self) cleanupAtRest = true
          else letGo()
        })
      }
    }
  })
  onUnmounted(() => {
    generation++
    cleanup()
  })
  return { active }
}
