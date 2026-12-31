<script setup lang="ts">
import ToolCallPreviewTransition from './ToolCallPreviewTransition.vue'
import ToolCallFileLines from './ToolCallFileLines.vue'
import { t } from '@/shared/i18n'
import {
  computed,
  effectScope,
  nextTick,
  onScopeDispose,
  shallowRef,
  watch,
  type EffectScope,
} from 'vue'
import { FileText } from '@/shared/icons'
import { buildWriteLines, type FriendlyWriteLine, type FriendlyWriteView } from './toolCallFriendly'
import ToolCallFlipCount from '../ToolCallFlipCount.vue'
import { useToolCallFloatingPreview } from './useToolCallFloatingPreview'
import { displayFilePath } from './toolFilePath'
import { useDisplaySequence } from '../messageBubble/useDisplaySequence'
import { useToolStreamText, type UseToolStreamTextResult } from '../toolStream/useToolStreamText'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = withDefaults(
  defineProps<{
    write: FriendlyWriteView
    isRunning?: boolean
    argsStreaming?: boolean
    variant?: 'inline' | 'row'
    // The content is open in place: hovering the file must not repeat it.
    previewDisabled?: boolean
  }>(),
  {
    variant: 'inline',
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
  showPreview: showFloatingPreview,
  hidePreview,
} = useToolCallFloatingPreview({
  maxWidthPx: props.variant === 'row' ? 704 : 544,
  disabled: () => props.previewDisabled,
})

const sequence = useDisplaySequence()
const isArgsStreaming = computed(() => props.argsStreaming ?? !!props.isRunning)
const hasPath = computed(() => !!props.write.filePath.trim())

const previewStream = shallowRef<UseToolStreamTextResult | null>(null)
let previewScope: EffectScope | null = null

const stopPreviewStream = () => {
  previewScope?.stop()
  previewScope = null
  previewStream.value = null
}

watch(
  previewOpen,
  (open) => {
    if (!open) {
      stopPreviewStream()
      return
    }
    if (previewScope) return
    const scope = effectScope()
    const result = scope.run(() =>
      useToolStreamText(() => props.write.content, {
        streaming: () => previewOpen.value && isArgsStreaming.value,
        finish: () => sequence?.snapping.value === true,
      })
    )
    previewScope = scope
    previewStream.value = result ?? null
  },
  { immediate: true }
)
onScopeDispose(stopPreviewStream)

const previewContent = computed(() => previewStream.value?.text.value ?? props.write.content)
const previewRuns = computed(() => previewStream.value?.runs.value ?? [])
const previewLines = computed<FriendlyWriteLine[]>(() =>
  previewStream.value ? buildWriteLines(previewContent.value) : props.write.lines
)

const shouldStickScroll = computed(
  () => previewOpen.value && (isArgsStreaming.value || !!previewStream.value?.pending.value)
)

let stickToBottom = true
const isNearBottom = (el: HTMLElement | null) =>
  !el || el.scrollHeight - el.scrollTop - el.clientHeight <= 24

function onPreviewScroll() {
  const el = previewBodyRef.value
  if (el) stickToBottom = isNearBottom(el)
}

watch(
  [previewOpen, previewContent, shouldStickScroll],
  async ([open, , keepScrolling], [wasOpen, , wasKeepingScrolling]) => {
    if (!open) {
      stickToBottom = true
      return
    }
    if (!keepScrolling && !wasKeepingScrolling) return
    const shouldScroll = !wasOpen ? true : stickToBottom && isNearBottom(previewBodyRef.value)
    if (!shouldScroll) {
      stickToBottom = false
      return
    }
    await nextTick()
    if (!wasOpen) await nextTick()
    const body = previewBodyRef.value
    if (body && previewOpen.value && stickToBottom) {
      body.scrollTop = body.scrollHeight
      stickToBottom = true
    }
  },
  { flush: 'pre' }
)

const displayFileName = computed(() => {
  const path = props.write.filePath.trim()
  if (!path) return t('tools.write.writingPath')
  const parts = path.split(/[\\/]+/).filter(Boolean)
  return parts.at(-1) || path
})

const displayPath = computed(() => {
  const path = props.write.filePath.trim()
  if (!path) return t('tools.write.writingPath')

  return displayFilePath(path)
})

const previewLabel = computed(() =>
  t('tools.images.previewAlt', { label: props.write.filePath || t('tools.write.fallback') })
)

function showPreview() {
  if (!props.write.hasContent) return
  void showFloatingPreview()
}
</script>

<template>
  <div v-if="variant === 'row'" class="relative text-xs">
    <div
      :ref="setPreviewTriggerRef"
      :role="write.hasContent ? 'button' : undefined"
      :tabindex="write.hasContent ? 0 : undefined"
      :aria-label="write.hasContent ? previewLabel : undefined"
      class="flex min-w-0 items-center gap-3 rounded-sm px-0.5 py-0 transition-colors"
      :class="write.hasContent ? 'cursor-default hover:bg-fill-1' : ''"
      @mouseenter="showPreview"
      @mouseleave="hidePreview"
      @focus="showPreview"
      @blur="hidePreview"
    >
      <span class="flex min-w-0 flex-1 items-center gap-1.5">
        <FileText class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
        <span class="min-w-0 truncate font-mono text-xs leading-4 text-ink-soft">
          <ToolStreamText v-if="hasPath" :text="displayPath" :streaming="isArgsStreaming" />
          <template v-else>{{ displayPath }}</template>
        </span>
      </span>
      <ToolCallFlipCount
        class="shrink-0 text-xs leading-4"
        sign="+"
        tone="added"
        :value="write.lineCount"
        :animate="isRunning"
      />
    </div>

    <Teleport to="body">
      <ToolCallPreviewTransition>
        <div
          v-if="previewOpen && write.hasContent"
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
            class="mx-1.5 mb-1.5 overflow-auto tool-code-well py-1"
            :style="{ maxHeight: `${previewBodyMaxHeight}px` }"
            @scroll="onPreviewScroll"
          >
            <ToolCallFileLines
              :lines="previewLines"
              :content="previewContent"
              :runs="previewRuns"
            />
            <span
              v-if="previewLines.length === 0"
              class="block px-2 py-1 font-mono text-meta text-ink-3"
            >
              {{ t('tools.write.emptyFile') }}
            </span>
          </div>
        </div>
      </ToolCallPreviewTransition>
    </Teleport>
  </div>

  <span
    v-else
    :ref="setPreviewTriggerRef"
    :role="write.hasContent ? 'button' : undefined"
    :tabindex="write.hasContent ? 0 : undefined"
    :aria-label="write.hasContent ? previewLabel : undefined"
    class="relative inline-flex min-w-0 shrink-0 items-center gap-2 text-xs text-ink-2 outline-none"
    :class="
      write.hasContent ? 'cursor-default rounded-sm transition-colors hover:text-ink-soft' : ''
    "
    @mouseenter="showPreview"
    @mouseleave="hidePreview"
    @focus="showPreview"
    @blur="hidePreview"
  >
    <span
      class="min-w-0 max-w-36 truncate font-mono text-ink-2"
      :title="write.filePath || undefined"
    >
      <ToolStreamText v-if="hasPath" :text="displayFileName" :streaming="isArgsStreaming" />
      <template v-else>{{ displayFileName }}</template>
    </span>
    <ToolCallFlipCount
      class="shrink-0 text-xs leading-tight"
      sign="+"
      tone="added"
      :value="write.lineCount"
      :animate="isRunning"
    />

    <Teleport to="body">
      <ToolCallPreviewTransition>
        <span
          v-if="previewOpen && write.hasContent"
          :class="[
            'fixed z-50 block overflow-hidden rounded-md border border-edge bg-popover text-left text-ink shadow-2',
            previewCanScroll ? 'pointer-events-auto' : 'pointer-events-none',
          ]"
          :style="previewStyle"
          @mouseenter="showPreview"
          @mouseleave="hidePreview"
        >
          <span class="block truncate px-2.5 pb-1 pt-1.5 font-mono text-meta text-ink-2">
            {{ write.filePath || t('tools.write.fallback') }}
          </span>
          <span
            :ref="setPreviewBodyRef"
            class="mx-1.5 mb-1.5 block overflow-auto tool-code-well py-1"
            :style="{ maxHeight: `${previewBodyMaxHeight}px` }"
            @scroll="onPreviewScroll"
          >
            <ToolCallFileLines
              :lines="previewLines"
              :content="previewContent"
              :runs="previewRuns"
            />
            <span
              v-if="previewLines.length === 0"
              class="block px-2 py-1 font-mono text-meta text-ink-3"
            >
              {{ t('tools.write.emptyFile') }}
            </span>
          </span>
        </span>
      </ToolCallPreviewTransition>
    </Teleport>
  </span>
</template>
