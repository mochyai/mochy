<script setup lang="ts">
import { computed } from 'vue'
import { FileText, Folder } from '@/shared/icons'
import { useInnerFold, useToolInnerFoldForceOpen } from './useToolAutoDisclosure'
import ToolInnerFold from './toolFold/ToolInnerFold.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import type { FriendlySkillView } from './toolCallFriendly'

const props = defineProps<{
  skill: FriendlySkillView
}>()

const FOLDED_ROWS = 4
const FOLDED_HEIGHT = 'calc(4 * 1.125rem + 0.5rem)'
const open = useInnerFold('skill')
const forceOpen = useToolInnerFoldForceOpen()
const foldable = computed(() => props.skill.resources.length > FOLDED_ROWS)
const shownFiles = (restingFolded: boolean) =>
  restingFolded ? props.skill.resources.slice(0, FOLDED_ROWS + 1) : props.skill.resources
const hiddenCount = computed(() =>
  Math.max(
    0,
    props.skill.resources.length -
      (foldable.value && !open.value && !forceOpen.value
        ? FOLDED_ROWS
        : props.skill.resources.length)
  )
)
</script>

<template>
  <ToolCallPanel class="space-y-1">
    <div v-if="skill.directory" class="flex min-w-0 items-center gap-1.5 font-mono text-ink-soft">
      <Folder class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
      <span class="min-w-0 truncate" :title="skill.directory">{{ skill.directory }}</span>
      <span v-if="hiddenCount" class="shrink-0 font-sans text-meta text-ink-3">
        · +{{ hiddenCount }}
      </span>
    </div>
    <ToolCallDivider v-if="skill.directory && skill.resources.length" tight />
    <ToolInnerFold
      v-if="skill.resources.length"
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
          class="flex min-w-0 items-center gap-1.5 pl-2.5 text-ink-soft"
        >
          <FileText class="h-3 w-3 shrink-0 text-ink-3" aria-hidden="true" />
          <span class="min-w-0 truncate font-mono leading-4" :title="file">{{ file }}</span>
        </li>
      </ul>
    </ToolInnerFold>
  </ToolCallPanel>
</template>
