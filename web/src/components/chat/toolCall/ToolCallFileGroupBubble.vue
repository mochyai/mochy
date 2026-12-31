<script setup lang="ts">
import { t } from '@/shared/i18n'
import {
  toolCallDisplayStatus,
  toolCallIndicatorStatus,
} from '@/features/chat/utils/toolCallDisplayStatus'
import { computed, ref, useId } from 'vue'
import { storeToRefs } from 'pinia'
import ToolCallHeader from './ToolCallHeader.vue'
import { useToolAborted, useUnexecutedLabel } from './useToolAborted'
import ToolCallDetailsTransition from './ToolCallDetailsTransition.vue'
import ToolCallFileDetails from './ToolCallFileDetails.vue'
import { useToolAutoDisclosure, type ToolAutoDetails } from './useToolAutoDisclosure'
import { provideRetainedScope } from '../retainedState'
import { useBubbleResizeMotion } from '../useBubbleResizeMotion'
import { FilePlus2, FileText, PencilLine } from '@/shared/icons'
import type { ToolCallState } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { parseToolCallPayload, parseToolResult } from './toolCallFormat'
import {
  buildFriendlyToolView,
  getToolCallFailure,
  type FriendlyEditView,
  type FriendlyReadView,
  type FriendlyToolView,
  type FriendlyWriteView,
} from './toolCallFriendly'
import ToolCallEditView from './ToolCallEditView.vue'
import ToolCallFileListTransition from './ToolCallFileListTransition.vue'
import ToolCallImages from './ToolCallImages.vue'
import ToolCallRawView from './ToolCallRawView.vue'
import ToolCallReadFileView from './ToolCallReadFileView.vue'
import ToolCallWriteFileView from './ToolCallWriteFileView.vue'
import ToolOutputNotice from './ToolOutputNotice.vue'
import ToolCallFailureBar from './toolFailure/ToolCallFailureBar.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { countTrimmedEditLines } from './editDiff/editDiff'
import { resolveImageItems } from '@/features/chat/mappers/displayMetadata'
import { injectToolImageRepeats, shownToolImages } from '../image/turnToolImageDedup'

export type FileGroupKind = 'read' | 'write' | 'edit'
type FriendlyFileView = FriendlyReadView | FriendlyWriteView | FriendlyEditView

const HEADER_LABELS: Record<FileGroupKind, string> = {
  get read() {
    return t('tools.name.read')
  },
  get write() {
    return t('tools.name.write')
  },
  get edit() {
    return t('tools.name.edit')
  },
}

function isMatchingFileView(
  view: FriendlyToolView | null,
  kind: FileGroupKind
): view is FriendlyFileView {
  return view?.kind === kind
}

const props = defineProps<{
  kind: FileGroupKind
  toolCalls: ToolCallState[]
  autoDetails?: ToolAutoDetails
  autoExpandedToolIds?: ReadonlySet<string>
  animateInitialFileList?: boolean
  sourceMessageId?: (toolCall: ToolCallState) => string
}>()

// A group grows by appending calls, so its first call names it for its whole life.
provideRetainedScope(`tcg:${props.toolCalls[0]?.id}`)
const { toolCallCompact } = storeToRefs(usePreferenceStore())
const toolRoot = ref<HTMLElement | null>(null)
const detailsId = useId()
const {
  visible: detailsVisible,
  toggle: toggleDetails,
  managed: autoDetailsManaged,
} = useToolAutoDisclosure(() => props.autoDetails, true)
useBubbleResizeMotion(toolRoot, [
  () => (!autoDetailsManaged.value ? detailsVisible.value : undefined),
])

const headerLabel = computed(() => HEADER_LABELS[props.kind])

// A file's content is open in place (tap to expand if folded): no hover preview.
const fileDetailsOpen = (id: string) =>
  autoDetailsManaged.value &&
  (!!props.autoExpandedToolIds?.has(id) ||
    (props.autoDetails === 'collapsed' && detailsVisible.value))

// A row leaves out the pictures an earlier tool of its turn shows, unless its file
// details are open: those show every picture.
const imageRepeats = injectToolImageRepeats()
const rowImages = (toolCall: ToolCallState) => {
  const all = resolveImageItems(toolCall.images, toolCall.imageItems)
  const shown = fileDetailsOpen(toolCall.id)
    ? all
    : shownToolImages(all, imageRepeats.value.get(toolCall.id))
  return { all, shown, repeated: all.length - shown.length }
}

const groupOutputBadge = computed(() => {
  const outputs = props.toolCalls
    .map((toolCall) => toolCall.meta?.toolOutput)
    .filter((output): output is NonNullable<typeof output> => !!output)
  if (!outputs.length) return null
  const failed = outputs.some((output) => !output.path || !output.environment_id || !!output.error)
  return failed
    ? { label: t('tools.call.saveFailed'), warn: true }
    : { label: t('tools.call.saved'), warn: false }
})

const parsedEntries = computed(() =>
  props.toolCalls.map((toolCall, index) => {
    const parsedArgs = parseToolCallPayload(toolCall, 'args')
    const parsedResult = parseToolCallPayload(toolCall, 'result')
    const failure = getToolCallFailure(toolCall, parsedResult)
    const messageId = props.sourceMessageId?.(toolCall)
    const rowKey = `${messageId ?? ''}:${toolCall.id}:${index}`

    return {
      toolCall,
      messageId,
      rowKey,
      parsedArgs,
      parsedResult,
      failure,
      status: toolCallIndicatorStatus(toolCall, failure),
      argsStreaming: toolCall.status === 'running' && !toolCall.awaitingResult,
    }
  })
)

const friendlyEntries = computed(() =>
  parsedEntries.value.map((entry) => {
    const view = buildFriendlyToolView(
      entry.toolCall.name,
      entry.parsedArgs,
      entry.toolCall.meta?.toolOutput
        ? parseToolResult(entry.toolCall.meta.toolOutput.preview)
        : entry.parsedResult,
      {
        status: toolCallDisplayStatus(entry.toolCall),
        resultAvailable: entry.toolCall.result !== undefined,
        errorAvailable: !!entry.toolCall.error,
        toolDisplay: entry.toolCall.meta?.toolDisplay,
      }
    )
    return isMatchingFileView(view, props.kind)
      ? {
          id: entry.toolCall.id,
          rowKey: entry.rowKey,
          messageId: entry.messageId,
          toolCall: entry.toolCall,
          parsedArgs: entry.parsedArgs,
          argsStreaming: entry.argsStreaming,
          view,
          images: rowImages(entry.toolCall),
        }
      : null
  })
)

const canShowFriendly = computed(
  () => friendlyEntries.value.length > 0 && friendlyEntries.value.every(Boolean)
)

const visibleFriendlyEntries = computed(() =>
  friendlyEntries.value.filter((entry): entry is NonNullable<typeof entry> => entry !== null)
)

const hasRunningToolCall = computed(() =>
  props.toolCalls.some((toolCall) => toolCallDisplayStatus(toolCall) === 'running')
)

const failures = computed(() =>
  parsedEntries.value
    .filter((entry) => entry.failure)
    .map((entry) => ({ key: `${entry.rowKey}-error`, text: entry.failure }))
)

const aborted = useToolAborted(() => props.toolCalls)
const unexecutedLabel = useUnexecutedLabel(() => props.toolCalls)
const groupStatus = computed<ToolCallState['status']>(() => {
  if (parsedEntries.value.some((entry) => entry.status === 'error')) return 'error'
  return hasRunningToolCall.value ? 'running' : 'done'
})

const groupFileCountLabel = computed(() =>
  t('tools.call.fileCount', { count: props.toolCalls.length })
)
const groupLineTotals = computed(() => {
  if (props.kind === 'edit') {
    let added = 0
    let removed = 0
    let hasEdits = false
    for (const entry of visibleFriendlyEntries.value) {
      if (entry.view.kind !== 'edit' || !entry.view.edits.length) continue
      hasEdits = true
      const counts = countTrimmedEditLines(entry.view.edits, { trimSuffix: !entry.argsStreaming })
      added += counts.added
      removed += counts.removed
    }
    return hasEdits ? { added, removed, showRemoved: true } : null
  }
  if (props.kind === 'write') {
    let added = 0
    let hasContent = false
    for (const entry of visibleFriendlyEntries.value) {
      if (entry.view.kind !== 'write' || !entry.view.hasContent) continue
      hasContent = true
      added += entry.view.lineCount
    }
    return hasContent ? { added, removed: 0, showRemoved: false } : null
  }
  return null
})
const hasOpenGroupFileDetails = computed(() =>
  visibleFriendlyEntries.value.some((entry) => fileDetailsOpen(entry.id))
)
</script>

<template>
  <div ref="toolRoot" class="tool-friendly">
    <ToolCallHeader
      v-if="canShowFriendly || autoDetails !== undefined"
      :status="groupStatus"
      :aborted="aborted"
      :unexecuted-label="unexecutedLabel"
      :can-toggle-details="autoDetails === 'collapsed'"
      :expanded="detailsVisible"
      :details-id="detailsId"
      @toggle-details="toggleDetails"
    >
      <span class="tool-header-identity">
        <FileText v-if="kind === 'read'" class="tool-header-icon" />
        <FilePlus2 v-else-if="kind === 'write'" class="tool-header-icon" />
        <PencilLine v-else class="tool-header-icon" />
        <span class="tool-header-title">{{ headerLabel }}</span>
      </span>
      <span
        data-testid="tool-group-count"
        class="shrink-0 text-xs leading-tight tabular-nums text-ink-2"
        >{{ groupFileCountLabel }}</span
      >
      <span
        v-if="groupLineTotals && !detailsVisible"
        data-testid="tool-group-stats"
        class="flex shrink-0 items-center gap-1.5 font-mono text-xs leading-tight tabular-nums"
      >
        <span class="text-ok-ink">+{{ groupLineTotals.added }}</span>
        <span v-if="groupLineTotals.showRemoved" class="text-danger-ink"
          >-{{ groupLineTotals.removed }}</span
        >
      </span>
      <span
        v-if="groupOutputBadge && !detailsVisible"
        class="tool-header-meta-optional shrink-0 rounded-sm px-1.5 py-0.5 text-meta font-medium leading-none"
        :class="groupOutputBadge.warn ? 'bg-warn-soft text-warn-ink' : 'bg-fill-1 text-ink-3'"
      >
        {{ groupOutputBadge.label }}
      </span>
    </ToolCallHeader>
    <div v-if="failures.length" class="tool-body-slot space-y-1">
      <ToolCallFailureBar
        v-for="failure in failures"
        :key="failure.key"
        :text="failure.text"
        :expanded="detailsVisible"
      />
    </div>
    <ToolCallDetailsTransition :flow="autoDetailsManaged">
      <div v-show="detailsVisible" :id="detailsId" class="tool-details" data-tool-details>
        <ToolCallPanel v-if="canShowFriendly">
          <ToolCallFileListTransition
            class="space-y-1"
            :is-running="hasRunningToolCall"
            :appear="animateInitialFileList"
          >
            <div
              v-for="(entry, entryIndex) in visibleFriendlyEntries"
              :key="entry.rowKey"
              :data-tool-ids="entry.id"
              :data-tool-message-id="entry.messageId"
              class="min-w-0"
            >
              <ToolCallDivider v-if="entryIndex > 0 && hasOpenGroupFileDetails" tight />
              <ToolCallReadFileView
                v-if="entry.view.kind === 'read'"
                :read="entry.view"
                :is-running="toolCallDisplayStatus(entry.toolCall) === 'running'"
                :args-streaming="entry.argsStreaming"
                :images="entry.toolCall.images"
                :has-images="!!(entry.toolCall.images?.length || entry.toolCall.imageItems?.length)"
                variant="row"
                :preview-disabled="fileDetailsOpen(entry.id)"
              />
              <ToolCallWriteFileView
                v-else-if="entry.view.kind === 'write'"
                :write="entry.view"
                :is-running="toolCallDisplayStatus(entry.toolCall) === 'running'"
                :args-streaming="entry.argsStreaming"
                variant="row"
                :preview-disabled="fileDetailsOpen(entry.id)"
              />
              <ToolCallEditView
                v-else
                :edit="entry.view"
                :is-running="toolCallDisplayStatus(entry.toolCall) === 'running'"
                :args-streaming="entry.argsStreaming"
                :preview-disabled="fileDetailsOpen(entry.id)"
              />
              <ToolCallImages
                v-if="entry.view.kind === 'read' && entry.images.all.length"
                :images="entry.images.shown.map((item) => item.src)"
                :image-items="entry.images.shown"
                :repeated="entry.images.repeated"
                :label="entry.view.filePath"
              />
              <ToolCallFileDetails
                v-if="autoDetailsManaged"
                :view="entry.view"
                :args="entry.parsedArgs"
                :expanded="fileDetailsOpen(entry.id)"
                :retain-name="entry.rowKey"
                :args-streaming="entry.argsStreaming"
                :tool-id="entry.id"
              />
              <ToolOutputNotice
                v-if="
                  entry.toolCall.meta?.toolOutput &&
                  (!autoDetailsManaged || fileDetailsOpen(entry.id))
                "
                :output="entry.toolCall.meta.toolOutput"
              />
            </div>
          </ToolCallFileListTransition>
        </ToolCallPanel>

        <div v-else class="space-y-2">
          <ToolCallDetailsTransition
            v-for="entry in parsedEntries"
            :key="entry.rowKey"
            :flow="autoDetailsManaged"
          >
            <div
              v-show="
                autoDetails === undefined ||
                !!autoExpandedToolIds?.has(entry.toolCall.id) ||
                (autoDetails === 'collapsed' && detailsVisible)
              "
              :data-tool-ids="entry.toolCall.id"
              :data-tool-message-id="entry.messageId"
            >
              <ToolCallRawView
                :tool-call="entry.toolCall"
                :framed="false"
                :tool-call-compact="toolCallCompact"
                :status="entry.status"
              />
              <ToolOutputNotice
                v-if="entry.toolCall.meta?.toolOutput"
                :output="entry.toolCall.meta.toolOutput"
              />
            </div>
          </ToolCallDetailsTransition>
        </div>
      </div>
    </ToolCallDetailsTransition>
  </div>
</template>
