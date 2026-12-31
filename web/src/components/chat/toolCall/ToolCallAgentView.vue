<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from 'vue'
import { t } from '@/shared/i18n'
import { markdownLanguage } from '@/shared/lib/markdownLanguage'
import { ChevronDown, ChevronRight, ChevronUp } from '@/shared/icons'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import 'md-editor-v3/lib/preview.css'
import { useTheme } from '@/shared/composables/useTheme'
import { sanitizeMarkdownHtml } from '@/shared/lib/markdownSanitizer'
import type { FriendlyAgentView } from './toolCallFriendly'
import ToolCallDetailsTransition from './ToolCallDetailsTransition.vue'
import ToolCallFailureBar from './toolFailure/ToolCallFailureBar.vue'
import ToolCallDivider from './toolShell/ToolCallDivider.vue'
import ToolCallPanel from './toolShell/ToolCallPanel.vue'
import { useHeightFold } from './useHeightFold'
import { useInnerFold } from './useToolAutoDisclosure'
import { foldMaskStyle, foldPocketStyle } from './toolFold/foldVisual'
import ToolStreamText from '../toolStream/ToolStreamText.vue'

const props = defineProps<{
  agent: FriendlyAgentView
  isRunning?: boolean
  argsStreaming?: boolean
}>()

const tags = computed(() =>
  [
    props.agent.agentName || props.agent.agentId,
    props.agent.fork ? t('tools.agent.inheritContext') : '',
  ].filter(Boolean)
)

// The final message reads as the sub-agent's reply; its status is in the bubble header.
const { isDark } = useTheme()
const markdownTheme = computed(() => (isDark.value ? 'dark' : 'light'))
const previewId = `agent-result-${useId()}`
// The task prompt opens under its note like the tool's own details.
const promptOpen = useInnerFold('agent:prompt', () => false)
const promptId = useId()
// Long results fold to a few lines; the full text is one tap away.
const resultBox = ref<HTMLElement>()
const resultOpen = useInnerFold('agent:result', () => false)
const resultOverflows = ref(false)
const resultFold = useHeightFold(resultBox)
const toggleResult = () => resultFold.toggle(() => (resultOpen.value = !resultOpen.value))
const resultEdge = computed(() => {
  if (!resultOverflows.value) return 1
  const openness = resultFold.openness.value
  return openness === undefined ? (resultOpen.value ? 1 : 0) : openness
})
const resultMask = computed(() =>
  resultOverflows.value ? foldMaskStyle(resultEdge.value, { depth: '3rem' }) : undefined
)
const resultPocketStyle = computed(() => foldPocketStyle(resultEdge.value))
// Markdown renders after mount, so measure whenever the content settles.
const measure = new ResizeObserver(() => {
  const box = resultBox.value
  if (box && !resultOpen.value) resultOverflows.value = box.scrollHeight > box.clientHeight + 1
})
watch(resultBox, (box, old) => {
  if (old) measure.unobserve(old)
  if (box) {
    measure.observe(box)
    if (box.firstElementChild) measure.observe(box.firstElementChild)
  }
})
onBeforeUnmount(() => measure.disconnect())
</script>

<template>
  <ToolCallPanel class="space-y-1.5">
    <div>
      <button
        type="button"
        class="flex cursor-pointer items-center gap-1.5 text-ink-3 hover:text-ink"
        :aria-expanded="promptOpen"
        :aria-controls="promptId"
        data-agent-prompt-toggle
        @click="promptOpen = !promptOpen"
      >
        <ChevronRight
          class="h-3 w-3 shrink-0 transition-transform duration-150"
          :class="promptOpen && 'rotate-90'"
          aria-hidden="true"
        />
        <span>{{
          agent.continuedSessionId ? t('tools.agent.messageContent') : t('tools.agent.taskPrompt')
        }}</span>
        <span
          v-for="tag in tags"
          :key="tag"
          class="shrink-0 rounded-sm bg-fill-1 px-1.5 py-0.5 text-meta leading-none"
        >
          {{ tag }}
        </span>
      </button>
      <ToolCallDetailsTransition flow>
        <div v-if="promptOpen" :id="promptId" class="flow-root">
          <p class="mt-1 whitespace-pre-wrap pl-4.5 leading-5 text-ink-2 [overflow-wrap:anywhere]">
            <ToolStreamText :text="agent.prompt" :streaming="argsStreaming" />
          </p>
        </div>
      </ToolCallDetailsTransition>
    </div>

    <ToolCallDivider v-if="(agent.error || agent.result) && !isRunning" />

    <ToolCallFailureBar v-if="agent.error && !isRunning" :text="agent.error" expanded />

    <div v-if="agent.result && !isRunning">
      <div
        ref="resultBox"
        class="agent-result text-sm"
        :class="{ 'agent-result--folded': !resultOpen }"
        :style="resultMask"
      >
        <MdPreview
          :editor-id="previewId"
          :model-value="agent.result"
          :sanitize="sanitizeMarkdownHtml"
          :theme="markdownTheme"
          :language="markdownLanguage"
          :show-code-row-number="false"
          code-theme="github"
          preview-theme="default"
          :custom-icon="markdownIcons"
          :code-foldable="false"
        />
      </div>
      <span
        v-if="resultOverflows && resultEdge < 1"
        aria-hidden="true"
        class="pointer-events-none relative z-10 block h-0"
      >
        <span class="tool-fold-pocket tool-fold-pocket--bottom" :style="resultPocketStyle" />
      </span>
      <button
        v-if="resultOverflows || resultOpen"
        type="button"
        class="mt-1 flex w-full cursor-pointer items-center gap-1 rounded-sm px-1.5 py-0.5 text-left text-xs transition-colors hover:bg-fill-1"
        :class="resultOpen ? 'text-ink-3 hover:text-ink-soft' : 'text-ink-2 hover:text-ink'"
        :aria-expanded="resultOpen"
        @click="toggleResult"
      >
        <ChevronDown v-if="!resultOpen" class="h-3.5 w-3.5" aria-hidden="true" />
        <ChevronUp v-else class="h-3.5 w-3.5" aria-hidden="true" />
        <span>{{ resultOpen ? t('tools.bubble.collapse') : t('tools.agent.expandFull') }}</span>
      </button>
    </div>
  </ToolCallPanel>
</template>

<style scoped>
.agent-result--folded {
  max-height: 12rem;
  overflow: hidden;
}
.agent-result :deep(.md-editor) {
  background: transparent;
}
.agent-result :deep(.md-editor-preview) {
  font-size: inherit;
  padding: 0;
}
</style>
