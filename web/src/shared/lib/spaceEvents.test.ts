import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  createCoalescedSpaceRefresh,
  isSpaceDirectoryAffected,
  isSpaceSearchAffected,
  notifySpaceChanged,
  onSpaceChanged,
} from './spaceEvents'

describe('spaceEvents', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('delivers space-changed notifications and isolates listener errors', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    let countA = 0
    let countB = 0

    let offB: (() => void) | undefined
    const offA = onSpaceChanged(() => {
      countA += 1
      if (countA === 2) offB?.()
    })
    const offBad = onSpaceChanged(() => {
      throw new Error('listener boom')
    })
    offB = onSpaceChanged(() => {
      countB += 1
    })

    try {
      notifySpaceChanged()
      expect(countA).toBe(1)
      expect(countB).toBe(1)
      expect(warn).toHaveBeenCalledTimes(1)

      notifySpaceChanged()
      expect(countA).toBe(2)
      // Snapshot iteration keeps listeners active for the current dispatch, then drops offB.
      expect(countB).toBe(2)

      notifySpaceChanged()
      expect(countA).toBe(3)
      expect(countB).toBe(2)
    } finally {
      offA()
      offBad()
      offB()
    }
  })

  it('coalesces bursts with trailing debounce (300ms default) and bounds sustained bursts by maxWait (1500ms default)', async () => {
    const run = vi.fn<() => Promise<void>>().mockResolvedValue(undefined)
    const scheduler = createCoalescedSpaceRefresh(run)

    // Burst within trailing debounce window runs once after 300ms of quiet.
    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(200)
    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(299)
    expect(run).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(run).toHaveBeenCalledTimes(1)

    // Sustained triggers every 200ms fire at maxWait (1500ms) instead of starving.
    run.mockClear()
    for (let elapsed = 0; elapsed < 3400; elapsed += 200) {
      scheduler.trigger()
      await vi.advanceTimersByTimeAsync(200)
    }
    // Fires at ~1500ms and ~3100ms while sustained triggers continue.
    expect(run).toHaveBeenCalledTimes(2)

    // Trailing refresh runs 300ms after the last trigger at t=3200ms.
    await vi.advanceTimersByTimeAsync(300)
    expect(run).toHaveBeenCalledTimes(3)

    scheduler.dispose()
  })

  it('keeps at most one refresh in flight and honors maxWait from first pending trigger across slow requests', async () => {
    let resolveFirst!: () => void
    let resolveSecond!: () => void
    const run = vi
      .fn<() => Promise<void>>()
      .mockImplementationOnce(
        () =>
          new Promise<void>((resolve) => {
            resolveFirst = resolve
          })
      )
      .mockImplementationOnce(
        () =>
          new Promise<void>((resolve) => {
            resolveSecond = resolve
          })
      )
      .mockResolvedValue(undefined)

    const scheduler = createCoalescedSpaceRefresh(run, { debounceMs: 300, maxWaitMs: 1500 })

    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(300)
    expect(run).toHaveBeenCalledTimes(1)

    // Slow in-flight request: triggers arriving mid-flight coalesce without overlapping.
    scheduler.trigger()
    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(2000)
    expect(run).toHaveBeenCalledTimes(1)

    // Because 2000ms >= maxWaitMs (1500ms) already elapsed since first pending trigger,
    // settling the first run flushes the follow-up immediately without an extra wait.
    resolveFirst()
    await Promise.resolve()
    await Promise.resolve()
    expect(run).toHaveBeenCalledTimes(2)

    // Fast in-flight request: settling 100ms after a mid-flight trigger waits the remaining 200ms debounce.
    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(100)
    resolveSecond()
    await Promise.resolve()
    await Promise.resolve()
    expect(run).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(199)
    expect(run).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1)
    expect(run).toHaveBeenCalledTimes(3)

    scheduler.dispose()
  })

  it('routes triggerImmediate through single-flight scheduling without overlapping an in-flight run', async () => {
    let resolveFirst!: () => void
    const run = vi
      .fn<() => Promise<void>>()
      .mockImplementationOnce(
        () =>
          new Promise<void>((resolve) => {
            resolveFirst = resolve
          })
      )
      .mockResolvedValue(undefined)

    const scheduler = createCoalescedSpaceRefresh(run, { debounceMs: 300, maxWaitMs: 1500 })

    // Idle triggerImmediate runs right away without waiting for debounce.
    scheduler.triggerImmediate()
    expect(run).toHaveBeenCalledTimes(1)

    // triggerImmediate while in flight does not overlap; flushes immediately on settle.
    scheduler.triggerImmediate()
    expect(run).toHaveBeenCalledTimes(1)
    resolveFirst()
    await Promise.resolve()
    await Promise.resolve()
    expect(run).toHaveBeenCalledTimes(2)

    scheduler.dispose()
  })

  it('defers refreshes while canRun is false and flushes pending work on flushIfPending', async () => {
    let allowed = false
    const run = vi.fn<() => Promise<void>>().mockResolvedValue(undefined)
    const scheduler = createCoalescedSpaceRefresh(run, {
      debounceMs: 300,
      maxWaitMs: 1500,
      canRun: () => allowed,
    })

    // No-op flush when nothing is pending.
    allowed = true
    scheduler.flushIfPending()
    expect(run).not.toHaveBeenCalled()

    // While canRun() is false, triggers coalesce into pending without running.
    allowed = false
    scheduler.trigger()
    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(3000)
    expect(run).not.toHaveBeenCalled()

    // Once canRun() flips back to true, flushIfPending runs once immediately.
    allowed = true
    scheduler.flushIfPending()
    expect(run).toHaveBeenCalledTimes(1)

    // If canRun() turns false after a timer was already scheduled, pending is preserved.
    await Promise.resolve()
    await Promise.resolve()
    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(100)
    allowed = false
    await vi.advanceTimersByTimeAsync(2000)
    expect(run).toHaveBeenCalledTimes(1)

    allowed = true
    scheduler.flushIfPending()
    expect(run).toHaveBeenCalledTimes(2)

    // clearPending drops deferred work without disposing the scheduler.
    await Promise.resolve()
    await Promise.resolve()
    allowed = false
    scheduler.trigger()
    scheduler.clearPending()
    allowed = true
    scheduler.flushIfPending()
    expect(run).toHaveBeenCalledTimes(2)

    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(300)
    expect(run).toHaveBeenCalledTimes(3)

    scheduler.dispose()
  })

  it('recovers from rejected runs and cancels pending work cleanly on dispose', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    let rejectFirst!: (err: Error) => void
    const run = vi
      .fn<() => Promise<void>>()
      .mockImplementationOnce(
        () =>
          new Promise<void>((_resolve, reject) => {
            rejectFirst = reject
          })
      )
      .mockResolvedValue(undefined)

    const scheduler = createCoalescedSpaceRefresh(run, { debounceMs: 100, maxWaitMs: 500 })

    scheduler.trigger()
    await vi.advanceTimersByTimeAsync(100)
    expect(run).toHaveBeenCalledTimes(1)

    // Queue a follow-up while the failing run is in flight.
    scheduler.trigger()
    rejectFirst(new Error('network error'))
    await Promise.resolve()
    await Promise.resolve()
    await vi.advanceTimersByTimeAsync(100)
    expect(warn).toHaveBeenCalledTimes(1)
    expect(run).toHaveBeenCalledTimes(2)

    // dispose() drops scheduled timers and ignores future triggers/flushes.
    scheduler.trigger()
    scheduler.dispose()
    scheduler.trigger()
    scheduler.flushIfPending()
    await vi.advanceTimersByTimeAsync(1000)
    expect(run).toHaveBeenCalledTimes(2)
  })
})

describe('spaceEvents scope matching', () => {
  it('matches root, exact dir, known-subfolder upsert skip, and subtree/move scopes accurately', () => {
    const rootHas = (name: string) => name === '.agents' || name === 'Documents'

    // Unscoped / wildcard events affect every directory.
    expect(isSpaceDirectoryAffected('', {}, rootHas)).toBe(true)
    expect(isSpaceDirectoryAffected('Documents', { paths: ['/'] })).toBe(true)

    // Root direct entry (".") affects only root, never subdirectories.
    expect(isSpaceDirectoryAffected('', { paths: ['.'] }, rootHas)).toBe(true)
    expect(isSpaceDirectoryAffected('Documents', { paths: ['.'] })).toBe(false)

    // Upsert inside an already-known subfolder skips ancestor root, refreshes target only.
    expect(isSpaceDirectoryAffected('', { paths: ['.agents/memories'] }, rootHas)).toBe(false)
    expect(isSpaceDirectoryAffected('Documents', { paths: ['.agents/memories'] })).toBe(false)
    expect(isSpaceDirectoryAffected('.agents/memories', { paths: ['.agents/memories'] })).toBe(true)

    // Upsert creating a brand-new top-level folder refreshes root because root does not list it yet.
    expect(isSpaceDirectoryAffected('', { paths: ['Reports/q4'] }, rootHas)).toBe(true)

    // Single-entry delete token ("Documents/.") affects Documents and ancestors that list Documents,
    // but never affects expanded descendants ("Documents/sub") or ancestors that do not list it.
    expect(isSpaceDirectoryAffected('Documents', { paths: ['Documents/.'] })).toBe(true)
    expect(isSpaceDirectoryAffected('', { paths: ['Documents/.'] }, rootHas)).toBe(true)
    expect(isSpaceDirectoryAffected('Documents/sub', { paths: ['Documents/.'] })).toBe(false)
    expect(isSpaceDirectoryAffected('', { paths: ['Unknown/.'] }, rootHas)).toBe(false)

    // Subtree/move scopes ("TargetParent/Archive/") always affect ancestor even when destination did not exist yet,
    // plus the target itself and open descendants beneath it.
    const parentHas = (name: string) => name === 'Existing'
    expect(
      isSpaceDirectoryAffected('TargetParent', { paths: ['TargetParent/Archive/'] }, parentHas)
    ).toBe(true)
    expect(
      isSpaceDirectoryAffected('TargetParent/Archive/sub', { paths: ['TargetParent/Archive/'] })
    ).toBe(true)
    expect(
      isSpaceDirectoryAffected('OtherParent', { paths: ['TargetParent/Archive/'] }, parentHas)
    ).toBe(false)
  })

  it('matches scoped searches accurately for upsert, entry-delete, and subtree tokens', () => {
    expect(isSpaceSearchAffected('', { paths: ['.agents/memories'] })).toBe(true)
    expect(isSpaceSearchAffected('Projects', { paths: ['.agents/memories'] })).toBe(false)
    expect(isSpaceSearchAffected('Projects', { paths: ['Projects/app'] })).toBe(true)
    expect(isSpaceSearchAffected('Projects/app', { paths: ['Projects/'] })).toBe(true)
    expect(isSpaceSearchAffected('Projects/app', { paths: ['Projects/.'] })).toBe(false)
    expect(isSpaceSearchAffected('Projects/app', { paths: ['Projects'] })).toBe(false)
  })
})
