<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { ArrowRight, FileText } from '@/shared/icons'
import { useInnerFold, useToolInnerFoldForceOpen } from './useToolAutoDisclosure'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { cloudSyncPercent, type FriendlyCloudSyncView } from './toolCallFriendly'
import { formatBytes } from './toolCallFormat'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  sync: FriendlyCloudSyncView
  isRunning?: boolean
  argsStreaming?: boolean
}>()

const FOLDED_ROWS = 4
const FOLDED_HEIGHT = 'calc(4 * 1.125rem + 0.5rem)'
const open = useInnerFold('cloud-sync')
const forceOpen = useToolInnerFoldForceOpen()
const foldable = computed(() => props.sync.files.length > FOLDED_ROWS)
const shownFiles = (restingFolded: boolean) =>
  restingFolded ? props.sync.files.slice(0, FOLDED_ROWS + 1) : props.sync.files

const progress = computed(() => (props.isRunning ? props.sync.progress : undefined))
const percent = computed(() => cloudSyncPercent(progress.value))
const progressLabel = computed(() => {
  const p = progress.value
  if (!p) return ''
  const files =
    p.total > 0
      ? t('tools.sync.filesProgress', { done: p.done, total: p.total })
      : t('tools.call.fileCount', { count: p.done })
  const bytes =
    p.total_bytes > 0 ? ` · ${formatBytes(p.bytes)} / ${formatBytes(p.total_bytes)}` : ''
  return files + bytes
})

// Progress lands every 300ms (backend cloud_progress.go). Each value is where the
// transfer will be one interval on: the fill heads there at the speed that covers
// the gap in one interval, so a steady transfer moves at one steady speed across
// events instead of rushing and stopping at each. It slides (translateX), so the
// rounded end keeps its shape and nothing is laid out per frame.
const PROGRESS_INTERVAL_MS = 300
const fill = ref<HTMLElement>()
const media = window.matchMedia('(prefers-reduced-motion: reduce)')
let shown: number | undefined
let target = 0
let rate = 0
let last: number | undefined
let frame: number | undefined
const paint = () => {
  if (fill.value && shown !== undefined) fill.value.style.transform = `translateX(${shown - 100}%)`
}
const step = (now: number) => {
  frame = undefined
  if (shown === undefined) return
  shown = Math.min(target, shown + rate * (now - (last ?? now)))
  last = now
  paint()
  if (shown < target) frame = requestAnimationFrame(step)
  else last = undefined
}
// A fill element appearing (mounted, remounted for a new transfer) is shown at its
// value at once; later values on the same element are moved toward.
let paintedOn: HTMLElement | undefined
const follow = () => {
  const el = fill.value
  const value = percent.value
  if (!el || value === null) return
  // Shown first, or going back: it is where it is.
  if (el !== paintedOn || shown === undefined || value < shown || media.matches) {
    paintedOn = el
    shown = target = value
    paint()
    return
  }
  target = value
  rate = (target - shown) / PROGRESS_INTERVAL_MS
  frame ??= requestAnimationFrame(step)
}
onMounted(follow)
watch([fill, percent], follow, { flush: 'post' })
onBeforeUnmount(() => {
  if (frame !== undefined) cancelAnimationFrame(frame)
})

const transferredCount = computed(() => props.sync.newCount + props.sync.updatedCount)
const summary = computed(() => {
  if (props.isRunning) {
    if (progress.value) {
      if (props.sync.direction === 'copy') return t('tools.sync.copying')
      return props.sync.direction === 'pull' ? t('tools.sync.pulling') : t('tools.sync.pushing')
    }
    return t('tools.sync.comparing')
  }
  if (!props.sync.hasResult) return ''
  const parts: string[] = []
  if (props.sync.newCount) parts.push(t('tools.sync.added', { count: props.sync.newCount }))
  if (props.sync.updatedCount)
    parts.push(t('tools.sync.updated', { count: props.sync.updatedCount }))
  if (props.sync.unchangedCount)
    parts.push(t('tools.sync.unchanged', { count: props.sync.unchangedCount }))
  if (props.sync.errorCount) parts.push(t('tools.sync.failed', { count: props.sync.errorCount }))
  if (parts.length === 0) return t('tools.sync.nothingToSync')
  if (transferredCount.value === 0 && !props.sync.errorCount)
    return t('tools.sync.allUpToDate', { count: props.sync.unchangedCount })
  return parts.join(' · ')
})

const shownCount = computed(() =>
  foldable.value && !open.value && !forceOpen.value ? FOLDED_ROWS : props.sync.files.length
)
const hiddenFileCount = computed(() => Math.max(0, transferredCount.value - shownCount.value))
const serverOmittedCount = computed(() =>
  Math.max(0, transferredCount.value - props.sync.files.length)
)
</script>

<template>
  <ToolCallPanel class="space-y-1.5">
    <div class="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 font-mono text-ink-3">
      <span class="min-w-0 text-ink-soft [overflow-wrap:anywhere]" :title="sync.source">
        <ToolStreamText v-if="sync.source" :text="sync.source" :streaming="argsStreaming" />
        <template v-else>{{ t('tools.sync.readingPath') }}</template>
      </span>
      <ArrowRight class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
      <span class="min-w-0 text-ink-soft [overflow-wrap:anywhere]" :title="sync.target">
        <ToolStreamText v-if="sync.target" :text="sync.target" :streaming="argsStreaming" />
      </span>
    </div>

    <div v-if="progress" class="space-y-1">
      <div
        class="cloud-sync-track"
        role="progressbar"
        :aria-label="sync.displayName"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-valuenow="percent ?? undefined"
        :aria-valuetext="progressLabel"
      >
        <div v-if="percent === null" class="cloud-sync-fill cloud-sync-fill--indeterminate" />
        <div v-else ref="fill" class="cloud-sync-fill" />
      </div>
      <div class="flex items-center justify-between gap-3 text-xs text-ink-3">
        <span class="tabular-nums">{{ progressLabel }}</span>
        <span v-if="percent !== null" class="shrink-0 tabular-nums">{{ percent }}%</span>
      </div>
    </div>

    <div
      v-if="summary"
      class="text-meta"
      :data-state="!isRunning && sync.errorCount > 0 ? 'error' : 'ok'"
      :class="!isRunning && sync.errorCount > 0 ? 'text-danger-ink' : 'text-ink-3'"
    >
      {{ summary }}
      <span v-if="sync.createdEnvironment" class="text-ink-3">{{
        t('tools.sync.createdEnv')
      }}</span>
      <span
        v-if="!isRunning && foldable && !open && !forceOpen && hiddenFileCount > 0"
        class="text-ink-3"
      >
        · +{{ hiddenFileCount }}
      </span>
    </div>

    <ToolCallDivider v-if="!isRunning && sync.files.length" tight />

    <ToolInnerFold
      v-if="!isRunning && sync.files.length"
      v-slot="{ restingFolded }"
      v-model:open="open"
      :collapsible="foldable"
      :folded-height="FOLDED_HEIGHT"
      toggle="below"
    >
      <ul class="space-y-0.5">
        <li
          v-for="file in shownFiles(restingFolded)"
          :key="file"
          class="flex min-w-0 items-center gap-1.5 text-ink-soft"
        >
          <FileText class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
          <span class="min-w-0 truncate font-mono leading-4" :title="file">{{ file }}</span>
        </li>
        <li
          v-if="serverOmittedCount > 0 && (!foldable || open || forceOpen)"
          class="text-meta text-ink-3"
        >
          {{ t('tools.sync.moreFiles', { count: serverOmittedCount }) }}
        </li>
      </ul>
    </ToolInnerFold>
  </ToolCallPanel>
</template>

<style scoped>
.cloud-sync-track {
  position: relative;
  height: 4px;
  overflow: hidden;
  border-radius: 999px;
  background: var(--fill-1);
}
.cloud-sync-fill {
  height: 100%;
  border-radius: inherit;
  background: var(--tool-status-running);
  transform: translateX(-100%);
}
.cloud-sync-fill--indeterminate {
  width: 32%;
  animation: cloud-sync-sweep 1.2s ease-in-out infinite;
}
@keyframes cloud-sync-sweep {
  from {
    transform: translateX(-100%);
  }
  to {
    transform: translateX(320%);
  }
}
@media (prefers-reduced-motion: reduce) {
  .cloud-sync-fill--indeterminate {
    animation: none;
    transform: none;
    width: 100%;
    opacity: 0.4;
  }
}
</style>
