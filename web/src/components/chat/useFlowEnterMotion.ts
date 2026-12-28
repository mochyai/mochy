import { inject, nextTick, onUnmounted, watch, type Ref } from 'vue'
import { onViewportResize } from '@/shared/composables/useViewportWidth'
import { captureBottomAnchorKey } from './messageBubble/useStickToBottom'
import { springDriver, writeLengths, type SpringDriver } from '@/shared/motion/springAnimate'
import { FLOW_EASING, MOTION, layoutDuration, layoutSpring } from '@/shared/motion/tokens'

/**
 * When a new row reads as open: the layout spring is 85% of the way there over
 * LAYOUT_REACH or less. The display sequencer starts the next step on this beat; the
 * spring's tail, longer for a taller row, runs on under it.
 */
export const ENTER_MS = 220
/** How long a new row counts as entering: outlasts every bubble entrance (--motion-pop). */
export const BUBBLE_ENTRANCE_MS = 600

/**
 * Layout entry for a wrapper whose first child contains all its content. The row
 * opens on the layout spring; content that grows while it opens bends the motion
 * toward the new height, keeping its speed. Rows whose content pops in on its own
 * stay unclipped while they open; `clip` suits content without its own entrance,
 * so it can't paint over what follows, and `fade` brings that content in on the
 * fade token as its space opens. Content marked `data-flow-clip="y"` (a picture or
 * its placeholder, hundreds of pixels tall) is clipped below in any row it opens in, so
 * it never paints past the row's bottom, under the composer; its sides stay unclipped.
 * While it opens, the row is marked `data-flow-entering`: content inside it leaves its
 * opening to the row instead of opening again on its own.
 */
export function useFlowEnterMotion(
  options: {
    leaveInPlace?: boolean
    clip?: boolean
    fade?: boolean
    /** Keep a pinned scroll viewport anchored frame-by-frame while the row opens. */
    pin?: boolean
  } = {}
) {
  const captureBottomAnchor = options.pin
    ? inject(captureBottomAnchorKey, () => () => {})
    : undefined
  // overflowY after overflow: the shorthand resets it.
  const enterOverflow = (el: HTMLElement) =>
    options.clip
      ? { overflow: 'clip' }
      : el.querySelector('[data-flow-clip="y"]')
        ? { overflow: 'visible', overflowY: 'clip' }
        : { overflow: 'visible' }
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const entries = new Map<
    Element,
    {
      restore: () => void
      done?: () => void
      observer?: ResizeObserver
      driver?: SpringDriver
      animation?: Animation
    }
  >()
  const cancel = (element: Element) => {
    const state = entries.get(element)
    if (!state) return
    entries.delete(element)
    state.observer?.disconnect()
    state.driver?.stop()
    state.animation?.cancel()
    const restore = captureBottomAnchor?.()
    state.restore()
    restore?.(false)
    state.done?.()
  }
  const beforeEnter = (element: Element) => {
    const el = element as HTMLElement
    if (media.matches || el.dataset.flowEnter === 'false' || !el.animate) return
    const saved = {
      height: el.style.height,
      minHeight: el.style.minHeight,
      overflow: el.style.overflow,
      overflowY: el.style.overflowY,
      marginTop: el.style.marginTop,
      marginBottom: el.style.marginBottom,
    }
    entries.set(el, {
      restore: () => {
        Object.assign(el.style, saved)
        delete el.dataset.flowEntering
      },
    })
    el.dataset.flowEntering = 'true'
    Object.assign(el.style, {
      height: '0px',
      minHeight: '0px',
      ...enterOverflow(el),
      marginTop: '0px',
      marginBottom: '0px',
    })
  }
  const enter = (element: Element, done: () => void) => {
    const el = element as HTMLElement
    const state = entries.get(el)
    const inner = el.firstElementChild as HTMLElement | null
    if (!state || !inner) {
      cancel(el)
      done()
      return
    }
    state.done = done
    const restoreInit = captureBottomAnchor?.()
    state.restore()
    el.dataset.flowEntering = 'true'
    const natural = getComputedStyle(el)
    const margins = {
      marginTop: parseFloat(natural.marginTop) || 0,
      marginBottom: parseFloat(natural.marginBottom) || 0,
    }
    Object.assign(el.style, {
      height: '0px',
      minHeight: '0px',
      ...enterOverflow(el),
      marginTop: '0px',
      marginBottom: '0px',
    })
    restoreInit?.(false)
    // Past the entrance window the row only finishes its own opening: content growing
    // from then on (it moves on its own motion) is added to the row at once, so the
    // row neither lags behind it nor jumps when it hands back to its own height at rest.
    const deadline = performance.now() + BUBBLE_ENTRANCE_MS
    let grown = 0
    const write = writeLengths(el)
    const writePinned = (values: Parameters<typeof write>[0]) => {
      const restore = captureBottomAnchor?.()
      write(values)
      restore?.(false)
    }
    const driver = springDriver(
      (values) => writePinned({ ...values, height: Math.max(0, (values.height ?? 0) + grown) }),
      {
        motion: layoutSpring,
        from: { height: 0, marginTop: 0, marginBottom: 0 },
        onRest: () => cancel(el),
      }
    )
    state.driver = driver
    let target = -1
    const retarget = () => {
      if (!entries.has(el)) return
      const style = getComputedStyle(inner)
      const height =
        parseFloat(style.height) +
        (parseFloat(style.marginTop) || 0) +
        (parseFloat(style.marginBottom) || 0)
      if (!Number.isFinite(height) || height === target) return
      const previous = target
      target = height
      if (previous >= 0 && performance.now() >= deadline) {
        grown += height - previous
        writePinned({ height: Math.max(0, (driver.state().at.height ?? 0) + grown) })
        return
      }
      driver.to({ height, ...margins })
    }
    retarget()
    if (options.fade && entries.has(el)) {
      state.animation = inner.animate?.([{ opacity: 0 }, { opacity: 1 }], {
        duration: MOTION.fade.duration,
        easing: MOTION.fade.easing,
        fill: 'backwards',
      })
    }
    if (typeof ResizeObserver !== 'undefined' && entries.has(el)) {
      state.observer = new ResizeObserver(retarget)
      state.observer.observe(inner)
    }
  }
  const leave = (element: Element, done: () => void) => {
    const el = element as HTMLElement
    // Read the current frame before cancelling an interrupted entrance.
    const rect = el.getBoundingClientRect()
    const style = getComputedStyle(el)
    const from = {
      height: `${rect.height}px`,
      marginTop: style.marginTop,
      marginBottom: style.marginBottom,
    }
    cancel(el)
    if (media.matches || !el.animate) {
      done()
      return
    }
    const saved = {
      height: el.style.height,
      minHeight: el.style.minHeight,
      overflow: el.style.overflow,
      position: el.style.position,
      opacity: el.style.opacity,
      width: el.style.width,
      boxSizing: el.style.boxSizing,
      marginTop: el.style.marginTop,
      marginBottom: el.style.marginBottom,
    }
    const inert = el.inert
    const state = {
      restore: () => {
        Object.assign(el.style, saved)
        el.inert = inert
        delete el.dataset.flowLeaving
      },
      done,
      animation: undefined as Animation | undefined,
    }
    entries.set(el, state)
    el.inert = true
    el.dataset.flowLeaving = 'true'
    Object.assign(el.style, {
      ...from,
      minHeight: '0px',
      overflow: 'clip',
      width: `${rect.width}px`,
      boxSizing: 'border-box',
    })
    if (options.leaveInPlace) el.style.position = 'absolute'
    const animation = el.animate(
      options.leaveInPlace
        ? [{ opacity: style.opacity }, { opacity: 0 }]
        : [from, { height: '0px', marginTop: '0px', marginBottom: '0px' }],
      {
        duration: options.leaveInPlace ? MOTION.fade.duration : layoutDuration(rect.height),
        easing: FLOW_EASING[options.leaveInPlace ? 'fade' : 'layout'],
        fill: 'forwards',
      }
    )
    state.animation = animation
    animation.finished
      .then(() => {
        if (entries.get(el) === state) cancel(el)
      })
      .catch(() => {})
  }
  const cancelAll = () => {
    for (const el of [...entries.keys()]) cancel(el)
  }
  media.addEventListener?.('change', cancelAll)
  onViewportResize(cancelAll)
  onUnmounted(() => {
    cancelAll()
    media.removeEventListener?.('change', cancelAll)
  })
  return { beforeEnter, enter, leave, cancel }
}

/**
 * When a reasoning fold reads as done: the layout spring is 99% of the way over
 * LAYOUT_REACH or less. The display sequencer plays on at this beat; the fold runs its
 * spring, longer for a taller thought, to rest under it.
 */
export const REASONING_COLLAPSE_MS = 300

/**
 * A block folding shut and open (the reasoning body), its height on the layout spring
 * for the distance (layoutSpring). The block's classes say how it rests: a grid whose one
 * row is 0fr or 1fr. A grid-template-rows transition would move the block's own height
 * and its row's on two different curves (a container's intrinsic height and its flexible
 * track resolve 0.x fr differently), leaving a gap below the content that whatever sits
 * under the block crosses on its own. So the spring moves the block's height, its row held
 * at 1fr meanwhile; at rest the classes take over again. A toggle mid-flight bends the
 * motion from the frame on screen, keeping its speed.
 */
const FOLD_FADE_PX = 120

export function useFoldHeight(
  target: Ref<HTMLElement | null>,
  folded: Ref<boolean>,
  /**
   * Fades with the fold's last FOLD_FADE_PX (all of it, for a block shorter than that):
   * the eye follows the edge, not text being cut.
   */
  fading?: Ref<HTMLElement | null>
) {
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  let driver: SpringDriver | undefined
  let element: HTMLElement | undefined
  // Its open resting height, and over how much of it it fades: open, it is fully shown.
  let open = 0
  let fadeSpan = FOLD_FADE_PX
  const rest = () => {
    if (element) Object.assign(element.style, { height: '', gridTemplateRows: '', transition: '' })
    fading?.value?.style.removeProperty('opacity')
  }
  const write = (el: HTMLElement) => {
    const lengths = writeLengths(el)
    return (values: Parameters<typeof lengths>[0]) => {
      lengths(values)
      const height = values.height
      if (fading?.value && height !== undefined)
        fading.value.style.opacity = String(Math.min(1, Math.max(0, height) / fadeSpan))
    }
  }
  // Taken before the patch that flips it: where the block is on screen now.
  watch(
    folded,
    () => {
      const el = target.value
      if (!el || media.matches) {
        driver?.stop()
        rest()
        return
      }
      const running = driver?.running && element === el ? driver : undefined
      const from = running?.state().at.height ?? parseFloat(getComputedStyle(el).height)
      void nextTick(() => {
        if (target.value !== el || !el.isConnected) return
        // The new state's resting height, with the motion's styles off.
        Object.assign(el.style, { height: '', gridTemplateRows: '', transition: 'none' })
        const to = parseFloat(getComputedStyle(el).height)
        // Turned mid-flight, it keeps the open height it was heading to or from.
        open = running ? Math.max(open, to) : Math.max(from, to)
        fadeSpan = Math.min(FOLD_FADE_PX, open) || FOLD_FADE_PX
        if (!running) {
          if (element !== el) driver?.stop()
          element = el
          driver = springDriver(write(el), {
            motion: layoutSpring,
            from: { height: from },
            onRest: rest,
          })
        }
        Object.assign(el.style, { gridTemplateRows: '1fr', height: `${from}px` })
        driver?.to({ height: to }, running ? undefined : { height: from })
      })
    },
    { flush: 'pre' }
  )
  onUnmounted(() => {
    driver?.stop()
    rest()
  })
}

/**
 * Keep reasoning line growth in layout, without tweening its text or width: the
 * shell's height follows each new line on the stream spring, bending (not
 * restarting) when the next line arrives mid-move.
 */
// Below the caret's line to the shell's edge: its descenders and a little air.
const CARET_ROOM = 4
// The most the shell grows by in one frame when the caret leads it: about the stream
// spring's own fastest step for one line.
const CARET_STEP_PX = 20

export function useReasoningHeightMotion(
  shell: Ref<HTMLElement | null>,
  inner: Ref<HTMLElement | null>
) {
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  let observer: ResizeObserver | undefined
  // The caret's line to keep inside the shell: called as the caret moves.
  let caretMoved = () => {}
  let restore: (() => void) | undefined
  let update: (() => void) | undefined
  watch(
    [shell, inner],
    ([el, content]) => {
      observer?.disconnect()
      caretMoved = () => {}
      restore?.()
      update = undefined
      if (!el || !content || typeof ResizeObserver === 'undefined') return
      const saved = { height: el.style.height, transition: el.style.transition }
      // Set the resting size before the next content mutation, so the first line
      // grows from an explicit height rather than an un-animatable auto value.
      el.style.transition = 'none'
      el.style.height = getComputedStyle(content).height
      // The shell clips the lines laid out inside it: it keeps up with them on the
      // stream spring, as the body's shell does.
      // Re-pinned in the frame it grows: a pinned view left to its resize observer lags a
      // frame in WebKit, and what is below (the waiting dots) wobbles line by line.
      const write = writeLengths(el)
      // How far the caret has opened the shell ahead of its spring (caretMoved).
      let opened = 0
      // Never below the caret's line: lines arriving several at once (a burst, a blank
      // line) grow the text faster than the shell follows, and the caret, sliding there
      // on its own, would type below the shell's edge, cut off.
      const caretFloor = () => {
        const caret = el.querySelector<HTMLElement>('.stream-cursor')
        if (!caret?.offsetHeight) return 0
        return caret.getBoundingClientRect().bottom - el.getBoundingClientRect().top + CARET_ROOM
      }
      const driver = springDriver(
        (values) => {
          const restore = captureBottomAnchor()
          // Never back under where the caret has opened it, until the spring is past it.
          const height = values.height ?? 0
          write({ height: Math.max(height, opened) })
          if (height >= opened) opened = 0
          restore()
        },
        {
          motion: 'stream',
          from: { height: parseFloat(el.style.height) || 0 },
        }
      )
      let catchUp: number | undefined
      restore = () => {
        if (catchUp !== undefined) {
          cancelAnimationFrame(catchUp)
          catchUp = undefined
        }
        driver.stop()
        Object.assign(el.style, saved)
      }
      // Where the shell heads: its text, or the caret's line if the caret got there first.
      let natural = NaN
      let target = NaN
      const aim = () => {
        const next = Math.max(natural, caretFloor())
        if (!Number.isFinite(next) || next === target) return
        target = next
        driver.to({ height: next })
      }
      update = () => {
        if (media.matches) {
          driver.stop()
          el.style.height = ''
          return
        }
        natural = parseFloat(getComputedStyle(content).height)
        aim()
      }
      observer = new ResizeObserver(() => update?.())
      observer.observe(content)
      // The caret moves on its own frames: the shell heads for it as it moves.
      // The caret moves on its own frames: the shell opens to it as it moves, by at
      // most CARET_STEP_PX in a frame on top of where the frame began (the page moves
      // with it), however many times the shell is written in that frame.
      let frameStart: { at: number; height: number } | undefined
      caretMoved = () => {
        if (media.matches) return
        const floor = caretFloor()
        const height = parseFloat(el.style.height)
        if (!(floor > height + 0.5)) return
        const now = performance.now()
        if (!frameStart || now - frameStart.at > 8) frameStart = { at: now, height }
        const next = Math.min(floor, Math.max(height, frameStart.height + CARET_STEP_PX))
        if (next <= height + 0.5) return
        const restoreAnchor = captureBottomAnchor()
        el.style.height = `${next}px`
        opened = next
        restoreAnchor()
        aim()
        // Held back by the cap: the rest on the next frames, the caret moving or not.
        if (next < floor && catchUp === undefined)
          catchUp = requestAnimationFrame(() => {
            catchUp = undefined
            caretMoved()
          })
      }
      update()
    },
    { flush: 'post' }
  )
  const preferenceChanged = () => update?.()
  media.addEventListener?.('change', preferenceChanged)
  onUnmounted(() => {
    observer?.disconnect()
    restore?.()
    media.removeEventListener?.('change', preferenceChanged)
  })
  return () => caretMoved()
}
