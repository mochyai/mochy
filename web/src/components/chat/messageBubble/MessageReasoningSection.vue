<script setup lang="ts">
import { computed, ref, toRef, watch } from 'vue'
import { ChevronDown, ChevronRight, ChevronUp, Lightbulb } from '@/shared/icons'
import { MdPreview } from 'md-editor-v3'
import { markdownIcons } from '@/shared/icons/markdownIcons'
import { MOTION, layoutDuration } from '@/shared/motion/tokens'
import { useFoldHeight, useReasoningHeightMotion } from '../useFlowEnterMotion'

const props = defineProps<{
  visible: boolean
  previewId: string
  displayReasoning: string
  sanitize: (html: string) => string
  markdownTheme: 'light' | 'dark'
  isThinking: boolean
  reasoningTitle: string
  showHeader: boolean
  collapsed: boolean
  cursorVisible: boolean
  cursorTyping: boolean
  cursorStalled: boolean
  cursorExiting: boolean
  cursorExitStyle: Record<string, string>
  caretHanded: boolean
  onBeforeEnter: (el: Element) => void
  onEnter: (el: Element, done: () => void) => void
  onEnterCancelled: (el: Element) => void
}>()

const emit = defineEmits<{
  'update:collapsed': [collapsed: boolean]
}>()

const streamRef = ref<HTMLElement>()
const caretEl = ref<HTMLElement>()
const reasoningShell = ref<HTMLElement | null>(null)
const reasoningInner = ref<HTMLElement | null>(null)
const reasoningFoldBody = ref<HTMLElement | null>(null)

const caretMoved = useReasoningHeightMotion(reasoningShell, reasoningInner)
// The body folds on the layout spring over its height (useFoldHeight); the display
// sequencer plays on at REASONING_COLLAPSE_MS, when it reads as done, under its tail.
useFoldHeight(reasoningFoldBody, toRef(props, 'collapsed'), reasoningShell)

// The compact header growing in over it runs the same curve for the same distance,
// taken before the patch that flips it (pre flush).
const reasoningFoldDuration = ref(MOTION.layout.duration)
watch(
  () => props.collapsed,
  () => (reasoningFoldDuration.value = layoutDuration(reasoningShell.value?.offsetHeight ?? 0)),
  { flush: 'pre' }
)
const reasoningFoldStyle = computed(() => ({
  transitionDuration: `${reasoningFoldDuration.value}ms`,
  transitionTimingFunction: 'var(--motion-layout)',
}))

defineExpose({
  streamRef,
  caretEl,
  onCaretMove: () => caretMoved(),
})
</script>

<template>
  <Transition
    :css="false"
    @before-enter="onBeforeEnter"
    @enter="onEnter"
    @enter-cancelled="onEnterCancelled"
  >
    <div v-if="visible" data-message-chrome class="reasoning-section mb-1 ml-1">
      <div class="flow-root">
        <!-- 带标题模式：header 始终可见 -->
        <div
          v-if="showHeader"
          class="flex items-center gap-1.5 mb-1 cursor-pointer select-none"
          @click="emit('update:collapsed', !collapsed)"
        >
          <Lightbulb
            class="w-4 h-4 -translate-y-px text-ink-3"
            :class="{ 'animate-pulse motion-reduce:animate-none': isThinking }"
          />
          <span class="text-xs text-ink-3">
            {{ isThinking ? '思考中' : reasoningTitle }}
          </span>
          <component :is="collapsed ? ChevronRight : ChevronDown" class="w-3 h-3 text-ink-3" />
        </div>

        <!-- Compact header grows in while the body folds away, without a header-height jump. -->
        <div
          v-else
          class="grid transition-[grid-template-rows,opacity] motion-reduce:transition-none"
          :style="reasoningFoldStyle"
          :class="collapsed ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0'"
          :inert="!collapsed"
          :aria-hidden="!collapsed"
        >
          <div class="min-h-0 overflow-hidden">
            <div
              class="flex items-center gap-1.5 mb-1 cursor-pointer select-none"
              @click="emit('update:collapsed', false)"
            >
              <Lightbulb class="w-4 h-4 -translate-y-px text-ink-3" />
              <span class="text-xs text-ink-3">{{ reasoningTitle }}</span>
              <ChevronRight class="w-3 h-3 text-ink-3" />
            </div>
          </div>
        </div>

        <!-- 内容区：grid 高度动画 -->
        <div
          ref="reasoningFoldBody"
          class="reasoning-collapse-wrapper grid"
          :class="collapsed ? 'grid-rows-[0fr]' : 'grid-rows-[1fr]'"
        >
          <div class="overflow-hidden">
            <div
              ref="reasoningShell"
              class="reasoning-content overflow-hidden border-l-2 border-muted-foreground/30 pl-3 ml-0.5"
            >
              <div
                ref="reasoningInner"
                class="reasoning-markdown-content flow-root text-xs text-ink-3"
              >
                <div ref="streamRef" class="smooth-stream-text">
                  <MdPreview
                    :editor-id="previewId"
                    :model-value="displayReasoning"
                    :sanitize="sanitize"
                    :theme="markdownTheme"
                    language="zh-CN"
                    :show-code-row-number="false"
                    code-theme="github"
                    preview-theme="default"
                    :custom-icon="markdownIcons"
                    :code-foldable="false"
                  />
                  <span
                    v-show="cursorVisible && !caretHanded"
                    ref="caretEl"
                    class="stream-cursor stream-cursor-muted"
                    :class="{
                      'is-typing': cursorTyping,
                      'is-stalled': cursorStalled,
                      'is-exiting': cursorExiting,
                    }"
                    :style="cursorExitStyle"
                    aria-hidden="true"
                    ><span class="stream-cursor-ink"
                  /></span>
                </div>
              </div>
            </div>
          </div>
        </div>

        <!-- 简洁模式展开态：悬浮显示的收起按钮 -->
        <button
          v-if="!showHeader && !collapsed && !isThinking"
          class="reasoning-collapse-btn"
          aria-label="收起思考过程"
          @click.stop="emit('update:collapsed', true)"
        >
          <ChevronUp class="w-3.5 h-3.5" />
        </button>
      </div>
    </div>
  </Transition>
</template>

<style scoped src="./styles/index.css"></style>
