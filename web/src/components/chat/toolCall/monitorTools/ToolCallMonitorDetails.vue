<script setup lang="ts">
import ToolInnerFold from '../toolFold/ToolInnerFold.vue'
import ToolCallKvRow from '../toolShell/ToolCallKvRow.vue'
import ToolCallPanel from '../toolShell/ToolCallPanel.vue'
import { useInnerFold } from '../useToolAutoDisclosure'
import type { MonitorToolView } from './monitorToolView'
import ToolStreamText from '../../toolStream/ToolStreamText.vue'

defineProps<{ view: MonitorToolView; argsStreaming?: boolean }>()
// The task, the command and the output read can run long; each folds on its own.
const open = {
  prompt: useInnerFold('monitor-prompt'),
  command: useInnerFold('monitor-command'),
  output: useInnerFold('monitor-output'),
}
const isLong = (text: string) => text.split(/\r?\n/).length > 3 || text.length > 300
</script>

<template>
  <ToolCallPanel>
    <ul class="space-y-1.5">
      <li v-for="(row, index) in view.rows" :key="index">
        <ToolCallKvRow :label="row.label">
          <ToolInnerFold
            v-if="row.field"
            v-model:open="open[row.field].value"
            :collapsible="isLong(row.value)"
            folded-height="calc(2.6 * 1.25rem)"
            class="min-w-0 flex-1"
          >
            <span
              class="block min-w-0 whitespace-pre-wrap break-words pr-[var(--fold-reserve,0px)] text-ink-soft"
              :class="row.field !== 'prompt' && 'font-mono'"
              ><ToolStreamText
                v-if="row.field === 'prompt' || row.field === 'command'"
                :text="row.value"
                :streaming="argsStreaming"
              /><template v-else>{{ row.value }}</template></span
            >
          </ToolInnerFold>
          <span v-else class="min-w-0 whitespace-pre-wrap break-words text-ink-soft">{{
            row.value
          }}</span>
        </ToolCallKvRow>
      </li>
    </ul>
  </ToolCallPanel>
</template>
