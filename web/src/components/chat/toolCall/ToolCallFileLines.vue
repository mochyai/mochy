<script setup lang="ts">
import { computed } from 'vue'
import type { FriendlyReadLine } from './toolCallFriendly'
import {
  lineNumberOpacity,
  sliceStreamRuns,
  type StreamFadeRun,
  type StreamTextSlice,
} from '../toolStream/useToolStreamText'

// File lines with their numbers, shared by the open pane and hover previews.
// Streaming lines animate only newly revealed characters via inline opacity runs.
const props = defineProps<{
  lines: FriendlyReadLine[]
  content?: string
  runs?: readonly StreamFadeRun[]
}>()

const lineRows = computed(() => {
  const content = props.content
  const runs = props.runs
  const hasRuns = !!runs?.length
  let offset = 0
  return props.lines.map((line) => {
    const start = offset
    const nlOffset = offset + line.text.length
    const crlf = content !== undefined && content.slice(nlOffset, nlOffset + 2) === '\r\n'
    offset = nlOffset + (crlf ? 2 : 1)

    let gutterStyle: { opacity: string } | undefined
    let slices: StreamTextSlice[] | null = null

    if (hasRuns && runs) {
      const numOpacity = lineNumberOpacity(start, runs)
      if (numOpacity !== undefined) {
        gutterStyle = { opacity: String(numOpacity) }
      }
      if (line.text) {
        const end = start + line.text.length
        const intersects = runs.some((run) => run.opacity < 1 && run.end > start && run.start < end)
        if (intersects) {
          if (content !== undefined) {
            slices = sliceStreamRuns(content, runs, start, end)
          } else {
            const shifted = runs
              .filter((run) => run.end > start && run.start < end)
              .map((run) => ({
                start: Math.max(0, run.start - start),
                end: Math.min(line.text.length, run.end - start),
                opacity: run.opacity,
              }))
            slices = sliceStreamRuns(line.text, shifted, 0, line.text.length)
          }
        }
      }
    }

    return { line, gutterStyle, slices }
  })
})
</script>

<template>
  <span
    v-for="(row, index) in lineRows"
    :key="index"
    data-file-line
    class="grid grid-cols-[minmax(1.75rem,auto)_minmax(0,1fr)] gap-1.5 px-2 py-0 font-mono text-xs leading-5 text-ink-soft"
  >
    <span
      class="select-none text-right text-meta leading-5 tabular-nums text-ink-3"
      :style="row.gutterStyle"
    >
      {{ row.line.lineNumber || '-' }}
    </span>
    <span class="whitespace-pre-wrap pr-[var(--fold-reserve,0px)] [overflow-wrap:anywhere]"
      ><template v-if="!row.line.text">{{ ' ' }}</template
      ><template v-else-if="row.slices === null">{{ row.line.text }}</template
      ><template v-else
        ><template v-for="slice in row.slices" :key="slice.start"
          ><template v-if="slice.opacity >= 1">{{ slice.text }}</template
          ><span v-else data-stream-fade :style="{ opacity: String(slice.opacity) }">{{
            slice.text
          }}</span></template
        ></template
      ></span
    >
  </span>
</template>
