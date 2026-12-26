<script setup lang="ts">
import { computed, ref } from 'vue'
import { ChevronDown, ChevronUp } from '@/shared/icons'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import { sanitizeMarkdownHtml } from '@/shared/lib/markdownSanitizer'
import { useHiddenContextFold } from './useHiddenContextFold'

const props = defineProps<{
  editorId: string
  content: string
  notice?: boolean
  markdownTheme: 'light' | 'dark'
  autoCollapse: boolean
}>()

// Unrecognized injected text renders as markdown, with its tags shown literally.
const hiddenMarkdown = computed(() =>
  (props.content || '').replace(/</g, '&lt;').replace(/>/g, '&gt;')
)
const hiddenContentRef = ref<HTMLElement>()
const { isCollapsed, toggle } = useHiddenContextFold(hiddenContentRef, () => props.autoCollapse)
// Recognized notices render as a pill; this fold only sees what was not recognized.
const label = computed(() => (props.notice ? '后台任务通知' : 'system context'))

defineExpose({
  setCollapsed: (collapsed: boolean) => {
    isCollapsed.value = collapsed
  },
})
</script>

<template>
  <div
    class="max-w-[95%] md:max-w-[85%] text-ink-3 text-sm cursor-pointer select-none"
    @click="toggle"
  >
    <div
      ref="hiddenContentRef"
      class="hidden-context-fold markdown-content relative"
      :class="isCollapsed ? 'is-collapsed max-h-[3.5rem] overflow-hidden' : ''"
    >
      <MdPreview
        :editor-id="editorId"
        :model-value="hiddenMarkdown"
        :sanitize="sanitizeMarkdownHtml"
        :theme="markdownTheme"
        language="zh-CN"
        :show-code-row-number="false"
        code-theme="github"
        preview-theme="default"
        :custom-icon="markdownIcons"
        :code-foldable="false"
      />
    </div>
    <div v-if="isCollapsed" class="flex items-center gap-0.5 text-xs text-ink-3 mt-0.5">
      <ChevronDown class="w-3 h-3" />
      <span>{{ label }}</span>
    </div>
    <div v-else class="flex items-center gap-0.5 text-xs text-ink-3 mt-0.5">
      <ChevronUp class="w-3 h-3" />
      <span>收起</span>
    </div>
  </div>
</template>

<style scoped src="./styles/md-editor.css"></style>

<style scoped>
/* Hidden context fades out over the bottom 2.45rem of its 3.5rem fold (black 30% →
 * transparent). Opened, the fade is pushed below the box, so it slides out with the
 * fold instead of switching off in the first frame. */
.hidden-context-fold {
  --hidden-fade: 2.45rem;
  mask-image: linear-gradient(to bottom, black calc(100% - var(--hidden-fade)), transparent 100%);
  -webkit-mask-image: linear-gradient(
    to bottom,
    black calc(100% - var(--hidden-fade)),
    transparent 100%
  );
  mask-repeat: no-repeat;
  -webkit-mask-repeat: no-repeat;
  mask-size: 100% calc(100% + var(--hidden-fade));
  -webkit-mask-size: 100% calc(100% + var(--hidden-fade));
}
.hidden-context-fold.is-collapsed {
  mask-size: 100% 100%;
  -webkit-mask-size: 100% 100%;
}
</style>
