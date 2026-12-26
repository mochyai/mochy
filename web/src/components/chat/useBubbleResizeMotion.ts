import { inject, nextTick, onUnmounted, watch, type Ref, type WatchSource } from 'vue'

import { captureBottomAnchorKey } from './messageBubble/useStickToBottom'
import { withoutLeavingDetails } from './useToolBubbleMotion'
import { pinWidths, shellSpring } from './useToolBubbleWidthMotion'
import { layoutSize, type SpringOwner } from '@/shared/motion/sharedSpring'
import { writeLengths } from '@/shared/motion/springAnimate'
import { onViewportResize } from '@/shared/composables/useViewportWidth'

// The shell's insets the spring moves with its width: a bubble losing its last tool
// closes its padding and border too (.tool-bubble-leaving), not in one frame.
const INSETS = [
  'paddingTop',
  'paddingBottom',
  'paddingLeft',
  'paddingRight',
  'borderWidth',
] as const
type Insets = Record<(typeof INSETS)[number], number>
type Shape = { width: number; height: number } & Insets

const shapeOf = (bubble: HTMLElement): Shape => {
  const style = getComputedStyle(bubble)
  return {
    ...layoutSize(bubble),
    paddingTop: parseFloat(style.paddingTop) || 0,
    paddingBottom: parseFloat(style.paddingBottom) || 0,
    paddingLeft: parseFloat(style.paddingLeft) || 0,
    paddingRight: parseFloat(style.paddingRight) || 0,
    borderWidth: parseFloat(style.borderTopWidth) || 0,
  }
}
const insetsOf = (shape: Shape): Insets =>
  Object.fromEntries(INSETS.map((key) => [key, shape[key]])) as Insets

/**
 * Animate the bubble's layout, not text scale/opacity, on the shell's springs: a
 * change while it moves bends the motion, keeping its speed. Auto sizing resumes at
 * rest. While the bubble streams, its height belongs to the streaming follower
 * (useMessageBubbleEffects); this moves width and padding.
 */
export function useBubbleResizeMotion(root: Ref<HTMLElement | null>, sources: WatchSource[]) {
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  let generation = 0
  let moving:
    | {
        bubble: HTMLElement
        // The shell's own inline styles before this motion wrote any.
        previous: Partial<CSSStyleDeclaration>
        unpinDetails: () => void
        resting: number
      }
    | undefined
  const stop = () => {
    const current = moving
    moving = undefined
    if (!current) return
    shellSpring(current.bubble, 'width').release(self)
    shellSpring(current.bubble, 'height').release(self)
    current.unpinDetails()
    Object.assign(current.bubble.style, current.previous)
  }
  const self: SpringOwner = {
    // Both springs reached the destination.
    onRest: () => {
      if (moving && --moving.resting <= 0) stop()
    },
    // A disclosure holds the shell where it is from here on; what is inline was
    // only this motion's frame.
    onLost: stop,
  }
  const media =
    typeof window !== 'undefined' ? window.matchMedia('(prefers-reduced-motion: reduce)') : null
  const cancelForLayoutChange = () => {
    generation++
    stop()
  }
  onViewportResize(cancelForLayoutChange)
  media?.addEventListener('change', cancelForLayoutChange)
  watch(
    sources,
    async () => {
      const bubble = root.value?.closest<HTMLElement>('.ai-bubble')
      if (!bubble) return
      const restoreBottomAnchor = captureBottomAnchor()
      // Before the patch: what is on screen (a running motion's frame included).
      const start = shapeOf(bubble)
      const streaming = bubble.classList.contains('streaming-bubble')
      const version = ++generation
      // A change mid-flight bends the running motion instead of restarting it.
      const carried = moving?.bubble === bubble ? moving : undefined
      if (!carried) stop()
      const previous: Partial<CSSStyleDeclaration> = carried?.previous ?? {
        overflow: bubble.style.overflow,
        width: bubble.style.width,
        paddingTop: bubble.style.paddingTop,
        paddingBottom: bubble.style.paddingBottom,
        paddingLeft: bubble.style.paddingLeft,
        paddingRight: bubble.style.paddingRight,
        borderWidth: bubble.style.borderWidth,
        // While streaming the follower's height stays as it is.
        ...(streaming ? {} : { height: bubble.style.height }),
      }
      await nextTick()
      if (version !== generation) return
      if (!bubble.isConnected || media?.matches) {
        stop()
        restoreBottomAnchor()
        return
      }
      // The destination: the shell's natural layout for the new content. Details
      // collapsing in this same change are neither the destination nor content to
      // lay out at it.
      carried?.unpinDetails()
      Object.assign(bubble.style, previous)
      const { end, details } = withoutLeavingDetails(bubble, () => ({
        end: shapeOf(bubble),
        // Lay out revealed content at its destination width while the shell opens.
        // Otherwise each intermediate shell width rewraps commands, output and an
        // opening gate (whose panes would then chase the rewrap on their own spring).
        // The header stays fluid so its existing actions move with the shell.
        details: Array.from(
          root.value?.querySelectorAll<HTMLElement>('.tool-details, .gate') ?? []
        ).filter(
          (element) => element.getClientRects().length > 0 && !element.dataset.toolDetailsLeaving
        ),
      }))
      const resizes =
        Math.abs(end.width - start.width) >= 0.5 ||
        INSETS.some((key) => Math.abs(end[key] - start[key]) >= 0.5)
      const grows = !streaming && Math.abs(end.height - start.height) >= 0.5
      if (!resizes && !grows) {
        stop()
        restoreBottomAnchor()
        return
      }
      const unpinDetails = pinWidths(details)
      bubble.style.overflow = 'clip'
      moving = { bubble, previous, unpinDetails, resting: 1 + Number(grows) }
      const { width, height } = start
      const across = { width, ...insetsOf(start) }
      // Take the springs over before writing: a previous owner lets go of its inline
      // frame on losing them, which would otherwise wipe the start written here.
      shellSpring(bubble, 'width').claim(self)
      if (grows) shellSpring(bubble, 'height').claim(self)
      // Back on screen where it was; the next frames carry it on to the destination.
      writeLengths(bubble)(grows ? { ...across, height } : across)
      shellSpring(bubble, 'width').to({ width: end.width, ...insetsOf(end) }, self, across)
      if (grows) shellSpring(bubble, 'height').to({ height: end.height }, self, { height })
      else shellSpring(bubble, 'height').release(self)
      restoreBottomAnchor()
    },
    { flush: 'pre' }
  )
  onUnmounted(() => {
    generation++
    stop()
    media?.removeEventListener('change', cancelForLayoutChange)
  })
}
