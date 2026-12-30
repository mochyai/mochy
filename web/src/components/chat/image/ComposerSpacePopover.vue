<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from '@/shared/i18n'
import { FolderOpen, Upload } from '@/shared/icons'
import type { SpacePickedAttachment } from './useComposerAttachments'
import ComposerSpaceBrowserPanel from './ComposerSpaceBrowserPanel.vue'

const props = defineProps<{
  open: boolean
  allowAnyFile: boolean
  maxImages: number
  selectedFileIds: ReadonlySet<string>
}>()

const emit = defineEmits<{
  close: []
  localFile: []
  pick: [item: SpacePickedAttachment]
  openManager: [path: string]
}>()

const { t } = useI18n()
const rootRef = ref<HTMLElement | null>(null)
const panelRef = ref<InstanceType<typeof ComposerSpaceBrowserPanel> | null>(null)

const GUTTER = 16
let boundaryObserver: ResizeObserver | null = null

function placePopover() {
  const el = rootRef.value
  const anchor = el?.parentElement
  if (!el || !anchor) return
  const anchorRect = anchor.getBoundingClientRect()
  const boundary =
    el.closest<HTMLElement>('.chat-window-core') ?? el.closest<HTMLElement>('.chat-frame')
  const boundaryRect = boundary?.getBoundingClientRect()
  const boundLeft = (boundaryRect ? Math.max(0, boundaryRect.left) : 0) + GUTTER
  const boundRight =
    (boundaryRect ? Math.min(window.innerWidth, boundaryRect.right) : window.innerWidth) - GUTTER
  const boundTop = (boundaryRect ? Math.max(0, boundaryRect.top) : 0) + GUTTER

  const availableWidth = Math.max(220, boundRight - boundLeft)
  el.style.maxWidth = `${availableWidth}px`
  const availableHeight = Math.max(200, anchorRect.top - 12 - boundTop)
  const maxPopoverH = Math.min(440, availableHeight)
  el.style.maxHeight = `${maxPopoverH}px`
  el.style.setProperty('--space-list-max-h', `${Math.max(96, Math.min(248, maxPopoverH - 144))}px`)

  const width = el.getBoundingClientRect().width
  const left = Math.max(boundLeft, Math.min(anchorRect.left, boundRight - width))
  el.style.left = `${left - anchorRect.left}px`
}

const triggerLocalFile = () => {
  emit('close')
  emit('localFile')
}

let pressInside = false
const isInsideTriggerOrPopover = (event: Event) => {
  const path = event.composedPath()
  return Boolean(
    (rootRef.value && path.includes(rootRef.value)) ||
    (rootRef.value?.parentElement && path.includes(rootRef.value.parentElement))
  )
}
const handlePointerDown = (event: PointerEvent) => {
  pressInside = isInsideTriggerOrPopover(event)
}
const handleOutsideClick = (event: MouseEvent) => {
  const inside = pressInside
  pressInside = false
  if (!inside && !isInsideTriggerOrPopover(event)) {
    emit('close')
  }
}
const handleKeydown = (event: KeyboardEvent) => {
  if (event.key !== 'Escape' || !props.open) return
  event.preventDefault()
  if (panelRef.value?.back()) return
  const inside = Boolean(rootRef.value?.contains(document.activeElement))
  const trigger = rootRef.value?.parentElement?.querySelector<HTMLElement>('button')
  emit('close')
  if (inside) trigger?.focus()
}

onMounted(() => {
  placePopover()
  void nextTick(placePopover)
  window.addEventListener('resize', placePopover)
  if (typeof ResizeObserver !== 'undefined' && rootRef.value) {
    const boundary =
      rootRef.value.closest<HTMLElement>('.chat-window-core') ??
      rootRef.value.closest<HTMLElement>('.chat-frame')
    const composer = rootRef.value.closest<HTMLElement>('.chat-input-integrated')
    boundaryObserver = new ResizeObserver(placePopover)
    if (boundary) boundaryObserver.observe(boundary)
    if (composer) boundaryObserver.observe(composer)
  }
  document.addEventListener('pointerdown', handlePointerDown, true)
  document.addEventListener('click', handleOutsideClick)
  document.addEventListener('keydown', handleKeydown)
})
onBeforeUnmount(() => {
  window.removeEventListener('resize', placePopover)
  boundaryObserver?.disconnect()
  boundaryObserver = null
  document.removeEventListener('pointerdown', handlePointerDown, true)
  document.removeEventListener('click', handleOutsideClick)
  document.removeEventListener('keydown', handleKeydown)
})
</script>

<template>
  <div
    ref="rootRef"
    data-testid="composer-space-popover"
    class="composer-space-popover workspace-popover absolute bottom-full left-0 z-[130] mb-3 flex max-h-[calc(100dvh-120px)] w-[272px] max-w-[calc(100vw-32px)] flex-col overflow-hidden rounded-xl origin-bottom-left"
    role="dialog"
    :aria-label="
      allowAnyFile ? t('spacePicker.popoverAriaAll') : t('spacePicker.popoverAriaImages')
    "
  >
    <ComposerSpaceBrowserPanel
      ref="panelRef"
      variant="popover"
      :open="open"
      :allow-any-file="allowAnyFile"
      :max-images="maxImages"
      :selected-file-ids="selectedFileIds"
      @pick="emit('pick', $event)"
    />

    <div class="shrink-0 mx-2 border-t border-edge py-1.5 space-y-0.5">
      <button
        v-if="allowAnyFile"
        type="button"
        data-testid="composer-popover-local-file"
        class="footer-action w-full px-3 py-1.5 rounded-lg hover:bg-fill-1 text-xs font-medium flex items-center justify-center gap-2.5 transition-colors duration-200 cursor-pointer text-ink"
        @click="triggerLocalFile"
      >
        <span class="grid h-5 w-5 shrink-0 place-items-center text-ink-2" aria-hidden="true">
          <Upload :size="14" />
        </span>
        <span class="truncate">{{ t('spacePicker.uploadLocalFile') }}</span>
      </button>
      <button
        type="button"
        data-testid="composer-space-open-manager"
        class="footer-action w-full px-3 py-1.5 rounded-lg hover:bg-fill-1 text-xs font-medium flex items-center justify-center gap-2.5 transition-colors duration-200 cursor-pointer"
        :class="allowAnyFile ? 'text-ink-2 hover:text-ink' : 'text-ink'"
        @click="emit('openManager', panelRef?.currentPath ?? '')"
      >
        <span class="grid h-5 w-5 shrink-0 place-items-center text-ink-3" aria-hidden="true">
          <FolderOpen :size="14" />
        </span>
        <span class="truncate">{{ t('spacePicker.openManager') }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
/* Multiple footer actions left-align on the list row icon column (mx-2 + px-2 = p-1 + px-3). */
.footer-action:not(:only-child) {
  justify-content: flex-start;
  padding-inline: 8px;
}
.footer-action:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
</style>
