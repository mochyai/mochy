<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from '@/shared/i18n'
import { Copy, Download, Eye, Folder, FolderOpen, Pencil, Quote, Trash2 } from '@/shared/icons'
import type { CloudFile } from '@/features/cloud-space'
import { focusFirstMenuItem, handleMenuKeydown } from '@/shared/lib/menuKeyboard'
import { isAgentsSpacePath } from '@/shared/uri/deliverableUri'

const props = defineProps<{
  entry: CloudFile | null
  x: number
  y: number
  inChat?: boolean
  expanded?: boolean
}>()

const emit = defineEmits<{
  close: []
  preview: [entry: CloudFile]
  quote: [entry: CloudFile]
  download: [entry: CloudFile]
  copyPath: [entry: CloudFile]
  toggleFolder: [entry: CloudFile]
  openManager: [entry: CloudFile]
  rename: [entry: CloudFile]
  move: [entry: CloudFile]
  delete: [entry: CloudFile]
}>()

const { t } = useI18n()
const menuRef = ref<HTMLElement | null>(null)
const posLeft = ref(0)
const posTop = ref(0)

const canQuote = computed(() =>
  Boolean(props.entry && !props.entry.is_dir && !isAgentsSpacePath(props.entry.path))
)

const GUTTER = 12
function placeMenu() {
  const el = menuRef.value
  if (!el || !props.entry) return
  const rect = el.getBoundingClientRect()
  const maxLeft = Math.max(GUTTER, window.innerWidth - rect.width - GUTTER)
  const maxTop = Math.max(GUTTER, window.innerHeight - rect.height - GUTTER)
  posLeft.value = Math.max(GUTTER, Math.min(props.x, maxLeft))
  posTop.value = Math.max(GUTTER, Math.min(props.y, maxTop))
}

watch(
  () => [props.entry, props.x, props.y] as const,
  ([entry]) => {
    if (!entry) return
    posLeft.value = props.x
    posTop.value = props.y
    void nextTick(() => {
      placeMenu()
      focusFirstMenuItem(menuRef.value)
    })
  },
  { immediate: true }
)

const close = () => emit('close')

const pick = (fn: (target: CloudFile) => void) => {
  if (!props.entry) return
  fn(props.entry)
  close()
}

const onPointerDown = (event: PointerEvent) => {
  if (!props.entry) return
  if (menuRef.value && event.composedPath().includes(menuRef.value)) return
  close()
}

const onKeydown = (event: KeyboardEvent) => {
  if (!props.entry) return
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    close()
  }
}

const onMenuKeydown = (event: KeyboardEvent) => {
  handleMenuKeydown(event, close)
}

const onViewportChange = () => {
  if (props.entry) close()
}

onMounted(() => {
  document.addEventListener('pointerdown', onPointerDown, true)
  document.addEventListener('keydown', onKeydown)
  window.addEventListener('resize', onViewportChange)
  document.addEventListener('scroll', onViewportChange, true)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onPointerDown, true)
  document.removeEventListener('keydown', onKeydown)
  window.removeEventListener('resize', onViewportChange)
  document.removeEventListener('scroll', onViewportChange, true)
})
</script>

<template>
  <Teleport to="body">
    <div
      v-if="entry"
      ref="menuRef"
      data-testid="file-tree-context-menu"
      class="file-tree-context-menu workspace-popover fixed z-[140] min-w-[176px] rounded-xl p-1"
      :style="{ left: `${posLeft}px`, top: `${posTop}px` }"
      role="menu"
      :aria-label="t('files.entryMenuAria', { name: entry.name })"
      @keydown="onMenuKeydown"
      @contextmenu.prevent
    >
      <template v-if="!entry.is_dir">
        <button
          type="button"
          role="menuitem"
          data-testid="tree-menu-preview"
          class="tree-menu-item"
          @click="pick((target) => emit('preview', target))"
        >
          <Eye :size="14" aria-hidden="true" />
          <span>{{ t('env.preview') }}</span>
        </button>
        <button
          v-if="canQuote"
          type="button"
          role="menuitem"
          data-testid="tree-menu-quote"
          class="tree-menu-item"
          @click="pick((target) => emit('quote', target))"
        >
          <Quote :size="13" aria-hidden="true" />
          <span>{{ t('files.quoteToChat') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          data-testid="tree-menu-download"
          class="tree-menu-item"
          @click="pick((target) => emit('download', target))"
        >
          <Download :size="14" aria-hidden="true" />
          <span>{{ t('env.download') }}</span>
        </button>
      </template>
      <template v-else>
        <button
          v-if="inChat"
          type="button"
          role="menuitem"
          data-testid="tree-menu-toggle"
          class="tree-menu-item"
          @click="pick((target) => emit('toggleFolder', target))"
        >
          <component :is="expanded ? Folder : FolderOpen" :size="14" aria-hidden="true" />
          <span>{{ expanded ? t('files.collapseSubdirAria') : t('files.expandSubdirAria') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          data-testid="tree-menu-open-manager"
          class="tree-menu-item"
          @click="pick((target) => emit('openManager', target))"
        >
          <FolderOpen :size="14" aria-hidden="true" />
          <span>{{ inChat ? t('files.openInManager') : t('env.openDir') }}</span>
        </button>
      </template>

      <button
        type="button"
        role="menuitem"
        data-testid="tree-menu-copy-path"
        class="tree-menu-item"
        @click="pick((target) => emit('copyPath', target))"
      >
        <Copy :size="14" aria-hidden="true" />
        <span>{{ t('env.copyPath') }}</span>
      </button>

      <div class="my-1 h-px bg-line" role="separator" />

      <button
        type="button"
        role="menuitem"
        data-testid="tree-menu-rename"
        class="tree-menu-item"
        @click="pick((target) => emit('rename', target))"
      >
        <Pencil :size="14" aria-hidden="true" />
        <span>{{ t('env.rename') }}</span>
      </button>
      <button
        type="button"
        role="menuitem"
        data-testid="tree-menu-move"
        class="tree-menu-item"
        @click="pick((target) => emit('move', target))"
      >
        <FolderOpen :size="14" aria-hidden="true" />
        <span>{{ t('files.moveTo') }}</span>
      </button>

      <div class="my-1 h-px bg-line" role="separator" />

      <button
        type="button"
        role="menuitem"
        data-testid="tree-menu-delete"
        class="tree-menu-item is-danger"
        @click="pick((target) => emit('delete', target))"
      >
        <Trash2 :size="14" aria-hidden="true" />
        <span>{{ t('files.delete') }}</span>
      </button>
    </div>
  </Teleport>
</template>

<style scoped>
.tree-menu-item {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 32px;
  padding: 0 10px;
  border-radius: var(--radius-md);
  text-align: left;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  color: var(--ink);
  transition: background-color var(--motion-fade-duration) var(--motion-fade);
}
.tree-menu-item:hover,
.tree-menu-item:focus-visible {
  background-color: var(--fill-1);
  outline: none;
}
.tree-menu-item.is-danger {
  color: var(--danger-ink);
}
.tree-menu-item.is-danger:hover,
.tree-menu-item.is-danger:focus-visible {
  background-color: var(--danger-soft);
}
@media (pointer: coarse) {
  .tree-menu-item {
    min-height: 44px;
  }
}
</style>
