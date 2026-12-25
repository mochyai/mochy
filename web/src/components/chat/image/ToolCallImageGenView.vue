<script setup lang="ts">
import { computed } from 'vue'
import { formatImageParamsSummary } from '@/shared/models/imageCapabilities'
import ToolCallKvRow from '../toolCall/toolShell/ToolCallKvRow.vue'
import ToolCallPanel from '../toolCall/toolShell/ToolCallPanel.vue'
import type { FriendlyImageGenView } from './imageToolView'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  view: FriendlyImageGenView
  argsStreaming?: boolean
}>()

const paramSummary = computed(() => formatImageParamsSummary(props.view.params))
</script>

<template>
  <ToolCallPanel class="tool-image-gen-details space-y-1.5 text-ink-soft">
    <ToolCallKvRow v-if="view.prompt" label="提示词">
      <p class="whitespace-pre-wrap break-words text-ink">
        <ToolStreamText :text="view.prompt" :streaming="argsStreaming" />
      </p>
    </ToolCallKvRow>

    <ToolCallKvRow v-if="paramSummary" label="参数">
      <p class="font-mono text-meta leading-5 text-ink-soft">{{ paramSummary }}</p>
    </ToolCallKvRow>

    <ToolCallKvRow v-if="view.referenceImages.length" label="参考图">
      <ul class="space-y-0.5">
        <li
          v-for="(refItem, idx) in view.referenceImages"
          :key="idx"
          class="truncate font-mono text-meta leading-5 text-ink-2"
        >
          {{ refItem }}
        </li>
      </ul>
    </ToolCallKvRow>

    <ToolCallKvRow v-if="view.revisedPrompt" label="改写">
      <p class="whitespace-pre-wrap break-words text-ink-2">
        {{ view.revisedPrompt }}
      </p>
    </ToolCallKvRow>
  </ToolCallPanel>
</template>
