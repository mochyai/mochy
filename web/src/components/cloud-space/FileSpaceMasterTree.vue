<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, onUpdated, ref, watch } from 'vue'
import { BookOpenText, Folder, Home, Loader2, Zap } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { fetchCloudFiles, type CloudFile } from '@/features/cloud-space'
import { springDriver } from '@/shared/motion/springAnimate'
import FileSpaceTreeBranch from './FileSpaceTreeBranch.vue'
import {
  fileSpaceShowHidden,
  fileSpaceTreeRevision,
  getAgentSpaceKind,
  isHiddenSegment,
  normalizeSpacePath,
  sortSpaceEntries,
  splitSpacePath,
  toggleFileSpaceHidden,
} from './fileSpaceState'

const props = withDefaults(
  defineProps<{
    activePath?: string
    collapsed?: boolean
    embedded?: boolean
    fullBleed?: boolean
  }>(),
  {
    activePath: '',
    collapsed: false,
    embedded: false,
    fullBleed: false,
  }
)

const emit = defineEmits<{
  select: [path: string]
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

const rootFolders = ref<CloudFile[]>([])
const loadingRoot = ref(false)
const expandedPaths = ref<Record<string, boolean>>({})
const childrenByPath = ref<Record<string, CloudFile[]>>({})

const TREE_PAGE_LIMIT = 100
const TREE_MAX_PAGES = 50
const directoryGenerations = new Map<string, number>()

const loadDirectoryChildren = async (path: string) => {
  const norm = normalizeSpacePath(path)
  const gen = (directoryGenerations.get(norm) ?? 0) + 1
  directoryGenerations.set(norm, gen)
  try {
    const allFiles: CloudFile[] = []
    let offset = 0
    for (let page = 0; page < TREE_MAX_PAGES; page += 1) {
      const res = await fetchCloudFiles(undefined, TREE_PAGE_LIMIT, offset, norm || undefined)
      if (directoryGenerations.get(norm) !== gen) return
      allFiles.push(...res.files)
      const received = res.files.length
      if (received === 0) break
      offset += received
      if (offset >= res.total) break
    }
    if (directoryGenerations.get(norm) !== gen) return
    if (!norm) {
      rootFolders.value = sortSpaceEntries(
        allFiles.filter((f) => f.is_dir),
        true
      )
    } else {
      childrenByPath.value = {
        ...childrenByPath.value,
        [norm]: allFiles,
      }
    }
  } catch {
    // Keep last loaded tree state on transient errors.
  }
}

const loadRootTree = async () => {
  loadingRoot.value = true
  try {
    await loadDirectoryChildren('')
  } finally {
    loadingRoot.value = false
  }
}

const handleToggleFolder = async (path: string) => {
  const norm = normalizeSpacePath(path)
  const next = !expandedPaths.value[norm]
  expandedPaths.value = { ...expandedPaths.value, [norm]: next }
  if (next && !childrenByPath.value[norm]) {
    await loadDirectoryChildren(norm)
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

watch(fileSpaceTreeRevision, () => {
  void loadDirectoryChildren('')
  for (const [path, open] of Object.entries(expandedPaths.value)) {
    if (open) void loadDirectoryChildren(path)
  }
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
  void loadRootTree()
  window.addEventListener('keydown', handleKeydown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', handleKeydown)
})

const visibleRootFolders = computed(() => rootFolders.value.filter((f) => !isHiddenSegment(f.name)))

const hiddenRootFolders = computed(() =>
  fileSpaceShowHidden.value ? rootFolders.value.filter((f) => isHiddenSegment(f.name)) : []
)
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
      <div class="flex h-[52px] items-center justify-between px-3 md:px-2">
        <h1 v-if="!collapsed" class="text-lg font-medium text-ink">{{ t('files.title') }}</h1>
        <Folder v-else :size="18" class="mx-auto text-ink-2" aria-hidden="true" />
      </div>
    </div>

    <!-- Scrollable tree -->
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
      <!-- Section 1: Unix-home root directory tree -->
      <section class="master-section" :aria-label="t('files.locationsAria')">
        <div v-if="!collapsed" class="master-section-head">
          <span class="master-section-title">{{ t('files.locationsTitle') }}</span>
          <span class="font-mono text-meta text-ink-3">space:/</span>
        </div>

        <div class="master-list">
          <div class="flex items-center gap-0.5">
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
            v-if="loadingRoot && !rootFolders.length"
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
              :expanded-paths="expandedPaths"
              :children-by-path="childrenByPath"
              :show-hidden="fileSpaceShowHidden"
              @select="(p) => emit('select', p)"
              @toggle="handleToggleFolder"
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
              'nav-selected': activeAgentKind === 'memories',
              'justify-center': collapsed,
            }"
            :aria-current="activeAgentKind === 'memories' ? 'page' : undefined"
            title="space:/.agents/memories"
            data-testid="shortcut-memories"
            @click="emit('select', '.agents/memories')"
          >
            <BookOpenText
              :size="17"
              class="shrink-0"
              :class="activeAgentKind === 'memories' ? 'text-accent-ink' : 'text-ink-2'"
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
              'nav-selected': activeAgentKind === 'skills',
              'justify-center': collapsed,
            }"
            :aria-current="activeAgentKind === 'skills' ? 'page' : undefined"
            title="space:/.agents/skills"
            data-testid="shortcut-skills"
            @click="emit('select', '.agents/skills')"
          >
            <Zap
              :size="17"
              class="shrink-0"
              :class="activeAgentKind === 'skills' ? 'text-accent-ink' : 'text-ink-2'"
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
          <span class="font-mono text-meta text-ink-3">dot-prefix</span>
        </div>

        <div class="master-list">
          <FileSpaceTreeBranch
            v-for="folder in hiddenRootFolders"
            :key="folder.path"
            :folder="folder"
            :depth="0"
            :active-path="normalizedActivePath"
            :expanded-paths="expandedPaths"
            :children-by-path="childrenByPath"
            :show-hidden="fileSpaceShowHidden"
            @select="(p) => emit('select', p)"
            @toggle="handleToggleFolder"
          />
        </div>
      </section>
    </div>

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
