<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import type { FriendlyCommandView } from './toolCallFriendly'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { useInnerFold } from './useToolAutoDisclosure'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  command: FriendlyCommandView
  isRunning?: boolean
  argsStreaming?: boolean
}>()

// Restored folds render through ToolInnerFold; outer reopen collapses them back.
const commandExpanded = useInnerFold('command:expanded')
const outputExpanded = useInnerFold('command:output-expanded')

const commandComment = computed(() => (props.command.workdir ? `# ${props.command.workdir}` : ''))
// Exit 0 is the quiet default; a running session shows on the background status instead.
const failedExitCode = computed(() =>
  props.command.exited && props.command.exitCode !== '0' ? props.command.exitCode : ''
)

const commandCollapsible = computed(() => props.command.command.split(/\r?\n/).length > 3)

const outputLineCount = computed(() =>
  props.command.output ? props.command.output.split(/\r?\n/).length : 0
)

const outputCollapsible = computed(() => {
  if (!props.command.output) return false
  return outputLineCount.value > 3 || props.command.output.length > 300
})

const outputExpandText = computed(() =>
  outputLineCount.value > 3
    ? t('tools.cmd.expandLines', { count: outputLineCount.value })
    : t('tools.cmd.expand')
)

const CODE_FOLDED_HEIGHT = 'calc(2.6 * 1.25rem)'
</script>

<template>
  <ToolCallPanel mono class="text-ink-soft [overflow-wrap:anywhere]">
    <div v-if="commandComment" class="mb-1 whitespace-pre-wrap text-ink-3 [overflow-wrap:anywhere]">
      <ToolStreamText
        :text="commandComment"
        :streaming="argsStreaming && !command.output && !command.exited"
      />
    </div>
    <ToolInnerFold
      v-model:open="commandExpanded"
      :collapsible="commandCollapsible"
      :folded-height="CODE_FOLDED_HEIGHT"
      toggle="corner"
      pin="top"
      :expand-label="t('tools.cmd.expandFullCmd')"
      :collapse-label="t('tools.cmd.collapseCmd')"
    >
      <div class="flex min-w-0 items-start gap-1.5">
        <span class="shrink-0 text-ink-3" aria-hidden="true">$</span>
        <span
          v-if="command.command"
          class="min-w-0 flex-1 whitespace-pre-wrap pr-[var(--fold-reserve,0px)]"
          ><ToolStreamText
            :text="command.command"
            :streaming="argsStreaming && !command.output && !command.exited"
        /></span>
        <span v-else class="text-meta text-ink-2">{{ t('tools.cmd.readingCmd') }}</span>
      </div>
    </ToolInnerFold>
    <ToolCallDivider v-if="command.output" />
    <div v-if="command.output" class="mt-1">
      <ToolInnerFold
        v-model:open="outputExpanded"
        :collapsible="outputCollapsible"
        :folded-height="CODE_FOLDED_HEIGHT"
        toggle="below"
        pin="bottom"
        :expand-label="t('tools.cmd.expandFullOutput')"
        :collapse-label="t('tools.cmd.collapseOutput')"
        :expand-text="outputExpandText"
      >
        <pre class="shrink-0 whitespace-pre-wrap text-ink-soft"><ToolStreamText
            :text="command.output ?? ''"
            :pace="false"
          /></pre>
      </ToolInnerFold>
    </div>
    <div v-else-if="isRunning" class="mt-1 text-meta text-ink-2">
      {{ t('tools.cmd.waitingOutput') }}
    </div>
    <div v-if="command.aborted" class="mt-1 text-meta text-ink-2">
      {{ t('tools.cmd.aborted') }}
    </div>
    <div v-else-if="command.lost" class="mt-1 text-meta text-ink-2">
      {{ t('tools.cmd.lost') }}
    </div>
    <div v-else-if="failedExitCode" class="mt-1 text-meta text-ink-2">
      {{ t('tools.cmd.exitedCode', { code: failedExitCode }) }}
    </div>
    <div
      v-if="command.savedPath"
      class="mt-1 whitespace-pre-wrap text-ink-3 [overflow-wrap:anywhere]"
      v-text="t('tools.cmd.savedOutput', { path: command.savedPath })"
    />
    <div
      v-for="(note, index) in command.notes"
      :key="index"
      class="mt-1 whitespace-pre-wrap text-ink-3 [overflow-wrap:anywhere]"
      v-text="note"
    />
  </ToolCallPanel>
</template>
