import { inject, nextTick, onBeforeUnmount, ref, watch, type Ref } from 'vue'
import { captureBottomAnchorKey } from '../messageBubble/useStickToBottom'
import { springDriver, type Lengths, type SpringDriver } from '@/shared/motion/springAnimate'
import { subscribeViewportResize } from '@/shared/composables/useViewportWidth'
import { layoutSize } from '@/shared/motion/sharedSpring'

/** Where an element's box is laid out in the root, transforms aside. */
interface Place {
  /** From the edge the pictures stand against: the left, or a user's right. */
  x: number
  y: number
}

// Each carried element's way, written once per motion: it is painted at
// `from + span * --unfold` off where the current layout puts it (ChatImages.vue).
const TRAVEL = ['--fold-from-x', '--fold-from-y', '--fold-span-x', '--fold-span-y'] as const

function placeIn(root: HTMLElement, el: HTMLElement, fromEnd: boolean): Place {
  let x = 0
  let y = 0
  for (let node: HTMLElement | null = el; node && node !== root; ) {
    x += node.offsetLeft
    y += node.offsetTop
    node = node.offsetParent as HTMLElement | null
  }
  return { x: fromEnd ? root.offsetWidth - x - el.offsetWidth : x, y }
}

function onScreen(el: HTMLElement) {
  if (document.hidden) return false
  const box = el.getBoundingClientRect()
  return box.width > 0 && box.height > 0 && box.bottom > 0 && box.top < window.innerHeight
}

/**
 * A message's pictures folding into a pile and spreading out again, on the layout
 * spring as it is: not stretched for the distance, as other tall blocks are, because a
 * stretched fold read as slow (motion.md section 4). One DOM serves both states: the class the fold sets lays the pictures out as
 * a list or as a pile, and this carries them from where the old layout painted them to
 * where the new one puts them.
 *  - The root's height is the one length that moves. How open the fold is (`--unfold`,
 *    0 piled to 1 spread) follows from it, and every carried element is painted between
 *    its two placements by that amount, so all of them keep in step with the height.
 *  - Across the patch the root keeps its painted height, so the layout around it (the
 *    chat's bottom pin on a send) sees nothing change until the motion starts.
 *  - The clock starts once the patched frame has painted: a send's frame is a heavy one.
 *  - A toggle mid-flight bends the motion from the frame on screen, at its speed.
 *  - A change it may not play (off screen, reduced motion, not the reader's own nor a
 *    turn the reader watched begin) lands at once; so does a motion whose pictures
 *    resize, or whose window does, mid-flight.
 * At rest nothing of it stays on the elements.
 */
export function useImageFoldMotion(options: {
  root: Ref<HTMLElement | undefined>
  folded: Ref<boolean>
  /** Everything the fold moves inside the root: the pictures and what stands by them. */
  carried: () => HTMLElement[]
  /** Whether a change of the fold now may play. */
  mayPlay: () => boolean
  /** The pictures stand against the right edge. */
  alignEnd: () => boolean
}) {
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const moving = ref(false)
  let driver: SpringDriver | undefined
  let version = 0
  // The root's height on screen while it moves.
  let painted: number | undefined
  // The resting heights of the two layouts.
  const ends = { folded: 0, open: 0 }
  let travelling: HTMLElement[] = []
  let resizes: ResizeObserver | undefined
  let stopViewportResize: (() => void) | undefined

  const openness = (height: number) => {
    const span = ends.open - ends.folded
    if (Math.abs(span) < 0.5) return options.folded.value ? 0 : 1
    return Math.min(1, Math.max(0, (height - ends.folded) / span))
  }
  const write = ({ height = 0 }: Lengths) => {
    const el = options.root.value
    if (!el) return
    painted = height
    el.style.height = `${height}px`
    el.style.setProperty('--unfold', String(openness(height)))
  }

  const rest = () => {
    moving.value = false
    painted = undefined
    resizes?.disconnect()
    resizes = undefined
    stopViewportResize?.()
    stopViewportResize = undefined
    media.removeEventListener?.('change', settle)
    const el = options.root.value
    el?.style.removeProperty('height')
    el?.style.removeProperty('--unfold')
    for (const item of travelling) for (const name of TRAVEL) item.style.removeProperty(name)
    travelling = []
  }
  // Straight to the state's own layout.
  function settle() {
    version++
    driver?.stop()
    rest()
  }

  // A picture loading or failing changes the layout the motion was measured against.
  const settleOnResize = (elements: HTMLElement[]) => {
    stopViewportResize?.()
    stopViewportResize = subscribeViewportResize(settle)
    media.addEventListener?.('change', settle)
    if (typeof ResizeObserver !== 'function') return
    const sizes = new WeakMap<Element, string>()
    resizes = new ResizeObserver((entries) => {
      for (const { target, contentRect } of entries) {
        const size = `${contentRect.width}x${contentRect.height}`
        const was = sizes.get(target)
        sizes.set(target, size)
        if (was !== undefined && was !== size) return settle()
      }
    })
    for (const el of elements) resizes.observe(el)
  }

  // The resting height of the layout now in place, read with the hold lifted.
  const restingHeight = (el: HTMLElement) => {
    const restoreAnchor = captureBottomAnchor()
    const held = el.style.height
    el.style.removeProperty('height')
    const { height } = layoutSize(el)
    el.style.height = held
    restoreAnchor()
    return height
  }

  watch(
    options.folded,
    async (next) => {
      const el = options.root.value
      const play = options.mayPlay() && !!el && !media.matches && onScreen(el)
      if (!el || !play) {
        if (moving.value) settle()
        return
      }
      const fromEnd = options.alignEnd()
      const before = new Map(options.carried().map((item) => [item, placeIn(el, item, fromEnd)]))
      const reversing = moving.value
      const from = painted ?? layoutSize(el).height
      if (!reversing) ends[next ? 'open' : 'folded'] = from
      // Held where it is painted while the new layout is patched in.
      el.style.height = `${from}px`
      moving.value = true
      const run = ++version
      await nextTick()
      if (run !== version) return
      if (!el.isConnected) return settle()
      const after = new Map(options.carried().map((item) => [item, placeIn(el, item, fromEnd)]))
      if (after.size !== before.size) return settle()
      const to = restingHeight(el)
      ends[next ? 'folded' : 'open'] = to
      const sign = fromEnd ? -1 : 1
      for (const [item, now] of after) {
        const old = before.get(item)
        if (!old) return settle()
        const [pile, spread] = next ? [now, old] : [old, now]
        item.style.setProperty('--fold-from-x', `${sign * (pile.x - now.x)}px`)
        item.style.setProperty('--fold-from-y', `${pile.y - now.y}px`)
        item.style.setProperty('--fold-span-x', `${sign * (spread.x - pile.x)}px`)
        item.style.setProperty('--fold-span-y', `${spread.y - pile.y}px`)
      }
      travelling = [...after.keys()]
      // The first frame paints everything where it was.
      write({ height: from })
      if (reversing && driver?.running) {
        driver.to({ height: to })
        return
      }
      driver?.stop()
      const fold = springDriver(write, {
        motion: 'layout',
        from: { height: from },
        onRest: rest,
      })
      driver = fold
      if (!resizes) settleOnResize(travelling)
      requestAnimationFrame(() => {
        if (run === version) fold.to({ height: to })
      })
    },
    { flush: 'pre' }
  )

  onBeforeUnmount(settle)
  return { moving }
}
