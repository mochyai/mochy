export type SpaceChangedListener = () => void

export interface CoalescedSpaceRefreshOptions {
  debounceMs?: number
  maxWaitMs?: number
  canRun?: () => boolean
}

export interface CoalescedSpaceRefresh {
  trigger: () => void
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
 * refreshes bounded by a maximum wait so sustained multi-file writes still refresh periodically.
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
  let debounceTimer: ReturnType<typeof setTimeout> | undefined
  let maxWaitTimer: ReturnType<typeof setTimeout> | undefined

  const clearTimers = () => {
    if (debounceTimer !== undefined) {
      clearTimeout(debounceTimer)
      debounceTimer = undefined
    }
    if (maxWaitTimer !== undefined) {
      clearTimeout(maxWaitTimer)
      maxWaitTimer = undefined
    }
  }

  const scheduleTimers = () => {
    if (disposed || !pending || inFlight || !canRun()) return
    if (debounceTimer !== undefined) {
      clearTimeout(debounceTimer)
    }
    debounceTimer = setTimeout(() => {
      debounceTimer = undefined
      attemptRun()
    }, debounceMs)
    if (maxWaitTimer === undefined) {
      maxWaitTimer = setTimeout(() => {
        maxWaitTimer = undefined
        attemptRun()
      }, maxWaitMs)
    }
  }

  const attemptRun = () => {
    clearTimers()
    if (disposed || !pending || inFlight || !canRun()) return
    pending = false
    inFlight = true
    void (async () => {
      try {
        await run()
      } catch (error) {
        console.warn('[space-events] refresh error', error)
      } finally {
        inFlight = false
        if (!disposed && pending && canRun()) {
          scheduleTimers()
        }
      }
    })()
  }

  const trigger = () => {
    if (disposed) return
    pending = true
    if (inFlight || !canRun()) return
    scheduleTimers()
  }

  const flushIfPending = () => {
    if (disposed || !pending || inFlight || !canRun()) return
    attemptRun()
  }

  const clearPending = () => {
    pending = false
    clearTimers()
  }

  const dispose = () => {
    disposed = true
    clearPending()
  }

  return {
    trigger,
    flushIfPending,
    clearPending,
    dispose,
  }
}
