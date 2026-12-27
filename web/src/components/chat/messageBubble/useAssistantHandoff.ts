import { inject, nextTick, onUnmounted, ref, watch, type Ref } from 'vue'
import { onViewportResize } from '@/shared/composables/useViewportWidth'
import { createFirstTextReveal, type FirstTextReveal } from './firstTextReveal'
import { captureBottomAnchorKey } from './useStickToBottom'
import { sharedSpring, type SpringOwner } from '@/shared/motion/sharedSpring'
import {
  springDriver,
  writeLengths,
  type Lengths,
  type SpringDriver,
} from '@/shared/motion/springAnimate'

/** From the first rendered text, how long the morph takes text growth before handing over. */
const DURATION = 220
const CORNERS = [
  'borderTopLeftRadius',
  'borderTopRightRadius',
  'borderBottomRightRadius',
  'borderBottomLeftRadius',
] as const
const SHAPE = ['width', 'height', 'paddingTop', 'paddingBottom', 'paddingRight', ...CORNERS]

/** The shell as handed to the streaming text motion: its shape, and how fast it moves. */
export interface ReleasedShape {
  width: string
  height: string
  paddingRight: string
  /** px/ms */
  vx: number
  vy: number
  firstText?: FirstTextReveal
}

/**
 * Layout continuity between the existing loader, reasoning and the first output (text
 * or a tool card). Output arriving mid-morph bends the shell toward the new shape,
 * keeping its speed. Text morphs on the stream spring and hands over to the streaming
 * text motion on the same spring; a tool card morphs on the layout spring to rest, as
 * does a sent turn opening from the draft's dots.
 */
export function useAssistantHandoff(options: {
  bubble: Ref<HTMLElement | null>
  content: Ref<HTMLElement | null>
  waiting: Ref<boolean>
  /** What opens arrives whole (tools, a user turn): no streaming text takes the morph over. */
  whole: Ref<boolean>
  /**
   * A pinned list keeps up in the frame the shell grows, without trailing it. A reply
   * grows below its top-left tail and may trail into the room under the last line; a
   * user turn's tail is its bottom, which trailing would sink before it rises.
   */
  pinGrowth?: Ref<boolean>
  leadSpace?: Ref<number>
}) {
  const active = ref(false)
  const releasedShape = ref<ReleasedShape>()
  const media = window.matchMedia('(prefers-reduced-motion: reduce)')
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})
  let driver: SpringDriver | undefined
  let restore: (() => void) | undefined
  let deadline: number | undefined
  let version = 0
  let firstText: FirstTextReveal | undefined
  // The morph moves the shell's width, so it holds the shell's shared width spring: a
  // disclosure opening mid-morph takes the width over from here instead of measuring
  // the morph's frame as the shell's own width.
  let shell: HTMLElement | undefined
  const self: SpringOwner = { onLost: () => stop() }

  function clearMotion() {
    document.fonts?.removeEventListener('loadingdone', fontsLoaded)
    driver?.stop()
    driver = undefined
    restore?.()
    restore = undefined
  }
  function release(bubble: HTMLElement | null): ReleasedShape | undefined {
    if (!bubble) return undefined
    firstText?.seal()
    const state = driver?.state()
    const now = state?.at ?? shape(bubble)
    return {
      width: `${now.width}px`,
      height: `${now.height}px`,
      paddingRight: `${now.paddingRight}px`,
      vx: state?.speed.width ?? 0,
      vy: state?.speed.height ?? 0,
      firstText,
    }
  }
  function stop(continueLayout = false) {
    const handed = continueLayout ? release(options.bubble.value) : undefined
    releasedShape.value?.firstText?.dispose()
    if (firstText !== handed?.firstText) firstText?.dispose()
    releasedShape.value = handed
    version++
    clearMotion()
    releaseHold?.()
    releaseHold = undefined
    firstShape = undefined
    firstText = undefined
    deadline = undefined
    active.value = false
    if (shell) delete shell.dataset.morphing
    const spring = shell && sharedSpring(shell, 'width')
    shell = undefined
    spring?.release(self)
  }

  let contentObserver: MutationObserver | undefined
  let releaseHold: (() => void) | undefined
  let firstShape: Lengths | undefined
  function shape(bubble: HTMLElement): Lengths {
    const style = getComputedStyle(bubble)
    return Object.fromEntries(
      SHAPE.map((k) => [k, parseFloat(style[k as keyof CSSStyleDeclaration] as string) || 0])
    )
  }
  function morphRenderedContent() {
    const bubble = options.bubble.value
    const content = options.content.value
    // Measure after MdPreview actually commits its parsed DOM, not when its
    // input prop changes; measuring the earlier empty DOM collapses the shell.
    if (!active.value || !bubble || !content?.textContent?.trim()) return
    // Parsing/rendering may lag the display-state change. The morph gets its
    // full duration from the first rendered body, not from transport completion.
    // Text hands the morph over to its streaming motion; a tool shell has none, so its
    // morph runs to rest.
    if (!options.whole.value) deadline ??= performance.now() + DURATION
    if (
      (deadline !== undefined && performance.now() >= deadline) ||
      media?.matches ||
      !bubble.isConnected
    ) {
      stop(!media?.matches && bubble.isConnected)
      return
    }
    // Where the shell is on screen and how fast it moves, before measuring the new shape.
    const from = driver ? undefined : (firstShape ?? shape(bubble))
    firstShape = undefined
    releaseHold?.()
    releaseHold = undefined
    if (!driver) {
      if (!from) return
      const saved = {
        width: bubble.style.width,
        overflow: bubble.style.overflow,
        contentWidth: content.style.width,
        contentClip: content.style.clipPath,
      }
      restore = () => {
        for (const k of SHAPE)
          bubble.style.removeProperty(k.replace(/[A-Z]/g, (c) => '-' + c.toLowerCase()))
        bubble.style.width = saved.width
        bubble.style.overflow = saved.overflow
        content.style.width = saved.contentWidth
        content.style.clipPath = saved.contentClip
      }
      if (!options.whole.value) {
        firstText = createFirstTextReveal(bubble, content)
        document.fonts?.addEventListener('loadingdone', fontsLoaded)
      }
      const write = writeLengths(bubble)
      driver = springDriver(
        (lengths) => {
          const restore = options.pinGrowth?.value ? captureBottomAnchor() : undefined
          write(lengths)
          restore?.(false)
          if (firstText) content.style.clipPath = firstText.clip(lengths) ?? saved.contentClip
        },
        {
          // Text: the streaming motion that follows runs this spring too, so it takes the
          // morph over unbroken. A tool shell has no follower: it opens on the layout spring.
          motion: options.whole.value ? 'layout' : 'stream',
          from,
          onRest: () => stop(true),
        }
      )
    }
    // The destination: the shell's natural shape for what is rendered now.
    const held = driver.state().at
    for (const k of SHAPE)
      bubble.style.removeProperty(k.replace(/[A-Z]/g, (c) => '-' + c.toLowerCase()))
    content.style.width = ''
    const leadSpace = options.leadSpace?.value ?? 0
    if (leadSpace)
      bubble.style.width = `${parseFloat(getComputedStyle(bubble).width) + leadSpace}px`
    const to = shape(bubble)
    // Keep the fractional layout width, including the inline cursor. Rounding
    // offsetWidth down can move the cursor (or the newest letter) to a second
    // line while the shell is still morphing from the loader.
    content.style.width = getComputedStyle(content).width
    firstText?.measure(to)
    bubble.style.overflow = 'clip'
    // Back on screen where it was; the next frame carries on toward the new shape.
    writeLengths(bubble)(held)
    if (firstText) content.style.clipPath = firstText.clip(held) ?? ''
    driver.to(to)
  }
  watch(
    options.content,
    (content) => {
      contentObserver?.disconnect()
      if (!content) return
      contentObserver = new MutationObserver(morphRenderedContent)
      contentObserver.observe(content, { subtree: true, childList: true, characterData: true })
    },
    { flush: 'post' }
  )
  watch(
    options.waiting,
    async (waiting, wasWaiting) => {
      if (waiting || media?.matches) {
        if (active.value) stop()
        return
      }
      if (!wasWaiting) return
      const bubble = options.bubble.value
      if (!bubble?.animate) return
      deadline = undefined
      shell = bubble
      // The morph heads for what renders in the shell now: content opening on its own
      // motion (a picture's place, ChatImages) waits until it is over.
      bubble.dataset.morphing = 'true'
      sharedSpring(bubble, 'width').takeOver(self)
      active.value = true
      firstShape = shape(bubble)
      const width = bubble.style.width
      const overflow = bubble.style.overflow
      // Held at the dots, the shell shows only them: what renders inside it meanwhile
      // (a tool's details, laid out at the dots' width) must not spill out and
      // lengthen the list under the reader.
      bubble.style.width = `${firstShape.width}px`
      bubble.style.height = `${firstShape.height}px`
      bubble.style.overflow = 'clip'
      releaseHold = () => {
        bubble.style.width = width
        bubble.style.height = ''
        bubble.style.overflow = overflow
      }
      const token = ++version
      await nextTick()
      if (token === version) morphRenderedContent()
    },
    { flush: 'pre' }
  )

  function cancelAll() {
    stop()
  }
  // Font swaps can change glyph widths without a DOM or content-box resize.
  const fontsLoaded = () => {
    if (firstText) morphRenderedContent()
  }
  onViewportResize(cancelAll)
  media?.addEventListener('change', cancelAll)
  onUnmounted(() => {
    contentObserver?.disconnect()
    cancelAll()
    media?.removeEventListener('change', cancelAll)
  })
  return { active, releasedShape }
}
