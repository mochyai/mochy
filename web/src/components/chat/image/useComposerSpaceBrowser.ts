import { computed, onBeforeUnmount, onScopeDispose, ref, watch } from 'vue'
import {
  cloudEntryKey,
  cloudFileContentUrl,
  fetchCloudFiles,
  type CloudFile,
} from '@/features/cloud-space'
import {
  fileSpaceLastBumpEvent,
  fileSpaceShowHidden,
  fileSpaceTreeRevision,
  isSpaceEntryVisible,
  sortSpaceEntries,
} from '@/components/cloud-space/fileSpaceState'
import { chatImageType, inferAttachmentMime } from '@/features/chat/utils/chatImages'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { t } from '@/shared/i18n'
import { onAccountReset } from '@/shared/lib/accountReset'
import { reconcileKeyedList } from '@/shared/lib/reconcileList'
import {
  createCoalescedSpaceRefresh,
  isSpaceDirectoryAffected,
  onSpaceChanged,
  type SpaceChangedEvent,
} from '@/shared/lib/spaceEvents'
import { isAgentsSpacePath } from '@/shared/uri/deliverableUri'
import { buildPickedAttachment, type SpacePickedAttachment } from './useComposerAttachments'

const isAgentsEntry = (entry: CloudFile): boolean => isAgentsSpacePath(entry.path)

const PAGE_SIZE = 100
const MAX_DIR_CACHE = 64
const SEARCH_DEBOUNCE_MS = 180

interface DirCacheEntry {
  entries: CloudFile[]
  rawLoaded: number
  total: number
}

const dirCache = new Map<string, DirCacheEntry>()
let rootPrefetchPromise: Promise<void> | null = null
let rootPrefetchVersion = 0
let cacheEpoch = 0

function nonAgentsEvent(event: SpaceChangedEvent): SpaceChangedEvent | null {
  if (!event.paths?.length) return event
  const paths = event.paths.filter((raw) => {
    const clean = raw.replace(/\/\.$|\/+$/g, '').replace(/^\/+/g, '')
    return !clean || !isAgentsSpacePath(clean)
  })
  return paths.length > 0 ? { paths } : null
}

function invalidateDirCache(event?: SpaceChangedEvent) {
  const scoped = event ? nonAgentsEvent(event) : {}
  if (!scoped) return
  if (!scoped.paths?.length) {
    dirCache.clear()
    rootPrefetchPromise = null
    rootPrefetchVersion += 1
    cacheEpoch += 1
    return
  }
  const rootCached = dirCache.get('')
  const rootHasFolder = rootCached
    ? (name: string) => rootCached.entries.some((f) => f.is_dir && f.name === name)
    : undefined
  if (isSpaceDirectoryAffected('', scoped, rootHasFolder)) {
    rootPrefetchPromise = null
    rootPrefetchVersion += 1
  }
  for (const [cachedPath, cachedEntry] of [...dirCache.entries()]) {
    const hasFolder = (name: string) => cachedEntry.entries.some((f) => f.is_dir && f.name === name)
    if (isSpaceDirectoryAffected(cachedPath, scoped, hasFolder)) {
      dirCache.delete(cachedPath)
    }
  }
}

function clearDirCache() {
  invalidateDirCache()
}

onAccountReset(clearDirCache)
onSpaceChanged(invalidateDirCache)

function writeDirCache(path: string, entry: DirCacheEntry) {
  if (dirCache.has(path)) {
    dirCache.delete(path)
  } else if (dirCache.size >= MAX_DIR_CACHE) {
    const oldest = dirCache.keys().next().value
    if (oldest !== undefined) dirCache.delete(oldest)
  }
  dirCache.set(path, entry)
}

export function primeComposerSpaceRoot(): void {
  if (dirCache.has('') || rootPrefetchPromise) return
  const version = rootPrefetchVersion
  rootPrefetchPromise = fetchCloudFiles(undefined, PAGE_SIZE, 0, '')
    .then((res) => {
      if (version !== rootPrefetchVersion) return
      const rawFiles = res.files ?? []
      const nextFiles = rawFiles.filter((entry) => !isAgentsEntry(entry))
      const nextTotal =
        typeof res.total === 'number' && Number.isFinite(res.total) ? res.total : nextFiles.length
      writeDirCache('', {
        entries: nextFiles,
        rawLoaded: rawFiles.length,
        total: nextTotal,
      })
    })
    .catch(() => {
      // Silent prefetch; opening the popover runs the normal load path and surfaces errors.
    })
    .finally(() => {
      if (version === rootPrefetchVersion) rootPrefetchPromise = null
    })
}

export const isSpaceEntryImage = (entry: CloudFile): boolean => {
  if (entry.is_dir) return false
  const mime = inferAttachmentMime({ type: entry.content_type || '', name: entry.name })
  return !!chatImageType({ type: mime, name: entry.name })
}

export const spaceEntryThumbUrl = (entry: CloudFile): string =>
  cloudFileContentUrl(cloudEntryKey(entry))

export const toSpacePickedAttachment = (entry: CloudFile): SpacePickedAttachment =>
  buildPickedAttachment({
    fileId: cloudEntryKey(entry),
    name: entry.name,
    contentType: entry.content_type,
    size: entry.size,
    spacePath: entry.path,
  })

export function useComposerSpaceBrowser(options: {
  open: () => boolean
  allowAnyFile: () => boolean
  maxImages: () => number
}) {
  const initialCache = dirCache.get('')
  const currentPath = ref('')
  const searchQuery = ref('')
  const committedPath = ref('')
  const committedQuery = ref('')
  const entries = ref<CloudFile[]>(initialCache?.entries ?? [])
  const rawLoadedCount = ref(initialCache?.rawLoaded ?? 0)
  const totalCount = ref(initialCache?.total ?? 0)
  const hasCommitted = ref(Boolean(initialCache))
  const isLoading = ref(false)
  const isLoadingMore = ref(false)
  const errorMessage = ref('')
  let requestSeq = 0
  let suppressSearchWatch = false
  let searchTimer: ReturnType<typeof setTimeout> | undefined

  const hasMore = computed(
    () =>
      hasCommitted.value &&
      !isLoading.value &&
      !errorMessage.value &&
      rawLoadedCount.value < totalCount.value
  )

  const breadcrumbs = computed(() => {
    const clean = currentPath.value.replace(/^\/+|\/+$/g, '')
    if (!clean) return []
    const parts = clean.split('/').filter(Boolean)
    return parts.map((name, index) => ({
      name,
      path: parts.slice(0, index + 1).join('/'),
    }))
  })

  const committedIsSearching = computed(() => Boolean(committedQuery.value))

  const isAdmissible = (entry: CloudFile): boolean => {
    if (!isSpaceEntryVisible(entry, fileSpaceShowHidden.value)) return false
    if (entry.is_dir) return true
    if (isSpaceEntryImage(entry)) return options.maxImages() > 0
    return options.allowAnyFile()
  }

  const visibleEntries = computed(() => {
    const isRoot = !committedPath.value && !committedQuery.value
    return sortSpaceEntries(entries.value.filter(isAdmissible), isRoot)
  })

  const imageEntries = computed(() =>
    options.maxImages() > 0 ? visibleEntries.value.filter(isSpaceEntryImage) : []
  )

  const folderEntries = computed(() => visibleEntries.value.filter((entry) => entry.is_dir))

  const fileEntries = computed(() =>
    visibleEntries.value.filter((entry) => !entry.is_dir && !isSpaceEntryImage(entry))
  )

  const selectableEntries = computed(() => visibleEntries.value.filter((entry) => !entry.is_dir))

  let isRefreshing = false

  const runLoad = async (
    targetPath: string,
    targetQuery: string,
    forceSpinner: boolean,
    silent = false
  ) => {
    const seq = ++requestSeq
    const epoch = cacheEpoch
    isRefreshing = true
    isLoadingMore.value = false
    if (!silent) {
      errorMessage.value = ''
    }
    // Only show a loading placeholder when nothing is committed yet (or on explicit reload),
    // keeping the current list height steady until the next view resolves.
    if (!silent && (forceSpinner || !hasCommitted.value)) {
      isLoading.value = true
    }

    const targetRawCount =
      silent &&
      hasCommitted.value &&
      committedPath.value === targetPath &&
      committedQuery.value === targetQuery
        ? Math.max(PAGE_SIZE, rawLoadedCount.value)
        : PAGE_SIZE

    try {
      const nextFiles: CloudFile[] = []
      const seen = new Set<string>()
      let offset = 0
      let nextTotal = 0

      while (offset < targetRawCount) {
        const res = await fetchCloudFiles(
          targetQuery || undefined,
          PAGE_SIZE,
          offset,
          targetQuery ? undefined : targetPath
        )
        if (seq !== requestSeq || epoch !== cacheEpoch) return
        const rawFiles = res.files ?? []
        for (const entry of rawFiles) {
          if (isAgentsEntry(entry)) continue
          const key = cloudEntryKey(entry) || entry.path
          if (seen.has(key)) continue
          seen.add(key)
          nextFiles.push(entry)
        }
        offset += rawFiles.length
        nextTotal =
          typeof res.total === 'number' && Number.isFinite(res.total) ? res.total : nextFiles.length
        if (rawFiles.length < PAGE_SIZE || offset >= nextTotal) break
      }
      if (!targetQuery) {
        writeDirCache(targetPath, {
          entries: nextFiles,
          rawLoaded: offset,
          total: nextTotal,
        })
      }
      const sameView =
        hasCommitted.value &&
        committedPath.value === targetPath &&
        committedQuery.value === targetQuery
      if (sameView) {
        entries.value = reconcileKeyedList(
          entries.value,
          nextFiles,
          (entry) => cloudEntryKey(entry) || entry.path
        )
      } else {
        entries.value = nextFiles
        committedPath.value = targetPath
        committedQuery.value = targetQuery
        hasCommitted.value = true
      }
      rawLoadedCount.value = offset
      totalCount.value = nextTotal
      errorMessage.value = ''
      isLoading.value = false
      isRefreshing = false
    } catch (error) {
      if (seq !== requestSeq || epoch !== cacheEpoch) return
      isLoading.value = false
      isLoadingMore.value = false
      isRefreshing = false
      if (!silent || !hasCommitted.value) {
        committedPath.value = targetPath
        committedQuery.value = targetQuery
        errorMessage.value = localizeApiErrorMessage(error, t('files.loadSpaceFailed'))
      }
    }
  }

  const loadMore = async () => {
    if (!hasMore.value || isLoading.value || isLoadingMore.value || isRefreshing) return
    const targetPath = committedPath.value
    const targetQuery = committedQuery.value
    const offset = rawLoadedCount.value
    const seq = requestSeq
    const epoch = cacheEpoch
    isLoadingMore.value = true
    try {
      const res = await fetchCloudFiles(
        targetQuery || undefined,
        PAGE_SIZE,
        offset,
        targetQuery ? undefined : targetPath
      )
      if (
        seq !== requestSeq ||
        epoch !== cacheEpoch ||
        rawLoadedCount.value !== offset ||
        committedPath.value !== targetPath ||
        committedQuery.value !== targetQuery
      ) {
        return
      }
      const rawFiles = res.files ?? []
      if (rawFiles.length === 0) {
        totalCount.value = rawLoadedCount.value
        if (!targetQuery) {
          writeDirCache(targetPath, {
            entries: entries.value,
            rawLoaded: rawLoadedCount.value,
            total: totalCount.value,
          })
        }
        return
      }
      // Advance by raw page count before .agents filtering so the next server offset stays aligned.
      const nextRawLoaded = offset + rawFiles.length
      const nextTotal =
        typeof res.total === 'number' && Number.isFinite(res.total)
          ? res.total
          : Math.max(totalCount.value, nextRawLoaded)
      const seen = new Set(entries.value.map((entry) => cloudEntryKey(entry) || entry.path))
      const appended: CloudFile[] = []
      for (const entry of rawFiles) {
        if (isAgentsEntry(entry)) continue
        const key = cloudEntryKey(entry) || entry.path
        if (seen.has(key)) continue
        seen.add(key)
        appended.push(entry)
      }
      const merged = appended.length > 0 ? [...entries.value, ...appended] : entries.value
      entries.value = merged
      rawLoadedCount.value = nextRawLoaded
      totalCount.value = nextTotal
      if (!targetQuery) {
        writeDirCache(targetPath, {
          entries: merged,
          rawLoaded: nextRawLoaded,
          total: nextTotal,
        })
      }
    } catch {
      // Keep already-loaded entries visible so the user can retry pagination.
    } finally {
      if (seq === requestSeq) {
        isLoadingMore.value = false
      }
    }
  }

  const spaceRefresh = createCoalescedSpaceRefresh(async () => {
    if (!options.open()) return
    await runLoad(currentPath.value, searchQuery.value.trim(), false, true)
  })

  const loadDirectory = (targetPath: string, targetQuery: string, forceSpinner = false) => {
    spaceRefresh.clearPending()
    const cached = !targetQuery && !forceSpinner ? dirCache.get(targetPath) : undefined
    if (cached) {
      entries.value = cached.entries
      committedPath.value = targetPath
      committedQuery.value = ''
      rawLoadedCount.value = cached.rawLoaded
      totalCount.value = cached.total
      hasCommitted.value = true
      isLoading.value = false
      isLoadingMore.value = false
      errorMessage.value = ''
      void runLoad(targetPath, '', false)
      return
    }
    void runLoad(targetPath, targetQuery, forceSpinner)
  }

  const isActiveViewAffected = (scoped: SpaceChangedEvent): boolean => {
    const activeQuery = searchQuery.value.trim()
    const activePath = currentPath.value
    // Search queries run globally across all non-.agents files regardless of currentPath.
    return activeQuery
      ? true
      : isSpaceDirectoryAffected(
          activePath,
          scoped,
          hasCommitted.value && committedPath.value === activePath && !committedQuery.value
            ? (name: string) => entries.value.some((f) => f.is_dir && f.name === name)
            : undefined
        )
  }

  watch(fileSpaceTreeRevision, () => {
    const event = fileSpaceLastBumpEvent.value
    invalidateDirCache(event)
    if (!options.open()) return
    const scoped = nonAgentsEvent(event)
    if (scoped && isActiveViewAffected(scoped)) {
      loadDirectory(currentPath.value, searchQuery.value.trim(), false)
    }
  })

  const unsubscribeSpaceChanged = onSpaceChanged((event) => {
    if (!options.open()) return
    const scoped = nonAgentsEvent(event)
    if (scoped && isActiveViewAffected(scoped)) {
      spaceRefresh.trigger()
    }
  })

  onScopeDispose(() => {
    unsubscribeSpaceChanged()
    spaceRefresh.dispose()
  })

  watch(
    () => options.open(),
    (isOpen) => {
      clearTimeout(searchTimer)
      if (!isOpen) {
        spaceRefresh.clearPending()
        requestSeq += 1
        isRefreshing = false
        isLoadingMore.value = false
        return
      }
      loadDirectory(currentPath.value, searchQuery.value.trim(), false)
    },
    { immediate: true }
  )

  watch(searchQuery, () => {
    clearTimeout(searchTimer)
    if (suppressSearchWatch) {
      suppressSearchWatch = false
      return
    }
    if (!options.open()) return
    const q = searchQuery.value.trim()
    if (!q) {
      loadDirectory(currentPath.value, '', false)
      return
    }
    searchTimer = setTimeout(() => {
      loadDirectory(currentPath.value, q, false)
    }, SEARCH_DEBOUNCE_MS)
  })

  onBeforeUnmount(() => {
    clearTimeout(searchTimer)
    requestSeq += 1
    isRefreshing = false
    isLoadingMore.value = false
  })

  const enterFolder = (path: string) => {
    const clean = path.replace(/^\/+|\/+$/g, '')
    clearTimeout(searchTimer)
    if (searchQuery.value !== '') {
      suppressSearchWatch = true
      searchQuery.value = ''
    }
    currentPath.value = clean
    errorMessage.value = ''
    if (options.open()) {
      loadDirectory(clean, '', false)
    }
  }

  return {
    currentPath,
    committedPath,
    committedQuery,
    committedIsSearching,
    searchQuery,
    breadcrumbs,
    imageEntries,
    folderEntries,
    fileEntries,
    selectableEntries,
    totalCount,
    isLoading,
    isLoadingMore,
    hasMore,
    errorMessage,
    enterFolder,
    loadMore,
    reload: () => loadDirectory(currentPath.value, searchQuery.value.trim(), true),
  }
}
