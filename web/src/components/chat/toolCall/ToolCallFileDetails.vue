<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import ToolCallDetailsTransition from './ToolCallDetailsTransition.vue'
import ToolCallEditDiff from './ToolCallEditDiff.vue'
import ToolCallFileLines from './ToolCallFileLines.vue'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { useInnerFold } from './useToolAutoDisclosure'
import { cachedFormatValue } from './toolCallFormat'
import { useDisplaySequence } from '../messageBubble/useDisplaySequence'
import { useToolStreamText } from '../toolStream/useToolStreamText'
import ToolStreamText from '../toolStream/ToolStreamText.vue'
import {
  buildWriteLines,
  type FriendlyEditView,
  type FriendlyReadView,
  type FriendlyWriteView,
} from './toolCallFriendly'

// The owner has already parsed the args and built the view; this lays it out as its
// hover preview does, so the open pane and the preview read the same.
const props = withDefaults(
  defineProps<{
    view: FriendlyReadView | FriendlyWriteView | FriendlyEditView
    args: unknown
    expanded?: boolean
    /** Distinguishes files inside a group that shares one retained scope. */
    retainName?: string
    /** True while the call's arguments are still streaming in. */
    argsStreaming?: boolean
    toolId?: string
  }>(),
  { expanded: true, argsStreaming: false }
)

const sequence = useDisplaySequence()
const streamedWrite = useToolStreamText(
  () => (props.view.kind === 'write' ? props.view.content : ''),
  {
    streaming: () => props.argsStreaming,
    finish: () =>
      sequence?.snapping.value === true ||
      (props.toolId ? sequence?.tool(props.toolId).fastForward === true : false),
  }
)

const edits = computed(() => (props.view.kind === 'edit' ? props.view.edits : []))
const lines = computed(() => {
  if (props.view.kind === 'edit') return []
  if (props.view.kind === 'write') return buildWriteLines(streamedWrite.text.value)
  return props.view.lines
})
const lineContent = computed(() =>
  props.view.kind === 'write' ? streamedWrite.text.value : undefined
)
const lineRuns = computed(() =>
  props.view.kind === 'write' ? streamedWrite.runs.value : undefined
)
// Until the file text arrives on a settled call the pane shows the args; while streaming,
// keep the pane quiet instead of flashing raw JSON args.
const fallback = computed(() => cachedFormatValue(props.args) || '')
const showFallback = computed(
  () =>
    !lines.value.length &&
    !props.argsStreaming &&
    !(props.view.kind === 'write' && props.view.hasContent) &&
    !!fallback.value
)
const open = useInnerFold(props.retainName ? `file:${props.retainName}` : 'file')
const editRetainName = computed(() => (props.retainName ? `edit:${props.retainName}` : 'edit'))
// Long enough to fold: more than three lines or 300 characters, as a command's output.
const collapsible = computed(() => {
  if (lines.value.length) {
    const charCount =
      lines.value.reduce((sum, line) => sum + line.text.length, 0) +
      Math.max(0, lines.value.length - 1)
    return lines.value.length > 3 || charCount > 300
  }
  if (!showFallback.value) return false
  return fallback.value.split('\n').length > 3 || fallback.value.length > 300
})
// Folded to two full rows and a soft peeking third (2.6 * 20px = 52px): the third line
// dissolves along an S-curve into the lineless recess shadow before reaching the clip edge.
const CODE_FOLDED_HEIGHT = 'calc(2.6 * 1.25rem)'
const expandText = computed(() =>
  lines.value.length > 3
    ? t('tools.cmd.expandLines', { count: lines.value.length })
    : t('tools.cmd.expand')
)
</script>

<template>
  <div>
    <ToolCallDetailsTransition flow>
      <div v-show="expanded" :class="{ 'mt-1': !!toolId }" data-tool-file-details>
        <ToolCallEditDiff
          v-if="edits.length"
          :edits="edits"
          foldable
          :retain-name="editRetainName"
          :streaming="argsStreaming"
        />
        <ToolCallPanel
          v-else-if="lines.length || showFallback"
          :padding="lines.length ? 'lines' : 'default'"
        >
          <ToolInnerFold
            v-model:open="open"
            :collapsible="collapsible"
            :folded-height="CODE_FOLDED_HEIGHT"
            toggle="below"
            :pin="view.kind === 'write' ? 'bottom' : 'top'"
            :expand-text="expandText"
            :toggle-class="lines.length ? 'px-2' : ''"
          >
            <div v-if="lines.length">
              <ToolCallFileLines :lines="lines" :content="lineContent" :runs="lineRuns" />
            </div>
            <pre
              v-else
              class="whitespace-pre-wrap break-words font-mono text-xs leading-5 text-ink-soft [overflow-wrap:anywhere]"
            ><ToolStreamText :text="fallback" :pace="false"
            /></pre>
          </ToolInnerFold>
        </ToolCallPanel>
      </div>
    </ToolCallDetailsTransition>
  </div>
</template>
