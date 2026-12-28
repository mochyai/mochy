import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import type { CloudFile } from '@/features/cloud-space'
import { bumpFileSpaceTree } from '@/components/cloud-space/fileSpaceState'
import {
  getSpaceCacheEntry,
  needsSpacePathFetch,
  retrySpacePath,
  scheduleSpacePathResolution,
  SPACE_RESOLVE_DEBOUNCE_MS,
} from './spacePathCache'

const api = vi.hoisted(() => ({
  resolveCloudSpacePaths:
    vi.fn<(paths: readonly string[], signal?: AbortSignal) => Promise<Record<string, CloudFile>>>(),
}))

vi.mock('@/features/cloud-space', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/cloud-space')>()
  return {
    ...actual,
    resolveCloudSpacePaths: api.resolveCloudSpacePaths,
  }
})

const makeCloudFile = (path: string, overrides: Partial<CloudFile> = {}): CloudFile => ({
  id: `enc:${path}`,
  file_id: `fid:${path}`,
  name: path.split('/').pop() || path,
  path,
  is_dir: false,
  size: 512,
  content_type: 'text/plain',
  created_at: '2026-10-01T00:00:00Z',
  ...overrides,
})

const settle = async () => {
  await vi.advanceTimersByTimeAsync(SPACE_RESOLVE_DEBOUNCE_MS)
  await vi.runAllTimersAsync()
}

describe('spacePathCache', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.clearAllMocks()
    notifyAccountReset()
    api.resolveCloudSpacePaths.mockResolvedValue({})
  })

  afterEach(() => {
    notifyAccountReset()
    vi.useRealTimers()
  })

  it('batches debounced lookups, deduplicates queued paths, and marks missing/dir entries missing', async () => {
    const fileA = makeCloudFile('docs/a.md')
    const dirB = makeCloudFile('docs/sub', { is_dir: true })
    api.resolveCloudSpacePaths.mockResolvedValueOnce({
      'docs/a.md': fileA,
      'docs/sub': dirB,
    })

    expect(needsSpacePathFetch('docs/a.md')).toBe(true)
    scheduleSpacePathResolution(['docs/a.md', 'docs/a.md'])
    scheduleSpacePathResolution(['docs/sub', 'docs/missing.txt'])
    expect(getSpaceCacheEntry('docs/a.md')).toEqual({ status: 'pending' })
    expect(needsSpacePathFetch('docs/a.md')).toBe(false)

    await settle()

    expect(api.resolveCloudSpacePaths).toHaveBeenCalledTimes(1)
    expect(api.resolveCloudSpacePaths).toHaveBeenCalledWith(
      ['docs/a.md', 'docs/sub', 'docs/missing.txt'],
      expect.any(AbortSignal)
    )
    expect(getSpaceCacheEntry('docs/a.md')).toEqual({ status: 'resolved', file: fileA })
    expect(getSpaceCacheEntry('docs/sub')).toEqual({ status: 'missing' })
    expect(getSpaceCacheEntry('docs/missing.txt')).toEqual({ status: 'missing' })

    // Already-settled fresh paths are no-ops when scheduled again.
    scheduleSpacePathResolution(['docs/a.md', 'docs/missing.txt'])
    await settle()
    expect(api.resolveCloudSpacePaths).toHaveBeenCalledTimes(1)
  })

  it('uses stale-while-revalidate on fileSpaceTreeRevision bumps without wiping resolved entries', async () => {
    const v1 = makeCloudFile('docs/report.pdf', { id: 'enc-v1', size: 100 })
    const v2 = makeCloudFile('docs/report.pdf', { id: 'enc-v2', size: 200 })
    api.resolveCloudSpacePaths.mockResolvedValueOnce({ 'docs/report.pdf': v1 })

    scheduleSpacePathResolution(['docs/report.pdf'])
    await settle()
    expect(getSpaceCacheEntry('docs/report.pdf')).toEqual({ status: 'resolved', file: v1 })

    // Tree bump marks the resolved entry stale while keeping v1 intact (zero flicker).
    let releaseRevalidate!: (res: Record<string, CloudFile>) => void
    api.resolveCloudSpacePaths.mockImplementationOnce(
      () =>
        new Promise<Record<string, CloudFile>>((resolve) => {
          releaseRevalidate = resolve
        })
    )
    bumpFileSpaceTree()
    await nextTick()

    expect(getSpaceCacheEntry('docs/report.pdf')).toEqual({
      status: 'resolved',
      file: v1,
      stale: true,
    })
    expect(needsSpacePathFetch('docs/report.pdf')).toBe(true)

    // Re-scheduling clears stale and keeps v1 visible during debounce + in-flight RTT.
    scheduleSpacePathResolution(['docs/report.pdf'])
    expect(getSpaceCacheEntry('docs/report.pdf')).toEqual({
      status: 'resolved',
      file: v1,
      stale: false,
    })
    expect(needsSpacePathFetch('docs/report.pdf')).toBe(false)

    await vi.advanceTimersByTimeAsync(SPACE_RESOLVE_DEBOUNCE_MS)
    expect(api.resolveCloudSpacePaths).toHaveBeenCalledTimes(2)
    expect(getSpaceCacheEntry('docs/report.pdf')?.file).toEqual(v1)

    releaseRevalidate({ 'docs/report.pdf': v2 })
    await vi.runAllTimersAsync()
    expect(getSpaceCacheEntry('docs/report.pdf')).toEqual({ status: 'resolved', file: v2 })

    // Transient network failure during background revalidation preserves v2 instead of flickering to error.
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    api.resolveCloudSpacePaths.mockRejectedValueOnce(new Error('transient'))
    bumpFileSpaceTree()
    await nextTick()
    scheduleSpacePathResolution(['docs/report.pdf'])
    await settle()
    expect(warn).toHaveBeenCalled()
    expect(getSpaceCacheEntry('docs/report.pdf')).toEqual({ status: 'resolved', file: v2 })

    // Subsequent revalidation where file was actually deleted transitions cleanly to missing.
    api.resolveCloudSpacePaths.mockResolvedValueOnce({})
    bumpFileSpaceTree()
    await nextTick()
    scheduleSpacePathResolution(['docs/report.pdf'])
    await settle()
    expect(getSpaceCacheEntry('docs/report.pdf')).toEqual({ status: 'missing' })
    warn.mockRestore()
  })

  it('aborts pending batches on tree bump or account reset and ignores late responses', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    let capturedSignal: AbortSignal | undefined
    let releaseLate!: (res: Record<string, CloudFile>) => void
    api.resolveCloudSpacePaths.mockImplementationOnce((_paths, signal) => {
      capturedSignal = signal
      return new Promise<Record<string, CloudFile>>((resolve) => {
        releaseLate = resolve
      })
    })

    // Tree bump while a debounce timer is still pending cancels the timer and clears the pending entry.
    scheduleSpacePathResolution(['docs/queued-only.txt'])
    bumpFileSpaceTree()
    await nextTick()
    await settle()
    expect(api.resolveCloudSpacePaths).toHaveBeenCalledTimes(0)
    expect(getSpaceCacheEntry('docs/queued-only.txt')).toBeUndefined()

    scheduleSpacePathResolution(['docs/pending.txt'])
    await vi.advanceTimersByTimeAsync(SPACE_RESOLVE_DEBOUNCE_MS)
    expect(capturedSignal?.aborted).toBe(false)

    // Tree bump while initial lookup is pending deletes pending entry and aborts request.
    bumpFileSpaceTree()
    await nextTick()
    expect(capturedSignal?.aborted).toBe(true)
    expect(getSpaceCacheEntry('docs/pending.txt')).toBeUndefined()

    // Late resolution from aborted epoch must be ignored.
    releaseLate({ 'docs/pending.txt': makeCloudFile('docs/pending.txt') })
    await vi.runAllTimersAsync()
    expect(getSpaceCacheEntry('docs/pending.txt')).toBeUndefined()

    // Initial failure marks error, and retrySpacePath clears & re-fetches immediately.
    let rejectLate!: (err: Error) => void
    api.resolveCloudSpacePaths
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValueOnce({ 'docs/retry.png': makeCloudFile('docs/retry.png') })
      .mockImplementationOnce(
        () =>
          new Promise<Record<string, CloudFile>>((_resolve, reject) => {
            rejectLate = reject
          })
      )

    scheduleSpacePathResolution(['docs/retry.png'])
    await settle()
    expect(getSpaceCacheEntry('docs/retry.png')).toEqual({ status: 'error' })

    retrySpacePath('docs/retry.png')
    await settle()
    expect(getSpaceCacheEntry('docs/retry.png')?.status).toBe('resolved')

    // Account reset performs a full clear (not stale-while-revalidate) and ignores late rejection.
    scheduleSpacePathResolution(['docs/in-flight.txt'])
    await vi.advanceTimersByTimeAsync(SPACE_RESOLVE_DEBOUNCE_MS)
    notifyAccountReset()
    expect(getSpaceCacheEntry('docs/retry.png')).toBeUndefined()
    expect(getSpaceCacheEntry('docs/in-flight.txt')).toBeUndefined()
    rejectLate(new Error('late error'))
    await vi.runAllTimersAsync()
    expect(getSpaceCacheEntry('docs/in-flight.txt')).toBeUndefined()
    warn.mockRestore()
  })
})
