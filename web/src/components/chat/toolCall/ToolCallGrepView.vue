<script setup lang="ts">
import ToolCallPreviewTransition from './ToolCallPreviewTransition.vue'
import { computed, ref } from 'vue'
import { t } from '@/shared/i18n'
import { FileText } from '@/shared/icons'
import { useInnerFold } from './useToolAutoDisclosure'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type { FriendlyGrepContentMatch, FriendlyGrepView } from './grepTool/grepToolView'
import ToolCallFileListTransition from './ToolCallFileListTransition.vue'
import { useToolCallFloatingPreview } from './useToolCallFloatingPreview'
import { useToolCallFileListAnimation } from './useToolCallFileListAnimation'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  grep: FriendlyGrepView
  isRunning?: boolean
  argsStreaming?: boolean
  animateInitialFileList?: boolean
}>()

const activePreviewId = ref<string | null>(null)
const {
  previewOpen,
  previewTriggerRef,
  setPreviewBodyRef,
  previewStyle,
  previewBodyMaxHeight,
  showPreview: showFloatingPreview,
  hidePreview: hideFloatingPreview,
} = useToolCallFloatingPreview({ maxWidthPx: 544, closeDelayMs: 0 })

const modeLabel = computed(() => {
  switch (props.grep.mode) {
    case 'content':
      return ''
    case 'count':
      return t('tools.grep.modeCount')
    default:
      return t('tools.grep.modeFiles')
  }
})

const filters = computed(() => {
  const items: string[] = []
  if (props.grep.glob) items.push(props.grep.glob)
  if (props.grep.type) items.push(`type:${props.grep.type}`)
  if (props.grep.caseInsensitive) items.push(t('tools.grep.caseInsensitive'))
  if (props.grep.multiline) items.push(t('tools.grep.multiline'))
  if (props.grep.headLimit) items.push(`limit:${props.grep.headLimit}`)
  if (props.grep.offset) items.push(`offset:${props.grep.offset}`)
  return items
})

const hasResultData = computed(
  () =>
    props.grep.numFiles > 0 ||
    props.grep.contentMatches.length > 0 ||
    props.grep.countEntries.length > 0 ||
    props.grep.filenames.length > 0
)

const resultSummary = computed(() => {
  if (props.isRunning && !props.grep.pattern) return t('tools.grep.readingCondition')
  if (props.isRunning && !hasResultData.value) return t('tools.grep.searching')
  if (props.grep.noMatches) return t('tools.grep.noMatches')
  // No result data, nothing to summarize unless the search truncated before results.
  if (!hasResultData.value) return props.grep.truncated ? t('tools.grep.truncated') : ''
  if (props.grep.mode === 'content') {
    const totalMatches = Math.max(props.grep.numMatches, props.grep.contentMatches.length)
    return t('tools.grep.contentSummary', {
      files: props.grep.numFiles,
      matches: totalMatches,
    })
  }
  if (props.grep.mode === 'count') {
    return t('tools.grep.countSummary', {
      files: props.grep.numFiles,
      matches: props.grep.numMatches,
    })
  }
  return t('tools.glob.foundFiles', { count: props.grep.numFiles })
})

const contentGroups = computed(() => {
  const groups = new Map<string, FriendlyGrepContentMatch[]>()
  for (const match of props.grep.contentMatches) {
    const key = match.file || t('tools.grep.matchContentFallback')
    const list = groups.get(key) ?? []
    list.push(match)
    groups.set(key, list)
  }
  return Array.from(groups.entries()).map(([file, matches]) => ({ file, matches }))
})
const fileListItemCount = computed(() => {
  if (props.grep.mode === 'content') return contentGroups.value.length
  if (props.grep.mode === 'count') return props.grep.countEntries.length
  return props.grep.filenames.length
})
// More than four rows fold like the search results: four rows whole and an optical half
// of the fifth (0.75rem clears top leading + bottom fade). Each row is 0.25rem apart and 1rem tall.
const FOLDED_ROWS = 4
const FOLDED_HEIGHT = 'calc(4 * 1.25rem + 0.25rem + 0.75rem)'
const open = useInnerFold('grep')
const foldable = computed(() => fileListItemCount.value > FOLDED_ROWS)
// Folded and at rest, the rows past the half one are not mounted.
const shownRows = <T,>(rows: T[], restingFolded: boolean) =>
  restingFolded ? rows.slice(0, FOLDED_ROWS + 1) : rows
const fileListAnimation = useToolCallFileListAnimation({
  itemCount: fileListItemCount,
  isRunning: computed(() => props.isRunning),
  appear: computed(() => props.animateInitialFileList),
})

function showPreview(id: string, event: MouseEvent | FocusEvent) {
  previewTriggerRef.value = event.currentTarget as HTMLElement
  activePreviewId.value = id
  void showFloatingPreview()
}

function hidePreview(id: string) {
  if (activePreviewId.value !== id) return
  activePreviewId.value = null
  hideFloatingPreview()
}

function lineLabel(match: FriendlyGrepContentMatch) {
  return match.lineNumber ? `L${match.lineNumber}` : t('tools.grep.lineUnknown')
}
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-ink-2">
      <span class="font-mono text-ink-soft [overflow-wrap:anywhere]">
        <ToolStreamText v-if="grep.pattern" :text="grep.pattern" :streaming="argsStreaming" />
        <template v-else>{{ t('tools.glob.readingPatternRaw') }}</template>
      </span>
      <span class="text-ink-3">in</span>
      <span class="font-mono text-ink-2 [overflow-wrap:anywhere]">
        <ToolStreamText v-if="grep.path" :text="grep.path" :streaming="argsStreaming" />
        <template v-else>{{ t('tools.glob.cwd') }}</template>
      </span>
      <span v-if="filters.length" class="inline-flex flex-wrap items-center gap-1">
        <span
          v-for="(filter, fi) in filters"
          :key="fi"
          class="rounded-full bg-fill-1 px-1.5 py-0.5 font-mono text-meta text-ink-3 [overflow-wrap:anywhere]"
        >
          <ToolStreamText :text="filter" :streaming="argsStreaming" />
        </span>
      </span>
    </div>

    <div v-if="resultSummary" class="flex min-w-0 items-center gap-1 text-meta text-ink-3">
      <span>{{ resultSummary }}</span>
      <template v-if="modeLabel">
        <span class="text-ink-3">·</span>
        <span>{{ modeLabel }}</span>
      </template>
      <template v-if="grep.truncated">
        <span class="text-ink-3">·</span>
        <span>{{ t('tools.glob.truncated') }}</span>
      </template>
      <template v-else-if="grep.displayLimited">
        <span class="text-ink-3">·</span>
        <span>{{ t('tools.glob.displayLimited') }}</span>
      </template>
    </div>

    <ToolCallDivider v-if="grep.noMatches || fileListItemCount > 0" tight />

    <div v-if="grep.noMatches" class="text-meta text-ink-3">
      {{ t('tools.grep.noMatchesDetail') }}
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
        v-if="grep.mode === 'content'"
        class="space-y-1"
        :is-running="isRunning"
        :animate="fileListAnimation.shouldAnimate.value"
        :appear="fileListAnimation.shouldAppear.value"
        @settled="fileListAnimation.settled"
      >
        <div
          v-for="group in shownRows(contentGroups, restingFolded)"
          :key="group.file"
          class="relative -mx-1 flex min-w-0 items-center gap-3 rounded-sm px-1 py-0 transition-colors hover:bg-fill-1"
        >
          <FileText class="h-3 w-3 shrink-0 text-ink-3" />
          <span class="min-w-0 flex-1 truncate font-mono text-xs leading-4 text-ink-soft">
            {{ group.file || t('tools.grep.matchContentFallback') }}
          </span>
          <span class="flex shrink-0 flex-wrap justify-end gap-1">
            <span
              v-for="match in group.matches"
              :key="match.id"
              role="button"
              tabindex="0"
              class="relative inline-flex h-4 cursor-default items-center rounded-sm bg-fill-1 px-1.5 font-mono text-meta leading-none text-ink-soft outline-none transition-colors hover:bg-accent-fill-1 hover:text-accent-ink"
              :aria-label="
                t('tools.grep.previewAria', {
                  file: group.file || t('tools.grep.matchContentFallback'),
                  line: lineLabel(match),
                })
              "
              @mouseenter="showPreview(match.id, $event)"
              @mouseleave="hidePreview(match.id)"
              @focus="showPreview(match.id, $event)"
              @blur="hidePreview(match.id)"
            >
              {{ lineLabel(match) }}
            </span>
          </span>
          <template v-for="match in group.matches" :key="`${match.id}-preview`">
            <Teleport to="body">
              <ToolCallPreviewTransition>
                <span
                  v-if="previewOpen && activePreviewId === match.id"
                  class="pointer-events-none fixed z-50 block overflow-hidden rounded-md border border-edge bg-popover text-left text-ink shadow-2"
                  :style="previewStyle"
                >
                  <span class="block truncate px-2.5 pb-1 pt-1.5 font-mono text-meta text-ink-2">
                    {{ match.file || group.file || t('tools.grep.matchContentFallback') }}
                  </span>
                  <span
                    :ref="setPreviewBodyRef"
                    class="mx-1.5 mb-1.5 block overflow-auto tool-code-well py-1"
                    :style="{ maxHeight: `${previewBodyMaxHeight}px` }"
                  >
                    <span
                      v-for="line in match.previewLines"
                      :key="line.id"
                      class="grid grid-cols-[minmax(1.75rem,auto)_minmax(0,1fr)] gap-1.5 px-2.5 py-0 font-mono text-xs leading-5"
                      :class="line.isMatch ? 'bg-accent-fill-1 text-ink' : 'text-ink-2'"
                    >
                      <span
                        class="select-none text-right text-meta leading-5 tabular-nums text-ink-3"
                      >
                        {{ line.lineNumber || '-' }}
                      </span>
                      <span class="whitespace-pre-wrap [overflow-wrap:anywhere]">
                        {{ line.text || ' ' }}
                      </span>
                    </span>
                  </span>
                </span>
              </ToolCallPreviewTransition>
            </Teleport>
          </template>
        </div>
      </ToolCallFileListTransition>

      <ToolCallFileListTransition
        v-else-if="grep.mode === 'count'"
        class="space-y-1"
        :is-running="isRunning"
        :animate="fileListAnimation.shouldAnimate.value"
        :appear="fileListAnimation.shouldAppear.value"
        @settled="fileListAnimation.settled"
      >
        <div
          v-for="entry in shownRows(grep.countEntries, restingFolded)"
          :key="entry.id"
          class="-mx-1 grid min-w-0 grid-cols-[minmax(0,1fr)_auto] gap-3 rounded-sm px-1 py-0 font-mono text-xs leading-4 transition-colors hover:bg-fill-1"
        >
          <span class="truncate text-ink-soft">{{ entry.file }}</span>
          <span class="text-ink-2">{{ entry.count }}</span>
        </div>
      </ToolCallFileListTransition>

      <ToolCallFileListTransition
        v-else
        class="space-y-1"
        :is-running="isRunning"
        :animate="fileListAnimation.shouldAnimate.value"
        :appear="fileListAnimation.shouldAppear.value"
        @settled="fileListAnimation.settled"
      >
        <div
          v-for="file in shownRows(grep.filenames, restingFolded)"
          :key="file"
          class="-mx-1 flex min-w-0 items-center gap-1.5 rounded-sm px-1 py-0 font-mono text-xs leading-4 text-ink-soft transition-colors hover:bg-fill-1"
        >
          <FileText class="h-3 w-3 shrink-0 text-ink-3" />
          <span class="truncate">{{ file }}</span>
        </div>
      </ToolCallFileListTransition>
    </ToolInnerFold>
  </ToolCallPanel>
</template>
