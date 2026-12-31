export type SpaceChangedListener = () => void

export interface CoalescedSpaceRefreshOptions {
  debounceMs?: number
  maxWaitMs?: number
  canRun?: () => boolean
}

export interface CoalescedSpaceRefresh {
  trigger: () => void
  triggerImmediate: () => void
  flushIfPending: () => void
  clearPending: () => void
  dispose: () => void
}

const DEFAULT_DEBOUNCE_MS = 300
const DEFAULT_MAX_WAIT_MS = 1500

const spaceListeners = new Set<SpaceChangedListener>()

/** Subscribes to server-pushed File Space mutation notifications (`space-changed`). */
export const onSpaceChanged = (listener: SpaceChangedListener): (() => void) => {
  spaceListeners.add(listener)
  return () => {
    spaceListeners.delete(listener)
  }
}

/** Notifies subscribers that the server's File Space contents changed. */
export const notifySpaceChanged = (): void => {
  for (const listener of [...spaceListeners]) {
    try {
      listener()
    } catch (error) {
      console.warn('[space-events] listener error', error)
    }
  }
}

/**
 * Coalesces bursts of space-changed notifications into trailing-debounced, single-flight
 * refreshes bounded by a maximum wait measured from the first pending notification so
 * sustained multi-file writes still refresh periodically even across slow requests.
 */
export function createCoalescedSpaceRefresh(
  run: () => Promise<void>,
  opts?: CoalescedSpaceRefreshOptions
): CoalescedSpaceRefresh {
  const debounceMs = Math.max(0, opts?.debounceMs ?? DEFAULT_DEBOUNCE_MS)
  const maxWaitMs = Math.max(0, opts?.maxWaitMs ?? DEFAULT_MAX_WAIT_MS)
  const canRun = opts?.canRun ?? (() => true)

  let disposed = false
  let inFlight = false
  let pending = false
  let pendingImmediate = false
  let firstPendingAt: number | null = null
  let lastTriggerAt = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  const clearTimer = () => {
    if (timer !== undefined) {
      clearTimeout(timer)
      timer = undefined
    }
  }

  const scheduleOrRun = () => {
    clearTimer()
    if (disposed || !pending || inFlight || !canRun()) return
    const now = Date.now()
    const dueAt = Math.min(lastTriggerAt + debounceMs, (firstPendingAt ?? now) + maxWaitMs)
    const delay = pendingImmediate ? 0 : Math.max(0, dueAt - now)
    if (delay === 0) {
      attemptRun()
      return
    }
    timer = setTimeout(() => {
      timer = undefined
      attemptRun()
    }, delay)
  }

  const attemptRun = () => {
    clearTimer()
    if (disposed || !pending || inFlight || !canRun()) return
    pending = false
    pendingImmediate = false
    firstPendingAt = null
    inFlight = true
    void (async () => {
      try {
        await run()
      } catch (error) {
        console.warn('[space-events] refresh error', error)
      } finally {
        inFlight = false
        if (!disposed && pending && canRun()) {
          scheduleOrRun()
        }
      }
    })()
  }

  const trigger = () => {
    if (disposed) return
    const now = Date.now()
    if (!pending) {
      pending = true
      firstPendingAt = now
    }
    lastTriggerAt = now
    if (inFlight || !canRun()) return
    scheduleOrRun()
  }

  const triggerImmediate = () => {
    if (disposed) return
    const now = Date.now()
    if (!pending) {
      pending = true
      firstPendingAt = now
    }
    lastTriggerAt = now
    pendingImmediate = true
    if (inFlight || !canRun()) return
    attemptRun()
  }

  const flushIfPending = () => {
    if (disposed || !pending || inFlight || !canRun()) return
    attemptRun()
  }

  const clearPending = () => {
    pending = false
    pendingImmediate = false
    firstPendingAt = null
    clearTimer()
  }

  const dispose = () => {
    disposed = true
    clearPending()
  }

  return {
    trigger,
    triggerImmediate,
    flushIfPending,
    clearPending,
    dispose,
  }
}
