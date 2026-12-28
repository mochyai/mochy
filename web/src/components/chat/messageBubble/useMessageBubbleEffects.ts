import {
  computed,
  inject,
  nextTick,
  onMounted,
  onUnmounted,
  ref,
  toRaw,
  watch,
  type ComputedRef,
  type Ref,
} from 'vue'
import type { Message } from '@/features/chat'
import { captureBottomAnchorKey } from './useStickToBottom'
import { shellSpring } from '../useToolBubbleWidthMotion'
import type { SpringOwner } from '@/shared/motion/sharedSpring'
import { MOTION } from '@/shared/motion/tokens'
import { onAccountReset } from '@/shared/lib/accountReset'

// Module-level cache: used to decide whether to play entrance animation for a message.
const renderedMessageIds = new Set<string>()
onAccountReset(() => renderedMessageIds.clear())

// Bodies and reasonings a bubble has shown, by source object: a stream renames its
// message in place. One message is often both, so each has its own record.
const shownBodies = new WeakSet<Message>()
const shownReasonings = new WeakSet<Message>()
const record = (shown: WeakSet<Message>, source: Message) => {
  const raw = toRaw(source)
  if (shown.has(raw)) return true
  shown.add(raw)
  return false
}
/** Records a body as shown; true if a bubble showed it before (a virtualized row mounting again). */
export const recordShownBody = (body: Message) => record(shownBodies, body)
/** The same for a reasoning. */
export const recordShownReasoning = (reasoning: Message) => record(shownReasonings, reasoning)

export interface UseMessageBubbleEffectsOptions {
  message: Ref<Message>
  /** Tool calls shown in this bubble; defaults to the message's own. */
  toolCalls?: Ref<Message['tool_calls']>
  isStreaming: ComputedRef<boolean>
  hasDisplayablePayload: ComputedRef<boolean>
  isNew?: Ref<boolean | undefined>
  layoutTransitioning?: Ref<boolean>
  textLayoutManaged?: boolean
}

export interface UseMessageBubbleEffectsResult {
  markdownContentRef: Ref<HTMLElement | null>
  bubbleRef: Ref<HTMLElement | null>
  shouldPlayEntranceAnimation: Ref<boolean>
  shouldAnimateAI: ComputedRef<boolean>
  shouldAnimateUser: ComputedRef<boolean>
}

export function useMessageBubbleEffects(
  options: UseMessageBubbleEffectsOptions
): UseMessageBubbleEffectsResult {
  const { message, isStreaming, hasDisplayablePayload, isNew } = options
  const hasTools = () =>
    !!(options.toolCalls ? options.toolCalls.value : message.value.tool_calls)?.length
  const captureBottomAnchor = inject(captureBottomAnchorKey, () => () => {})

  const markdownContentRef = ref<HTMLElement | null>(null)
  const bubbleRef = ref<HTMLElement | null>(null)

  // Entrance animation state (only plays the first time a message is rendered)
  const isFirstRender = !renderedMessageIds.has(message.value.id)
  renderedMessageIds.add(message.value.id)
  // If caller explicitly marks this message as not-new, do not play entrance animation.
  const shouldPlayEntranceAnimation = ref(isNew?.value === false ? false : isFirstRender)

  let resizeObserver: ResizeObserver | null = null
  let animationFrameId: number | null = null
  let resizeObserverDelayId: ReturnType<typeof setTimeout> | null = null

  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)')
  const textHeightTransition = 'height 180ms cubic-bezier(.2,.7,.2,1)'

  const prepareTextHeight = () => {
    const bubble = bubbleRef.value
    const content = markdownContentRef.value
    if (!bubble || !content?.textContent?.trim() || hasTools() || managedText()) return
    bubble.style.transition = reducedMotion.matches ? 'none' : textHeightTransition
    if (reducedMotion.matches) bubble.style.height = ''
    else if (!bubble.style.height) bubble.style.height = getComputedStyle(bubble).height
  }

  // The loader morph releases its height when it finishes. Establish the
  // resting text height now, before the first new line has already laid out.
  watch(
    () => options.layoutTransitioning?.value,
    (active, wasActive) => {
      if (!active && wasActive && isStreaming.value) {
        setupResizeObserver()
      }
    },
    { flush: 'post' }
  )
  const onMotionPreferenceChange = () => {
    if (isStreaming.value && !options.layoutTransitioning?.value) prepareTextHeight()
  }
  reducedMotion.addEventListener?.('change', onMotionPreferenceChange)

  // The tool shell's height while it streams; sizes to content again once it ends.
  const stopObserving = () => {
    resizeObserver?.disconnect()
    resizeObserver = null
    if (animationFrameId !== null) cancelAnimationFrame(animationFrameId)
    animationFrameId = null
  }
  let releaseAtRest = false
  const releaseHeight = (bubble: HTMLElement) => {
    const spring = shellSpring(bubble, 'height')
    // Argument streaming can end while a picture is opening. Keep observing until
    // the shell settles, or it releases from an intermediate height in one jump.
    if (spring.running && spring.owner === streamHeight) {
      releaseAtRest = true
      return
    }
    stopObserving()
    if (!spring.owner || spring.owner === streamHeight) {
      spring.release(streamHeight)
      bubble.style.height = ''
    }
    bubble.style.transition = ''
  }
  const streamHeight: SpringOwner = {
    onRest: () => {
      if (!releaseAtRest || !bubbleRef.value || animationFrameId !== null) return
      releaseAtRest = false
      releaseHeight(bubbleRef.value)
    },
    // A disclosure or a resize moves the shell now and leaves it sized to content.
    onLost: () => {
      if (releaseAtRest) stopObserving()
      releaseAtRest = false
    },
  }

  const managedText = () =>
    options.textLayoutManaged && message.value.role === 'assistant' && !hasTools()

  const setupResizeObserver = (): void => {
    if (managedText()) return
    if (!isStreaming.value || !markdownContentRef.value || !bubbleRef.value) return

    resizeObserver?.disconnect()
    if (options.layoutTransitioning?.value) {
      bubbleRef.value.style.height = ''
      bubbleRef.value.style.transition = 'none'
      return
    }

    const bubble = bubbleRef.value
    // This observer owns height. useTextBubbleMotion owns shell width while
    // keeping the text laid out at its natural destination width. A tool shell's
    // height rides its layout spring instead of a transition.
    bubble.style.transition = hasTools() ? '' : 'height 0.15s ease-out'
    prepareTextHeight()
    // Hold the resting height, so the next change grows from what is on screen.
    if (hasTools() && !bubble.style.height) {
      const height = parseFloat(getComputedStyle(bubble).height)
      if (Number.isFinite(height)) bubble.style.height = `${height}px`
    }

    resizeObserver = new ResizeObserver(() => {
      if (
        (!isStreaming.value && !releaseAtRest) ||
        !bubbleRef.value ||
        options.layoutTransitioning?.value ||
        managedText()
      )
        return

      if (!hasTools()) {
        const content = markdownContentRef.value
        const bubble = bubbleRef.value
        if (!content?.textContent?.trim() || !bubble) return
        prepareTextHeight()
        if (reducedMotion.matches) return
        // Measure the natural inner content, leaving the animated shell height
        // in place. Clearing it to auto here paints a full-line jump and can
        // cancel the transition that was already in progress.
        const style = getComputedStyle(bubble)
        const contentHeight = parseFloat(getComputedStyle(content).height)
        const inset = [
          style.paddingTop,
          style.paddingBottom,
          style.borderTopWidth,
          style.borderBottomWidth,
        ].reduce((sum, value) => sum + (parseFloat(value) || 0), 0)
        if (Number.isFinite(contentHeight)) bubble.style.height = `${contentHeight + inset}px`
        return
      }

      if (animationFrameId) {
        cancelAnimationFrame(animationFrameId)
      }

      animationFrameId = requestAnimationFrame(() => {
        animationFrameId = null
        const bubble = bubbleRef.value
        if (!bubble || options.layoutTransitioning?.value) return

        // Temporarily remove the fixed height to measure the real target.
        // The natural size can be shorter for a moment and clamp the
        // conversation's scroll; keep its bottom pin across the measurement.
        const restoreAnchor = captureBottomAnchor()
        const spring = shellSpring(bubble, 'height')
        // On screen: the spring's frame mid-flight, else the held height.
        const current = spring.running
          ? (spring.state().at.height ?? (parseFloat(bubble.style.height) || bubble.offsetHeight))
          : parseFloat(bubble.style.height) || bubble.offsetHeight
        bubble.style.height = ''

        // `height` writes to a border-box element, so measure the real border-box
        // height without the entrance scale. `scrollHeight` excludes border and
        // leaves a 2px jump when the stream ends and the inline height is cleared.
        const targetHeight = bubble.offsetHeight

        // Back where it is; the next frame carries on toward the new height,
        // bending (not restarting) a motion already on its way.
        const from = reducedMotion.matches ? targetHeight : current
        bubble.style.height = `${from}px`
        spring.to({ height: targetHeight }, streamHeight, { height: from })
        restoreAnchor()
      })
    })

    resizeObserver.observe(markdownContentRef.value)
  }

  const switchToStreamingMode = (): void => {
    // Cancel delayed observer start
    if (resizeObserverDelayId) {
      clearTimeout(resizeObserverDelayId)
      resizeObserverDelayId = null
    }

    // Text entrance only transforms the surface; height measurement uses the
    // untransformed layout size, so the first token must not cancel its pop.
    // Keep the existing tool resize behavior.
    if (hasTools()) shouldPlayEntranceAnimation.value = false

    if (!resizeObserver && isStreaming.value) {
      setupResizeObserver()
    }
  }

  watch(
    isStreaming,
    (streaming, wasStreaming) => {
      if (streaming) {
        releaseAtRest = false
        nextTick(setupResizeObserver)
        return
      }

      if (wasStreaming) {
        if (resizeObserverDelayId) {
          clearTimeout(resizeObserverDelayId)
          resizeObserverDelayId = null
        }
        if (bubbleRef.value && !managedText()) releaseHeight(bubbleRef.value)
        else stopObserving()
      }
    },
    { immediate: true }
  )

  // As soon as any displayable payload appears, stop the waiting dot and resize smoothly.
  // Queued output (tools behind reasoning) can show after the transport has ended.
  watch(
    () => hasDisplayablePayload.value,
    (hasPayload, hadPayload) => {
      if (!hasPayload || hadPayload) return

      if (resizeObserverDelayId || shouldPlayEntranceAnimation.value) {
        switchToStreamingMode()
      }
    }
  )

  onMounted(() => {
    nextTick(() => {
      if (!isStreaming.value) return

      // A tool shell's entrance pop scales it; observe its height once the pop is over
      // (its own pop on the shell, at --motion-pop-duration).
      const delay = shouldPlayEntranceAnimation.value ? MOTION.pop.duration : 0
      if (delay > 0) {
        resizeObserverDelayId = setTimeout(() => {
          resizeObserverDelayId = null
          setupResizeObserver()
        }, delay)
      } else {
        setupResizeObserver()
      }
    })
  })

  onUnmounted(() => {
    stopObserving()
    reducedMotion.removeEventListener?.('change', onMotionPreferenceChange)

    if (resizeObserverDelayId) {
      clearTimeout(resizeObserverDelayId)
    }
  })

  const shouldAnimateAI = computed(
    () => shouldPlayEntranceAnimation.value && message.value.role === 'assistant'
  )
  const shouldAnimateUser = computed(
    () => shouldPlayEntranceAnimation.value && message.value.role === 'user'
  )

  return {
    markdownContentRef,
    bubbleRef,
    shouldPlayEntranceAnimation,
    shouldAnimateAI,
    shouldAnimateUser,
  }
}
