import { reactive, ref } from 'vue'
import { useCloudSpaceStore } from '../stores/cloudSpaceStore'
import {
  commitCloudSpaceUploads,
  requestUploadPlan,
  UPLOAD_PLAN_BATCH,
  uploadCloudFile,
} from '../api/cloudSpaceApi'
import type { UploadPlanEntry, UploadPlanFile } from '../types'
import type { UploadItem } from '../lib/collectFiles'
import { md5Hex } from '../lib/hashFile'
import { runPool } from '../lib/pool'
import { normalizeApiError } from '@/shared/api/errors'
import { uploadToPresignedUrl } from '@/shared/api/fileUploadApi'
import { canUseProxy } from '@/shared/composables/useFileUpload'
import { sha256File } from '@/shared/lib/sha256'
import { isAgentsSpacePath } from '@/shared/uri/deliverableUri'

/** Parallel direct-to-storage PUTs; browsers cap ~6 connections per host. */
export const UPLOAD_CONCURRENCY = 6
const HASH_CONCURRENCY = 4

export interface UploadProgress {
  total: number
  uploaded: number
  skipped: number
  failed: number
  loadedBytes: number
  totalBytes: number
}

interface ItemProgress {
  reset: () => void
  complete: () => void
  fail: () => void
  onProgress: (loaded: number, wireTotal?: number) => void
}

interface StagedCommitItem {
  objectId: string
  tracker: ItemProgress
}

// C0 and C1 control characters, matching Go's unicode.IsControl.
const hasControlChar = (value: string) =>
  [...value].some((char) => {
    const code = char.codePointAt(0) ?? 0
    return code <= 0x1f || (code >= 0x7f && code <= 0x9f)
  })

// The File Space upload endpoint keeps UTF-8 paths and validates directories
// and segment lengths strictly (400 on invalid paths), but normalizes leaf
// filenames (trimming outer whitespace, stripping backslashes, replacing
// controls) and trims outer slashes on path. Browsers also escape `"` as `%22`
// in multipart filename headers without server-side unescaping. Refuse fallback
// when any of these would silently change the destination path.
const canFallbackToSpaceUpload = (leafName: string, destDir: string) => {
  if (!leafName || leafName === '.' || leafName === '..') return false
  if (
    leafName.trim() !== leafName ||
    leafName.includes('\\') ||
    leafName.includes('"') ||
    hasControlChar(leafName)
  ) {
    return false
  }
  if (destDir.startsWith('/') || destDir.endsWith('/')) return false
  return !isAgentsSpacePath(joinPath(destDir, leafName))
}

const splitRel = (rel: string) => {
  const i = rel.lastIndexOf('/')
  return i < 0 ? { dir: '', name: rel } : { dir: rel.slice(0, i), name: rel.slice(i + 1) }
}

const joinPath = (...parts: string[]) => parts.filter(Boolean).join('/')

/**
 * Uploads a set of files (optionally a whole folder tree) into the current
 * cloud directory. Files are hashed locally, diffed against storage in
 * batches via upload-plan, and PUT straight to storage in parallel; the
 * listing reloads once at the end.
 */
export function useFolderUpload(reload: () => Promise<void>) {
  const store = useCloudSpaceStore()
  const isUploading = ref(false)
  const progress = reactive<UploadProgress>({
    total: 0,
    uploaded: 0,
    skipped: 0,
    failed: 0,
    loadedBytes: 0,
    totalBytes: 0,
  })

  const createItemProgress = (size: number): ItemProgress => {
    let current = 0
    let failed = false
    const set = (next: number) => {
      if (failed) return
      const clamped = Math.max(0, Math.min(size, Math.floor(next)))
      if (clamped === current) return
      progress.loadedBytes += clamped - current
      current = clamped
    }
    return {
      reset: () => set(0),
      complete: () => set(size),
      fail: () => {
        if (failed) return
        set(0)
        failed = true
        progress.totalBytes = Math.max(0, progress.totalBytes - size)
      },
      onProgress: (loaded, wireTotal) => {
        const fileBytes =
          wireTotal && wireTotal > 0
            ? Math.round((Math.min(loaded, wireTotal) / wireTotal) * size)
            : loaded
        set(fileBytes)
      },
    }
  }

  const fallbackUpload = async (base: string, item: UploadItem, tracker: ItemProgress) => {
    const { dir, name } = splitRel(item.rel)
    const destDir = joinPath(base, dir)
    if (!canFallbackToSpaceUpload(name, destDir)) {
      throw new Error(`direct upload failed: ${item.rel}`)
    }
    tracker.reset()
    await uploadCloudFile(item.file, destDir || undefined, {
      filename: name,
      onProgress: tracker.onProgress,
    })
    tracker.complete()
  }

  const putLegacyOne = async (
    base: string,
    item: UploadItem,
    entry: UploadPlanEntry,
    tracker: ItemProgress
  ) => {
    const ct = entry.content_type || 'application/octet-stream'
    const putOpts = { onProgress: tracker.onProgress }
    try {
      await uploadToPresignedUrl(entry.upload_url as string, item.file, ct, putOpts)
      tracker.complete()
    } catch {
      tracker.reset()
      try {
        await uploadToPresignedUrl(entry.upload_url as string, item.file, ct, putOpts)
        tracker.complete()
      } catch {
        await fallbackUpload(base, item, tracker)
      }
    }
  }

  const putDirectOne = async (
    base: string,
    item: UploadItem,
    entry: UploadPlanEntry,
    tracker: ItemProgress
  ): Promise<'staged' | 'proxied'> => {
    const ct = entry.content_type || 'application/octet-stream'
    const putOpts = { headers: entry.headers, staged: true, onProgress: tracker.onProgress }
    try {
      await uploadToPresignedUrl(entry.upload_url as string, item.file, ct, putOpts)
      tracker.complete()
      return 'staged'
    } catch (firstErr) {
      const err1 = normalizeApiError(firstErr)
      if (!canUseProxy(err1, 'put')) throw err1
      tracker.reset()
      try {
        await uploadToPresignedUrl(entry.upload_url as string, item.file, ct, putOpts)
        tracker.complete()
        return 'staged'
      } catch (secondErr) {
        const err2 = normalizeApiError(secondErr)
        if (!canUseProxy(err2, 'put')) throw err2
        await fallbackUpload(base, item, tracker)
        return 'proxied'
      }
    }
  }

  const commitStagedBatch = async (items: StagedCommitItem[]) => {
    if (!items.length) return
    const objectIds = items.map((entry) => entry.objectId)
    try {
      await commitCloudSpaceUploads({ object_ids: objectIds })
      progress.uploaded += items.length
      return
    } catch {
      if (items.length === 1) {
        items[0]?.tracker.fail()
        progress.failed += 1
        return
      }
    }
    // Batch commit failed: commit individually so one bad object does not fail the rest.
    await runPool(items, UPLOAD_CONCURRENCY, async ({ objectId, tracker }) => {
      try {
        await commitCloudSpaceUploads({ object_ids: [objectId] })
        progress.uploaded++
      } catch {
        tracker.fail()
        progress.failed++
      }
    })
  }

  const hashBatch = async (batch: UploadItem[]): Promise<UploadPlanFile[]> => {
    const files: UploadPlanFile[] = batch.map((item) => ({
      rel: item.rel,
      size: item.file.size,
      content_type: item.file.type || undefined,
    }))
    await runPool(batch, HASH_CONCURRENCY, async (item, i) => {
      const target = files[i] as UploadPlanFile
      // An unreadable hash just means "always upload".
      target.md5 = await md5Hex(item.file)
      target.sha256 = await sha256File(item.file)
    })
    return files
  }

  const uploadBatch = async (base: string, batch: UploadItem[]) => {
    const trackers = batch.map((item) => createItemProgress(Math.max(0, item.file.size)))
    const files = await hashBatch(batch)
    let entries: UploadPlanEntry[]
    try {
      entries = (await requestUploadPlan(base, files)).files
    } catch {
      // Backend without upload-plan: per-file legacy path.
      await runPool(batch, UPLOAD_CONCURRENCY, async (item, i) => {
        const tracker = trackers[i] as ItemProgress
        try {
          await fallbackUpload(base, item, tracker)
          progress.uploaded++
        } catch {
          tracker.fail()
          progress.failed++
        }
      })
      return
    }
    const pending: Array<{ item: UploadItem; entry: UploadPlanEntry; tracker: ItemProgress }> = []
    entries.forEach((entry, i) => {
      const tracker = trackers[i] as ItemProgress
      if (entry.status === 'unchanged') {
        tracker.complete()
        progress.skipped++
      } else if (entry.status === 'upload' && entry.upload_url) {
        pending.push({ item: batch[i] as UploadItem, entry, tracker })
      } else {
        tracker.fail()
        progress.failed++
      }
    })
    // Flush staged direct objects in small chunks so progress advances smoothly
    // during large folder uploads while keeping commit requests batched.
    let commitChain = Promise.resolve()
    let stagedQueue: StagedCommitItem[] = []
    const flushStaged = () => {
      if (!stagedQueue.length) return
      const chunk = stagedQueue
      stagedQueue = []
      commitChain = commitChain.then(() => commitStagedBatch(chunk))
    }
    await runPool(pending, UPLOAD_CONCURRENCY, async ({ item, entry, tracker }) => {
      try {
        if (entry.object_id) {
          const outcome = await putDirectOne(base, item, entry, tracker)
          if (outcome === 'staged') {
            stagedQueue.push({ objectId: entry.object_id, tracker })
            if (stagedQueue.length >= UPLOAD_CONCURRENCY) flushStaged()
          } else {
            progress.uploaded++
          }
        } else {
          await putLegacyOne(base, item, entry, tracker)
          progress.uploaded++
        }
      } catch {
        tracker.fail()
        progress.failed++
      }
    })
    flushStaged()
    await commitChain
  }

  const uploadItems = async (items: UploadItem[]): Promise<UploadProgress> => {
    if (!items.length || isUploading.value) return { ...progress }
    isUploading.value = true
    const totalBytes = items.reduce((sum, item) => sum + Math.max(0, item.file.size), 0)
    Object.assign(progress, {
      total: items.length,
      uploaded: 0,
      skipped: 0,
      failed: 0,
      loadedBytes: 0,
      totalBytes,
    })
    const base = store.currentPath
    try {
      for (let i = 0; i < items.length; i += UPLOAD_PLAN_BATCH) {
        await uploadBatch(base, items.slice(i, i + UPLOAD_PLAN_BATCH))
      }
    } finally {
      isUploading.value = false
      if (progress.uploaded > 0) {
        store.page = 1
        await reload().catch(() => undefined)
      }
    }
    return { ...progress }
  }

  return { isUploading, progress, uploadItems }
}
