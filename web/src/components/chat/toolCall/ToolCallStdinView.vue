<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import type { FriendlyStdinView } from './toolCallFriendly'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { useInnerFold } from './useToolAutoDisclosure'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  stdin: FriendlyStdinView
  isRunning?: boolean
  argsStreaming?: boolean
}>()

const inputOpen = useInnerFold('stdin:input')
const outputOpen = useInnerFold('stdin:output')
// Same threshold as file details and command output: >3 lines (escapeStdin maps newlines to ⏎) or >300 chars.
const inputCollapsible = computed(
  () => props.stdin.input.split(/\r?\n|⏎/).length > 3 || props.stdin.input.length > 300
)
const outputLineCount = computed(() =>
  props.stdin.output ? props.stdin.output.split(/\r?\n/).length : 0
)
const outputCollapsible = computed(() => {
  if (!props.stdin.output) return false
  return outputLineCount.value > 3 || props.stdin.output.length > 300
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
    <ToolInnerFold
      v-if="stdin.hasInput"
      v-model:open="inputOpen"
      :collapsible="inputCollapsible"
      :folded-height="CODE_FOLDED_HEIGHT"
    >
      <div class="flex min-w-0 items-start gap-1.5">
        <span class="shrink-0 text-ink-3" aria-hidden="true">›</span>
        <span class="sr-only">{{ t('tools.cmd.stdinSr') }}</span>
        <span class="min-w-0 flex-1 whitespace-pre-wrap pr-[var(--fold-reserve,0px)]"
          ><ToolStreamText
            :text="stdin.input"
            :streaming="argsStreaming && !stdin.output && !stdin.exited"
        /></span>
      </div>
    </ToolInnerFold>
    <ToolCallDivider v-if="stdin.hasInput && (stdin.output || stdin.exited)" />
    <ToolInnerFold
      v-if="stdin.output"
      v-model:open="outputOpen"
      :collapsible="outputCollapsible"
      :folded-height="CODE_FOLDED_HEIGHT"
      toggle="below"
      pin="bottom"
      :expand-label="t('tools.cmd.expandFullOutput')"
      :collapse-label="t('tools.cmd.collapseOutput')"
      :expand-text="outputExpandText"
    >
      <pre
        :aria-label="t('tools.cmd.outputAria')"
        class="shrink-0 whitespace-pre-wrap text-ink-soft"
      ><ToolStreamText :text="stdin.output" :pace="false"
        /></pre>
    </ToolInnerFold>
    <div v-if="stdin.aborted" class="mt-1 text-meta text-ink-2">{{ t('tools.cmd.aborted') }}</div>
    <div v-else-if="stdin.lost" class="mt-1 text-meta text-ink-2">{{ t('tools.cmd.lost') }}</div>
    <div v-else-if="stdin.exited" class="mt-1 text-meta text-ink-2">
      {{ t('tools.cmd.exitedCode', { code: stdin.exitCode ?? '' }) }}
    </div>
    <div v-else-if="isRunning && !stdin.output" class="text-meta text-ink-2">
      {{ t('tools.cmd.waitingOutput') }}
    </div>
    <div v-else-if="!stdin.output && !stdin.hasInput" class="text-meta text-ink-3">
      {{ t('tools.cmd.noNewOutput') }}
    </div>
    <div
      v-if="stdin.savedPath"
      class="mt-1 whitespace-pre-wrap text-ink-3 [overflow-wrap:anywhere]"
      v-text="t('tools.cmd.savedOutput', { path: stdin.savedPath })"
    />
  </ToolCallPanel>
</template>
