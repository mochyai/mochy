export interface SpaceChangedEvent {
  /**
   * Optional scope tokens emitted by the server on `pref-changed` (`topic: "space"`):
   * - omitted / empty (or contains `"/"`): whole File Space invalidated.
   * - `"."`: root directory direct entries changed.
   * - `"a/b"`: directory `"a/b"` changed (upsert/folder create); ancestors of `"a/b"` are
   *   affected only if they do not already list the immediate child folder leading toward `"a/b"`.
   * - `"a/b/."`: single-entry deletion/move-out inside `"a/b"`; affects `"a/b"` and ancestors
   *   that currently list the leading child folder (an implicit folder may have emptied), without
   *   invalidating descendants beneath `"a/b"`.
   * - `"a/b/"`: folder subtree drop/move at `"a/b"`; affects `"a/b"`, all ancestors, and all
   *   open descendants beneath `"a/b"`.
   */
  paths?: readonly string[]
}

export type SpaceChangedListener = (event: SpaceChangedEvent) => void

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

const normalizeDir = (raw?: string | null): string => {
  if (!raw) return ''
  return raw.replace(/^\/+|\/+$/g, '')
}

type ScopeTokenKind = 'subtree' | 'entry-delete' | 'upsert'

const parseScopeToken = (raw: string): { kind: ScopeTokenKind; dir: string } => {
  if (raw.endsWith('/.')) {
    return { kind: 'entry-delete', dir: normalizeDir(raw.slice(0, -2)) }
  }
  if (raw.endsWith('/')) {
    return { kind: 'subtree', dir: normalizeDir(raw) }
  }
  return { kind: 'upsert', dir: normalizeDir(raw) }
}

/**
 * Reports whether a directory view at `viewDir` could be affected by `event`.
 * When `hasDirectSubfolder` is provided for a loaded directory, deeper upserts inside an
 * already-known subfolder do not affect `viewDir`'s own listing, and entry deletions in a
 * subfolder only affect `viewDir` if `viewDir` currently lists that leading subfolder.
 */
export function isSpaceDirectoryAffected(
  viewDir: string,
  event?: SpaceChangedEvent,
  hasDirectSubfolder?: (childName: string) => boolean
): boolean {
  const paths = event?.paths
  if (!paths || paths.length === 0) return true
  const dir = normalizeDir(viewDir)

  for (const raw of paths) {
    if (raw === '' || raw === '/') return true
    if (raw === '.') {
      if (dir === '') return true
      continue
    }
    const { kind, dir: scopeDir } = parseScopeToken(raw)
    if (!scopeDir) return true

    if (scopeDir === dir) return true

    // `viewDir` lies strictly inside `scopeDir`: only folder subtree mutations affect descendants.
    if (dir !== '' && dir.startsWith(`${scopeDir}/`)) {
      if (kind === 'subtree') return true
      continue
    }

    // `scopeDir` lies strictly inside `viewDir`: `viewDir` is an ancestor of the mutated dir.
    if (dir === '' || scopeDir.startsWith(`${dir}/`)) {
      const rest = dir === '' ? scopeDir : scopeDir.slice(dir.length + 1)
      const childSeg = rest.split('/')[0] ?? ''
      if (!childSeg) return true
      if (kind === 'subtree') return true
      if (kind === 'entry-delete') {
        if (!hasDirectSubfolder || hasDirectSubfolder(childSeg)) return true
      } else if (!hasDirectSubfolder || !hasDirectSubfolder(childSeg)) {
        return true
      }
    }
  }
  return false
}

/**
 * Reports whether a recursive search rooted at `baseDir` could be affected by `event`.
 */
export function isSpaceSearchAffected(baseDir: string, event?: SpaceChangedEvent): boolean {
  const paths = event?.paths
  if (!paths || paths.length === 0) return true
  const base = normalizeDir(baseDir)
  if (base === '') return true

  for (const raw of paths) {
    if (raw === '' || raw === '/') return true
    if (raw === '.') continue
    const { kind, dir: scopeDir } = parseScopeToken(raw)
    if (!scopeDir) return true
    if (scopeDir === base || scopeDir.startsWith(`${base}/`)) return true
    if (kind === 'subtree' && base.startsWith(`${scopeDir}/`)) return true
  }
  return false
}

/** Subscribes to server-pushed File Space mutation notifications (`space-changed`). */
export const onSpaceChanged = (listener: SpaceChangedListener): (() => void) => {
  spaceListeners.add(listener)
  return () => {
    spaceListeners.delete(listener)
  }
}

/** Notifies subscribers that the server's File Space contents changed. */
export const notifySpaceChanged = (event?: SpaceChangedEvent): void => {
  const payload: SpaceChangedEvent = event?.paths?.length ? { paths: [...event.paths] } : {}
  for (const listener of [...spaceListeners]) {
    try {
      listener(payload)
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
