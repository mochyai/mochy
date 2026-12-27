<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useVirtualizer } from '@tanstack/vue-virtual'
import { useI18n } from '@/shared/i18n'
import {
  inFocus,
  type Focus,
  type TimelineMark,
  type TimelineRow,
} from '@/features/experience/lab/timeline'

// Virtualized merged timeline: only rows near the viewport are mounted, so a
// recording of any length scrolls at the cost of one screen.

const { t } = useI18n()

const ROW = 34

const props = defineProps<{
  rows: TimelineRow[]
  /** Placed before the first row at or after their position. */
  marks?: TimelineMark[]
  selected?: string
  focus?: Focus
  /** Index of the row at the playback position. */
  current?: number
}>()
const emit = defineEmits<{
  select: [row: TimelineRow, index: number]
  seek: [at: number]
  /** The last rows are on screen: load further pages. */
  end: []
}>()

// Rows and marks in axis order. Row indexes (select, current, scrollToIndex)
// stay those of `rows`; only the virtualizer counts the marks.
type Entry = { row: TimelineRow; index: number } | { mark: TimelineMark }
const entries = computed<Entry[]>(() => {
  const marks = [...(props.marks ?? [])].sort((a, b) => a.at - b.at)
  const merged: Entry[] = []
  let next = 0
  props.rows.forEach((row, index) => {
    while (next < marks.length) {
      const mark = marks[next]
      if (!mark || mark.at > row.at) break
      merged.push({ mark })
      next++
    }
    merged.push({ row, index })
  })
  for (const mark of marks.slice(next)) merged.push({ mark })
  return merged
})
const position = (key: string) =>
  entries.value.findIndex((entry) => ('mark' in entry ? entry.mark.key : entry.row.key) === key)

const scroller = ref<HTMLElement>()
const virtualizer = useVirtualizer(
  computed(() => ({
    count: entries.value.length,
    getScrollElement: () => scroller.value ?? null,
    estimateSize: () => ROW,
    overscan: 8,
    getItemKey: (index: number) => {
      const entry = entries.value[index]
      return entry ? ('mark' in entry ? `mark\u0000${entry.mark.key}` : entry.row.key) : index
    },
  }))
)
const items = computed(() =>
  virtualizer.value.getVirtualItems().flatMap(({ index, start }) => {
    const entry = entries.value[index]
    return entry ? [{ entry, start }] : []
  })
)
// Ask once per row count, so a lane that is already complete is not re-asked.
let asked = -1
watch(
  () => {
    const last = items.value.at(-1)?.entry
    // A trailing mark stands for the rows before it.
    const index = last ? ('mark' in last ? props.rows.length - 1 : last.index) : -1
    return [index, props.rows.length] as const
  },
  ([last, count]) => {
    if (count && last >= count - 4 && asked !== count) {
      asked = count
      emit('end')
    }
  }
)

const pad = (value: number, size = 2) => String(value).padStart(size, '0')
/** The event's own end wall clock, never converted to the other end's clock. */
function wall(row: TimelineRow) {
  const date = new Date(row.event.at)
  if (Number.isNaN(date.getTime())) return '—'
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}.${pad(date.getMilliseconds(), 3)}`
}
const highlighted = (row: TimelineRow) =>
  Boolean(props.focus && row.key !== props.selected && inFocus(row, props.focus))

const reveal = (at: number) => {
  if (at >= 0) virtualizer.value.scrollToIndex(at, { align: 'center' })
}
defineExpose({
  /** Scroll row `index` of `rows` into view. */
  scrollToIndex(index: number) {
    const row = props.rows[index]
    if (row) reveal(position(row.key))
  },
  scrollToMark(key: string) {
    reveal(position(key))
  },
})
</script>

<template>
  <div ref="scroller" class="timeline" role="list" :aria-label="t('lab.mergedEventTimeline')">
    <div :style="{ height: `${virtualizer.getTotalSize()}px`, position: 'relative' }">
      <template v-for="{ entry, start } in items">
        <div
          v-if="'mark' in entry"
          :key="`mark\u0000${entry.mark.key}`"
          role="listitem"
          class="timeline-item timeline-mark"
          :data-tone="entry.mark.tone"
          :title="entry.mark.title ?? entry.mark.label"
          :style="{ transform: `translateY(${start}px)` }"
        >
          <time class="axis">{{ (entry.mark.at / 1000).toFixed(3) }}</time>
          <span class="label">{{ entry.mark.label }}</span>
        </div>
        <div
          v-else
          :key="entry.row.key"
          role="listitem"
          class="timeline-item"
          :style="{ transform: `translateY(${start}px)` }"
        >
          <button
            type="button"
            class="timeline-row"
            :class="{
              'is-selected': entry.row.key === selected,
              'is-related': highlighted(entry.row),
              'is-current': entry.index === current,
            }"
            :data-source="entry.row.event.source"
            :aria-pressed="entry.row.key === selected"
            :title="entry.row.label"
            @click="emit('select', entry.row, entry.index)"
            @dblclick="emit('seek', entry.row.at)"
          >
            <time class="axis">{{ (entry.row.at / 1000).toFixed(3) }}</time>
            <span class="source">{{
              entry.row.event.source === 'server' ? t('lab.sourceServer') : t('lab.sourceClient')
            }}</span>
            <time class="wall" :datetime="entry.row.event.at">{{ wall(entry.row) }}</time>
            <span class="label">{{ entry.row.label }}</span>
          </button>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.timeline {
  min-height: 180px;
  flex: 1;
  overflow: auto;
  contain: strict;
}
.timeline-item {
  position: absolute;
  inset: 0 0 auto;
  height: 34px;
}
.timeline-row {
  display: flex;
  align-items: center;
  width: 100%;
  height: 34px;
  border: 0;
  border-left: 2px solid transparent;
  border-radius: 0;
  text-align: left;
  gap: 8px;
  white-space: nowrap;
  overflow: hidden;
  background: transparent;
  padding: 0 8px;
  color: inherit;
  cursor: pointer;
}
.timeline-row:hover {
  background: var(--fill-1);
}
.timeline-row[data-source='server'] {
  border-left-color: hsl(var(--primary) / 0.45);
}
.timeline-row.is-related {
  background: var(--accent-fill-1);
}
.timeline-row.is-selected {
  background: var(--accent-fill-2);
}
.timeline-row.is-current .axis {
  color: hsl(var(--primary));
  font-weight: 600;
}
.timeline-mark {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 0 8px;
  border-left: 2px dashed hsl(var(--muted-foreground) / 0.6);
  white-space: nowrap;
  overflow: hidden;
  font-size: 12px;
  color: var(--ink-2);
  background: var(--fill-1);
}
.timeline-mark[data-tone='difference'] {
  border-left-color: hsl(var(--destructive));
  color: hsl(var(--destructive));
  background: hsl(var(--destructive) / 0.08);
}
.timeline-row time,
.timeline-mark .axis,
.source {
  font-variant-numeric: tabular-nums;
  color: var(--ink-3);
  flex: none;
}
.axis {
  min-width: 56px;
}
.source {
  font-size: var(--text-xs);
}
.label {
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
