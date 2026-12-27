<script setup lang="ts">
import { computed } from 'vue'
import {
  BookOpenText,
  ChevronDown,
  Code2,
  Download,
  FileText,
  Folder,
  Image,
  Upload,
  Zap,
} from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { useUploadTitle } from './useUploadTitle'
import Collapse from '@/shared/ui/Collapse.vue'
import type { CloudFile } from '@/features/cloud-space'
import {
  formatSpaceUri,
  isHiddenSpacePath,
  normalizeSpacePath,
  sortSpaceEntries,
} from './fileSpaceState'

const props = defineProps<{
  folder: CloudFile
  depth: number
  activePath: string
  expandedPaths: Record<string, boolean>
  childrenByPath: Record<string, CloudFile[]>
  showHidden: boolean
}>()

const emit = defineEmits<{
  select: [path: string]
  toggle: [path: string]
}>()

const { t } = useI18n()
const sessionTitle = useUploadTitle(() => props.folder)
const folderPath = computed(() => normalizeSpacePath(props.folder.path))
const isActive = computed(() => props.activePath === folderPath.value)
const isHidden = computed(() => isHiddenSpacePath(folderPath.value))
const isExpanded = computed(() => Boolean(props.expandedPaths[folderPath.value]))

const childFolders = computed(() => {
  const raw = props.childrenByPath[folderPath.value]
  if (!raw) return []
  const filtered = raw.filter((item) => {
    if (!item.is_dir) return false
    if (!props.showHidden && item.name.startsWith('.')) return false
    return true
  })
  return sortSpaceEntries(filtered, false)
})

const hasKnownChildren = computed(() => {
  const raw = props.childrenByPath[folderPath.value]
  if (raw === undefined) return true
  return childFolders.value.length > 0
})

const folderIcon = computed(() => {
  const name = props.folder.name
  if (name === 'Documents') return FileText
  if (name === 'Pictures') return Image
  if (name === 'Projects') return Code2
  if (name === 'Downloads') return Download
  if (name === 'Uploads') return Upload
  if (name === 'memories') return BookOpenText
  if (name === 'skills') return Zap
  return Folder
})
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
        @click="emit('select', folderPath)"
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
      <div v-if="childFolders.length > 0" class="cloud-tree-children">
        <FileSpaceTreeBranch
          v-for="child in childFolders"
          :key="child.path"
          :folder="child"
          :depth="depth + 1"
          :active-path="activePath"
          :expanded-paths="expandedPaths"
          :children-by-path="childrenByPath"
          :show-hidden="showHidden"
          @select="(p) => emit('select', p)"
          @toggle="(p) => emit('toggle', p)"
        />
      </div>
    </Collapse>
  </div>
</template>

<style scoped>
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
