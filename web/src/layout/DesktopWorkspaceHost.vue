<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useI18n } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { viewportHeight, viewportOffsetTop } from '@/shared/composables/useVisualViewport'
import type { Message } from '@/features/chat/types'
import type { WorkspaceKind } from './useWorkspaceSlot'

const FilePreviewPane = defineAsyncComponent(
  () => import('@/components/file-preview/FilePreviewPane.vue')
)
const ToolSourcePane = defineAsyncComponent(
  () => import('@/components/tool-source/ToolSourcePane.vue')
)
const ContainerTerminalPane = defineAsyncComponent(
  () => import('@/components/container-terminal/ContainerTerminalPane.vue')
)

const props = defineProps<{
  activeWorkspace: WorkspaceKind | null
  workspaceOpen: boolean
  closing: boolean
  hasFile: boolean
  hasToolSource: boolean
  hasTerminal: boolean
  messages: Message[]
  toolSourceRunActive: boolean
  mobile: boolean
  inspectorWidth: number
  minWidth: number
  maxWidth: number
  isOverlay: boolean
}>()

const emit = defineEmits<{
  closeFile: []
  closeToolSource: []
  closeTerminal: []
  fileSaved: []
  openInDestination: [
    target: { source: 'cloud-space' | 'container'; path: string; containerId?: string },
  ]
  grow: []
  shrink: []
}>()

const { t } = useI18n()
const preferenceStore = usePreferenceStore()
const { fileInspectorStyle } = storeToRefs(preferenceStore)

const mobileSheetRef = ref<HTMLElement | null>(null)
const mobileSheetLabel = computed(() => {
  if (props.activeWorkspace === 'file') return t('workspace.filePreview')
  if (props.activeWorkspace === 'tool') return t('workspace.toolDetails')
  if (props.activeWorkspace === 'terminal') return t('workspace.terminal')
  return t('workspace.default')
})

let mobileOpener: HTMLElement | null = null
watch(
  () => props.mobile && props.workspaceOpen,
  (open, wasOpen) => {
    if (open) {
      // Capture opener synchronously before parent marks the background `inert`.
      mobileOpener = document.activeElement instanceof HTMLElement ? document.activeElement : null
      void nextTick(() => {
        const sheet = mobileSheetRef.value
        if (sheet && !sheet.contains(document.activeElement)) {
          sheet.focus({ preventScroll: true })
        }
      })
      return
    }
    if (wasOpen) {
      const target = mobileOpener
      mobileOpener = null
      void nextTick(() => {
        if (target?.isConnected && !target.closest('[inert]')) {
          target.focus({ preventScroll: true })
        }
      })
    }
  },
  { flush: 'sync', immediate: true }
)

const onMobileSheetKeydown = (event: KeyboardEvent) => {
  if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing) return
  // Terminal needs raw Escape (vim, shell editing, readline).
  if (props.activeWorkspace === 'terminal') return
  event.preventDefault()
  event.stopPropagation()
  if (props.activeWorkspace === 'file') emit('closeFile')
  else if (props.activeWorkspace === 'tool') emit('closeToolSource')
}

const mobileStyle = computed(() => {
  if (!props.mobile) return undefined
  return {
    top: `${viewportOffsetTop.value}px`,
    height: viewportHeight.value ? `${viewportHeight.value}px` : '100dvh',
  }
})
</script>

<template>
  <!-- Mobile PWA (< 768px): Teleport outside transformed tracks and backdrop-filter ancestors. -->
  <Teleport v-if="mobile" to="body">
    <div
      v-if="workspaceOpen"
      ref="mobileSheetRef"
      role="dialog"
      aria-modal="true"
      :aria-label="mobileSheetLabel"
      tabindex="-1"
      class="inspector-mobile-sheet workspace-mobile-sheet outline-none"
      :style="mobileStyle"
      data-testid="workspace-mobile-sheet"
      @keydown="onMobileSheetKeydown"
    >
      <FilePreviewPane
        v-if="hasFile && activeWorkspace === 'file'"
        hosted
        :closing="closing"
        @close="emit('closeFile')"
        @saved="emit('fileSaved')"
        @open-in="emit('openInDestination', $event)"
      />
      <ToolSourcePane
        v-if="hasToolSource"
        v-show="activeWorkspace === 'tool'"
        hosted
        :messages="messages"
        mobile
        :closing="closing"
        :run-active="toolSourceRunActive"
        @close="emit('closeToolSource')"
      />
      <ContainerTerminalPane
        v-if="hasTerminal"
        v-show="activeWorkspace === 'terminal'"
        hosted
        :closing="closing"
        @close="emit('closeTerminal')"
      />
    </div>
  </Teleport>

  <!-- Desktop: Hosted inside the single 20px .detail-plate alongside ChatCard.
       Zero visible resize grip bar; width/reveal driven solely by --workspace-reveal spring. -->
  <div
    v-else-if="workspaceOpen"
    class="inspector-slot"
    :class="[
      fileInspectorStyle === 'tapered' ? 'inspector-slot--tapered' : 'inspector-slot--inset',
      {
        'inspector-slot--overlay': isOverlay,
        'is-closing': closing,
      },
    ]"
    :data-inspector-style="fileInspectorStyle"
    data-testid="desktop-workspace-host"
  >
    <div
      v-if="!isOverlay && !closing"
      class="sr-only focus-visible:not-sr-only focus-visible:absolute focus-visible:inset-y-0 focus-visible:-left-1 focus-visible:z-40 focus-visible:w-2 focus-visible:rounded-full focus-visible:bg-mark focus-visible:outline-none"
      role="separator"
      aria-orientation="vertical"
      :aria-label="t('workspace.resizePreview')"
      :aria-valuenow="Math.round(inspectorWidth)"
      :aria-valuemin="Math.round(minWidth)"
      :aria-valuemax="Math.round(maxWidth)"
      tabindex="0"
      @keydown.left.prevent="emit('grow')"
      @keydown.right.prevent="emit('shrink')"
    />

    <div
      class="inspector-sheet"
      :class="[
        fileInspectorStyle === 'tapered' ? 'inspector-sheet--tapered' : 'inspector-sheet--inset',
        { 'inspector-sheet--overlay': isOverlay },
      ]"
    >
      <FilePreviewPane
        v-if="hasFile && activeWorkspace === 'file'"
        hosted
        :closing="closing"
        @close="emit('closeFile')"
        @saved="emit('fileSaved')"
        @open-in="emit('openInDestination', $event)"
      />
      <ToolSourcePane
        v-if="hasToolSource"
        v-show="activeWorkspace === 'tool'"
        hosted
        :messages="messages"
        :mobile="false"
        :closing="closing"
        :run-active="toolSourceRunActive"
        @close="emit('closeToolSource')"
      />
      <ContainerTerminalPane
        v-if="hasTerminal"
        v-show="activeWorkspace === 'terminal'"
        hosted
        :closing="closing"
        @close="emit('closeTerminal')"
      />
    </div>
  </div>
</template>

<style scoped>
@import '@/features/file-preview/components/inspectorSheetSlot.css';

.inspector-slot--overlay {
  --inspector-overlay-z: 35;
}
</style>
