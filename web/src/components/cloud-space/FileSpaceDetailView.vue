<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import {
  AlertCircle,
  ChevronLeft,
  ChevronRight,
  FolderOpen,
  Loader2,
  MessageSquare,
  RefreshCw,
  Upload,
} from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { preconnectStorageOrigin } from '@/shared/utils/signedUrl'
import {
  cloudEntryKey,
  itemsFromDataTransfer,
  itemsFromFileList,
  useCloudSpace,
  useFolderUpload,
  type CloudFile,
} from '@/features/cloud-space'
import {
  normalizePreviewKind,
  useInspectorPreviewStore,
  type PreviewFile,
  useInspectorMetrics,
} from '@/features/file-preview'
import {
  createCoalescedSpaceRefresh,
  isSpaceDirectoryAffected,
  isSpaceSearchAffected,
  onSpaceChanged,
  type SpaceChangedEvent,
} from '@/shared/lib/spaceEvents'
import MotionList from '@/shared/ui/MotionList.vue'
import SharedFileInspector from './SharedFileInspector.vue'
import FileSpaceEntryRow from './FileSpaceEntryRow.vue'
import FileSpaceModals from './FileSpaceModals.vue'
import FileSpaceReferencesBar from './FileSpaceReferencesBar.vue'
import FileSpaceToolbar from './FileSpaceToolbar.vue'
import { useFileSpaceActions } from './useFileSpaceActions'
import {
  bumpFileSpaceTree,
  fileSpaceDetailRevision,
  fileSpaceLastBumpEvent,
  fileSpaceShowHidden,
  fileSpaceUploading,
  formatSpaceUploadProgress,
  formatSpaceUri,
  getAgentSpaceKind,
  isHiddenSpacePath,
  isSpaceEntryVisible,
  normalizeSpacePath,
  sortSpaceEntries,
  splitSpacePath,
} from './fileSpaceState'

const props = withDefaults(
  defineProps<{
    activePath?: string
    mobile?: boolean
    fullBleed?: boolean
  }>(),
  {
    activePath: '',
    mobile: false,
    fullBleed: false,
  }
)

const emit = defineEmits<{
  back: []
  navigate: [path: string]
  quoteFile: [
    file: {
      id: string
      fileId?: string
      name: string
      path: string
      size?: number
      contentType?: string
    },
  ]
}>()

const { t } = useI18n()
const router = useRouter()
const capabilities = useCapabilitiesStore()
watch(
  () => capabilities.blobPublicOrigin,
  (origin) => preconnectStorageOrigin(origin),
  { immediate: true }
)
const { store, loadFiles, reload, getReferences, clearReferences } = useCloudSpace()
const selection = defineModel<{ directory: string; entryId: string; file: PreviewFile } | null>(
  'selection'
)
const filePreview = useInspectorPreviewStore()
const { currentFile } = storeToRefs(filePreview)

const plateRef = ref<HTMLElement | null>(null)
const { inspectorWidth, minWidth, maxWidth, isOverlay, layoutAttr, plateStyle, grow, shrink } =
  useInspectorMetrics({ plateRef, mode: 'files' })

const normalizedPath = computed(() => normalizeSpacePath(props.activePath))
const pathSegments = computed(() => splitSpacePath(normalizedPath.value))
const agentKind = computed(() => getAgentSpaceKind(normalizedPath.value))
const inHiddenPath = computed(() => !agentKind.value && isHiddenSpacePath(normalizedPath.value))
const currentUri = computed(() => formatSpaceUri(normalizedPath.value))

const searchInput = ref('')
const isDragging = ref(false)
const previewOpen = ref(false)
defineExpose({ previewOpen })
const activeFileId = ref<string | null>(null)
const menuEntryId = ref<string | null>(null)
const pathCopied = ref(false)

const handleCloseInspector = () => {
  previewOpen.value = false
  activeFileId.value = null
  selection.value = null
  clearReferences()
}

const {
  newFolderOpen,
  creatingFolder,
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
  actionError,
  confirmNewFolder: handleConfirmNewFolder,
  openMoveModal,
  confirmMove: handleConfirmMove,
  openDeleteModal,
  closeDeleteModal,
  confirmDelete: handleConfirmDelete,
  downloadEntry: handleDownloadEntry,
} = useFileSpaceActions({
  activeFileId,
  menuEntryId,
})

let searchTimer: ReturnType<typeof setTimeout> | undefined
let copyPathTimer: ReturnType<typeof setTimeout> | undefined
const completingUpload = ref(false)

let pendingUploadScopes: string[] | undefined

const handleUploadComplete = async (explicitPaths?: readonly string[]) => {
  completingUpload.value = true
  // Clear space-changed triggers accumulated from our own upload commits before reloading;
  // any new event arriving while reload() is in flight will flush in finally.
  spaceRefresh.clearPending()
  try {
    await reload()
    const paths = explicitPaths ?? pendingUploadScopes
    bumpFileSpaceTree({ detailSynced: true, ...(paths ? { paths } : {}) })
  } finally {
    completingUpload.value = false
    spaceRefresh.flushIfPending()
  }
}

const { isUploading, progress, uploadItems } = useFolderUpload(() => handleUploadComplete())
const uploadSummary = computed(() => formatSpaceUploadProgress(progress))

const isDetailViewAffected = (event: SpaceChangedEvent): boolean =>
  store.searchQuery
    ? isSpaceSearchAffected(normalizedPath.value, event)
    : isSpaceDirectoryAffected(
        normalizedPath.value,
        event,
        store.files.length > 0
          ? (name: string) => store.files.some((f) => f.is_dir && f.name === name)
          : undefined
      )

const spaceRefresh = createCoalescedSpaceRefresh(() => reload({ silent: true }), {
  canRun: () => !isUploading.value && !completingUpload.value,
})
const unsubscribeSpaceChanged = onSpaceChanged((event) => {
  if (isDetailViewAffected(event)) {
    spaceRefresh.trigger()
  }
})

watch(
  [isUploading, completingUpload],
  ([uploading, completing]) => {
    fileSpaceUploading.value = uploading || completing
    if (!uploading && !completing) {
      spaceRefresh.flushIfPending()
    }
  },
  { immediate: true }
)

watch(fileSpaceDetailRevision, () => {
  if (isDetailViewAffected(fileSpaceLastBumpEvent.value)) {
    spaceRefresh.triggerImmediate()
  }
})

const goingUp = ref(false)
watch(
  normalizedPath,
  (path, previous) => {
    goingUp.value = !!previous && (!path || previous.startsWith(path + '/'))
    clearTimeout(searchTimer)
    spaceRefresh.clearPending()
    store.pageSize = 100
    store.navigateTo(path)
    searchInput.value = ''
    menuEntryId.value = null
    actionError.value = ''
    void loadFiles()
  },
  { immediate: true }
)

watch(searchInput, (val) => {
  clearTimeout(searchTimer)
  const expectedPath = normalizedPath.value
  searchTimer = setTimeout(() => {
    if (normalizedPath.value !== expectedPath) return
    spaceRefresh.clearPending()
    store.searchQuery = val.trim()
    store.page = 1
    void loadFiles(store.searchQuery || undefined)
  }, 260)
})

const visibleEntries = computed(() => {
  const filtered = store.files.filter((entry) =>
    isSpaceEntryVisible(entry, fileSpaceShowHidden.value)
  )
  return sortSpaceEntries(filtered, normalizedPath.value === '')
})

const onlySessionFolders = computed(
  () => visibleEntries.value.length > 0 && visibleEntries.value.every((entry) => entry.session_tree)
)
const hiddenCount = computed(() => Math.max(0, store.files.length - visibleEntries.value.length))
const goToPath = (path: string) => emit('navigate', normalizeSpacePath(path))

const openEntry = (entry: CloudFile) => {
  menuEntryId.value = null
  if (entry.is_dir) {
    goToPath(entry.path)
    return
  }
  const previewKind = normalizePreviewKind(entry.preview_kind, entry.name, entry.content_type)
  const key = cloudEntryKey(entry)
  const previewPayload: PreviewFile = {
    source: 'cloud-space',
    id: key,
    ...(entry.file_id ? { fileId: entry.file_id } : {}),
    ...(entry.entry_token ? { entryToken: entry.entry_token } : {}),
    ...(entry.version !== undefined ? { version: entry.version } : {}),
    name: entry.name,
    path: entry.path,
    size: entry.size,
    contentType: entry.content_type,
    previewKind,
    previewable: entry.previewable ?? previewKind !== 'unsupported',
  }
  if (
    previewOpen.value &&
    filePreview.isSamePreviewTarget(previewPayload) &&
    !filePreview.errorCode
  ) {
    return
  }
  filePreview.guardUnsaved(() => {
    activeFileId.value = entry.id
    previewOpen.value = true
    selection.value = {
      directory: normalizedPath.value,
      entryId: entry.id,
      file: previewPayload,
    }
    void filePreview.open(previewPayload)
    void getReferences(key)
  })
}

const openReferenceConversation = (branchId: string) => {
  void router.push({ name: 'conversation', params: { id: branchId } })
}

const handleInspectorClosed = () => {
  if (!previewOpen.value && currentFile.value?.source === 'cloud-space') {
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

const handleQuote = (entry: {
  id: string
  file_id?: string
  name: string
  path: string
  size?: number
  content_type?: string
}) => {
  menuEntryId.value = null
  emit('quoteFile', {
    id: entry.id,
    fileId: entry.file_id || entry.id,
    name: entry.name,
    path: normalizeSpacePath(entry.path),
    size: entry.size,
    contentType: entry.content_type,
  })
}

const runUpload = async (items: ReturnType<typeof itemsFromFileList>) => {
  if (!items.length) return
  actionError.value = ''
  const base = normalizedPath.value
  const scopes = new Set<string>()
  for (const item of items) {
    const slash = item.rel.lastIndexOf('/')
    const relDir = slash < 0 ? '' : item.rel.slice(0, slash)
    const fullDir = [base, relDir].filter(Boolean).join('/')
    scopes.add(fullDir || '.')
    if (scopes.size > 32) break
  }
  pendingUploadScopes = scopes.size > 0 && scopes.size <= 32 ? [...scopes] : undefined
  try {
    const result = await uploadItems(items)
    if (result.failed) actionError.value = t('files.uploadFailedCount', { count: result.failed })
  } finally {
    pendingUploadScopes = undefined
  }
}

const handleUploadFiles = (files: FileList) => {
  void runUpload(itemsFromFileList(files))
}

const onDrop = async (e: DragEvent) => {
  isDragging.value = false
  if (!e.dataTransfer) return
  void runUpload(await itemsFromDataTransfer(e.dataTransfer))
}

const goPage = (p: number) => {
  store.page = p
  void loadFiles(store.searchQuery || undefined)
}

const closeRowMenu = () => {
  menuEntryId.value = null
}

let unmounting = false

const applySelection = (saved: typeof selection.value) => {
  if (!saved || saved.directory !== normalizedPath.value) return
  if (previewOpen.value && filePreview.isSamePreviewTarget(saved.file) && !filePreview.errorCode) {
    return
  }
  if (filePreview.hasUnsavedChanges) {
    const current = currentFile.value
    if (previewOpen.value && activeFileId.value && current) {
      const clean = normalizeSpacePath(current.path)
      const currentDir = clean.includes('/') ? clean.slice(0, clean.lastIndexOf('/')) : ''
      selection.value = { directory: currentDir, entryId: activeFileId.value, file: current }
    }
    filePreview.guardUnsaved(() => {
      activeFileId.value = saved.entryId
      previewOpen.value = true
      selection.value = saved
      void filePreview.open(saved.file)
      void getReferences(saved.file.id)
    })
    return
  }
  activeFileId.value = saved.entryId
  previewOpen.value = true
  void filePreview.open(saved.file)
  void getReferences(saved.file.id)
}

watch([selection, normalizedPath], ([saved]) => {
  applySelection(saved)
})

watch(currentFile, (file) => {
  if (unmounting) return
  if (!file) {
    if (previewOpen.value) handleCloseInspector()
    return
  }
  if (previewOpen.value && activeFileId.value) {
    const clean = normalizeSpacePath(file.path)
    const dir = clean.includes('/') ? clean.slice(0, clean.lastIndexOf('/')) : ''
    if (
      selection.value?.file !== file ||
      selection.value?.directory !== dir ||
      selection.value?.entryId !== activeFileId.value
    ) {
      selection.value = { directory: dir, entryId: activeFileId.value, file }
    }
  }
})

onMounted(() => {
  document.addEventListener('click', closeRowMenu)
  applySelection(selection.value)
})
onBeforeUnmount(() => {
  unmounting = true
  fileSpaceUploading.value = false
  unsubscribeSpaceChanged()
  spaceRefresh.dispose()
  selection.value =
    previewOpen.value && activeFileId.value && currentFile.value
      ? { directory: normalizedPath.value, entryId: activeFileId.value, file: currentFile.value }
      : null
  filePreview.close()
  document.removeEventListener('click', closeRowMenu)
  clearTimeout(searchTimer)
  clearTimeout(copyPathTimer)
  clearReferences()
})
</script>

<template>
  <div
    ref="plateRef"
    :style="plateStyle"
    :data-inspector-layout="layoutAttr"
    class="detail-plate relative flex h-full min-h-0 min-w-0 flex-1 overflow-hidden"
    :class="mobile || fullBleed ? '' : 'workspace-material rounded-2xl'"
    data-testid="file-space-detail-view"
    @dragover.prevent="isDragging = true"
    @dragleave.self="isDragging = false"
    @drop.prevent="onDrop"
  >
    <section
      :inert="(previewOpen && isOverlay) || undefined"
      class="explorer-pane-dir split-main flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
      :style="
        mobile || fullBleed ? { paddingTop: 'max(0.75rem, env(safe-area-inset-top))' } : undefined
      "
      :aria-label="t('files.dirAria')"
    >
      <FileSpaceToolbar
        :path-segments="pathSegments"
        :current-uri="currentUri"
        :path-copied="pathCopied"
        :agent-kind="agentKind"
        :in-hidden-path="inHiddenPath"
        :search-query="searchInput"
        :mobile="mobile"
        @back="emit('back')"
        @navigate="goToPath"
        @copy-path="copyPath(currentUri)"
        @update:search-query="(val) => (searchInput = val)"
        @new-folder="newFolderOpen = true"
        @upload-files="handleUploadFiles"
      />

      <div v-if="isUploading" class="mb-2 rounded-lg bg-fill-1 px-3 py-2" role="status">
        <div class="flex items-center justify-between gap-2 text-xs text-ink">
          <span class="min-w-0 truncate tabular-nums">{{ uploadSummary.label }}</span>
          <span class="shrink-0 tabular-nums text-ink-2">{{ uploadSummary.pct }}%</span>
        </div>
        <div
          class="mt-1.5 h-1 overflow-hidden rounded-full bg-fill-2"
          role="progressbar"
          :aria-label="t('files.uploadProgressAria')"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-valuenow="uploadSummary.pct"
          :aria-valuetext="uploadSummary.label"
        >
          <div
            class="h-full rounded-full bg-accent-color"
            :style="{ width: `${uploadSummary.pct}%` }"
          />
        </div>
      </div>

      <p
        v-if="actionError"
        class="mb-2 rounded-lg bg-danger-soft px-3 py-1.5 text-xs text-danger-ink"
        role="alert"
      >
        {{ actionError }}
      </p>

      <div
        :key="normalizedPath"
        :class="{ 'going-up': goingUp }"
        class="file-list-pane min-h-0 flex-1 overflow-y-auto"
      >
        <div
          v-if="!onlySessionFolders"
          class="file-table-head grid items-center px-2.5 pb-1.5 text-meta text-ink-3"
        >
          <span>{{ t('env.colName') }}</span>
          <span class="file-size text-right">{{ t('env.colSize') }}</span>
          <span class="file-date">{{ t('env.colModified') }}</span>
          <span />
        </div>

        <div
          v-if="store.isLoading && !store.files.length"
          class="flex justify-center py-12"
          role="status"
        >
          <Loader2 :size="20" class="animate-spin text-ink-3" aria-hidden="true" />
          <span class="sr-only">{{ t('env.loadingFilesSr') }}</span>
        </div>

        <div
          v-else-if="store.loadError && !store.files.length"
          class="flex flex-col items-center justify-center gap-3 py-12 text-center"
          role="alert"
          data-testid="file-space-load-error"
        >
          <AlertCircle :size="24" class="text-danger-ink" aria-hidden="true" />
          <p class="text-sm text-ink-2">{{ store.loadError }}</p>
          <button
            type="button"
            class="ms-btn ms-btn-quiet ms-btn-sm"
            data-testid="file-space-retry-btn"
            @click="() => void reload()"
          >
            <RefreshCw :size="14" aria-hidden="true" />
            <span>{{ t('files.retry') }}</span>
          </button>
        </div>

        <div
          v-else-if="!visibleEntries.length"
          class="flex flex-col items-center justify-center gap-2 py-12 text-center text-ink-3"
        >
          <FolderOpen :size="24" aria-hidden="true" />
          <p class="text-sm text-ink-2">
            {{ searchInput.trim() ? t('env.noMatchingFiles') : t('env.emptyDir') }}
          </p>
        </div>

        <MotionList v-else tag="ul" appear class="flex flex-col gap-0.5" role="list">
          <FileSpaceEntryRow
            v-for="entry in visibleEntries"
            :key="entry.id"
            :entry="entry"
            :selected="!entry.is_dir && activeFileId === entry.id"
            :menu-open="menuEntryId === entry.id"
            @open="openEntry"
            @toggle-menu="(id) => (menuEntryId = menuEntryId === id ? null : id)"
            @close-menu="menuEntryId = null"
            @download="handleDownloadEntry"
            @copy-path="
              (e) => {
                copyPath(formatSpaceUri(e.path))
                menuEntryId = null
              }
            "
            @quote="handleQuote"
            @rename="(e) => openMoveModal(e, 'rename')"
            @move="(e) => openMoveModal(e, 'move')"
            @delete="openDeleteModal"
          />
        </MotionList>
      </div>

      <footer
        class="explorer-footer flex shrink-0 items-center justify-between gap-2 px-2.5 text-meta text-ink-3"
      >
        <span>
          {{
            searchInput.trim()
              ? t('env.matchedCount', { count: visibleEntries.length })
              : hiddenCount > 0
                ? t('files.totalWithHidden', {
                    count: visibleEntries.length,
                    hidden: hiddenCount,
                  })
                : t('env.totalCount', { count: visibleEntries.length })
          }}
        </span>
        <div v-if="store.total > store.pageSize" class="flex items-center gap-1">
          <button
            type="button"
            class="grid h-11 w-11 md:h-6 md:w-6 place-items-center rounded hover:bg-fill-1 disabled:opacity-40"
            :disabled="store.page <= 1"
            :aria-label="t('files.prevPageAria')"
            @click="goPage(store.page - 1)"
          >
            <ChevronLeft :size="13" aria-hidden="true" />
          </button>
          <span class="tabular-nums">{{ store.page }}/{{ store.totalPages }}</span>
          <button
            type="button"
            class="grid h-11 w-11 md:h-6 md:w-6 place-items-center rounded hover:bg-fill-1 disabled:opacity-40"
            :disabled="store.page >= store.totalPages"
            :aria-label="t('files.nextPageAria')"
            @click="goPage(store.page + 1)"
          >
            <ChevronRight :size="13" aria-hidden="true" />
          </button>
        </div>
      </footer>
    </section>

    <SharedFileInspector
      :open="previewOpen"
      variant="files"
      history-key="workspace-files"
      :reveal-target="plateRef"
      :inspector-width="inspectorWidth"
      :min-width="minWidth"
      :max-width="maxWidth"
      :is-overlay="isOverlay"
      :mobile="mobile"
      :path-formatter="formatSpaceUri"
      @close="handleCloseInspector"
      @closed="handleInspectorClosed"
      @grow="grow"
      @shrink="shrink"
      @saved="handleUploadComplete([normalizedPath || '.'])"
    >
      <template #extra-actions>
        <button
          v-if="currentFile"
          type="button"
          class="ms-btn ms-btn-quiet quote-action-btn shrink-0"
          :title="t('files.quoteToChat')"
          :aria-label="t('files.quoteToChat')"
          @click="handleQuote(currentFile)"
        >
          <MessageSquare :size="13" aria-hidden="true" />
          <span class="hidden sm:inline">{{ t('files.quoteShort') }}</span>
        </button>
      </template>
      <template #below-body>
        <FileSpaceReferencesBar
          :references="store.activeReferences"
          :loading="store.referencesLoading"
          @open-conversation="openReferenceConversation"
        />
      </template>
    </SharedFileInspector>

    <div
      v-if="isDragging"
      class="absolute inset-0 z-40 flex items-center justify-center rounded-2xl border-2 border-dashed border-accent-color bg-accent-fill-1"
      @dragleave.prevent="isDragging = false"
      @drop.prevent="onDrop"
      @dragover.prevent
    >
      <div class="text-center text-accent-ink">
        <Upload :size="28" class="mx-auto mb-2" aria-hidden="true" />
        <p class="text-sm font-medium">{{ t('files.dropToUpload', { uri: currentUri }) }}</p>
      </div>
    </div>

    <FileSpaceModals
      :new-folder-open="newFolderOpen"
      :creating-folder="creatingFolder"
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
      @close-new-folder="newFolderOpen = false"
      @confirm-new-folder="handleConfirmNewFolder"
      @close-move="moveTarget = null"
      @confirm-move="handleConfirmMove"
      @close-delete="closeDeleteModal"
      @confirm-delete="handleConfirmDelete"
    />
  </div>
</template>

<style scoped>
@media (prefers-reduced-motion: no-preference) {
  .file-list-pane > :not(.file-table-head) {
    animation: enter-directory var(--motion-layout-duration) var(--motion-layout);
  }
  .file-list-pane.going-up {
    --directory-offset: -12px;
  }
}
@keyframes enter-directory {
  from {
    translate: var(--directory-offset, 12px) 0;
  }
}

/* Zero-jitter spring compensation: tracks --workspace-reveal directly with zero CSS transition. */
.explorer-pane-dir {
  padding-top: 12px;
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

.split-main {
  container: file-pane / inline-size;
}

.file-list-pane {
  scrollbar-gutter: stable;
}

.file-table-head {
  --menu-col: 36px;
  grid-template-columns: minmax(0, 1fr) 72px 88px var(--menu-col);
  gap: 8px;
}

@media (max-width: 767.98px) {
  .file-table-head {
    --menu-col: 44px;
  }
}

/* Columns give way to the pane's own width, not the viewport's: beside an open inspector
 * the pane is far narrower than the window, and the name must stay readable. A pure
 * @container rule, so nothing animates or toggles while the inspector springs. */
@container file-pane (max-width: 440px) {
  .file-table-head {
    grid-template-columns: minmax(0, 1fr) 72px var(--menu-col);
  }

  .file-date {
    display: none;
  }
}

@container file-pane (max-width: 340px) {
  .file-table-head {
    grid-template-columns: minmax(0, 1fr) var(--menu-col);
  }

  .file-size {
    display: none;
  }
}

.explorer-footer {
  padding-top: 4px;
  padding-bottom: 4px;
  line-height: var(--text-meta--line-height);
}

.quote-action-btn {
  min-height: 44px;
  min-width: 44px;
}

@media (min-width: 768px) {
  .quote-action-btn {
    min-height: 28px;
    min-width: 0;
  }
}
</style>
