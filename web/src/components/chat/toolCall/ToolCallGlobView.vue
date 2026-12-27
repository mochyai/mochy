<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { FileText } from '@/shared/icons'
import { useInnerFold, useToolInnerFoldForceOpen } from './useToolAutoDisclosure'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type { FriendlyGlobView } from './toolCallFriendly'
import ToolCallFileListTransition from './ToolCallFileListTransition.vue'
import { useToolCallFileListAnimation } from './useToolCallFileListAnimation'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  glob: FriendlyGlobView
  isRunning?: boolean
  argsStreaming?: boolean
  animateInitialFileList?: boolean
}>()

// Fold past four rows with an optical half-line peek on the fifth, matching Grep & WebSearch.
const FOLDED_ROWS = 4
const FOLDED_HEIGHT = 'calc(4 * 1.25rem + 0.25rem + 0.75rem)'
const open = useInnerFold('glob')
const forceOpen = useToolInnerFoldForceOpen()
const foldable = computed(() => props.glob.files.length > FOLDED_ROWS)
const shownFiles = (restingFolded: boolean) =>
  restingFolded ? props.glob.files.slice(0, FOLDED_ROWS + 1) : props.glob.files

const hiddenFileCount = computed(() =>
  Math.max(
    0,
    props.glob.fileCount -
      (foldable.value && !open.value && !forceOpen.value ? FOLDED_ROWS : props.glob.files.length)
  )
)

const fileListAnimation = useToolCallFileListAnimation({
  itemCount: computed(() => props.glob.files.length),
  isRunning: computed(() => props.isRunning),
  appear: computed(() => props.animateInitialFileList),
})

const resultSummary = computed(() => {
  if (props.isRunning && !props.glob.pattern) return t('tools.glob.readingPattern')
  if (props.isRunning && props.glob.files.length === 0) return t('tools.glob.searching')
  if (props.glob.noMatches) return t('tools.glob.noMatches')
  if (props.glob.files.length === 0 && props.glob.truncated) return t('tools.glob.truncatedEmpty')
  return t('tools.glob.foundFiles', { count: props.glob.fileCount })
})
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-ink-2">
      <span class="font-mono text-ink-soft [overflow-wrap:anywhere]">
        <ToolStreamText v-if="glob.pattern" :text="glob.pattern" :streaming="argsStreaming" />
        <template v-else>{{ t('tools.glob.readingPatternRaw') }}</template>
      </span>
      <span class="text-ink-3">in</span>
      <span class="font-mono text-ink-2 [overflow-wrap:anywhere]">
        <ToolStreamText v-if="glob.path" :text="glob.path" :streaming="argsStreaming" />
        <template v-else>{{ t('tools.glob.cwd') }}</template>
      </span>
    </div>

    <div class="flex min-w-0 items-center gap-1 text-meta text-ink-3">
      <span>{{ resultSummary }}</span>
      <span v-if="hiddenFileCount > 0" class="text-ink-3"> · +{{ hiddenFileCount }} </span>
      <span v-if="glob.truncated && glob.files.length > 0" class="text-ink-3">
        · {{ t('tools.glob.truncated') }}
      </span>
      <span v-else-if="glob.displayLimited" class="text-ink-3">
        · {{ t('tools.glob.displayLimited') }}
      </span>
    </div>

    <ToolCallDivider v-if="glob.noMatches || glob.files.length > 0" tight />

    <div v-if="glob.noMatches" class="text-meta text-ink-3">
      {{ t('tools.glob.noMatchingFiles') }}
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
          v-for="file in shownFiles(restingFolded)"
          :key="file.id"
          class="-mx-1 flex min-w-0 items-center gap-1.5 rounded-sm px-1 py-0 font-mono text-xs leading-4 text-ink-soft transition-colors hover:bg-fill-1"
        >
          <FileText class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
          <span class="truncate">{{ file.path }}</span>
        </div>
      </ToolCallFileListTransition>
    </ToolInnerFold>
  </ToolCallPanel>
</template>
