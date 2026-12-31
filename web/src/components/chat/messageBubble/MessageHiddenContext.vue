<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { t } from '@/shared/i18n'
import { markdownLanguage } from '@/shared/lib/markdownLanguage'
import { ChevronDown, ChevronUp } from '@/shared/icons'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import { sanitizeMarkdownHtml } from '@/shared/lib/markdownSanitizer'
import { useHiddenContextFold } from './useHiddenContextFold'

const INTERACTIVE_DESCENDANT = 'a, button, input, summary, [role="button"]'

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
const bodyId = useId()
const hiddenContentRef = ref<HTMLElement>()
const toggleBtnRef = ref<HTMLButtonElement | null>(null)
const { isCollapsed, toggle } = useHiddenContextFold(hiddenContentRef, () => props.autoCollapse)
// Recognized notices render as a pill; this fold only sees what was not recognized.
const label = computed(() => (props.notice ? t('session.notice.bgTaskDefault') : 'system context'))

watch(
  isCollapsed,
  (collapsed) => {
    // Move focus out synchronously before `inert` hides the collapsed body.
    if (collapsed && hiddenContentRef.value?.contains(document.activeElement)) {
      toggleBtnRef.value?.focus({ preventScroll: true })
    }
  },
  { flush: 'pre' }
)

const handleContainerClick = (event: MouseEvent) => {
  const target = event.target instanceof Element ? event.target : null
  if (target?.closest(INTERACTIVE_DESCENDANT)) return
  toggle()
}

defineExpose({
  setCollapsed: (collapsed: boolean) => {
    isCollapsed.value = collapsed
  },
})
</script>

<template>
  <div
    class="max-w-[95%] md:max-w-[85%] text-ink-3 text-sm cursor-pointer select-none"
    @click="handleContainerClick"
  >
    <div
      :id="bodyId"
      ref="hiddenContentRef"
      class="hidden-context-fold markdown-content relative"
      :class="isCollapsed ? 'is-collapsed max-h-[3.5rem] overflow-hidden' : ''"
      :inert="isCollapsed || undefined"
    >
      <MdPreview
        :editor-id="editorId"
        :model-value="hiddenMarkdown"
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
    <button
      ref="toggleBtnRef"
      type="button"
      class="flex items-center gap-0.5 text-xs text-ink-3 mt-0.5 cursor-pointer select-none rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-mark"
      :aria-expanded="!isCollapsed"
      :aria-controls="bodyId"
      @click.stop="toggle"
    >
      <ChevronDown v-if="isCollapsed" class="w-3 h-3" aria-hidden="true" />
      <ChevronUp v-else class="w-3 h-3" aria-hidden="true" />
      <span>{{ isCollapsed ? label : t('tools.bubble.collapse') }}</span>
    </button>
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
