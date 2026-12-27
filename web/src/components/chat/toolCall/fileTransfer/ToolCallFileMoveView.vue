<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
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
  if (props.isRunning) return t('tools.move.moving')
  if (!props.move.hasResult) return ''
  if (props.move.isDir || props.move.movedFiles > 1) {
    return t('tools.move.movedFiles', { count: props.move.movedFiles })
  }
  return props.move.overwrite ? t('tools.move.overwritten') : t('tools.move.done')
})
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div class="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 font-mono text-ink-3">
      <span class="min-w-0 text-ink-soft [overflow-wrap:anywhere]" :title="move.source">
        <ToolStreamText v-if="move.source" :text="move.source" :streaming="argsStreaming" />
        <template v-else>{{ t('tools.sync.readingPathEllipsis') }}</template>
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
