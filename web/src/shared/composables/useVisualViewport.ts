import { computed, shallowRef } from 'vue'
import {
  followedElements,
  followLayout,
  holdFollow,
  releaseFollow,
} from '@/shared/motion/followLayout'

let held = false
let applyViewport: (() => void) | undefined

// How far an open keyboard has shrunk the app, as --keyboard-inset, for what lays out
// against the app's height without it: an empty conversation's greeting and watermark hold
// still while the keyboard comes and goes. Each binds it on itself; an inherited variable on
// #app would restyle the whole conversation at every change.
const inset = shallowRef(0)
export const keyboardInsetStyle = computed(() =>
  inset.value ? { '--keyboard-inset': `${inset.value}px` } : undefined
)

// Published visual viewport geometry for top-level <Teleport to="body"> sheets (e.g. mobile
// FileInspectorSheet) that live outside #app and still need accurate virtual-keyboard sizing.
export const viewportHeight = shallowRef<number | null>(null)
export const viewportOffsetTop = shallowRef(0)

/** Freeze the app layout until the returned release is called.
 * iOS anchors native menus (the file source menu) to the tap point and closes the
 * keyboard after they appear; following that resize would leave the menu floating.
 */
export function holdVisualViewport(): () => void {
  held = true
  return () => {
    held = false
    applyViewport?.()
  }
}

/** Keep the app anchored to the visible viewport without scrolling the document.
 * Animate only the app container: an inherited CSS variable updated every frame
 * invalidates styles throughout the conversation and drops frames on phones.
 */
export function initVisualViewportFix(): (() => void) | undefined {
  if (typeof window === 'undefined') return undefined
  const app = document.getElementById('app')
  if (!app) return undefined

  // On desktop, #app is position:fixed with height:100dvh — the browser tracks
  // window height natively via CSS. Wiring JS resize listeners here sets
  // style.height on every window-resize event, which fights the CSS value and
  // produces layout jitter while the user drags the window edge.
  const isTouchDevice = 'ontouchstart' in window || navigator.maxTouchPoints > 0
  if (!isTouchDevice) return undefined

  const style = app.style
  const vv = window.visualViewport
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
  let height = vv?.height ?? window.innerHeight
  let targetHeight = height
  let keyboardOpen = false
  const releaseAll = () => followedElements().forEach(releaseFollow)

  // iOS reports the keyboard viewport after its native animation has started.
  // Relayout once, then move the composer and pinned messages with transforms.
  // Animating the entire app height forces the rich conversation to lay out and
  // repaint every frame, and delayed rAF callbacks skip large parts of the motion.
  function animateChatResize(nextHeight: number) {
    if (!app) return false
    const composer = app.querySelector<HTMLElement>('[data-keyboard-composer]')
    const scroll = app.querySelector<HTMLElement>('[data-keyboard-scroll]')
    const content = app.querySelector<HTMLElement>('[data-keyboard-content]')
    if (
      !composer ||
      !scroll ||
      !content ||
      composer.closest('[inert], .has-map') ||
      composer.getBoundingClientRect().width === 0
    )
      return false
    const backToBottom = app.querySelector<HTMLElement>('[data-keyboard-bottom-button]')
    // A floating dock carries more than the composer (the activity row above it);
    // move it as one piece so nothing in it snaps ahead of the rest.
    const dock = composer.closest<HTMLElement>('[data-keyboard-dock]') ?? composer
    const elements = [dock, content, backToBottom].filter((el): el is HTMLElement => !!el)
    // Measure the layout alone: a surface still moving extends the scroll range with
    // its transform. followLayout paints it back in this same task, so nothing shows.
    const painted = new Map(elements.map((el) => [el, holdFollow(el)]))
    const positions = elements.map((el) => el.getBoundingClientRect().top)
    const scrollTop = scroll.scrollTop
    const pinned = scroll.scrollHeight - scroll.clientHeight - scrollTop < 2
    height = nextHeight
    paint()
    scroll.scrollTop = pinned ? scroll.scrollHeight - scroll.clientHeight : scrollTop
    elements.forEach((element, index) =>
      followLayout(
        element,
        element.getBoundingClientRect().top - (positions[index] ?? 0),
        painted.get(element)
      )
    )
    return true
  }
  let velocity = 0
  let lastFrame = 0
  let rafId: number | null = null
  // Critically damped motion retains velocity when viewport updates arrive in
  // bursts. Restarting a CSS easing curve on each update produces visible steps.
  const response = 30

  function paint() {
    style.height = `${height}px`
    viewportHeight.value = height
  }

  function update(now: number) {
    rafId = null
    const elapsed = Math.max(0, (now - lastFrame) / 1000)
    lastFrame = Math.max(now, lastFrame)
    const offset = height - targetHeight
    const impulse = (velocity + response * offset) * elapsed
    const decay = Math.exp(-response * elapsed)
    height = targetHeight + (offset + impulse) * decay
    velocity = (velocity - response * impulse) * decay
    if (Math.abs(height - targetHeight) < 0.5 && Math.abs(velocity) < 10) {
      height = targetHeight
      velocity = 0
    } else {
      rafId = requestAnimationFrame(update)
    }
    paint()
  }

  paint()

  function onViewportChange() {
    if (held) return
    if (vv && Math.abs(vv.scale - 1) > 0.01) return

    // Compensate viewport panning without issuing competing document scrolls.
    const offsetTop = vv?.offsetTop ?? 0
    style.top = `${offsetTop}px`
    viewportOffsetTop.value = offsetTop
    const nextHeight = vv?.height ?? window.innerHeight
    const nextKeyboardOpen = window.innerHeight - nextHeight > 80
    inset.value = nextKeyboardOpen ? window.innerHeight - nextHeight : 0
    if (nextHeight !== targetHeight) {
      const animate = (nextKeyboardOpen || keyboardOpen) && !reducedMotion.matches
      targetHeight = nextHeight
      if (animate && animateChatResize(nextHeight)) {
        if (rafId !== null) cancelAnimationFrame(rafId)
        rafId = null
        velocity = 0
      } else if (animate) {
        releaseAll()
        if (rafId === null) {
          lastFrame = performance.now()
          rafId = requestAnimationFrame(update)
        }
      } else {
        releaseAll()
        if (rafId !== null) cancelAnimationFrame(rafId)
        rafId = null
        velocity = 0
        height = targetHeight
        paint()
      }
    }
    keyboardOpen = nextKeyboardOpen
  }

  onViewportChange()
  applyViewport = onViewportChange
  vv?.addEventListener('resize', onViewportChange)
  vv?.addEventListener('scroll', onViewportChange)
  window.addEventListener('resize', onViewportChange)

  return () => {
    applyViewport = undefined
    vv?.removeEventListener('resize', onViewportChange)
    vv?.removeEventListener('scroll', onViewportChange)
    window.removeEventListener('resize', onViewportChange)
    releaseAll()
    style.removeProperty('height')
    style.removeProperty('top')
    inset.value = 0
    viewportHeight.value = null
    viewportOffsetTop.value = 0
    if (rafId !== null) cancelAnimationFrame(rafId)
  }
}
