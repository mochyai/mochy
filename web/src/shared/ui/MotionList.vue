<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { springDriver, type SpringDriver } from '@/shared/motion/springAnimate'
import { useFollowHeight } from './useFollowHeight'

/**
 * A keyed list whose rows come, go and move on the chat's springs.
 *  - A row that goes leaves the flow at once and fades where it stands, so the rows
 *    after it move up from the same frame.
 *  - Rows that move (a row gone, one added before them, a reorder, a filter) glide
 *    from where they are on screen to their place on the layout spring. A change
 *    while they glide bends the motion and keeps its speed (typing in a search box).
 *  - A row that comes rises into place; rows arriving together enter one after
 *    another (50ms apart, at most STAGGER_MAX steps), counted within that batch.
 *  - The list's own height follows rows coming and going on the layout spring, so
 *    what follows the list moves with it.
 * Attributes (classes, role, aria) go to the list element, rendered as `tag`.
 */
defineOptions({ inheritAttrs: false })
withDefaults(defineProps<{ tag?: string }>(), { tag: 'div' })

const STAGGER_MS = 50
const STAGGER_MAX = 5

const box = ref<HTMLElement>()
const group = ref<{ $el: HTMLElement }>()
const media = window.matchMedia('(prefers-reduced-motion: reduce)')
const listEl = () => group.value?.$el as HTMLElement | undefined
const rows = () => [...(listEl()?.children ?? [])] as HTMLElement[]

// Rows came or went: the list's next resize is theirs to follow. Read by the resize
// observer of the frame that lays the change out; cleared in the frame after.
let changed = false
const markChanged = () => {
  if (changed) return
  changed = true
  requestAnimationFrame(() => requestAnimationFrame(() => (changed = false)))
}

// --- Moves: each row's top within the list, on screen, on a spring ---
interface Glide {
  driver: SpringDriver
  /** Where the row is laid out now; its `translate` is what is left to travel. */
  layout: number
}
const glides = new WeakMap<HTMLElement, Glide>()
const leaving = new WeakSet<HTMLElement>()
const onScreen = (el: HTMLElement) => {
  const glide = glides.get(el)
  return (glide?.driver.running ? glide.driver.state().at.top : undefined) ?? el.offsetTop
}
let before = new Map<HTMLElement, number>()
const measure = () => {
  before = new Map()
  for (const el of rows()) if (!leaving.has(el)) before.set(el, onScreen(el))
}
const glide = () => {
  const from = before
  before = new Map()
  if (media.matches) return
  for (const el of rows()) {
    const was = from.get(el)
    if (was === undefined || leaving.has(el)) continue
    const top = el.offsetTop
    let g = glides.get(el)
    if (!g) {
      if (Math.abs(was - top) < 0.5) continue
      const created: Glide = {
        layout: top,
        driver: springDriver((v) => (el.style.translate = `0 ${(v.top ?? 0) - created.layout}px`), {
          motion: 'layout',
          from: { top: was },
          onRest: () => (el.style.translate = ''),
        }),
      }
      g = created
      glides.set(el, g)
    } else if (!g.driver.running && Math.abs(was - top) < 0.5) continue
    g.layout = top
    // This frame paints the new layout: hold the row where it was on screen.
    el.style.translate = `0 ${was - top}px`
    g.driver.to({ top }, { top: was })
  }
}

// --- Enter and leave ---
// Rows entering in this update, staggered in the order they stand once it is laid out.
let entering: HTMLElement[] = []
const beforeEnter = (el: Element) => {
  markChanged()
  entering.push(el as HTMLElement)
}
const stagger = () => {
  const batch = entering
  entering = []
  if (media.matches || batch.length < 2) return
  const order = rows()
  batch.sort((a, b) => order.indexOf(a) - order.indexOf(b))
  batch.forEach((el, i) => {
    const step = Math.min(i, STAGGER_MAX)
    if (step) el.style.transitionDelay = `${step * STAGGER_MS}ms`
  })
}
const afterEnter = (el: Element) => {
  ;(el as HTMLElement).style.transitionDelay = ''
}
// Out of the flow where it stands on screen, so the rows after it are laid out
// without it.
const beforeLeave = (element: Element) => {
  markChanged()
  const el = element as HTMLElement
  const top = before.get(el) ?? el.offsetTop
  glides.get(el)?.driver.stop()
  leaving.add(el)
  Object.assign(el.style, {
    position: 'absolute',
    top: `${top}px`,
    left: `${el.offsetLeft}px`,
    width: `${el.offsetWidth}px`,
    margin: '0',
    translate: '',
    pointerEvents: 'none',
  })
}
const clearLeaveStyles = (el: HTMLElement) => {
  Object.assign(el.style, {
    position: '',
    top: '',
    left: '',
    width: '',
    margin: '',
    pointerEvents: '',
  })
}
const afterLeave = (el: Element) => {
  const htmlEl = el as HTMLElement
  leaving.delete(htmlEl)
  clearLeaveStyles(htmlEl)
}
const leaveCancelled = (el: Element) => {
  const htmlEl = el as HTMLElement
  leaving.delete(htmlEl)
  clearLeaveStyles(htmlEl)
}

const settleUpdate = () => {
  stagger()
  glide()
}

// --- The list's height ---
useFollowHeight(box, listEl, () => changed)
onBeforeUnmount(() => {
  for (const el of rows()) glides.get(el)?.driver.stop()
})
</script>

<template>
  <div ref="box">
    <TransitionGroup
      ref="group"
      name="motion-list"
      :tag="tag"
      v-bind="$attrs"
      class="motion-list relative"
      @vue:mounted="stagger"
      @vue:before-update="measure"
      @vue:updated="settleUpdate"
      @before-enter="beforeEnter"
      @after-enter="afterEnter"
      @enter-cancelled="afterEnter"
      @before-leave="beforeLeave"
      @after-leave="afterLeave"
      @leave-cancelled="leaveCancelled"
    >
      <slot />
    </TransitionGroup>
  </div>
</template>

<style>
.motion-list > .motion-list-enter-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-pop-duration) var(--motion-pop);
}
.motion-list > .motion-list-enter-from {
  opacity: 0;
  transform: translateY(8px);
}
.motion-list > .motion-list-leave-active {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.motion-list > .motion-list-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .motion-list > .motion-list-enter-from {
    opacity: 1;
    transform: none;
  }
  .motion-list > :is(.motion-list-enter-active, .motion-list-leave-active) {
    transition: none;
  }
}
</style>
