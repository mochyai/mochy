<script setup lang="ts">
import MotionList from '@/shared/ui/MotionList.vue'
import PathBreadcrumbs from '@/shared/ui/PathBreadcrumbs.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { storeToRefs } from 'pinia'
import {
  Check,
  Code2,
  Copy,
  File,
  FileText,
  Folder,
  FolderOpen,
  Image,
  Loader2,
  Moon,
  MoreVertical,
  Play,
  RefreshCw,
  Search,
  Upload,
} from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import {
  environmentTargetId,
  isRunningState,
  isUserMachine,
  uploadContainerFile,
  useContainerInspector,
  type ContainerDetail,
  type ContainerFileEntry,
} from '@/features/container-inspector'
import {
  downloadPreviewFile,
  normalizePreviewKind,
  useInspectorPreviewStore,
  type PreviewFile,
} from '@/features/file-preview'
import SharedFileInspector from '@/components/cloud-space/SharedFileInspector.vue'
import { focusFirstMenuItem, handleMenuKeydown } from '@/shared/lib/menuKeyboard'
import { envRootPath } from './envDisplay'

const props = defineProps<{
  env: ContainerDetail
  plateEl: HTMLElement | null
  inspectorWidth: number
  minWidth: number
  maxWidth: number
  isOverlay: boolean
  mobile?: boolean
  busy?: boolean
}>()

const emit = defineEmits<{
  wake: []
  grow: []
  shrink: []
}>()

const { t, locale } = useI18n()
const { store, loadFiles, navigateToPath, loadMoreFiles, closeFiles } = useContainerInspector()
const preview = defineModel<PreviewFile | null>('preview')
const filePreview = useInspectorPreviewStore()
const { currentFile } = storeToRefs(filePreview)

const targetId = computed(() => environmentTargetId(props.env))
const isRunning = computed(() => isRunningState(props.env.state))
const isMachine = computed(() => isUserMachine(props.env))
const rootDir = computed(() => envRootPath(props.env))

const searchQuery = ref('')
const previewOpen = ref(false)
defineExpose({ previewOpen })
const activeEntryPath = ref<string | null>(null)
const menuEntryPath = ref<string | null>(null)
const menuIdPrefix = useId()
const entryButtons = new Map<string, HTMLButtonElement>()
const menuTriggers = new Map<string, HTMLButtonElement>()
const menuEls = new Map<string, HTMLElement>()
let lastOpenedEntryPath: string | null = null

const setEntryButtonRef = (path: string, el: unknown) => {
  if (el instanceof HTMLButtonElement) entryButtons.set(path, el)
  else entryButtons.delete(path)
}
const setMenuTriggerRef = (path: string, el: unknown) => {
  if (el instanceof HTMLButtonElement) menuTriggers.set(path, el)
  else menuTriggers.delete(path)
}
const setMenuElRef = (path: string, el: unknown) => {
  if (el instanceof HTMLElement) menuEls.set(path, el)
  else menuEls.delete(path)
}
const menuTriggerIdOf = (index: number) => `${menuIdPrefix}-trigger-${index}`

watch(menuEntryPath, (path) => {
  if (path) void nextTick(() => focusFirstMenuItem(menuEls.get(path)))
})

const onRowMenuKeydown = (path: string, event: KeyboardEvent) => {
  handleMenuKeydown(
    event,
    () => {
      menuEntryPath.value = null
    },
    () => menuTriggers.get(path)?.focus({ preventScroll: true })
  )
}
const uploadingName = ref('')
const uploadError = ref('')
const pathCopied = ref(false)
let copyPathTimer: ReturnType<typeof setTimeout> | undefined

const loadDirectory = async (resetSearch = false) => {
  if (!isRunning.value) return
  if (resetSearch) searchQuery.value = ''
  menuEntryPath.value = null
  const path = store.selectedContainerId === targetId.value ? store.currentPath : rootDir.value
  await loadFiles(targetId.value, path)
}

onMounted(() => {
  if (!isMachine.value || store.selectedContainerId !== targetId.value) {
    void loadDirectory()
  }
  const saved = preview.value
  if (isRunning.value && saved?.containerId === targetId.value) {
    activeEntryPath.value = saved.path
    previewOpen.value = true
    void filePreview.open(saved)
  }
})

watch([targetId, isRunning], ([nextTarget, running], [prevTarget]) => {
  const sameTarget = nextTarget === prevTarget
  if (!sameTarget) {
    previewOpen.value = false
    activeEntryPath.value = null
    closeFiles()
    if (running) void loadDirectory(true)
    return
  }
  if (isMachine.value) {
    if (!running) {
      menuEntryPath.value = null
      return
    }
    if (store.selectedContainerId !== nextTarget) {
      void loadDirectory(false)
    }
    return
  }
  previewOpen.value = false
  activeEntryPath.value = null
  if (running) {
    void loadDirectory(false)
  } else {
    closeFiles()
  }
})

const breadcrumbs = computed(() => {
  const cur = store.currentPath || '/'
  const parts = cur.split('/').filter(Boolean)
  return parts.map((name, idx) => ({
    name,
    path: `/${parts.slice(0, idx + 1).join('/')}`,
  }))
})

const filteredEntries = computed(() => {
  const q = searchQuery.value.trim().toLowerCase()
  const list = store.entries
  const matched = q ? list.filter((e) => e.name.toLowerCase().includes(q)) : list
  return [...matched].sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    return a.name.localeCompare(b.name, locale.value)
  })
})

const formatSize = (bytes: number): string => {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

const formatDate = (iso: string): string => {
  if (!iso) return ''
  const ts = Date.parse(iso)
  if (Number.isNaN(ts)) return ''
  return new Date(ts).toLocaleDateString(locale.value, { month: 'short', day: 'numeric' })
}

const entryIcon = (entry: ContainerFileEntry) => {
  if (entry.is_dir) return Folder
  if (entry.content_type.startsWith('image/')) return Image
  if (entry.preview_kind === 'markdown') return FileText
  if (entry.preview_kind === 'text') return Code2
  return File
}

const entryIconClass = (entry: ContainerFileEntry) => {
  if (entry.is_dir) return 'text-accent-ink'
  if (entry.content_type.startsWith('image/')) return 'text-ok-ink'
  if (entry.preview_kind === 'text') return 'text-run-ink'
  return 'text-ink-2'
}

const openEntry = (entry: ContainerFileEntry) => {
  menuEntryPath.value = null
  const envId = targetId.value
  if (store.selectedContainerId && store.selectedContainerId !== envId) return
  if (entry.is_dir) {
    searchQuery.value = ''
    void navigateToPath(entry.path)
    return
  }
  const previewKind = normalizePreviewKind(entry.preview_kind, entry.name, entry.content_type)
  activeEntryPath.value = entry.path
  lastOpenedEntryPath = entry.path
  previewOpen.value = true
  void filePreview.open({
    source: 'container',
    id: entry.path,
    containerId: envId,
    name: entry.name,
    path: entry.path,
    size: entry.size,
    contentType: entry.content_type,
    previewKind,
    previewable: entry.previewable ?? previewKind !== 'unsupported',
  })
}

const handleCloseInspector = () => {
  const restorePath = lastOpenedEntryPath ?? activeEntryPath.value
  const shouldRestore = props.isOverlay && !!restorePath
  previewOpen.value = false
  activeEntryPath.value = null
  lastOpenedEntryPath = null
  if (shouldRestore) {
    void nextTick(() => {
      const target = entryButtons.get(restorePath)
      if (target?.isConnected && !target.closest('[inert]')) {
        target.focus({ preventScroll: true })
      }
    })
  }
}

const handleInspectorClosed = () => {
  if (!previewOpen.value && currentFile.value?.source === 'container') {
    filePreview.close()
  }
}

const copyPath = async (value: string) => {
  try {
    await navigator.clipboard.writeText(value)
    clearTimeout(copyPathTimer)
    pathCopied.value = true
    copyPathTimer = setTimeout(() => {
      pathCopied.value = false
    }, 1800)
  } catch {
    // Clipboard access may be restricted.
  }
}

const handleUploadInput = async (e: Event) => {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  const envId = targetId.value
  const currentDir = store.currentPath || rootDir.value
  uploadingName.value = file.name
  uploadError.value = ''
  try {
    await uploadContainerFile(envId, file)
    if (targetId.value === envId) {
      await loadFiles(envId, currentDir)
    }
  } catch (error) {
    if (targetId.value === envId) {
      uploadError.value = error instanceof Error ? error.message : t('env.uploadFailed')
    }
  } finally {
    uploadingName.value = ''
  }
}

const handleRowCopyPath = (path: string) => {
  menuEntryPath.value = null
  void copyPath(path)
}

const handleRowDownload = async (entry: ContainerFileEntry) => {
  menuEntryPath.value = null
  const envId = targetId.value
  if (store.selectedContainerId && store.selectedContainerId !== envId) return
  const previewKind = normalizePreviewKind(entry.preview_kind, entry.name, entry.content_type)
  uploadError.value = ''
  try {
    await downloadPreviewFile({
      source: 'container',
      id: entry.path,
      containerId: envId,
      name: entry.name,
      path: entry.path,
      size: entry.size,
      contentType: entry.content_type,
      previewKind,
      previewable: entry.previewable ?? previewKind !== 'unsupported',
    })
  } catch (error) {
    uploadError.value = error instanceof Error ? error.message : t('env.downloadFailed')
  }
}

const closeRowMenuOnDoc = () => {
  menuEntryPath.value = null
}

onMounted(() => document.addEventListener('click', closeRowMenuOnDoc))
onBeforeUnmount(() => {
  preview.value = previewOpen.value ? currentFile.value : null
  filePreview.close()
  document.removeEventListener('click', closeRowMenuOnDoc)
  clearTimeout(copyPathTimer)
})
</script>

<template>
  <div
    v-if="!isRunning && !isMachine"
    class="flex flex-1 flex-col items-center justify-center gap-3 px-6 py-12 text-center"
  >
    <div class="grid h-11 w-11 place-items-center rounded-xl bg-fill-1 text-ink-2">
      <Moon :size="20" aria-hidden="true" />
    </div>
    <p class="text-sm font-medium text-ink">{{ t('env.sleepingTitle') }}</p>
    <button type="button" class="ms-btn ms-btn-primary mt-1" :disabled="busy" @click="emit('wake')">
      <Loader2 v-if="busy" :size="15" class="animate-spin" aria-hidden="true" />
      <Play v-else :size="15" aria-hidden="true" />
      <span>{{ t('env.wakeAndBrowse') }}</span>
    </button>
  </div>

  <div
    v-else-if="isRunning || isMachine"
    v-show="isRunning"
    class="explorer-split flex min-h-0 min-w-0 flex-1 items-stretch overflow-hidden"
  >
    <section
      :inert="(previewOpen && isOverlay) || undefined"
      class="explorer-pane-dir split-main flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
      :aria-label="t('env.filesListAria')"
    >
      <div class="explorer-toolbar flex shrink-0 items-center justify-between gap-2.5">
        <PathBreadcrumbs :path="store.currentPath || '/'" :label="t('env.currentPathAria')">
          <button
            :key="-1"
            type="button"
            class="shrink-0 rounded px-1.5 py-0.5 text-xs"
            :class="
              breadcrumbs.length === 0
                ? 'font-medium text-ink'
                : 'text-ink-2 hover:bg-fill-1 hover:text-ink'
            "
            @click="navigateToPath('/')"
          >
            /
          </button>
          <span
            v-for="(crumb, idx) in breadcrumbs"
            :key="crumb.path"
            class="inline-flex shrink-0 items-center gap-0.5"
          >
            <span class="shrink-0 text-meta text-ink-3">/</span>
            <button
              type="button"
              class="shrink-0 rounded px-1.5 py-0.5 text-xs"
              :class="
                idx === breadcrumbs.length - 1
                  ? 'font-medium text-ink'
                  : 'text-ink-2 hover:bg-fill-1 hover:text-ink'
              "
              @click="navigateToPath(crumb.path)"
            >
              {{ crumb.name }}
            </button>
          </span>
          <template #copy>
            <button
              type="button"
              class="ml-0.5 grid h-6 w-6 shrink-0 place-items-center rounded text-ink-3 hover:bg-fill-1 hover:text-ink"
              :title="
                pathCopied
                  ? t('env.pathCopied')
                  : t('env.copyPathTitle', { path: store.currentPath || '/' })
              "
              :aria-label="t('env.copyCurrentPathAria')"
              @click="copyPath(store.currentPath || '/')"
            >
              <Check v-if="pathCopied" :size="12" class="text-ok-ink" aria-hidden="true" />
              <Copy v-else :size="12" aria-hidden="true" />
            </button>
          </template>
        </PathBreadcrumbs>

        <div class="toolbar-actions flex shrink-0 items-center gap-1.5">
          <div class="toolbar-search relative hidden sm:block w-32">
            <Search
              :size="13"
              class="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-ink-3"
              aria-hidden="true"
            />
            <input
              v-model="searchQuery"
              type="text"
              role="searchbox"
              :placeholder="t('env.filterFilesPlaceholder')"
              :aria-label="t('env.filterFilesAria')"
              class="surface-input h-7 w-full rounded-md pl-7 pr-2 text-xs text-ink placeholder:text-ink-3"
            />
          </div>
          <label
            class="toolbar-btn inline-flex h-11 md:h-7 shrink-0 cursor-pointer items-center gap-1 rounded-md bg-fill-1 px-2.5 text-xs font-medium text-ink-2 hover:bg-fill-2 hover:text-ink has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-accent-ink"
            :title="t('env.uploadFile')"
          >
            <Upload :size="14" aria-hidden="true" />
            <span>{{ t('env.upload') }}</span>
            <input
              type="file"
              class="sr-only"
              :aria-label="t('env.uploadFile')"
              @change="handleUploadInput"
            />
          </label>
          <button
            type="button"
            class="grid h-11 w-11 md:h-7 md:w-7 shrink-0 place-items-center rounded-md bg-fill-1 text-ink-2 hover:bg-fill-2 hover:text-ink"
            :title="t('env.refresh')"
            :aria-label="t('env.refreshFilesAria')"
            @click="loadFiles(targetId, store.currentPath || rootDir)"
          >
            <RefreshCw
              :size="14"
              :class="{ 'animate-spin': store.isFilesLoading }"
              aria-hidden="true"
            />
          </button>
        </div>
      </div>

      <div
        v-if="uploadingName"
        class="mb-2 flex items-center gap-2 rounded-lg bg-fill-1 px-3 py-1.5 text-xs text-ink"
        role="status"
      >
        <Loader2 :size="13" class="animate-spin text-accent-ink" aria-hidden="true" />
        <span class="truncate">{{ t('env.uploadingFile', { name: uploadingName }) }}</span>
      </div>
      <p
        v-if="uploadError || store.filesError"
        class="mb-2 rounded-lg bg-danger-soft px-3 py-1.5 text-xs text-danger-ink"
        role="alert"
      >
        {{ uploadError || store.filesError }}
      </p>

      <div class="file-list-pane min-h-0 flex-1 overflow-y-auto">
        <div class="file-table-head grid items-center px-2.5 pb-1.5 text-meta text-ink-3">
          <span>{{ t('env.colName') }}</span>
          <span class="file-size text-right">{{ t('env.colSize') }}</span>
          <span class="file-date">{{ t('env.colModified') }}</span>
          <span />
        </div>

        <div
          v-if="store.isFilesLoading && !store.entries.length"
          class="flex justify-center py-12"
          role="status"
        >
          <Loader2 :size="20" class="animate-spin text-ink-3" aria-hidden="true" />
          <span class="sr-only">{{ t('env.loadingFilesSr') }}</span>
        </div>

        <div
          v-else-if="!filteredEntries.length"
          class="flex flex-col items-center justify-center gap-2 py-12 text-center text-ink-3"
        >
          <FolderOpen :size="24" aria-hidden="true" />
          <p class="text-sm text-ink-2">
            {{ searchQuery ? t('env.noMatchingFiles') : t('env.emptyDir') }}
          </p>
        </div>

        <MotionList
          v-else
          :key="store.currentPath"
          tag="ul"
          appear
          class="flex flex-col gap-0.5"
          role="list"
        >
          <li
            v-for="(entry, entryIndex) in filteredEntries"
            :key="entry.path"
            class="file-row nav-row relative grid cursor-pointer items-center rounded-md px-2.5 py-1.5"
            :class="{ 'nav-selected': !entry.is_dir && activeEntryPath === entry.path }"
            @click="openEntry(entry)"
          >
            <button
              :ref="(el) => setEntryButtonRef(entry.path, el)"
              type="button"
              class="flex min-w-0 w-full items-center gap-2.5 text-left rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-mark"
              :aria-label="
                entry.is_dir
                  ? t('env.openDirAria', { name: entry.name })
                  : t('env.previewFileAria', { name: entry.name })
              "
            >
              <component
                :is="entryIcon(entry)"
                :size="17"
                class="shrink-0"
                :class="entryIconClass(entry)"
                aria-hidden="true"
              />
              <span class="truncate text-sm text-ink">{{ entry.name }}</span>
            </button>
            <span class="file-size truncate text-right font-mono text-xs tabular-nums text-ink-3">
              {{ entry.is_dir ? '—' : formatSize(entry.size) }}
            </span>
            <span class="file-date truncate text-xs text-ink-3">
              {{ formatDate(entry.modified_at) }}
            </span>
            <div class="relative flex justify-end" @click.stop>
              <button
                :id="menuTriggerIdOf(entryIndex)"
                :ref="(el) => setMenuTriggerRef(entry.path, el)"
                type="button"
                class="grid h-11 w-11 md:h-7 md:w-7 shrink-0 place-items-center rounded-md text-ink-3 hover:bg-fill-2 hover:text-ink"
                :aria-label="t('env.entryActionsAria', { name: entry.name })"
                aria-haspopup="menu"
                :aria-expanded="menuEntryPath === entry.path"
                @click="menuEntryPath = menuEntryPath === entry.path ? null : entry.path"
              >
                <MoreVertical :size="15" aria-hidden="true" />
              </button>
              <div
                v-if="menuEntryPath === entry.path"
                :ref="(el) => setMenuElRef(entry.path, el)"
                class="workspace-popover absolute right-0 top-full z-30 mt-1 min-w-36 rounded-lg p-1"
                role="menu"
                :aria-labelledby="menuTriggerIdOf(entryIndex)"
                @keydown="onRowMenuKeydown(entry.path, $event)"
              >
                <button
                  type="button"
                  role="menuitem"
                  class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
                  @click="openEntry(entry)"
                >
                  <span>{{ entry.is_dir ? t('env.openDir') : t('env.preview') }}</span>
                </button>
                <button
                  type="button"
                  role="menuitem"
                  class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
                  @click="handleRowCopyPath(entry.path)"
                >
                  <span>{{ t('env.copyPath') }}</span>
                </button>
                <button
                  v-if="!entry.is_dir"
                  type="button"
                  role="menuitem"
                  class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
                  @click="handleRowDownload(entry)"
                >
                  <span>{{ t('env.download') }}</span>
                </button>
              </div>
            </div>
          </li>
        </MotionList>

        <div v-if="store.nextCursor || store.directoryTruncated" class="py-3 text-center">
          <button
            v-if="store.nextCursor"
            type="button"
            class="ms-btn ms-btn-quiet ms-btn-sm"
            :disabled="store.isFilesLoading"
            @click="loadMoreFiles"
          >
            {{ store.isFilesLoading ? t('common.loading') : t('env.loadMore') }}
          </button>
          <p v-else class="text-meta text-ink-3">{{ t('env.listTruncated') }}</p>
        </div>
      </div>

      <footer class="explorer-footer flex shrink-0 items-center px-2.5 text-meta text-ink-3">
        <span>{{
          searchQuery.trim()
            ? t('env.matchedCount', { count: filteredEntries.length })
            : t('env.totalCount', { count: filteredEntries.length })
        }}</span>
      </footer>
    </section>

    <SharedFileInspector
      :open="previewOpen"
      variant="env"
      history-key="workspace-env"
      :reveal-target="plateEl"
      :inspector-width="inspectorWidth"
      :min-width="minWidth"
      :max-width="maxWidth"
      :is-overlay="isOverlay"
      :mobile="mobile"
      @close="handleCloseInspector"
      @closed="handleInspectorClosed"
      @grow="emit('grow')"
      @shrink="emit('shrink')"
    />
  </div>
</template>

<style scoped>
/* Zero-jitter spring compensation: tracks --workspace-reveal directly with zero CSS transition. */
.explorer-pane-dir {
  padding-top: 4px;
  padding-bottom: 8px;
  padding-left: 20px;
  padding-right: calc(20px - 12px * var(--workspace-reveal, 0));
}

@media (max-width: 767.98px) {
  .explorer-pane-dir {
    padding-left: 12px;
    padding-right: 12px;
    padding-bottom: max(8px, env(safe-area-inset-bottom));
  }
}

.explorer-toolbar {
  min-height: 40px;
  padding: 0 4px 8px;
}

.file-list-pane {
  scrollbar-gutter: stable;
}

.split-main {
  container: file-pane / inline-size;
}

.file-table-head,
.file-row {
  --menu-col: 36px;
  grid-template-columns: minmax(0, 1fr) 72px 88px var(--menu-col);
  gap: 8px;
}

@media (max-width: 767.98px) {
  .file-table-head,
  .file-row {
    --menu-col: 44px;
  }

  .file-row {
    min-height: 44px;
  }
}

/* Columns give way to the pane's own width, not the viewport's: beside an open inspector
 * the pane is far narrower than the window, and the name must stay readable. A pure
 * @container rule, so nothing animates or toggles while the inspector springs. */
@container file-pane (max-width: 440px) {
  .file-table-head,
  .file-row {
    grid-template-columns: minmax(0, 1fr) 72px var(--menu-col);
  }

  .file-date {
    display: none;
  }
}

@container file-pane (max-width: 340px) {
  .file-table-head,
  .file-row {
    grid-template-columns: minmax(0, 1fr) var(--menu-col);
  }

  .file-size {
    display: none;
  }
}

/* The toolbar tightens with the pane it sits in, so it never hits its min-content width. */
@container file-pane (max-width: 440px) {
  .toolbar-search {
    width: 6rem;
  }
}

@container file-pane (max-width: 340px) {
  .toolbar-search {
    width: 4.5rem;
  }

  .toolbar-actions {
    gap: 4px;
  }

  .toolbar-btn {
    padding-inline: 8px;
  }
}

.explorer-footer {
  padding-top: 4px;
  padding-bottom: 4px;
  line-height: var(--text-meta--line-height);
}
</style>
