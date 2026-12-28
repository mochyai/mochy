import { reactive, watch } from 'vue'
import { onAccountReset } from '@/shared/lib/accountReset'
import { resolveCloudSpacePaths, type CloudFile } from '@/features/cloud-space'
import { fileSpaceTreeRevision } from '@/components/cloud-space/fileSpaceState'

// References a reply names in a burst (a stream writing several) are asked for together.
export const SPACE_RESOLVE_DEBOUNCE_MS = 120

export interface SpaceCacheEntry {
  status: 'pending' | 'resolved' | 'missing' | 'error'
  file?: CloudFile
  stale?: boolean
}

let spaceCacheEpoch = 0
let spaceBatchAbort = new AbortController()
let spaceBatchTimer: ReturnType<typeof setTimeout> | undefined
const spaceCache = reactive(new Map<string, SpaceCacheEntry>())
const queuedSpacePaths = new Set<string>()

function abortPendingBatch() {
  spaceCacheEpoch += 1
  spaceBatchAbort.abort()
  spaceBatchAbort = new AbortController()
  if (spaceBatchTimer !== undefined) {
    clearTimeout(spaceBatchTimer)
    spaceBatchTimer = undefined
  }
  queuedSpacePaths.clear()
}

function clearSpacePathCache() {
  abortPendingBatch()
  spaceCache.clear()
}

// Stale-while-revalidate: preserve resolved entries across File Space writes so
// images and file cards stay interactive while a fresh batch check runs in the background.
function markSpacePathCacheStale() {
  abortPendingBatch()
  for (const [path, entry] of [...spaceCache.entries()]) {
    if (entry.status === 'pending') {
      spaceCache.delete(path)
    } else {
      spaceCache.set(path, { ...entry, stale: true })
    }
  }
}

onAccountReset(clearSpacePathCache)
watch(fileSpaceTreeRevision, markSpacePathCacheStale)

export function getSpaceCacheEntry(path: string): SpaceCacheEntry | undefined {
  return spaceCache.get(path)
}

export function needsSpacePathFetch(path: string): boolean {
  const entry = spaceCache.get(path)
  return !entry || Boolean(entry.stale)
}

export function scheduleSpacePathResolution(paths: readonly string[]): void {
  let added = false
  for (const path of paths) {
    if (queuedSpacePaths.has(path)) continue
    const existing = spaceCache.get(path)
    if (existing && !existing.stale) continue
    queuedSpacePaths.add(path)
    if (existing) {
      spaceCache.set(path, { ...existing, stale: false })
    } else {
      spaceCache.set(path, { status: 'pending' })
    }
    added = true
  }
  if (!added || spaceBatchTimer !== undefined) return
  const epoch = spaceCacheEpoch
  const signal = spaceBatchAbort.signal
  spaceBatchTimer = setTimeout(() => {
    spaceBatchTimer = undefined
    const batch = [...queuedSpacePaths]
    queuedSpacePaths.clear()
    if (!batch.length || epoch !== spaceCacheEpoch) return
    void resolveCloudSpacePaths(batch, signal)
      .then((resolved) => {
        if (epoch !== spaceCacheEpoch || signal.aborted) return
        for (const path of batch) {
          const entry = resolved[path]
          if (entry && !entry.is_dir) {
            spaceCache.set(path, { status: 'resolved', file: entry })
          } else {
            spaceCache.set(path, { status: 'missing' })
          }
        }
      })
      .catch((error) => {
        if (epoch !== spaceCacheEpoch || signal.aborted) return
        for (const path of batch) {
          const prev = spaceCache.get(path)
          if (prev?.status === 'resolved' && prev.file) {
            spaceCache.set(path, { status: 'resolved', file: prev.file })
          } else {
            spaceCache.set(path, { status: 'error' })
          }
        }
        console.warn('[chat] resolving File Space paths failed', error)
      })
  }, SPACE_RESOLVE_DEBOUNCE_MS)
}

export function retrySpacePath(spacePath: string): void {
  spaceCache.delete(spacePath)
  queuedSpacePaths.delete(spacePath)
  scheduleSpacePathResolution([spacePath])
}
