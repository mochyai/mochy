<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { FileText, FolderOpen } from '@/shared/icons'
import { useInnerFold, useToolInnerFoldForceOpen } from './useToolAutoDisclosure'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type { FriendlyListView } from './toolCallFriendly'
import ToolCallFileListTransition from './ToolCallFileListTransition.vue'
import { useToolCallFileListAnimation } from './useToolCallFileListAnimation'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  list: FriendlyListView
  isRunning?: boolean
  argsStreaming?: boolean
  animateInitialFileList?: boolean
}>()

const FOLDED_ROWS = 4
const FOLDED_HEIGHT = 'calc(4 * 1.25rem + 0.25rem + 0.75rem)'
const open = useInnerFold('ls')
const forceOpen = useToolInnerFoldForceOpen()
const foldable = computed(() => props.list.entries.length > FOLDED_ROWS)
const shownEntries = (restingFolded: boolean) =>
  restingFolded ? props.list.entries.slice(0, FOLDED_ROWS + 1) : props.list.entries
const totalEntryCount = computed(() => Math.max(props.list.entryCount, props.list.entries.length))
const hiddenEntryCount = computed(() =>
  Math.max(
    0,
    totalEntryCount.value -
      (foldable.value && !open.value && !forceOpen.value ? FOLDED_ROWS : props.list.entries.length)
  )
)
const fileListAnimation = useToolCallFileListAnimation({
  itemCount: computed(() => props.list.entries.length),
  isRunning: computed(() => props.isRunning),
  appear: computed(() => props.animateInitialFileList),
})

const resultSummary = computed(() => {
  if (props.isRunning && !props.list.path) return t('tools.list.readingDir')
  if (props.isRunning && props.list.entries.length === 0) return t('tools.list.listingDir')
  if (props.list.noEntries) return t('tools.list.empty')
  if (props.list.entries.length === 0 && props.list.truncated) return t('tools.list.truncatedEmpty')
  return ''
})
const listFooterSummary = computed(() => {
  const total = props.list.summary || t('tools.list.totalItems', { count: totalEntryCount.value })
  const base =
    hiddenEntryCount.value > 0
      ? t('tools.list.hiddenPrefix', { hidden: hiddenEntryCount.value, total })
      : total
  if (props.list.truncated) return `${base} · ${t('tools.glob.truncated')}`
  if (props.list.displayLimited) return `${base} · ${t('tools.glob.displayLimited')}`
  return base
})

function entryIndent(depth: number): string {
  return `${Math.min(Math.max(depth, 0), 4) * 10 + 2}px`
}
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-ink-2">
      <span class="font-mono text-ink-soft [overflow-wrap:anywhere]">
        <ToolStreamText v-if="list.path" :text="list.path" :streaming="argsStreaming" />
        <template v-else>{{ t('tools.list.readingPath') }}</template>
      </span>
    </div>

    <div
      v-if="list.ignore.length"
      class="flex min-w-0 flex-wrap items-center gap-1 text-meta text-ink-3"
    >
      <span>{{ t('tools.list.ignore') }}</span>
      <span
        v-for="item in list.ignore"
        :key="item"
        class="rounded-sm bg-fill-1 px-1 py-0.5 font-mono text-ink-3"
      >
        {{ item }}
      </span>
    </div>

    <div v-if="resultSummary" class="flex min-w-0 items-center gap-1.5 text-meta text-ink-3">
      <span>{{ resultSummary }}</span>
    </div>

    <ToolCallDivider v-if="list.noEntries || list.entries.length > 0" tight />

    <div v-if="list.noEntries" class="text-meta text-ink-3">
      {{ t('tools.list.noEntries') }}
    </div>

    <ToolInnerFold
      v-else
      v-slot="{ restingFolded }"
      v-model:open="open"
      :collapsible="foldable"
      :folded-height="FOLDED_HEIGHT"
      toggle="below"
    >
      <ToolCallFileListTransition
        class="space-y-1"
        :is-running="isRunning"
        :animate="fileListAnimation.shouldAnimate.value"
        :appear="fileListAnimation.shouldAppear.value"
        @settled="fileListAnimation.settled"
      >
        <div
          v-for="entry in shownEntries(restingFolded)"
          :key="entry.id"
          class="-mx-1 flex min-w-0 items-center gap-1.5 rounded-sm py-0 pr-1 font-mono text-xs leading-4 text-ink-soft transition-colors hover:bg-fill-1"
          :style="{ paddingLeft: entryIndent(entry.depth) }"
        >
          <FolderOpen
            v-if="entry.isDirectory"
            class="h-3 w-3 shrink-0 text-ink-3"
            aria-hidden="true"
          />
          <FileText v-else class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
          <span class="truncate">{{ entry.path }}</span>
          <span
            v-if="entry.size"
            class="ml-auto shrink-0 pl-2 font-sans text-meta tabular-nums text-ink-2"
          >
            {{ entry.size }}
          </span>
        </div>
      </ToolCallFileListTransition>
    </ToolInnerFold>

    <div v-if="!list.noEntries && list.entries.length > 0" class="text-meta text-ink-3">
      {{ listFooterSummary }}
    </div>
  </ToolCallPanel>
</template>
