import { computed, onUnmounted, ref, watch, type ComputedRef, type Ref } from 'vue'
import { followCritically } from '@/shared/motion/spring'

/**
 * View-only streaming text smoothing.
 *
 * Every streamed token mutates `message.content` at once, and md-editor-v3's
 * MdPreview re-parses the whole markdown on each change. This composable reads
 * the raw text (never mutates it: persistence, copy and reconnect-dedup depend on
 * it) and produces `displayContent` / `displayReasoning`, which grow on one
 * requestAnimationFrame loop, so reparses never outpace the refresh rate.
 *
 * Speed model: the shown count follows the received count on a critically damped
 * spring. Position and speed are both continuous: a new chunk bends the speed
 * instead of setting it, speeding up by at most MAX_ACCEL, and the typing slows into
 * the end of what has arrived instead of stopping dead. The speed stays within
 * [MIN_SPEED, MAX_SPEED]; a steady stream is trailed by about LAG ms.
 *
 * Hard guarantees:
 * - The first char of a fresh stream shows within one frame.
 * - A frame that releases nothing never writes the display ref (no reparse).
 * - dt is clamped (DT_CAP): one long frame cannot dump a line.
 * - Lag is bounded: once its channel is open, appended text is fully shown
 *   within MAX_LAG_MS of wall-clock time (budgetMs for tool output) however
 *   large the burst or slow the frames.
 * - MAX_CHARS_PER_FRAME bounds one frame's reparse work.
 * - A non-append change (error text, reconnect shrink) snaps instantly.
 * - On stream end the loop keeps running and drains the rest the same way.
 *
 * Per-channel orchestration controls (all optional; absent → behaviour unchanged):
 * - `gate()`   — while false, the channel HOLDS its queue (releases nothing) so a
 *                step can wait for its turn. Whatever is queued the moment it
 *                opens (including mount-time text) appears at once: a step that
 *                appears late joins the stream at its latest state.
 * - `finish()` — while true, the whole queue is released in one frame: the step
 *                was fast-forwarded because a successor already has data.
 * - `budgetMs`  — bounded-duration mode (for tool OUTPUT, which lands as one big
 *                blob, not a token stream): the lag bound tightened to budgetMs.
 * - `rawSettled()` — "no more raw is expected" predicate driving `isComplete`.
 *                Defaults to `!isStreaming`. Tool input passes
 *                `() => toolCall.status !== 'running'`.
 */

export interface StreamChannelControl {
  /** While false the channel holds its queue (releases nothing). */
  gate?: () => boolean
  /** While true the whole queue is released at once (fast-forward). */
  finish?: () => boolean
  /** Bounded-duration mode: show each append within this many ms (default MAX_LAG_MS). */
  budgetMs?: number
  /** How many queued chars after what is shown cannot be seen yet (released with it). */
  hidden?: (shown: string, queued: readonly string[]) => number
  /** "No more raw expected" predicate driving isComplete. Default !isStreaming. */
  rawSettled?: () => boolean
  /**
   * Text already present when a live bubble mounts for the first time lands whole: it
   * is held (like a closed gate) and shows at once when the bubble does, where the
   * presentation brings it in a line at a time. It is never typed as if it streamed.
   */
  animateInitial?: boolean
}

export interface UseStreamingTextOptions {
  /** Raw full answer text (message.content). */
  rawContent: Ref<string>
  /** Raw full reasoning text (message.reasoning_content). */
  rawReasoning: Ref<string | undefined>
  /** True only while message.status === 'streaming'. */
  isStreaming: ComputedRef<boolean> | Ref<boolean>
  /** Per-channel orchestration controls (optional). */
  content?: StreamChannelControl
  reasoning?: StreamChannelControl
  /**
   * Reasoning and the reply after it type as one stream: the reply's lag bound runs
   * while it waits behind reasoning (which speeds up to leave it time), and it goes on
   * at the speed reasoning ended at instead of showing what it has at once.
   */
  linked?: boolean
}

export interface UseStreamingTextResult {
  displayContent: ComputedRef<string>
  displayReasoning: ComputedRef<string>
  /** True when the content channel's queue is drained and no more raw is expected. */
  contentComplete: ComputedRef<boolean>
  /** True when the content channel has released its first char. */
  contentActive: ComputedRef<boolean>
  /** True while raw content is ahead of the display (queue non-empty = actively typing). */
  contentPending: ComputedRef<boolean>
  reasoningComplete: ComputedRef<boolean>
  reasoningActive: ComputedRef<boolean>
  /** True while raw reasoning is ahead of the display (queue non-empty = actively typing). */
  reasoningPending: ComputedRef<boolean>
}

interface Channel {
  /** Raw value we have already consumed (displayed + queued). */
  source: string
  /** Pending codepoints not yet displayed. */
  queue: string[]
  /** What the MdPreview binds to. */
  display: Ref<string>
  /** Shown codepoints as a continuous count (≥ released), and its speed per ms. */
  position: number
  speed: number
  /** Per-channel orchestration controls (may be empty). */
  ctrl: StreamChannelControl
  /** The gate opened over queued text: show that backlog at once. */
  held: boolean
  /** Codepoints ingested / released since the last snap, for the lag bound. */
  ingested: number
  released: number
  /** Per append: release everything up to `upTo` within `remainingMs`. */
  marks: StreamLagMark[]
  /** Reactive: queue non-empty (raw ahead of display). Drives isPending. */
  pending: Ref<boolean>
  /** Reactive: first char released (display went non-empty from a fresh stream). */
  active: Ref<boolean>
}

export interface StreamLagMark {
  upTo: number
  remainingMs: number
}

export interface StreamFollowInput {
  position: number
  speed: number
  ingested: number
  released: number
  dt: number
  elapsed: number
  need: { speed: number; due: number }
  budgetMs?: number
  behindText?: number
}

export const STREAM_SPRING = {
  // Hard cap on chars released per frame: bounds the worst case (one huge network
  // read) to ~ceil(len / cap) reparses instead of one-per-frame-forever, while
  // keeping each frame's reparse work comparable to a single append.
  MAX_CHARS_PER_FRAME: 400,
  // Clamp per-frame elapsed time fed to the spring. A real frame is ~16ms; one long
  // frame (a busy main thread) must not move the typing by a line at once.
  DT_CAP: 48,
  // The follow spring trails a steady stream by LAG ms (critically damped: lag = 2/ω):
  // enough to keep typing through the usual gaps between network reads, little enough
  // that a fast-forward has only a short tail left to show at once.
  LAG: 150,
  RESPONSE: Math.PI * 150,
  // Speed range (codepoints per ms): a tail never crawls, a burst never blurs past
  // ~16 per 60Hz frame.
  MIN_SPEED: 0.03,
  MAX_SPEED: 1,
  // Speeding up is gradual: from rest to MAX_SPEED takes ACCEL_MS (about the layout
  // spring's response). The spring alone pulls harder the larger the backlog, so a
  // burst would reach full speed within two or three frames.
  ACCEL_MS: 270,
  MAX_ACCEL: 1 / 270,
  // Lag bound: no appended text stays hidden longer than this once its channel is
  // open, whatever the spring would do.
  MAX_LAG_MS: 800,
} as const

/**
 * The speed (units per ms) every append needs to show within its bound: what
 * is behind it over the time left. Counts wall-clock time (`elapsed`, unclamped),
 * so the bound holds on slow frames too. `due` is what must show this frame: an
 * append whose bound ends now.
 */
export function lagNeed(
  marks: readonly StreamLagMark[],
  position: number,
  released: number,
  elapsed: number
) {
  let speed = 0
  let due = 0
  for (const mark of marks) {
    mark.remainingMs -= elapsed
    const behind = mark.upTo - position
    if (behind <= 0) continue
    if (mark.remainingMs <= elapsed) due = Math.max(due, mark.upTo - released)
    else speed = Math.max(speed, behind / mark.remainingMs)
  }
  return { speed, due }
}

/**
 * Position and speed after this frame. A stream follows the spring, speeding up by
 * at most MAX_ACCEL, the bound's speed included: it rises gradually as its end
 * nears. Budget mode (tool output) is not a stream: it paces by its budget alone.
 */
export function stepStreamFollow(input: StreamFollowInput): readonly [number, number] {
  const { position: pos, speed: curSpeed, ingested, released, dt, elapsed, need } = input
  const behindText = input.behindText ?? 0
  let speed: number
  if (input.budgetMs) {
    speed = Math.max(need.speed, STREAM_SPRING.MIN_SPEED)
  } else {
    const spring = followCritically(
      STREAM_SPRING.RESPONSE,
      pos,
      curSpeed,
      ingested + behindText,
      dt
    )[1]
    const target = Math.max(
      Math.min(spring, STREAM_SPRING.MAX_SPEED),
      need.speed,
      STREAM_SPRING.MIN_SPEED
    )
    speed = Math.min(
      target,
      Math.max(curSpeed, STREAM_SPRING.MIN_SPEED) + STREAM_SPRING.MAX_ACCEL * dt
    )
  }
  // A frame slower than DT_CAP still moves the bound's share of its wall-clock time.
  const step = speed * dt + need.speed * Math.max(elapsed - dt, 0)
  let position = Math.min(pos + step, ingested)
  // The bound's last frame: whatever is left of an append ending now shows.
  if (Math.floor(position) - released < need.due) position = released + need.due
  // The first char of a fresh stream shows on the first frame.
  if (position < 1 && released === 0) position = 1
  return [position, speed] as const
}

const hasRaf = typeof requestAnimationFrame === 'function'
const codepoints = (value: string) => [...value].length

export function useStreamingText(opts: UseStreamingTextOptions): UseStreamingTextResult {
  const { rawContent, rawReasoning, isStreaming } = opts

  const makeChannel = (initial: string, ctrl: StreamChannelControl): Channel => {
    // Text a closed gate already covers at mount waits for it like any delta. Text a live
    // row lands with (`animateInitial`) shows whole as it appears, as held text does: it
    // was complete before the reader saw it; the presentation lines it in.
    const held = !!initial && ((!!ctrl.gate && !ctrl.gate()) || !!ctrl.animateInitial)
    const size = codepoints(initial)
    const queued = held
    return {
      source: initial,
      queue: queued ? [...initial] : [],
      display: ref(queued ? '' : initial),
      position: queued ? 0 : size,
      speed: 0,
      ctrl,
      held,
      ingested: size,
      released: queued ? 0 : size,
      marks: [],
      pending: ref(queued),
      active: ref(!queued && initial.length > 0),
    }
  }

  // Baseline = mount-time content, snapped (shown instantly, never animated).
  // Only deltas arriving AFTER mount get the smoothing treatment. This makes a
  // placeholder→real-id remount mid-stream show its existing text immediately
  // rather than replaying it from empty.
  const text = makeChannel(rawContent.value, opts.content ?? {})
  const reasoning = makeChannel(rawReasoning.value ?? '', opts.reasoning ?? {})
  const channels = [text, reasoning]
  const linkedOn = () => !!opts.linked && reasoning.ingested > 0
  let carry = 0

  let rafId: number | null = null
  let lastTs = 0

  const setPending = (ch: Channel, pending: boolean) => {
    if (ch.pending.value === pending) return
    ch.pending.value = pending
  }

  const setActive = (ch: Channel) => {
    if (ch.active.value) return
    ch.active.value = true
  }

  /** Clear pending work and show `value` immediately. */
  const snap = (ch: Channel, value: string) => {
    ch.source = value
    ch.queue.length = 0
    ch.display.value = value
    ch.held = false
    ch.ingested = ch.released = ch.position = codepoints(value)
    ch.speed = 0
    ch.marks.length = 0
    setPending(ch, false)
    if (value.length > 0) setActive(ch)
  }

  /** Returns true if there is pending work to animate. */
  const ingest = (ch: Channel, raw: string): boolean => {
    if (raw === ch.source) return ch.queue.length > 0
    if (raw.startsWith(ch.source)) {
      // Append: queue only the new codepoints (spread avoids splitting surrogate
      // pairs / multi-byte emoji mid-character).
      const added = raw.slice(ch.source.length)
      for (const cp of added) {
        ch.queue.push(cp)
        ch.ingested++
      }
      ch.source = raw
      ch.marks.push({
        upTo: ch.ingested,
        remainingMs: ch.ctrl.budgetMs || STREAM_SPRING.MAX_LAG_MS,
      })
      if (ch.queue.length > 0) setPending(ch, true)
      return ch.queue.length > 0
    }
    // Not an append → replacement. Never animate; snap instantly.
    snap(ch, raw)
    return false
  }

  const follow = (ch: Channel, dt: number, elapsed: number) => {
    const need = lagNeed(ch.marks, ch.position, ch.released, elapsed)
    // One stream: reasoning leaves the reply behind it time to show by its deadlines.
    const behindText =
      ch === reasoning && linkedOn() && text.queue.length ? text.ingested - text.released : 0
    if (behindText) {
      const left = reasoning.ingested - reasoning.position
      for (const mark of text.marks)
        if (mark.remainingMs > elapsed)
          need.speed = Math.max(need.speed, (left + mark.upTo - text.released) / mark.remainingMs)
    }
    return stepStreamFollow({
      position: ch.position,
      speed: ch.speed,
      ingested: ch.ingested,
      released: ch.released,
      dt,
      elapsed,
      need,
      budgetMs: ch.ctrl.budgetMs,
      behindText,
    })
  }

  /** Per-channel: how many chars to release this frame (0 = nothing/gated). */
  const releaseCount = (ch: Channel, dt: number, elapsed: number): number => {
    const len = ch.queue.length
    if (len === 0) return 0
    // Gate: hold the queue without releasing anything (no reparse).
    if (ch.ctrl.gate && !ch.ctrl.gate()) {
      if (ch === text && linkedOn()) for (const mark of ch.marks) mark.remainingMs -= elapsed
      return 0
    }
    // Held text and a fast-forwarded step show their whole backlog at once.
    if (ch.held || ch.ctrl.finish?.()) {
      ch.held = false
      ch.position = ch.ingested
      ch.speed = 0
      return len
    }
    const [position, speed] = follow(ch, dt, elapsed)
    const n = Math.min(Math.floor(position) - ch.released, STREAM_SPRING.MAX_CHARS_PER_FRAME, len)
    ch.position = Math.min(position, ch.released + n + 1)
    ch.speed = speed
    return n
  }

  const tick = (ts: number) => {
    rafId = null
    // The spring steps by clamped time; deadlines count wall-clock time.
    const elapsed = lastTs ? ts - lastTs : 16
    const dt = Math.min(elapsed, STREAM_SPRING.DT_CAP)
    lastTs = ts

    let stillPending = false

    for (const ch of channels) {
      if (ch.queue.length === 0) continue

      const n = releaseCount(ch, dt, elapsed)
      if (n <= 0) {
        // Released nothing this frame (gated, or sub-threshold) → keep the RAF
        // alive but do NOT touch display (no reparse).
        stillPending = true
        continue
      }

      const shown = ch.display.value + ch.queue.splice(0, n).join('')
      // Text that would not show yet takes no typing time: it goes out with what precedes it.
      const hidden = ch.ctrl.hidden?.(shown, ch.queue) ?? 0
      ch.display.value = shown + ch.queue.splice(0, hidden).join('')
      ch.released += n + hidden
      ch.position = Math.max(ch.position, ch.released)
      while (ch.marks[0] && ch.marks[0].upTo <= ch.released) ch.marks.shift()
      setActive(ch)
      if (ch.queue.length > 0) {
        stillPending = true
      } else {
        // Caught up: at rest until more arrives.
        if (ch === reasoning) carry = ch.speed
        ch.speed = 0
        setPending(ch, false)
      }
    }

    // Queue drained this frame → reset the clock so the NEXT chunk's first frame
    // starts from a fresh ~16ms baseline instead of measuring the idle gap.
    if (!stillPending) lastTs = 0
    else schedule()
  }

  const schedule = () => {
    if (rafId != null) return
    if (!hasRaf) {
      // No RAF (SSR / test without polyfill): degrade to instant flush.
      flushAll()
      return
    }
    rafId = requestAnimationFrame(tick)
  }

  const stop = () => {
    if (rafId != null && hasRaf) cancelAnimationFrame(rafId)
    rafId = null
    lastTs = 0
  }

  /** Drain every queue to its source immediately (stream end / unmount / off). */
  const flushAll = () => {
    stop()
    for (const ch of channels) {
      if (ch.queue.length) {
        ch.display.value = ch.source
        ch.queue.length = 0
        ch.held = false
        ch.released = ch.position = ch.ingested
        ch.speed = 0
        ch.marks.length = 0
        setActive(ch)
        setPending(ch, false)
      }
    }
  }

  // Do NOT gate on isStreaming: the backend commonly delivers the final text
  // delta and RUN_FINISHED (status→sent) in the same network read, mutating both
  // synchronously; gating on isStreaming would see "sent" here and snap the whole
  // tail out at once (the "啪一下" dump). Historical (already-sent) messages
  // receive no post-mount deltas, so the mount-time baseline snap covers them
  // without this watcher firing.
  watch(
    () => rawContent.value,
    (raw) => {
      if (ingest(text, raw)) schedule()
    }
  )

  watch(
    () => rawReasoning.value ?? '',
    (raw) => {
      if (ingest(reasoning, raw)) schedule()
    }
  )

  // Stream end (streaming → sent): do NOT snap. Keep the RAF running to drain
  // the remaining queue smoothly — otherwise the leftover backlog (incl. a final
  // big chunk that landed just before RUN_FINISHED) would dump out in one frame.
  // The watchers above already aligned `source` to the full raw text, so the
  // queue holds exactly the tail still to be revealed; the spring types it out
  // within the lag bound. If there's nothing queued, this is a no-op.
  watch(
    () => isStreaming.value,
    (streaming) => {
      if (!streaming && (text.queue.length || reasoning.queue.length)) schedule()
    }
  )

  // A gate may open (the display sequencer reveals this step) or a fast-forward
  // start while the queue already holds chars but the RAF has gone idle. Re-arm
  // the loop whenever either channel has pending work.
  const reschedule = () => {
    if (text.queue.length || reasoning.queue.length) schedule()
  }
  for (const ch of channels) {
    const { gate, finish } = ch.ctrl
    // Decided at the opening itself, not by whichever frame first sees it open.
    if (gate)
      watch(gate, (open) => {
        if (open && ch.queue.length) {
          // One stream: the reply goes on at the speed reasoning ended at.
          if (ch === text && linkedOn()) ch.speed = carry
          else ch.held = true
        }
        reschedule()
      })
    if (finish) watch(finish, reschedule)
  }
  // Mount-time text held behind a closed gate is already queued.
  reschedule()

  // isComplete: queue drained AND no more raw expected. Per the doc above we must
  // NOT key "no more raw" purely on isStreaming (final delta + RUN_FINISHED can
  // land together); a channel may pass rawSettled() for its own precise signal
  // (e.g. tool input uses status !== 'running'). Default falls back to !streaming.
  const channelComplete = (ch: Channel): boolean => {
    const settled = ch.ctrl.rawSettled ? ch.ctrl.rawSettled() : !isStreaming.value
    return settled && !ch.pending.value
  }

  // Sufficient because MessageBubble is keyed by msg.id (ChatCard) and never
  // wrapped in <KeepAlive>, so a fresh composable (fresh RAF state) is created
  // on every remount — Vue never reuses this instance with stale state.
  onUnmounted(stop)

  return {
    displayContent: computed(() => text.display.value),
    displayReasoning: computed(() => reasoning.display.value),
    contentComplete: computed(() => channelComplete(text)),
    contentActive: computed(() => text.active.value),
    contentPending: computed(() => text.pending.value),
    reasoningComplete: computed(() => channelComplete(reasoning)),
    reasoningActive: computed(() => reasoning.active.value),
    reasoningPending: computed(() => reasoning.pending.value),
  }
}
