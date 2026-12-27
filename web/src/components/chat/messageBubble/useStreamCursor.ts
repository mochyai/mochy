import { computed, nextTick, onScopeDispose, ref, watch, type Ref } from 'vue'
import { MOTION } from '@/shared/motion/tokens'

export const STREAM_STALL_DELAY = 800
// Bound as --cursor-exit-duration on the cursor element, so CSS and the timer share it.
export const CURSOR_EXIT_DURATION = 748

/** Keep transport waiting separate from queued typing and the Markdown renderer. */
export function useStreamCursor(options: {
  receiving: Ref<boolean>
  pending: Ref<boolean>
  displayed: Ref<string>
  motionPending?: Ref<boolean>
  /**
   * The step was cut short by its successor (a tool call right after the text): the
   * reply goes on below, so the cursor fades as the next step comes in instead of
   * playing the "done" exit.
   */
  handedOff?: Ref<boolean>
}) {
  const rendering = ref(false)
  const stalled = ref(false)
  const exiting = ref(false)
  const handingOff = ref(false)
  // Handed off: the cursor has left for good, whatever the step does afterwards.
  const left = ref(false)
  let exitTimer: ReturnType<typeof setTimeout> | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let revision = 0

  watch(
    options.displayed,
    () => {
      revision++
      // Only streamed text holds the cursor; rewriting a settled message must not replay its exit.
      if (options.receiving.value || options.pending.value) rendering.value = true
    },
    { flush: 'sync' }
  )

  // MdPreview calls sanitize for every Markdown render, even when extra syntax
  // produces identical HTML (onHtmlChanged would not fire in that case).
  // Preserve its default identity sanitizer and wait for the resulting DOM commit.
  const trackRenderedHtml = (html: string) => {
    acknowledgeRender()
    return html
  }

  // Resolves the current render revision when an input update produces no tail prop change
  // so MdPreview skips invoking sanitize.
  const acknowledgeRender = () => {
    const renderedRevision = revision
    void Promise.resolve().then(() =>
      nextTick(() => {
        if (revision === renderedRevision) rendering.value = false
      })
    )
  }

  const typing = computed(
    () => options.pending.value || rendering.value || options.motionPending?.value === true
  )
  watch(
    [options.receiving, typing, options.displayed],
    () => {
      clearTimeout(timer)
      stalled.value = false
      if (!options.receiving.value || typing.value || !options.displayed.value) return
      timer = setTimeout(() => {
        stalled.value = true
      }, STREAM_STALL_DELAY)
    },
    { immediate: true, flush: 'sync' }
  )
  const active = computed(() => options.receiving.value || typing.value)
  const reducedMotion = () =>
    typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches
  watch(
    active,
    (value, wasActive) => {
      // Once handed off, the cursor has left: later typing is no longer its business.
      if (left.value) return
      clearTimeout(exitTimer)
      exiting.value = false
      if (value || !wasActive || !options.displayed.value.trim() || reducedMotion()) return
      exiting.value = true
      exitTimer = setTimeout(() => {
        exiting.value = false
      }, CURSOR_EXIT_DURATION)
    },
    { flush: 'sync' }
  )
  // The successor arrives: fade from where the cursor is, alongside the tail's fade-in.
  // It may arrive after the transport closed (the exit has just begun, same tick).
  watch(
    () => options.handedOff?.value === true,
    (on) => {
      if (!on || left.value || !(active.value || exiting.value) || reducedMotion()) return
      clearTimeout(exitTimer)
      exiting.value = false
      left.value = handingOff.value = true
      exitTimer = setTimeout(() => {
        handingOff.value = false
      }, MOTION.fade.duration)
    },
    { flush: 'sync' }
  )
  onScopeDispose(() => {
    clearTimeout(timer)
    clearTimeout(exitTimer)
  })

  return {
    visible: computed(() => handingOff.value || (!left.value && (active.value || exiting.value))),
    exiting,
    /** Fading out because the next step took over (the class runs the fade). */
    handingOff,
    stalled,
    typing,
    trackRenderedHtml,
    acknowledgeRender,
  }
}
