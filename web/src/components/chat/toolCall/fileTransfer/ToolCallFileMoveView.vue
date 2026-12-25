<script setup lang="ts">
import { computed } from 'vue'
import { ArrowRight } from '@/shared/icons'
import type { FriendlyFileMoveView } from './fileTransferToolView'
import ToolCallPanel from '../toolShell/ToolCallPanel.vue'
import ToolStreamText from '../../toolStream/ToolStreamText.vue'

const props = defineProps<{
  move: FriendlyFileMoveView
  isRunning?: boolean
  argsStreaming?: boolean
}>()

const summary = computed(() => {
  if (props.isRunning) return '正在移动…'
  if (!props.move.hasResult) return ''
  if (props.move.isDir || props.move.movedFiles > 1) {
    return `已移动 ${props.move.movedFiles} 个文件`
  }
  return props.move.overwrite ? '已覆盖目标并完成移动' : '已完成移动'
})
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div class="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 font-mono text-ink-3">
      <span class="min-w-0 text-ink-soft [overflow-wrap:anywhere]" :title="move.source">
        <ToolStreamText v-if="move.source" :text="move.source" :streaming="argsStreaming" />
        <template v-else>正在读取路径…</template>
      </span>
      <ArrowRight class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
      <span class="min-w-0 text-ink-soft [overflow-wrap:anywhere]" :title="move.target">
        <ToolStreamText v-if="move.target" :text="move.target" :streaming="argsStreaming" />
      </span>
    </div>
    <div v-if="summary" class="text-meta text-ink-3">
      {{ summary }}
    </div>
  </ToolCallPanel>
</template>
