<script setup lang="ts">
import { computed } from 'vue'
import { ChevronDown } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { useUploadTitle } from './useUploadTitle'
import Collapse from '@/shared/ui/Collapse.vue'
import { cloudEntryKey, type CloudFile } from '@/features/cloud-space'
import FileSpaceTreeFileRow from './FileSpaceTreeFileRow.vue'
import {
  formatSpaceUri,
  isHiddenSpacePath,
  normalizeSpacePath,
  sortSpaceEntries,
  spaceFolderIcon,
} from './fileSpaceState'

const props = defineProps<{
  folder: CloudFile
  depth: number
  activePath: string
  activeFileId?: string | null
  expandedPaths: Record<string, boolean>
  childrenByPath: Record<string, CloudFile[]>
  showHidden: boolean
  inChat?: boolean
}>()

const emit = defineEmits<{
  select: [path: string]
  toggle: [path: string]
  previewFile: [file: CloudFile]
  quoteFile: [file: CloudFile]
  contextMenuEntry: [payload: { entry: CloudFile; x: number; y: number }]
}>()

const { t } = useI18n()
const sessionTitle = useUploadTitle(() => props.folder)
const folderPath = computed(() => normalizeSpacePath(props.folder.path))
const isActive = computed(() => !props.inChat && props.activePath === folderPath.value)
const isHidden = computed(() => isHiddenSpacePath(folderPath.value))
const isExpanded = computed(() => Boolean(props.expandedPaths[folderPath.value]))

const visibleChildren = computed(() => {
  const raw = props.childrenByPath[folderPath.value]
  if (!raw) return []
  const filtered = raw.filter((item) => {
    if (!props.showHidden && item.name.startsWith('.')) return false
    return true
  })
  return sortSpaceEntries(filtered, false)
})

const childFolders = computed(() => visibleChildren.value.filter((item) => item.is_dir))
const childFiles = computed(() => visibleChildren.value.filter((item) => !item.is_dir))

const hasKnownChildren = computed(() => {
  const raw = props.childrenByPath[folderPath.value]
  if (raw === undefined) return true
  return visibleChildren.value.length > 0
})

const folderIcon = computed(() => spaceFolderIcon(props.folder.name))

const onFolderClick = () => {
  if (props.inChat) {
    emit('toggle', folderPath.value)
    return
  }
  emit('select', folderPath.value)
}

const onFolderMouseDown = (event: MouseEvent) => {
  if (event.button === 2 || (event.button === 0 && event.ctrlKey)) {
    event.preventDefault()
  }
}

const onFolderContextMenu = (event: MouseEvent) => {
  document.getSelection()?.removeAllRanges()
  emit('contextMenuEntry', { entry: props.folder, x: event.clientX, y: event.clientY })
}
</script>

<template>
  <div class="cloud-tree-node">
    <div class="flex items-center gap-0.5">
      <button
        v-if="hasKnownChildren"
        type="button"
        class="tree-chevron-btn grid h-11 w-11 md:h-7 md:w-5 shrink-0 place-items-center rounded-md text-ink-3 hover:bg-fill-1 hover:text-ink"
        :aria-label="isExpanded ? t('files.collapseSubdirAria') : t('files.expandSubdirAria')"
        :aria-expanded="isExpanded"
        @click.stop="emit('toggle', folderPath)"
      >
        <span class="tree-chevron-glyph" :class="{ 'is-open': isExpanded }">
          <ChevronDown :size="13" aria-hidden="true" />
        </span>
      </button>
      <span v-else class="w-11 md:w-5 shrink-0" aria-hidden="true" />

      <button
        type="button"
        class="nav-row cloud-loc-row flex min-h-11 md:min-h-8 min-w-0 flex-1 items-center gap-2 rounded-md px-2.5 text-left"
        :class="{
          'nav-selected': isActive,
          'text-ink-2 font-mono text-xs': isHidden && !isActive,
          'font-mono text-xs': isHidden && isActive,
        }"
        :aria-current="isActive ? 'page' : undefined"
        :title="formatSpaceUri(folderPath)"
        @click="onFolderClick"
        @mousedown="onFolderMouseDown"
        @contextmenu.prevent="onFolderContextMenu"
      >
        <component
          :is="folderIcon"
          :size="depth > 0 ? 15 : 17"
          class="nav-icon shrink-0 text-ink-3"
          aria-hidden="true"
        />
        <span class="min-w-0 flex-1 truncate" :class="depth > 0 ? 'text-xs' : 'text-sm'">
          {{ sessionTitle || folder.name }}
        </span>
      </button>
    </div>

    <Collapse v-if="hasKnownChildren" :open="isExpanded" lazy>
      <div v-if="childFolders.length > 0 || childFiles.length > 0" class="cloud-tree-children">
        <FileSpaceTreeBranch
          v-for="child in childFolders"
          :key="child.path"
          :folder="child"
          :depth="depth + 1"
          :active-path="activePath"
          :active-file-id="activeFileId"
          :expanded-paths="expandedPaths"
          :children-by-path="childrenByPath"
          :show-hidden="showHidden"
          :in-chat="inChat"
          @select="(p) => emit('select', p)"
          @toggle="(p) => emit('toggle', p)"
          @preview-file="(f) => emit('previewFile', f)"
          @quote-file="(f) => emit('quoteFile', f)"
          @context-menu-entry="(payload) => emit('contextMenuEntry', payload)"
        />

        <FileSpaceTreeFileRow
          v-for="file in childFiles"
          :key="file.path"
          :entry="file"
          :selected="activeFileId === cloudEntryKey(file)"
          @preview="(f) => emit('previewFile', f)"
          @quote="(f) => emit('quoteFile', f)"
          @contextmenu="(payload) => emit('contextMenuEntry', payload)"
        />
      </div>
    </Collapse>
  </div>
</template>

<style scoped>
.cloud-loc-row {
  user-select: none;
  -webkit-user-select: none;
}

.tree-chevron-glyph {
  display: grid;
  place-items: center;
  transform: rotate(-90deg);
  transition: transform var(--motion-layout-duration) var(--motion-layout);
}

.tree-chevron-glyph.is-open {
  transform: rotate(0deg);
}

.cloud-tree-children {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin-left: 16px;
  padding: 2px 0 2px 10px;
}

.cloud-tree-children::before {
  content: '';
  position: absolute;
  left: 0;
  top: 4px;
  bottom: 4px;
  width: 1px;
  background: linear-gradient(
    180deg,
    transparent 0%,
    var(--line) 18%,
    var(--line) 82%,
    transparent 100%
  );
  pointer-events: none;
}
</style>
