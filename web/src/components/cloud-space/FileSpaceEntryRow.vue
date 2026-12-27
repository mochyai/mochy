<script setup lang="ts">
import { computed, nextTick, ref, useId, watch } from 'vue'
import {
  Code2,
  Copy,
  Download,
  File,
  FileText,
  Folder,
  FolderOpen,
  Image,
  MessageSquare,
  MoreVertical,
  Pencil,
  Trash2,
  Upload,
} from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import type { CloudFile } from '@/features/cloud-space'
import { focusFirstMenuItem, handleMenuKeydown } from '@/shared/lib/menuKeyboard'
import { useUploadTitle } from './useUploadTitle'
import { isHiddenSegment } from './fileSpaceState'

const props = defineProps<{
  entry: CloudFile
  selected: boolean
  menuOpen: boolean
}>()

const emit = defineEmits<{
  open: [entry: CloudFile]
  toggleMenu: [entryId: string]
  closeMenu: []
  download: [entry: CloudFile]
  copyPath: [entry: CloudFile]
  quote: [entry: CloudFile]
  rename: [entry: CloudFile]
  move: [entry: CloudFile]
  delete: [entry: CloudFile]
}>()

const { t, locale } = useI18n()
const menuTriggerId = useId()
const menuTriggerRef = ref<HTMLButtonElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)

watch(
  () => props.menuOpen,
  (open) => {
    if (open) void nextTick(() => focusFirstMenuItem(menuRef.value))
  }
)

const onMenuKeydown = (event: KeyboardEvent) => {
  handleMenuKeydown(
    event,
    () => emit('closeMenu'),
    () => menuTriggerRef.value?.focus({ preventScroll: true })
  )
}

const sessionTitle = useUploadTitle(() => props.entry)
const showSubtitle = computed(() => sessionTitle.value && sessionTitle.value !== props.entry.name)
const uuid = computed(() => /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(props.entry.name))
const isDot = computed(() => isHiddenSegment(props.entry.name))

const icon = computed(() => {
  if (props.entry.is_dir) return props.entry.name === 'Uploads' ? Upload : Folder
  if (props.entry.content_type.startsWith('image/')) return Image
  if (props.entry.preview_kind === 'markdown') return FileText
  if (props.entry.preview_kind === 'text') return Code2
  return File
})

const iconClass = computed(() => {
  if (props.entry.is_dir) return 'text-accent-ink'
  if (props.entry.content_type.startsWith('image/')) return 'text-ok-ink'
  if (props.entry.preview_kind === 'text') return 'text-run-ink'
  return 'text-ink-2'
})

const formattedSize = computed(() => {
  if (props.entry.is_dir) return '—'
  const bytes = props.entry.size
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`
})

const formattedDate = computed(() => {
  if (!props.entry.created_at) return ''
  const ts = Date.parse(props.entry.created_at)
  if (Number.isNaN(ts)) return ''
  return new Date(ts).toLocaleDateString(locale.value, { month: 'short', day: 'numeric' })
})
</script>

<template>
  <li
    class="file-row nav-row relative grid cursor-pointer items-center rounded-md px-2.5 py-1.5"
    :class="{
      'nav-selected': selected,
      'session-folder': showSubtitle,
      'opacity-80 hover:opacity-100': isDot,
    }"
    @click="emit('open', entry)"
  >
    <button
      type="button"
      class="flex min-w-0 w-full items-center gap-2.5 text-left rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-mark"
      :aria-label="
        entry.is_dir
          ? t('env.openDirAria', {
              name: showSubtitle ? `${sessionTitle} (${entry.name})` : entry.name,
            })
          : t('env.previewFileAria', {
              name: showSubtitle ? `${sessionTitle} (${entry.name})` : entry.name,
            })
      "
    >
      <component :is="icon" :size="17" class="shrink-0" :class="iconClass" aria-hidden="true" />
      <span v-if="showSubtitle" class="block min-w-0 flex-1 py-0.5">
        <span class="block truncate text-sm text-ink" :title="sessionTitle">{{
          sessionTitle
        }}</span>
        <span
          v-if="uuid"
          class="flex min-w-0 font-mono text-meta text-ink-3"
          :title="entry.name"
          dir="ltr"
        >
          <span class="truncate">{{ entry.name.slice(0, -8) }}</span
          ><span class="shrink-0">{{ entry.name.slice(-8) }}</span>
        </span>
        <span v-else class="block truncate text-meta text-ink-3" :title="entry.name">{{
          entry.name
        }}</span>
      </span>
      <span v-else class="flex min-w-0 items-center gap-1.5">
        <span class="truncate text-sm text-ink" :class="isDot ? 'font-mono text-code' : ''">
          {{ entry.name }}
        </span>
        <span v-if="isDot" class="ms-chip">{{ t('files.hiddenBadge') }}</span>
      </span>
    </button>

    <span
      v-if="!showSubtitle"
      class="file-size truncate text-right font-mono text-xs tabular-nums text-ink-3"
    >
      {{ formattedSize }}
    </span>

    <span v-if="!showSubtitle" class="file-date truncate text-xs text-ink-3">
      {{ formattedDate }}
    </span>

    <div class="relative flex justify-end" @click.stop>
      <button
        :id="menuTriggerId"
        ref="menuTriggerRef"
        type="button"
        class="grid h-11 w-11 md:h-7 md:w-7 shrink-0 place-items-center rounded-md text-ink-3 hover:bg-fill-2 hover:text-ink"
        :aria-label="t('files.moreActionsAria', { name: sessionTitle || entry.name })"
        aria-haspopup="menu"
        :aria-expanded="menuOpen"
        @click="emit('toggleMenu', entry.id)"
      >
        <MoreVertical :size="15" aria-hidden="true" />
      </button>

      <div
        v-if="menuOpen"
        ref="menuRef"
        class="workspace-popover absolute right-0 top-full z-30 mt-1 min-w-40 rounded-lg p-1"
        role="menu"
        :aria-labelledby="menuTriggerId"
        @keydown="onMenuKeydown"
      >
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="emit('open', entry)"
        >
          <span>{{ entry.is_dir ? t('env.openDir') : t('env.preview') }}</span>
        </button>
        <button
          v-if="!entry.is_dir"
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="emit('download', entry)"
        >
          <Download :size="14" aria-hidden="true" />
          <span>{{ t('env.download') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="emit('copyPath', entry)"
        >
          <Copy :size="14" aria-hidden="true" />
          <span>{{ t('files.copyRealPath') }}</span>
        </button>
        <button
          v-if="!entry.is_dir"
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="emit('quote', entry)"
        >
          <MessageSquare :size="14" aria-hidden="true" />
          <span>{{ t('files.quoteToChat') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="emit('rename', entry)"
        >
          <Pencil :size="14" aria-hidden="true" />
          <span>{{ t('env.rename') }}</span>
        </button>
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-ink hover:bg-fill-1"
          @click="emit('move', entry)"
        >
          <FolderOpen :size="14" aria-hidden="true" />
          <span>{{ t('files.moveTo') }}</span>
        </button>
        <div class="my-1 h-px bg-line" />
        <button
          type="button"
          role="menuitem"
          class="flex min-h-11 md:min-h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-xs text-danger-ink hover:bg-danger-soft"
          @click="emit('delete', entry)"
        >
          <Trash2 :size="14" aria-hidden="true" />
          <span>{{ t('files.delete') }}</span>
        </button>
      </div>
    </div>
  </li>
</template>

<style scoped>
.file-row {
  --menu-col: 36px;
  grid-template-columns: minmax(0, 1fr) 72px 88px var(--menu-col);
  gap: 8px;
}

.file-row.session-folder {
  grid-template-columns: minmax(0, 1fr) var(--menu-col);
}

@media (max-width: 767.98px) {
  .file-row {
    --menu-col: 44px;
    min-height: 44px;
  }
}

/* Same container tiers as the column header in the detail view. */
@container file-pane (max-width: 440px) {
  .file-row {
    grid-template-columns: minmax(0, 1fr) 72px var(--menu-col);
  }

  .file-date {
    display: none;
  }
}

@container file-pane (max-width: 340px) {
  .file-row {
    grid-template-columns: minmax(0, 1fr) var(--menu-col);
  }

  .file-size {
    display: none;
  }
}
</style>
