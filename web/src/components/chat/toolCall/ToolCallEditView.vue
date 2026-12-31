<script setup lang="ts">
import ToolCallPreviewTransition from './ToolCallPreviewTransition.vue'
import { computed, nextTick, onScopeDispose, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { FileText } from '@/shared/icons'
import type { FriendlyEditView } from './toolCallFriendly'
import ToolCallEditDiff from './ToolCallEditDiff.vue'
import ToolCallFileListTransition from './ToolCallFileListTransition.vue'
import ToolCallFlipCount from '../ToolCallFlipCount.vue'
import { useToolCallFloatingPreview } from './useToolCallFloatingPreview'
import { displayFilePath } from './toolFilePath'
import { countTrimmedEditLines } from './editDiff/editDiff'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = withDefaults(
  defineProps<{
    edit: FriendlyEditView
    isRunning?: boolean
    argsStreaming?: boolean
    animateInitialFileList?: boolean
    variant?: 'inline' | 'row'
    // The diff is open in place: hovering the file must not repeat it.
    previewDisabled?: boolean
  }>(),
  {
    argsStreaming: false,
    variant: 'row',
  }
)

const {
  previewOpen,
  previewBodyRef,
  setPreviewTriggerRef,
  setPreviewBodyRef,
  previewStyle,
  previewBodyMaxHeight,
  previewCanScroll,
  showPreview,
  hidePreview,
} = useToolCallFloatingPreview({ maxWidthPx: 704, disabled: () => props.previewDisabled })

const hasPath = computed(() => !!(props.edit.filePath || props.edit.fileName))

const displayPath = computed(() => {
  const path = props.edit.filePath || props.edit.fileName
  if (!path) return t('tools.edit.editingFile')

  return displayFilePath(path)
})

const lineCounts = computed(() =>
  countTrimmedEditLines(props.edit.edits, { trimSuffix: !props.argsStreaming })
)
const addedLineCount = computed(() => lineCounts.value.added)
const removedLineCount = computed(() => lineCounts.value.removed)

const previewDiffRef = ref<{ pending?: boolean } | null>(null)
const previewStreaming = computed(() => props.argsStreaming || !!previewDiffRef.value?.pending)

let stickToBottom = true
let observer: MutationObserver | null = null

const isNearBottom = (el: HTMLElement | null) =>
  !el || el.scrollHeight - el.scrollTop - el.clientHeight <= 24

function disconnectObserver() {
  observer?.disconnect()
  observer = null
}

function onPreviewScroll() {
  const el = previewBodyRef.value
  if (el) stickToBottom = isNearBottom(el)
}

function scrollPreviewToBottom() {
  const body = previewBodyRef.value
  if (!body || !previewOpen.value || !stickToBottom) return
  body.scrollTop = body.scrollHeight
}

watch(
  [previewOpen, () => props.edit.edits, previewStreaming],
  async ([open, , streaming], [wasOpen, , wasStreaming]) => {
    if (!open) {
      stickToBottom = true
      disconnectObserver()
      return
    }
    if (!streaming && !wasStreaming) {
      disconnectObserver()
      return
    }
    const shouldScroll = !wasOpen ? true : stickToBottom && isNearBottom(previewBodyRef.value)
    if (!shouldScroll) {
      stickToBottom = false
      if (!streaming) disconnectObserver()
      return
    }
    await nextTick()
    if (!wasOpen) await nextTick()
    const body = previewBodyRef.value
    if (body && previewOpen.value && stickToBottom) {
      body.scrollTop = body.scrollHeight
      stickToBottom = true
    }
    if (streaming && body && !observer && typeof MutationObserver === 'function') {
      observer = new MutationObserver(() => scrollPreviewToBottom())
      observer.observe(body, { childList: true, subtree: true, characterData: true })
    } else if (!streaming) {
      disconnectObserver()
    }
  },
  { flush: 'pre' }
)
onScopeDispose(disconnectObserver)
</script>

<template>
  <span
    v-if="variant === 'inline'"
    :ref="setPreviewTriggerRef"
    :role="edit.edits.length ? 'button' : undefined"
    :tabindex="edit.edits.length ? 0 : undefined"
    :aria-label="edit.edits.length ? t('tools.edit.previewAria', { path: displayPath }) : undefined"
    class="relative inline-flex min-w-0 shrink-0 items-center gap-2 text-xs text-ink-2 outline-none"
    :class="
      edit.edits.length ? 'cursor-default rounded-sm transition-colors hover:text-ink-soft' : ''
    "
    @mouseenter="showPreview"
    @mouseleave="hidePreview"
    @focus="showPreview"
    @blur="hidePreview"
  >
    <span
      class="min-w-0 max-w-44 truncate font-mono text-ink-2"
      :title="edit.filePath || undefined"
    >
      <ToolStreamText v-if="hasPath" :text="displayPath" :streaming="argsStreaming" />
      <template v-else>{{ displayPath }}</template>
    </span>
    <span
      v-if="edit.edits.length"
      class="flex shrink-0 items-center gap-1.5 font-mono text-xs leading-tight"
    >
      <ToolCallFlipCount sign="+" tone="added" :value="addedLineCount" :animate="isRunning" />
      <ToolCallFlipCount sign="-" tone="removed" :value="removedLineCount" :animate="isRunning" />
    </span>
  </span>

  <template v-else>
    <ToolCallFileListTransition
      class="contents"
      :is-running="isRunning"
      :appear="animateInitialFileList"
    >
      <div
        v-if="edit.edits.length"
        :key="displayPath"
        :ref="setPreviewTriggerRef"
        class="relative flex min-w-0 items-center gap-3 rounded-sm px-0.5 py-0 text-xs transition-colors hover:bg-fill-1"
        role="button"
        tabindex="0"
        :aria-label="t('tools.edit.previewAria', { path: displayPath })"
        @mouseenter="showPreview"
        @mouseleave="hidePreview"
        @focus="showPreview"
        @blur="hidePreview"
      >
        <span class="flex min-w-0 flex-1 items-center gap-1.5">
          <FileText class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
          <span class="min-w-0 truncate font-mono text-xs leading-4 text-ink-soft">
            <ToolStreamText v-if="hasPath" :text="displayPath" :streaming="argsStreaming" />
            <template v-else>{{ displayPath }}</template>
          </span>
        </span>
        <span class="flex shrink-0 items-center gap-1 font-mono text-xs leading-4">
          <ToolCallFlipCount sign="+" tone="added" :value="addedLineCount" :animate="isRunning" />
          <ToolCallFlipCount
            sign="-"
            tone="removed"
            :value="removedLineCount"
            :animate="isRunning"
          />
        </span>
      </div>
    </ToolCallFileListTransition>
    <div v-if="!edit.edits.length" class="mt-0.5 text-meta text-ink-3">
      {{ t('tools.edit.parsingEdits') }}
    </div>
  </template>

  <Teleport to="body">
    <ToolCallPreviewTransition>
      <div
        v-if="previewOpen"
        :class="[
          'fixed z-50 overflow-hidden rounded-md border border-edge bg-popover text-ink shadow-2',
          previewCanScroll ? 'pointer-events-auto' : 'pointer-events-none',
        ]"
        :style="previewStyle"
        @mouseenter="showPreview"
        @mouseleave="hidePreview"
      >
        <div class="truncate px-2.5 pb-1 pt-1.5 font-mono text-meta text-ink-2">
          {{ displayPath }}
        </div>
        <div
          :ref="setPreviewBodyRef"
          class="overflow-auto p-1.5 pt-0"
          :style="{ maxHeight: `${previewBodyMaxHeight}px` }"
          @scroll="onPreviewScroll"
        >
          <ToolCallEditDiff ref="previewDiffRef" :edits="edit.edits" :streaming="argsStreaming" />
        </div>
      </div>
    </ToolCallPreviewTransition>
  </Teleport>
</template>
