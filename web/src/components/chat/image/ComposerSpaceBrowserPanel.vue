<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from '@/shared/i18n'
import { Check, ChevronLeft, ChevronRight, Loader2, Search, X } from '@/shared/icons'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { cloudEntryKey, type CloudFile } from '@/features/cloud-space'
import { filePreviewIcon } from '@/features/file-preview'
import { resolveUploadFolderTitle, spaceFolderIcon } from '@/components/cloud-space/fileSpaceState'
import { useFollowHeight } from '@/shared/ui/useFollowHeight'
import { formatImageSize, type SpacePickedAttachment } from './useComposerAttachments'
import {
  isSpaceEntryImage,
  spaceEntryThumbUrl,
  toSpacePickedAttachment,
  useComposerSpaceBrowser,
} from './useComposerSpaceBrowser'

const props = withDefaults(
  defineProps<{
    open: boolean
    allowAnyFile: boolean
    maxImages: number
    selectedFileIds: ReadonlySet<string>
    variant?: 'popover' | 'sheet'
  }>(),
  { variant: 'popover' }
)

const emit = defineEmits<{
  pick: [item: SpacePickedAttachment]
}>()

const { t } = useI18n()
const chatStore = useChatStore()
const searchInputRef = ref<HTMLInputElement | null>(null)
const listBoxRef = ref<HTMLElement>()
const listStageRef = ref<HTMLElement>()
const drillDir = ref<'left' | 'right'>('right')
const drillName = computed(() =>
  drillDir.value === 'left' ? 'space-drill-left' : 'space-drill-right'
)

const {
  currentPath,
  committedPath,
  committedIsSearching,
  searchQuery,
  breadcrumbs,
  imageEntries,
  folderEntries,
  fileEntries,
  selectableEntries,
  totalCount: serverTotalCount,
  isLoading,
  isLoadingMore,
  hasMore,
  errorMessage,
  enterFolder,
  loadMore,
  reload,
} = useComposerSpaceBrowser({
  open: () => props.open,
  allowAnyFile: () => props.allowAnyFile,
  maxImages: () => props.maxImages,
})

const isSheet = () => props.variant === 'sheet'
const isSearching = computed(() => Boolean(searchQuery.value.trim()))
const parentPath = computed(() =>
  breadcrumbs.value.length > 1 ? (breadcrumbs.value.at(-2)?.path ?? '') : ''
)
const committedListKey = computed(() =>
  committedIsSearching.value ? 'search' : `dir:${committedPath.value}`
)
const totalCount = computed(() =>
  committedIsSearching.value
    ? Math.max(serverTotalCount.value, folderEntries.value.length + selectableEntries.value.length)
    : folderEntries.value.length + selectableEntries.value.length
)

const { hold: holdListHeight } = useFollowHeight(
  listBoxRef,
  () => listStageRef.value,
  () => !isSheet() && props.open
)

watch(
  [
    committedListKey,
    () => folderEntries.value.length + selectableEntries.value.length,
    isLoading,
    hasMore,
    errorMessage,
  ],
  () => {
    if (!isSheet() && props.open) holdListHeight()
  },
  { flush: 'sync' }
)

watch(isSearching, (searching, prev) => {
  if (searching !== prev) drillDir.value = searching ? 'right' : 'left'
})

interface BreadcrumbItem {
  name: string
  path: string
  isRoot: boolean
}
const allCrumbs = computed<BreadcrumbItem[]>(() => {
  if (!breadcrumbs.value.length) return []
  return [
    { name: 'space:', path: '', isRoot: true },
    ...breadcrumbs.value.map((crumb) => ({
      name: crumb.name,
      path: crumb.path,
      isRoot: false,
    })),
  ]
})
const breadcrumbRowRef = ref<HTMLElement | null>(null)
const breadcrumbNavRef = ref<HTMLElement | null>(null)
const collapsedCount = ref(0)
const visibleCrumbs = computed(() => allCrumbs.value.slice(collapsedCount.value))

let fitSeq = 0
let breadcrumbObserver: ResizeObserver | null = null

const fitBreadcrumbs = async () => {
  const seq = ++fitSeq
  if (!allCrumbs.value.length) {
    collapsedCount.value = 0
    return
  }
  collapsedCount.value = 0
  await nextTick()
  if (seq !== fitSeq) return
  const row = breadcrumbRowRef.value
  const nav = breadcrumbNavRef.value
  if (!row || !nav || row.clientWidth <= 0) return
  // Measure actual child span width (not nav.scrollWidth, which is floored by nav.clientWidth
  // and reads 22px wider while `<` is still expanding from 0 to 20px) against the settled nav width.
  const targetNavWidth = Math.max(0, row.clientWidth - (allCrumbs.value.length > 0 ? 22 : 0))
  const maxCollapse = allCrumbs.value.length - 1
  const navContentWidth = () => {
    const last = nav.lastElementChild
    if (!last) return 0
    return last.getBoundingClientRect().right - nav.getBoundingClientRect().left
  }
  while (collapsedCount.value < maxCollapse && navContentWidth() > targetNavWidth + 1) {
    collapsedCount.value += 1
    await nextTick()
    if (seq !== fitSeq) return
  }
}

watch(
  [allCrumbs, isSearching, () => props.open],
  ([, searching, open]) => {
    if (!isSheet() && open && !searching) void fitBreadcrumbs()
  },
  { immediate: true }
)

onMounted(() => {
  if (typeof ResizeObserver === 'undefined' || isSheet()) return
  breadcrumbObserver = new ResizeObserver(() => {
    if (props.open && !isSearching.value && allCrumbs.value.length) void fitBreadcrumbs()
  })
  if (breadcrumbRowRef.value) breadcrumbObserver.observe(breadcrumbRowRef.value)
})

watch(breadcrumbRowRef, (el, prev) => {
  if (!breadcrumbObserver) return
  if (prev) breadcrumbObserver.unobserve(prev)
  if (el) breadcrumbObserver.observe(el)
})

onBeforeUnmount(() => {
  breadcrumbObserver?.disconnect()
  breadcrumbObserver = null
})

const isSelected = (entry: CloudFile) => props.selectedFileIds.has(cloudEntryKey(entry))

const fileIconOf = (entry: CloudFile) =>
  filePreviewIcon(entry.name, entry.content_type, entry.preview_kind)

const folderIconOf = spaceFolderIcon

const folderDisplayName = (entry: CloudFile): string =>
  resolveUploadFolderTitle(entry, chatStore.treeActivities) || entry.name

const entryMetaLabel = (entry: CloudFile): string => {
  if (committedIsSearching.value) {
    const clean = entry.path.replace(/^\/+|\/+$/g, '')
    const slash = clean.lastIndexOf('/')
    if (slash > 0) {
      const dir = clean.slice(0, slash)
      const tail = dir.split('/').at(-1)
      if (tail) return tail
    }
  }
  return entry.size ? formatImageSize(entry.size) : ''
}

const navigateFolder = (path: string, dir?: 'left' | 'right') => {
  const clean = path.replace(/^\/+|\/+$/g, '')
  if (clean === currentPath.value && !searchQuery.value.trim()) return
  if (dir) {
    drillDir.value = dir
  } else {
    const nextDepth = clean ? clean.split('/').length : 0
    drillDir.value = nextDepth >= breadcrumbs.value.length ? 'right' : 'left'
  }
  enterFolder(clean)
}

const clearSearch = () => {
  drillDir.value = 'left'
  searchQuery.value = ''
}

const back = (): boolean => {
  if (searchQuery.value.trim()) {
    clearSearch()
    return true
  }
  if (currentPath.value) {
    navigateFolder(parentPath.value, 'left')
    return true
  }
  return false
}

const LOAD_MORE_THRESHOLD_PX = 80

const handleListScroll = (event: Event) => {
  if (!hasMore.value || isLoadingMore.value) return
  const el = event.currentTarget as HTMLElement | null
  if (!el) return
  if (el.scrollHeight - el.scrollTop - el.clientHeight <= LOAD_MORE_THRESHOLD_PX) {
    void loadMore()
  }
}

const handlePick = (entry: CloudFile) => {
  emit('pick', toSpacePickedAttachment(entry))
}

defineExpose({
  currentPath,
  back,
  focusSearch: () => searchInputRef.value?.focus({ preventScroll: true }),
})
</script>

<template>
  <div class="flex min-h-0 flex-1 flex-col">
    <!-- Mobile Sheet Header & Search -->
    <template v-if="isSheet()">
      <div class="px-4 pt-3 pb-2">
        <div class="mb-2 flex items-center justify-between">
          <span class="text-xs font-medium text-ink-2">{{ t('files.title') }}</span>
          <div
            v-if="!isSearching && breadcrumbs.length"
            class="flex items-center gap-1 overflow-x-auto text-meta text-ink-3 scrollbar-hide"
          >
            <button
              type="button"
              class="shrink-0 rounded px-1 py-0.5 hover:bg-fill-1 hover:text-ink"
              @click="navigateFolder('', 'left')"
            >
              {{ t('spacePicker.rootDir') }}
            </button>
            <template v-for="crumb in breadcrumbs" :key="crumb.path">
              <ChevronRight :size="11" class="shrink-0" />
              <button
                type="button"
                class="max-w-[96px] shrink-0 truncate rounded px-1 py-0.5 hover:bg-fill-1 hover:text-ink"
                :class="crumb.path === currentPath ? 'font-medium text-ink' : ''"
                @click="navigateFolder(crumb.path)"
              >
                {{ crumb.name }}
              </button>
            </template>
          </div>
        </div>

        <div class="relative flex items-center">
          <Search :size="14" class="pointer-events-none absolute left-3 text-ink-3" />
          <input
            ref="searchInputRef"
            v-model="searchQuery"
            type="text"
            role="searchbox"
            data-testid="mobile-sheet-space-search"
            :placeholder="t('spacePicker.searchPlaceholder')"
            :aria-label="t('files.searchSpaceAria')"
            class="surface-input h-9 w-full rounded-lg pl-9 pr-8 text-xs text-ink placeholder:text-ink-3"
          />
          <button
            v-if="searchQuery"
            type="button"
            class="absolute right-2 grid h-5 w-5 place-items-center rounded text-ink-3 hover:bg-fill-2 hover:text-ink"
            :aria-label="t('spacePicker.clearSearchAria')"
            @click="clearSearch"
          >
            <X :size="12" />
          </button>
        </div>
      </div>

      <div class="min-h-0 flex-1 overflow-y-auto px-4 pb-3" @scroll="handleListScroll">
        <div
          v-if="isLoading"
          class="flex items-center justify-center gap-2 py-8 text-xs text-ink-3"
        >
          <Loader2 :size="14" class="animate-spin" />
          <span>{{ t('common.loading') }}</span>
        </div>

        <div v-else-if="errorMessage" class="px-2 py-6 text-center text-xs text-danger-ink">
          <p>{{ errorMessage }}</p>
          <button
            type="button"
            class="mt-2 rounded-md bg-fill-1 px-2.5 py-1 text-ink-2 hover:bg-fill-2 hover:text-ink"
            @click="reload"
          >
            {{ t('files.retry') }}
          </button>
        </div>

        <template v-else>
          <div v-if="imageEntries.length" class="mb-3">
            <div class="flex gap-2 overflow-x-auto pb-1 scrollbar-hide">
              <button
                v-for="img in imageEntries"
                :key="cloudEntryKey(img)"
                type="button"
                data-testid="mobile-sheet-space-image"
                class="space-browser-thumb relative h-16 w-16 shrink-0 overflow-hidden rounded-lg border border-edge bg-fill-1"
                :class="{ 'is-selected': isSelected(img) }"
                :title="img.path"
                @click="handlePick(img)"
              >
                <img
                  :src="spaceEntryThumbUrl(img)"
                  :alt="img.name"
                  loading="lazy"
                  class="h-full w-full object-cover"
                />
                <span
                  v-if="isSelected(img)"
                  class="absolute right-1 top-1 grid h-4 w-4 place-items-center rounded-full bg-accent-color text-on-accent"
                >
                  <Check :size="10" />
                </span>
              </button>
            </div>
          </div>

          <div v-if="folderEntries.length" class="space-y-1">
            <button
              v-for="folder in folderEntries"
              :key="folder.id || folder.path"
              type="button"
              data-testid="mobile-sheet-space-folder"
              class="flex w-full items-center gap-2.5 rounded-xl px-2.5 py-2 text-left text-xs text-ink-soft transition-colors active:bg-fill-1"
              @click="navigateFolder(folder.path, 'right')"
            >
              <component :is="folderIconOf(folder.name)" :size="16" class="shrink-0 text-ink-2" />
              <span class="min-w-0 flex-1 truncate font-medium text-ink">
                {{ folderDisplayName(folder) }}
              </span>
              <ChevronRight :size="14" class="shrink-0 text-ink-3" />
            </button>
          </div>

          <div v-if="fileEntries.length" class="mt-1 space-y-1">
            <button
              v-for="file in fileEntries"
              :key="cloudEntryKey(file)"
              type="button"
              data-testid="mobile-sheet-space-file"
              class="flex w-full items-center gap-2.5 rounded-xl px-2.5 py-2 text-left text-xs transition-colors active:bg-fill-1"
              :class="isSelected(file) ? 'bg-accent-fill-1 text-ink' : 'text-ink-soft'"
              @click="handlePick(file)"
            >
              <component :is="fileIconOf(file)" :size="16" class="shrink-0 text-ink-2" />
              <div class="min-w-0 flex-1">
                <p class="truncate font-medium text-ink">{{ file.name }}</p>
                <p class="truncate text-meta tabular-nums text-ink-3">
                  {{ isSearching ? file.path : formatImageSize(file.size ?? 0) }}
                </p>
              </div>
              <span
                v-if="isSelected(file)"
                class="inline-flex shrink-0 items-center gap-0.5 text-meta font-medium text-accent-ink"
              >
                <Check :size="13" />
                {{ t('spacePicker.added') }}
              </span>
            </button>
          </div>

          <p
            v-if="!imageEntries.length && !folderEntries.length && !fileEntries.length && !hasMore"
            class="py-8 text-center text-xs text-ink-3"
          >
            {{ isSearching ? t('spacePicker.noMatchingFiles') : t('env.emptyDir') }}
          </p>

          <button
            v-if="hasMore"
            type="button"
            data-testid="mobile-sheet-space-load-more"
            class="mt-1 flex w-full items-center justify-center gap-1.5 rounded-lg px-3 py-1.5 text-xs text-ink-2 transition-colors hover:bg-fill-1 disabled:opacity-60 cursor-pointer"
            :disabled="isLoadingMore"
            @click="loadMore"
          >
            <Loader2 v-if="isLoadingMore" :size="14" class="animate-spin" />
            <span>{{ isLoadingMore ? t('common.loading') : t('env.loadMore') }}</span>
          </button>
        </template>
      </div>
    </template>

    <!-- Desktop Popover: aligned to ComposerResponderMenu (flat rounded-md search, breadcrumb, concentric rows) -->
    <template v-else>
      <div class="shrink-0 px-2 pt-2 pb-1">
        <div
          class="surface-input flex h-8 items-center gap-1.5 rounded-md px-2.5 transition-colors duration-150"
        >
          <Search :size="13" class="shrink-0 text-ink-3" aria-hidden="true" />
          <input
            ref="searchInputRef"
            v-model="searchQuery"
            type="text"
            role="searchbox"
            data-testid="composer-space-search"
            :placeholder="t('spacePicker.searchPlaceholder')"
            :aria-label="t('files.searchSpaceAria')"
            class="min-w-0 flex-1 border-0 bg-transparent text-xs text-ink placeholder:text-ink-3 outline-none"
          />
          <button
            v-if="searchQuery"
            type="button"
            class="grid h-4 w-4 shrink-0 place-items-center rounded-sm text-ink-3 transition-colors hover:bg-fill-2 hover:text-ink cursor-pointer"
            :aria-label="t('spacePicker.clearSearchAria')"
            @click="clearSearch"
          >
            <X :size="11" />
          </button>
        </div>
      </div>

      <!-- Breadcrumb bar stays stationary at fixed height while the list slides underneath -->
      <div class="menu-section shrink-0">
        <template v-if="isSearching">
          <span class="px-1">{{ t('files.searchResultsAria') }}</span>
          <span
            v-if="!isLoading && !errorMessage && committedIsSearching"
            class="px-1 text-label-sm font-normal tabular-nums text-ink-3 shrink-0"
          >
            {{ t('spacePicker.resultCount', { count: totalCount }) }}
          </span>
        </template>
        <div v-else ref="breadcrumbRowRef" class="breadcrumb-row">
          <span class="breadcrumb-back-slot shrink-0" :class="{ 'is-shown': allCrumbs.length > 0 }">
            <button
              type="button"
              data-testid="composer-space-back"
              class="breadcrumb-back"
              :title="t('spacePicker.goUp')"
              :aria-label="t('spacePicker.goUp')"
              :tabindex="allCrumbs.length ? 0 : -1"
              :aria-hidden="!allCrumbs.length || undefined"
              :disabled="!allCrumbs.length"
              @click="navigateFolder(parentPath, 'left')"
            >
              <ChevronLeft :size="14" />
            </button>
          </span>
          <nav
            ref="breadcrumbNavRef"
            class="breadcrumb-nav"
            :aria-label="t('spacePicker.currentPathAria')"
          >
            <span
              v-if="!allCrumbs.length"
              data-testid="composer-space-current"
              class="breadcrumb-current"
            >
              space:/
            </span>
            <template v-else>
              <template v-if="collapsedCount > 0">
                <button
                  type="button"
                  data-testid="composer-space-breadcrumb-root"
                  class="breadcrumb-btn shrink-0"
                  :title="t('spacePicker.backToSpaceRootTitle')"
                  :aria-label="t('spacePicker.backToRootAria')"
                  @click="navigateFolder('', 'left')"
                >
                  …
                </button>
                <span class="breadcrumb-sep shrink-0" aria-hidden="true">/</span>
              </template>
              <template v-for="(crumb, idx) in visibleCrumbs" :key="crumb.path || '__root__'">
                <span v-if="idx > 0" class="breadcrumb-sep shrink-0" aria-hidden="true">/</span>
                <button
                  v-if="idx < visibleCrumbs.length - 1"
                  type="button"
                  class="breadcrumb-btn shrink-0"
                  :data-testid="
                    crumb.isRoot ? 'composer-space-breadcrumb-root' : 'composer-space-breadcrumb'
                  "
                  :title="crumb.isRoot ? t('spacePicker.backToSpaceRootTitle') : crumb.path"
                  @click="navigateFolder(crumb.path, 'left')"
                >
                  {{ crumb.name }}
                </button>
                <span
                  v-else
                  data-testid="composer-space-current"
                  class="breadcrumb-current is-leaf"
                  :class="collapsedCount >= allCrumbs.length - 1 ? 'min-w-0 truncate' : 'shrink-0'"
                  :title="crumb.path"
                  aria-current="location"
                >
                  {{ crumb.name }}
                </span>
              </template>
            </template>
          </nav>
        </div>
      </div>

      <div ref="listBoxRef" class="space-list-box shrink-0">
        <div ref="listStageRef" class="space-list-stage">
          <Transition :name="drillName">
            <div :key="committedListKey" class="space-list-page">
              <div
                class="space-list-scroll overflow-y-auto p-1 space-y-0.5 scrollbar-hide"
                role="listbox"
                :aria-label="
                  committedIsSearching
                    ? t('files.searchResultsAria')
                    : breadcrumbs.at(-1)?.name || 'space:/'
                "
                @scroll="handleListScroll"
              >
                <div
                  v-if="isLoading"
                  class="flex items-center justify-center gap-2 py-8 text-xs text-ink-3"
                >
                  <Loader2 :size="14" class="animate-spin" />
                  <span>{{ t('common.loading') }}</span>
                </div>

                <div v-else-if="errorMessage" class="px-3 py-6 text-center text-xs text-danger-ink">
                  <p>{{ errorMessage }}</p>
                  <button
                    type="button"
                    class="mt-2 rounded-md bg-fill-1 px-2.5 py-1 text-ink-2 hover:bg-fill-2 hover:text-ink"
                    @click="reload"
                  >
                    {{ t('files.retry') }}
                  </button>
                </div>

                <template v-else>
                  <!-- Folders -->
                  <button
                    v-for="folder in folderEntries"
                    :key="folder.id || folder.path"
                    type="button"
                    data-testid="composer-space-folder-item"
                    class="w-full px-3 py-1.5 text-left rounded-lg hover:bg-fill-1 transition-all duration-200 group cursor-pointer"
                    :title="folder.path"
                    @click="navigateFolder(folder.path, 'right')"
                  >
                    <div class="flex items-center gap-2.5">
                      <span
                        class="grid h-5 w-5 shrink-0 place-items-center text-ink-2 group-hover:scale-105 group-hover:text-ink transition-all duration-300"
                        aria-hidden="true"
                      >
                        <component :is="folderIconOf(folder.name)" :size="15" />
                      </span>
                      <span class="text-xs font-medium text-ink truncate flex-1">
                        {{ folderDisplayName(folder) }}
                      </span>
                      <ChevronRight
                        :size="14"
                        class="text-ink-3 group-hover:text-ink-2 group-hover:translate-x-0.5 transition-all shrink-0"
                        aria-hidden="true"
                      />
                    </div>
                  </button>

                  <!-- Files & images in one unified single-line row pattern -->
                  <button
                    v-for="entry in selectableEntries"
                    :key="cloudEntryKey(entry)"
                    type="button"
                    role="option"
                    :aria-selected="isSelected(entry)"
                    :data-testid="
                      isSpaceEntryImage(entry)
                        ? 'composer-space-image-item'
                        : 'composer-space-file-item'
                    "
                    class="w-full px-3 py-1.5 text-left rounded-lg transition-all duration-200 group cursor-pointer"
                    :class="
                      isSelected(entry)
                        ? 'bg-accent-fill-1 hover:bg-accent-fill-2'
                        : 'hover:bg-fill-1'
                    "
                    :title="entry.path"
                    @click="handlePick(entry)"
                  >
                    <div class="flex items-center gap-2.5">
                      <span
                        v-if="isSpaceEntryImage(entry)"
                        class="space-row-thumb shrink-0 group-hover:scale-105 transition-transform duration-300"
                      >
                        <img
                          :src="spaceEntryThumbUrl(entry)"
                          :alt="entry.name"
                          loading="lazy"
                          class="h-full w-full object-cover"
                        />
                      </span>
                      <span
                        v-else
                        class="grid h-5 w-5 shrink-0 place-items-center group-hover:scale-105 transition-transform duration-300"
                        :class="isSelected(entry) ? 'text-accent-ink' : 'text-ink-2'"
                        aria-hidden="true"
                      >
                        <component :is="fileIconOf(entry)" :size="15" />
                      </span>
                      <span
                        class="text-xs font-medium truncate flex-1"
                        :class="isSelected(entry) ? 'text-accent-ink' : 'text-ink'"
                      >
                        {{ entry.name }}
                      </span>
                      <Check v-if="isSelected(entry)" class="w-3 h-3 text-accent-ink shrink-0" />
                      <span
                        v-else-if="entryMetaLabel(entry)"
                        class="max-w-[72px] truncate text-label-sm tabular-nums text-ink-3 shrink-0"
                      >
                        {{ entryMetaLabel(entry) }}
                      </span>
                    </div>
                  </button>

                  <p
                    v-if="!folderEntries.length && !selectableEntries.length && !hasMore"
                    class="py-8 text-center text-xs text-ink-3"
                  >
                    {{
                      committedIsSearching ? t('spacePicker.noMatchingFiles') : t('env.emptyDir')
                    }}
                  </p>

                  <button
                    v-if="hasMore"
                    type="button"
                    data-testid="composer-space-load-more"
                    class="flex w-full items-center justify-center gap-1.5 rounded-lg px-3 py-1.5 text-xs text-ink-2 transition-colors hover:bg-fill-1 disabled:opacity-60 cursor-pointer"
                    :disabled="isLoadingMore"
                    @click="loadMore"
                  >
                    <Loader2 v-if="isLoadingMore" :size="14" class="animate-spin" />
                    <span>{{ isLoadingMore ? t('common.loading') : t('env.loadMore') }}</span>
                  </button>
                </template>
              </div>
            </div>
          </Transition>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.menu-section {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 30px;
  padding: 2px 8px 0;
  font-size: var(--text-meta);
  font-weight: 500;
  color: var(--ink-2);
  line-height: var(--text-meta--line-height);
}
.breadcrumb-row {
  display: flex;
  min-width: 0;
  flex: 1;
  align-items: center;
}
.breadcrumb-back-slot {
  display: flex;
  align-items: center;
  width: 0;
  margin-right: 0;
  opacity: 0;
  overflow: hidden;
  pointer-events: none;
  transition:
    width var(--motion-layout-duration) var(--motion-layout),
    margin-right var(--motion-layout-duration) var(--motion-layout),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.breadcrumb-back-slot.is-shown {
  width: 20px;
  margin-right: 2px;
  opacity: 1;
  pointer-events: auto;
}
.breadcrumb-back {
  display: grid;
  place-items: center;
  width: 20px;
  height: 20px;
  flex-shrink: 0;
  border-radius: var(--radius-sm);
  color: var(--ink-2);
  cursor: pointer;
  transform: translateX(-6px);
  transition:
    transform var(--motion-layout-duration) var(--motion-layout),
    background-color var(--motion-fade-duration) var(--motion-fade),
    color var(--motion-fade-duration) var(--motion-fade);
}
.breadcrumb-back-slot.is-shown .breadcrumb-back {
  transform: translateX(0);
}
.breadcrumb-back:hover {
  background: var(--fill-1);
  color: var(--ink);
}
.breadcrumb-nav {
  display: flex;
  align-items: center;
  gap: 2px;
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
}
.breadcrumb-btn {
  padding: 2px 4px;
  border-radius: var(--radius-sm);
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  font-weight: 500;
  color: var(--ink-3);
  cursor: pointer;
  transition:
    background-color var(--motion-fade-duration) var(--motion-fade),
    color var(--motion-fade-duration) var(--motion-fade);
}
.breadcrumb-btn:hover {
  background: var(--fill-1);
  color: var(--ink);
}
.breadcrumb-sep {
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  color: var(--ink-3);
  opacity: 0.55;
  user-select: none;
}
.breadcrumb-current {
  padding: 2px 4px;
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  font-weight: 500;
  color: var(--ink-2);
}
.breadcrumb-current.is-leaf {
  color: var(--ink);
}
.space-list-box {
  overflow-x: clip;
}
.space-list-stage {
  position: relative;
}
.space-list-scroll {
  max-height: var(--space-list-max-h, 248px);
}
.space-drill-right-enter-active,
.space-drill-right-leave-active,
.space-drill-left-enter-active,
.space-drill-left-leave-active {
  transition:
    transform var(--motion-layout-duration) var(--motion-layout),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.space-drill-right-leave-active,
.space-drill-left-leave-active {
  position: absolute;
  inset: 0 0 auto;
  pointer-events: none;
}
.space-drill-right-enter-from,
.space-drill-left-leave-to {
  opacity: 0;
  transform: translateX(24px);
}
.space-drill-right-leave-to,
.space-drill-left-enter-from {
  opacity: 0;
  transform: translateX(-24px);
}
.space-row-thumb {
  width: 20px;
  height: 20px;
  overflow: hidden;
  border-radius: var(--radius-sm);
  background: var(--fill-1);
  box-shadow: inset 0 0 0 1px var(--line);
}
.space-browser-thumb.is-selected {
  border-color: var(--accent-color);
  box-shadow: 0 0 0 1px var(--accent-color);
}
button:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
@media (prefers-reduced-motion: reduce) {
  .breadcrumb-back-slot,
  .breadcrumb-back,
  .breadcrumb-btn,
  .space-drill-right-enter-active,
  .space-drill-right-leave-active,
  .space-drill-left-enter-active,
  .space-drill-left-leave-active {
    transition: none;
  }
}
</style>
