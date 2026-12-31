<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, onUpdated, ref, watch } from 'vue'
import { BookOpenText, Folder, FolderOpen, Home, Loader2, Search, X, Zap } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { cloudEntryKey, fetchCloudFiles, type CloudFile } from '@/features/cloud-space'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import {
  createCoalescedSpaceRefresh,
  isSpaceDirectoryAffected,
  onSpaceChanged,
  type SpaceChangedEvent,
} from '@/shared/lib/spaceEvents'
import { reconcileKeyedList } from '@/shared/lib/reconcileList'
import { springDriver } from '@/shared/motion/springAnimate'
import FileSpaceModals from './FileSpaceModals.vue'
import FileSpaceTreeBranch from './FileSpaceTreeBranch.vue'
import FileSpaceTreeContextMenu from './FileSpaceTreeContextMenu.vue'
import FileSpaceTreeFileRow from './FileSpaceTreeFileRow.vue'
import { useFileSpaceActions } from './useFileSpaceActions'
import {
  fileSpaceLastBumpEvent,
  fileSpaceShowHidden,
  fileSpaceTreeRevision,
  fileSpaceUploading,
  formatSpaceUri,
  getAgentSpaceKind,
  isHiddenSegment,
  isSpaceEntryVisible,
  normalizeSpacePath,
  sortSpaceEntries,
  splitSpacePath,
  toggleFileSpaceHidden,
} from './fileSpaceState'

const props = withDefaults(
  defineProps<{
    activePath?: string
    activeFileId?: string | null
    collapsed?: boolean
    inactive?: boolean
    embedded?: boolean
    fullBleed?: boolean
    inChat?: boolean
  }>(),
  {
    activePath: '',
    activeFileId: null,
    collapsed: false,
    inactive: false,
    embedded: false,
    fullBleed: false,
    inChat: false,
  }
)

const emit = defineEmits<{
  select: [path: string]
  openManager: [path: string]
  previewFile: [file: CloudFile]
  quoteFile: [file: CloudFile]
}>()

const { t } = useI18n()
const normalizedActivePath = computed(() => normalizeSpacePath(props.activePath))
const activeAgentKind = computed(() => getAgentSpaceKind(normalizedActivePath.value))

const tree = ref<HTMLElement>()
const selectedRow = () => tree.value?.querySelector<HTMLElement>('[aria-current="page"]')
let previousRow: HTMLElement | undefined
const slip = ref<HTMLElement>()
const hideSlip = () => {
  if (slip.value) slip.value.hidden = true
}
const positionSlip = ({ x = 0, y = 0 }: Record<string, number>) => {
  const el = slip.value
  if (!el) return
  el.style.left = `${x}px`
  el.style.transform = `translateY(${y}px)`
}
const highlight = springDriver(positionSlip, {
  motion: 'layout',
  from: { x: 0, y: 0 },
  onRest: hideSlip,
})

watch(normalizedActivePath, () => {
  previousRow = selectedRow() ?? previousRow
})
// The row can arrive after its ancestors load. Keep the moving surface outside
// their clipped folds and hand the selection back to the row at rest.
onUpdated(() => {
  const scroller = tree.value
  const el = slip.value
  if (!previousRow || !scroller || !el) return
  const row = selectedRow()
  if (!row) return
  const old = previousRow
  previousRow = undefined
  if (old === row) return
  const origin = scroller.getBoundingClientRect()
  const target = row.getBoundingClientRect()
  const source = old.getBoundingClientRect()
  if (
    !source.height ||
    !target.height ||
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  ) {
    highlight.stop()
    hideSlip()
    return
  }
  const point = (rect: DOMRect) => ({
    x: rect.left - origin.left + scroller.scrollLeft,
    y: rect.top - origin.top + scroller.scrollTop,
  })
  const start = highlight.running ? highlight.state().at : point(source)
  el.style.height = `${target.height}px`
  el.style.right = `${origin.right - target.right}px`
  el.hidden = false
  positionSlip(start)
  highlight.to(point(target), start)
})
onBeforeUnmount(() => highlight.stop())

const rootEntries = ref<CloudFile[]>([])
const loadingRoot = ref(false)
const expandedPaths = ref<Record<string, boolean>>({})
const childrenByPath = ref<Record<string, CloudFile[]>>({})

const searchQuery = ref('')
const searchResults = ref<CloudFile[]>([])
const searching = ref(false)
const searchError = ref('')
let searchTimer: ReturnType<typeof setTimeout> | undefined
let searchSeq = 0

const TREE_PAGE_LIMIT = 100
const TREE_MAX_PAGES = 50
const directoryGenerations = new Map<string, number>()

interface DirectoryFetchResult {
  norm: string
  gen: number
  files: CloudFile[]
}

const fetchDirectoryChildren = async (path: string): Promise<DirectoryFetchResult | null> => {
  const norm = normalizeSpacePath(path)
  const gen = (directoryGenerations.get(norm) ?? 0) + 1
  directoryGenerations.set(norm, gen)
  try {
    const allFiles: CloudFile[] = []
    let offset = 0
    for (let page = 0; page < TREE_MAX_PAGES; page += 1) {
      const res = await fetchCloudFiles(undefined, TREE_PAGE_LIMIT, offset, norm || undefined)
      if (directoryGenerations.get(norm) !== gen) return null
      allFiles.push(...res.files)
      const received = res.files.length
      if (received === 0) break
      offset += received
      if (offset >= res.total) break
    }
    if (directoryGenerations.get(norm) !== gen) return null
    return { norm, gen, files: allFiles }
  } catch {
    // Keep last loaded tree state on transient errors.
    return null
  }
}

const commitRootEntries = (files: CloudFile[]) => {
  rootEntries.value = reconcileKeyedList(
    rootEntries.value,
    sortSpaceEntries(files, true),
    (f) => f.path
  )
}

const commitDirectoryResults = (results: ReadonlyArray<DirectoryFetchResult | null>) => {
  let nextChildren: Record<string, CloudFile[]> | null = null
  for (const result of results) {
    if (!result || directoryGenerations.get(result.norm) !== result.gen) continue
    if (!result.norm) {
      commitRootEntries(result.files)
      continue
    }
    const base = nextChildren ?? childrenByPath.value
    const existing = base[result.norm]
    if (existing) {
      const reconciled = reconcileKeyedList(existing, result.files, (f) => f.path)
      if (reconciled === existing) continue
      if (!nextChildren) nextChildren = { ...childrenByPath.value }
      nextChildren[result.norm] = reconciled
    } else {
      if (!nextChildren) nextChildren = { ...childrenByPath.value }
      nextChildren[result.norm] = result.files
    }
  }
  if (nextChildren) {
    childrenByPath.value = nextChildren
  }
}

const loadDirectoryChildren = async (path: string) => {
  commitDirectoryResults([await fetchDirectoryChildren(path)])
}

let initialRootLoaded = false

const loadRootTree = async () => {
  loadingRoot.value = true
  try {
    await loadDirectoryChildren('')
  } finally {
    initialRootLoaded = true
    loadingRoot.value = false
    spaceRefresh.flushIfPending()
  }
}

const runSearch = async (query: string, options?: { silent?: boolean }) => {
  const silent = Boolean(options?.silent)
  const seq = ++searchSeq
  const trimmed = query.trim()
  if (!trimmed) {
    searching.value = false
    searchError.value = ''
    searchResults.value = []
    return
  }
  if (!silent) {
    searching.value = true
    searchError.value = ''
  }
  try {
    const res = await fetchCloudFiles(trimmed, 50, 0)
    if (seq !== searchSeq) return
    const nextResults = (res.files ?? []).filter((f) => !f.is_dir)
    searchResults.value = reconcileKeyedList(searchResults.value, nextResults, (f) => f.path)
    searchError.value = ''
  } catch (error) {
    if (seq === searchSeq && !silent) {
      searchResults.value = []
      searchError.value = localizeApiErrorMessage(error, t('files.searchFailedRetry'))
    }
  } finally {
    if (seq === searchSeq) searching.value = false
  }
}

watch(searchQuery, (val) => {
  clearTimeout(searchTimer)
  if (!val.trim()) {
    searchSeq += 1
    searching.value = false
    searchError.value = ''
    searchResults.value = []
    return
  }
  searchTimer = setTimeout(() => {
    void runSearch(val)
  }, 200)
})

const isExpandedVisible = (path: string): boolean => {
  if (path === '') return true
  const segs = splitSpacePath(path)
  for (let i = 1; i <= segs.length; i++) {
    if (!expandedPaths.value[segs.slice(0, i).join('/')]) return false
  }
  return true
}

const handleToggleFolder = async (path: string) => {
  const norm = normalizeSpacePath(path)
  const next = !expandedPaths.value[norm]
  expandedPaths.value = { ...expandedPaths.value, [norm]: next }
  if (!next) return
  const toFetch: string[] = []
  const candidates = [
    norm,
    ...Object.entries(expandedPaths.value)
      .filter(
        ([candidate, open]) =>
          open && candidate.startsWith(`${norm}/`) && isExpandedVisible(candidate)
      )
      .map(([candidate]) => candidate),
  ]
  for (const dir of candidates) {
    if (!childrenByPath.value[dir] || dirtyAll || dirtyDirs.has(dir)) {
      toFetch.push(dir)
      dirtyDirs.delete(dir)
    }
  }
  if (toFetch.length > 0) {
    commitDirectoryResults(await Promise.all(toFetch.map((dir) => fetchDirectoryChildren(dir))))
  }
}

// Expand ancestor folders automatically when navigating deep into a path.
watch(
  normalizedActivePath,
  (path) => {
    const segs = splitSpacePath(path)
    if (segs.length <= 1) return
    const nextExpanded = { ...expandedPaths.value }
    for (let i = 1; i < segs.length; i++) {
      const ancestor = segs.slice(0, i).join('/')
      nextExpanded[ancestor] = true
      if (!childrenByPath.value[ancestor]) {
        void loadDirectoryChildren(ancestor)
      }
    }
    expandedPaths.value = nextExpanded
  },
  { immediate: true }
)

let dirtyAll = false
const dirtyDirs = new Set<string>()
let dirtySearch = false

const hasFolderIn = (dir: string): ((name: string) => boolean) | undefined => {
  const list =
    dir === '' ? (initialRootLoaded ? rootEntries.value : undefined) : childrenByPath.value[dir]
  if (!list) return undefined
  return (name: string) => list.some((f) => f.is_dir && f.name === name)
}

const refreshTreeSilently = async () => {
  const refreshAll = dirtyAll
  const snapshotDirtyDirs = new Set(dirtyDirs)
  const shouldRefreshSearch = dirtySearch && Boolean(searchQuery.value.trim())

  dirtyAll = false
  dirtyDirs.clear()
  dirtySearch = false

  const dirsToRefresh: string[] = []
  const dirsToEvict: string[] = []
  if (refreshAll) {
    dirsToRefresh.push('')
    for (const [p, open] of Object.entries(expandedPaths.value)) {
      if (open && isExpandedVisible(p)) dirsToRefresh.push(p)
    }
    for (const cachedPath of Object.keys(childrenByPath.value)) {
      if (!isExpandedVisible(cachedPath)) dirsToEvict.push(cachedPath)
    }
  } else {
    for (const dir of snapshotDirtyDirs) {
      if (isExpandedVisible(dir)) {
        dirsToRefresh.push(dir)
      } else if (dir in childrenByPath.value) {
        dirsToEvict.push(dir)
      }
    }
  }

  if (dirsToEvict.length > 0) {
    const next = { ...childrenByPath.value }
    for (const dir of dirsToEvict) {
      delete next[dir]
    }
    childrenByPath.value = next
  }

  const fetchTasks = dirsToRefresh.map((dir) => fetchDirectoryChildren(dir))
  const searchTask = shouldRefreshSearch ? runSearch(searchQuery.value, { silent: true }) : null

  const [dirResults] = await Promise.all([Promise.all(fetchTasks), searchTask])
  commitDirectoryResults(dirResults)
}

const isTreeActive = computed(() => !props.collapsed && !props.inactive)

const spaceRefresh = createCoalescedSpaceRefresh(refreshTreeSilently, {
  canRun: () => initialRootLoaded && isTreeActive.value && !fileSpaceUploading.value,
})

const recordSpaceChange = (event: SpaceChangedEvent, immediate: boolean) => {
  if (!event.paths?.length) {
    dirtyAll = true
    dirtyDirs.clear()
  } else if (!dirtyAll) {
    const candidates = new Set<string>(['', ...Object.keys(childrenByPath.value)])
    for (const [path, open] of Object.entries(expandedPaths.value)) {
      if (open) candidates.add(path)
    }
    for (const dir of candidates) {
      if (isSpaceDirectoryAffected(dir, event, hasFolderIn(dir))) {
        dirtyDirs.add(dir)
      }
    }
  }
  if (searchQuery.value.trim()) {
    dirtySearch = true
  }
  if (dirtyAll || dirtyDirs.size > 0 || dirtySearch) {
    if (immediate) {
      spaceRefresh.triggerImmediate()
    } else {
      spaceRefresh.trigger()
    }
  }
}

const unsubscribeSpaceChanged = onSpaceChanged((event) => {
  recordSpaceChange(event, false)
})

watch([isTreeActive, fileSpaceUploading], ([active, uploading]) => {
  if (!active) return
  if (!initialRootLoaded) {
    if (!loadingRoot.value) void loadRootTree()
    return
  }
  if (!uploading) {
    spaceRefresh.flushIfPending()
  }
})

watch(fileSpaceTreeRevision, () => {
  recordSpaceChange(fileSpaceLastBumpEvent.value, true)
})

// Finder-style Cmd+Shift+. / Ctrl+Shift+. shortcut toggles hidden dot-entries.
const handleKeydown = (e: KeyboardEvent) => {
  // Shift turns '.' into '>' (or '<' on some layouts), so the physical key is the reliable match.
  if ((e.metaKey || e.ctrlKey) && e.shiftKey && (e.key === '.' || e.code === 'Period')) {
    e.preventDefault()
    toggleFileSpaceHidden()
  }
}

onMounted(() => {
  if (isTreeActive.value) {
    void loadRootTree()
  }
  window.addEventListener('keydown', handleKeydown)
})

onBeforeUnmount(() => {
  unsubscribeSpaceChanged()
  spaceRefresh.dispose()
  clearTimeout(searchTimer)
  window.removeEventListener('keydown', handleKeydown)
})

const visibleRootFolders = computed(() =>
  rootEntries.value.filter((f) => f.is_dir && !isHiddenSegment(f.name))
)

const visibleRootFiles = computed(() =>
  rootEntries.value.filter(
    (f) => !f.is_dir && (fileSpaceShowHidden.value || !isHiddenSegment(f.name))
  )
)

const hiddenRootFolders = computed(() =>
  fileSpaceShowHidden.value
    ? rootEntries.value.filter((f) => f.is_dir && isHiddenSegment(f.name))
    : []
)

const visibleSearchResults = computed(() =>
  searchResults.value.filter((entry) => isSpaceEntryVisible(entry, fileSpaceShowHidden.value))
)

const contextMenu = ref<{ entry: CloudFile; x: number; y: number } | null>(null)
const menuEntryId = ref<string | null>(null)

const {
  moveTarget,
  moveMode,
  moving,
  moveError,
  deleteTarget,
  deleting,
  deleteImpact,
  impactLoading,
  impactError,
  impactDrifted,
  openMoveModal,
  confirmMove,
  openDeleteModal,
  closeDeleteModal,
  confirmDelete,
  downloadEntry,
} = useFileSpaceActions({
  menuEntryId,
})

const openContextMenu = (payload: { entry: CloudFile; x: number; y: number }) => {
  if (tree.value && document.getSelection()?.containsNode(tree.value, true)) {
    document.getSelection()?.removeAllRanges()
  }
  contextMenu.value = payload
  menuEntryId.value = payload.entry.id
}

const closeContextMenu = () => {
  contextMenu.value = null
  menuEntryId.value = null
}

const copyEntryPath = async (entry: CloudFile) => {
  try {
    await navigator.clipboard.writeText(formatSpaceUri(entry.path))
  } catch {
    // Clipboard access may be restricted.
  }
}

const contextMenuFolderExpanded = computed(() => {
  const entry = contextMenu.value?.entry
  if (!entry?.is_dir) return false
  return Boolean(expandedPaths.value[normalizeSpacePath(entry.path)])
})
</script>

<template>
  <div
    class="file-space-master flex h-full min-h-0 flex-col overflow-hidden"
    :class="{ 'items-center': collapsed }"
    data-testid="file-space-master-tree"
  >
    <!-- Header -->
    <div
      class="shrink-0 md:pt-2"
      :style="fullBleed ? { paddingTop: 'env(safe-area-inset-top)' } : undefined"
    >
      <div class="flex h-[52px] items-center justify-between gap-2 px-3 md:px-2">
        <h1 v-if="!collapsed" class="text-lg font-medium text-ink">{{ t('files.title') }}</h1>
        <Folder v-else :size="18" class="mx-auto text-ink-2" aria-hidden="true" />
        <button
          v-if="!collapsed && inChat"
          type="button"
          class="open-manager-btn inline-flex h-8 shrink-0 items-center gap-1 rounded-md px-2 text-xs text-ink-2 transition-colors hover:bg-fill-1 hover:text-ink"
          :title="t('files.openFullManagerTitle')"
          :aria-label="t('files.openManagerAria')"
          data-testid="open-file-manager-btn"
          @click="emit('openManager', normalizedActivePath)"
        >
          <FolderOpen :size="14" aria-hidden="true" />
          <span>{{ t('files.manageShort') }}</span>
        </button>
      </div>

      <!-- Compact search input -->
      <div v-if="!collapsed" class="px-2 pb-2 md:px-1">
        <div class="master-search surface-input flex items-center gap-1.5 rounded-md px-2.5 py-1.5">
          <Search :size="14" class="shrink-0 text-ink-3" aria-hidden="true" />
          <input
            v-model="searchQuery"
            type="search"
            class="min-w-0 flex-1 border-0 bg-transparent text-xs text-ink placeholder:text-ink-3 focus:outline-none"
            :placeholder="t('files.searchFilesPlaceholder')"
            :aria-label="t('files.searchSpaceAria')"
            data-testid="master-tree-search"
          />
          <button
            v-if="searchQuery"
            type="button"
            class="grid h-4 w-4 shrink-0 place-items-center rounded text-ink-3 hover:text-ink"
            :aria-label="t('files.clearSearchAria')"
            @click="searchQuery = ''"
          >
            <X :size="12" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>

    <!-- Scrollable tree or search results -->
    <div
      ref="tree"
      class="master-scroll relative isolate min-h-0 flex-1 overflow-y-auto px-2 md:px-0 pb-4"
    >
      <span
        ref="slip"
        class="selection-slip pointer-events-none absolute top-0 -z-10 rounded-md"
        hidden
        aria-hidden="true"
      />
      <!-- Search results mode -->
      <section
        v-if="!collapsed && searchQuery.trim()"
        class="master-section"
        :aria-label="t('files.searchResultsAria')"
      >
        <div v-if="searching" class="flex justify-center py-6" role="status">
          <Loader2 :size="16" class="animate-spin text-ink-3" aria-hidden="true" />
        </div>
        <div
          v-else-if="searchError"
          class="px-3 py-6 text-center text-xs text-danger-ink"
          role="alert"
        >
          <p>{{ searchError }}</p>
          <button
            type="button"
            class="mt-2 rounded-md bg-fill-1 px-2.5 py-1 text-ink-2 hover:bg-fill-2 hover:text-ink"
            @click="void runSearch(searchQuery)"
          >
            {{ t('files.retry') }}
          </button>
        </div>
        <div
          v-else-if="visibleSearchResults.length === 0"
          class="px-3 py-6 text-center text-xs text-ink-3"
        >
          {{ t('env.noMatchingFiles') }}
        </div>
        <div v-else class="master-list">
          <FileSpaceTreeFileRow
            v-for="file in visibleSearchResults"
            :key="file.path"
            :entry="file"
            :selected="activeFileId === cloudEntryKey(file)"
            :subtitle="file.path"
            :icon-size="15"
            row-test-id="tree-search-file-row"
            @preview="(f) => emit('previewFile', f)"
            @quote="(f) => emit('quoteFile', f)"
            @contextmenu="openContextMenu"
          />
        </div>
      </section>

      <!-- Default tree mode -->
      <template v-else>
        <!-- Section 1: Unix-home root directory & file tree -->
        <section class="master-section" :aria-label="t('files.locationsAria')">
          <div v-if="!collapsed" class="master-section-head">
            <span class="master-section-title">{{ t('files.locationsTitle') }}</span>
            <span class="font-mono text-meta text-ink-3">space:/</span>
          </div>

          <div class="master-list">
            <div v-if="!inChat" class="flex items-center gap-0.5">
              <span v-if="!collapsed" class="w-11 md:w-5 shrink-0" aria-hidden="true" />
              <button
                type="button"
                class="nav-row flex min-h-11 md:min-h-8 min-w-0 flex-1 items-center gap-2 rounded-md px-2.5 text-left"
                :class="{
                  'nav-selected': normalizedActivePath === '',
                  'justify-center': collapsed,
                }"
                :aria-current="normalizedActivePath === '' ? 'page' : undefined"
                title="space:/"
                @click="emit('select', '')"
              >
                <Home :size="17" class="nav-icon shrink-0 text-ink-3" aria-hidden="true" />
                <span v-if="!collapsed" class="min-w-0 flex-1 truncate text-sm">{{
                  t('files.homeDir')
                }}</span>
                <span v-if="!collapsed" class="font-mono text-meta text-ink-3">/</span>
              </button>
            </div>

            <div
              v-if="loadingRoot && !rootEntries.length"
              class="flex justify-center py-6"
              role="status"
            >
              <Loader2 :size="16" class="animate-spin text-ink-3" aria-hidden="true" />
            </div>

            <template v-else-if="!collapsed">
              <FileSpaceTreeBranch
                v-for="folder in visibleRootFolders"
                :key="folder.path"
                :folder="folder"
                :depth="0"
                :active-path="normalizedActivePath"
                :active-file-id="activeFileId"
                :expanded-paths="expandedPaths"
                :children-by-path="childrenByPath"
                :show-hidden="fileSpaceShowHidden"
                :in-chat="inChat"
                @select="(p) => emit('select', p)"
                @toggle="handleToggleFolder"
                @preview-file="(f) => emit('previewFile', f)"
                @quote-file="(f) => emit('quoteFile', f)"
                @context-menu-entry="openContextMenu"
              />

              <FileSpaceTreeFileRow
                v-for="file in visibleRootFiles"
                :key="file.path"
                :entry="file"
                :selected="activeFileId === cloudEntryKey(file)"
                :icon-size="15"
                row-class="pl-5"
                @preview="(f) => emit('previewFile', f)"
                @quote="(f) => emit('quoteFile', f)"
                @contextmenu="openContextMenu"
              />
            </template>
          </div>
        </section>

        <!-- Section 2: Dedicated Memories & Skills shortcuts (always visible, orthogonal to hidden-files toggle) -->
        <section
          class="master-section"
          :aria-label="t('files.memoriesAndSkills')"
          data-testid="file-space-agent-shortcuts"
        >
          <div v-if="!collapsed" class="master-section-head">
            <span class="master-section-title">{{ t('files.memoriesAndSkills') }}</span>
            <span class="font-mono text-meta text-ink-3">/.agents</span>
          </div>

          <div class="master-list">
            <button
              type="button"
              class="nav-row flex min-h-11 md:min-h-8 w-full items-center gap-2.5 rounded-md px-2.5 text-left"
              :class="{
                'nav-selected': !inChat && activeAgentKind === 'memories',
                'justify-center': collapsed,
              }"
              :aria-current="!inChat && activeAgentKind === 'memories' ? 'page' : undefined"
              title="space:/.agents/memories"
              data-testid="shortcut-memories"
              @click="emit('select', '.agents/memories')"
            >
              <BookOpenText
                :size="17"
                class="shrink-0"
                :class="
                  !inChat && activeAgentKind === 'memories' ? 'text-accent-ink' : 'text-ink-2'
                "
                aria-hidden="true"
              />
              <span v-if="!collapsed" class="min-w-0 flex-1 truncate text-sm text-ink">{{
                t('files.memories')
              }}</span>
            </button>

            <button
              type="button"
              class="nav-row flex min-h-11 md:min-h-8 w-full items-center gap-2.5 rounded-md px-2.5 text-left"
              :class="{
                'nav-selected': !inChat && activeAgentKind === 'skills',
                'justify-center': collapsed,
              }"
              :aria-current="!inChat && activeAgentKind === 'skills' ? 'page' : undefined"
              title="space:/.agents/skills"
              data-testid="shortcut-skills"
              @click="emit('select', '.agents/skills')"
            >
              <Zap
                :size="17"
                class="shrink-0"
                :class="!inChat && activeAgentKind === 'skills' ? 'text-accent-ink' : 'text-ink-2'"
                aria-hidden="true"
              />
              <span v-if="!collapsed" class="min-w-0 flex-1 truncate text-sm text-ink">{{
                t('files.skills')
              }}</span>
            </button>
          </div>
        </section>

        <!-- Section 3: Hidden root directories (shown only when show hidden files is ON) -->
        <section
          v-if="!collapsed && hiddenRootFolders.length > 0"
          class="master-section"
          :aria-label="t('files.hiddenDirs')"
          data-testid="file-space-hidden-dirs"
        >
          <div class="master-section-head">
            <span class="master-section-title">{{ t('files.hiddenDirs') }}</span>
            <span class="font-mono text-meta text-ink-3">{{ t('files.dotPrefix') }}</span>
          </div>

          <div class="master-list">
            <FileSpaceTreeBranch
              v-for="folder in hiddenRootFolders"
              :key="folder.path"
              :folder="folder"
              :depth="0"
              :active-path="normalizedActivePath"
              :active-file-id="activeFileId"
              :expanded-paths="expandedPaths"
              :children-by-path="childrenByPath"
              :show-hidden="fileSpaceShowHidden"
              :in-chat="inChat"
              @select="(p) => emit('select', p)"
              @toggle="handleToggleFolder"
              @preview-file="(f) => emit('previewFile', f)"
              @quote-file="(f) => emit('quoteFile', f)"
              @context-menu-entry="openContextMenu"
            />
          </div>
        </section>
      </template>
    </div>

    <FileSpaceTreeContextMenu
      :entry="contextMenu?.entry ?? null"
      :x="contextMenu?.x ?? 0"
      :y="contextMenu?.y ?? 0"
      :in-chat="inChat"
      :expanded="contextMenuFolderExpanded"
      @close="closeContextMenu"
      @preview="(entry) => emit('previewFile', entry)"
      @quote="(entry) => emit('quoteFile', entry)"
      @download="(entry) => void downloadEntry(entry)"
      @copy-path="(entry) => void copyEntryPath(entry)"
      @toggle-folder="(entry) => void handleToggleFolder(entry.path)"
      @open-manager="
        (entry) =>
          inChat
            ? emit('openManager', normalizeSpacePath(entry.path))
            : emit('select', normalizeSpacePath(entry.path))
      "
      @rename="(entry) => openMoveModal(entry, 'rename')"
      @move="(entry) => openMoveModal(entry, 'move')"
      @delete="(entry) => void openDeleteModal(entry)"
    />

    <FileSpaceModals
      :new-folder-open="false"
      :creating-folder="false"
      :move-target="moveTarget"
      :move-mode="moveMode"
      :moving="moving"
      :move-error="moveError"
      :delete-target="deleteTarget"
      :deleting="deleting"
      :delete-impact="deleteImpact"
      :impact-loading="impactLoading"
      :impact-error="impactError"
      :impact-drifted="impactDrifted"
      @close-new-folder="() => {}"
      @confirm-new-folder="() => {}"
      @close-move="moveTarget = null"
      @confirm-move="confirmMove"
      @close-delete="closeDeleteModal"
      @confirm-delete="confirmDelete"
    />

    <!-- Bottom footer: Show hidden files (⌘⇧.) switch -->
    <div
      v-if="!collapsed"
      class="cloud-sidebar-footer shrink-0 px-2 md:px-0 pb-[calc(env(safe-area-inset-bottom)+var(--mobile-nav-footer-clearance))] md:pb-2"
    >
      <!-- The whole row is the switch, so a phone gets a full-width 44px target. -->
      <button
        type="button"
        role="switch"
        class="flex min-h-11 md:min-h-9 w-full items-center justify-between gap-2 rounded-md px-2.5 text-left hover:bg-fill-1 transition-colors duration-150"
        :aria-checked="fileSpaceShowHidden"
        :aria-label="t('files.showHidden')"
        :title="t('files.showHiddenTitle')"
        data-testid="toggle-hidden-files"
        @click="toggleFileSpaceHidden"
      >
        <span class="flex min-w-0 items-center gap-1.5">
          <span class="truncate text-xs text-ink-2">{{ t('files.showHidden') }}</span>
          <kbd class="kbd-hint hidden md:inline-flex">⌘⇧.</kbd>
        </span>
        <span class="ui-switch ui-switch--sm" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.file-space-master {
  user-select: none;
  -webkit-user-select: none;
}
.master-search input {
  user-select: text;
  -webkit-user-select: text;
}
.master-search input::-webkit-search-cancel-button {
  -webkit-appearance: none;
  appearance: none;
}
.selection-slip {
  background: var(--selected-surface);
  box-shadow: var(--elev-0);
}
.selection-slip:not([hidden]) ~ section :deep(.nav-selected) {
  background: transparent;
  box-shadow: none;
}

.master-scroll {
  scrollbar-width: none;
}

.master-scroll::-webkit-scrollbar {
  display: none;
}

.master-section + .master-section {
  margin-top: 20px;
}

.master-section-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0 10px 6px;
}

.master-section-title {
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  color: var(--ink-3);
}

.master-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.cloud-sidebar-footer {
  position: relative;
  padding-top: 8px;
}

.cloud-sidebar-footer::before {
  content: '';
  position: absolute;
  left: 8px;
  right: 8px;
  top: 0;
  height: 1px;
  background: linear-gradient(
    90deg,
    transparent 0%,
    var(--line) 15%,
    var(--line) 85%,
    transparent 100%
  );
  pointer-events: none;
}

.kbd-hint {
  align-items: center;
  padding: 1px 5px;
  border-radius: var(--radius-sm);
  background: var(--fill-1);
  font-family: var(--font-mono);
  font-size: var(--text-label-sm);
  line-height: var(--text-label-sm--line-height);
  color: var(--ink-3);
}
</style>
