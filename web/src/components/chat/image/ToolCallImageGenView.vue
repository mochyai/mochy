<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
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
    <ToolCallKvRow v-if="view.prompt" :label="t('tools.imageGen.prompt')">
      <p class="whitespace-pre-wrap break-words text-ink">
        <ToolStreamText :text="view.prompt" :streaming="argsStreaming" />
      </p>
    </ToolCallKvRow>

    <ToolCallKvRow v-if="paramSummary" :label="t('tools.imageGen.params')">
      <p class="font-mono text-meta leading-5 text-ink-soft">{{ paramSummary }}</p>
    </ToolCallKvRow>

    <ToolCallKvRow v-if="view.referenceImages.length" :label="t('tools.imageGen.refImages')">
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

    <ToolCallKvRow v-if="view.revisedPrompt" :label="t('tools.imageGen.revisedPrompt')">
      <p class="whitespace-pre-wrap break-words text-ink-2">
        {{ view.revisedPrompt }}
      </p>
    </ToolCallKvRow>
  </ToolCallPanel>
</template>
