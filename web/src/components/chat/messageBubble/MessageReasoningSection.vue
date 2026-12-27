<script setup lang="ts">
import { computed, nextTick, ref, toRef, useId, watch } from 'vue'
import { t } from '@/shared/i18n'
import { ChevronDown, ChevronRight, ChevronUp, Lightbulb } from '@/shared/icons'
import { sanitizeMarkdownHtml } from '@/shared/lib/markdownSanitizer'
import { MOTION, layoutDuration } from '@/shared/motion/tokens'
import { useFoldHeight, useReasoningHeightMotion } from '../useFlowEnterMotion'
import StreamingMarkdown from './StreamingMarkdown.vue'

const props = withDefaults(
  defineProps<{
    visible: boolean
    previewId: string
    displayReasoning: string
    sanitize: (html: string) => string
    restingSanitize?: (html: string) => string
    freeze?: boolean
    holdFreeze?: boolean
    onTailBoundary?: (boundary: {
      segmentKey: string
      settledLength: number
      settledBlockCount: number
    }) => void
    onUnchangedTail?: () => void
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
  }>(),
  {
    restingSanitize: sanitizeMarkdownHtml,
    freeze: false,
    holdFreeze: false,
    onTailBoundary: undefined,
    onUnchangedTail: undefined,
  }
)

const emit = defineEmits<{
  'update:collapsed': [collapsed: boolean]
}>()

const bodyId = useId()
const streamRef = ref<HTMLElement>()
const caretEl = ref<HTMLElement>()
const fullHeaderBtn = ref<HTMLButtonElement | null>(null)
const compactHeaderBtn = ref<HTMLButtonElement | null>(null)
const collapseBtn = ref<HTMLButtonElement | null>(null)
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
  (collapsed) => {
    reasoningFoldDuration.value = layoutDuration(reasoningShell.value?.offsetHeight ?? 0)
    const active = document.activeElement
    if (collapsed) {
      // Transfer focus BEFORE `inert` hides reasoningFoldBody (or unmounts collapseBtn).
      if (reasoningFoldBody.value?.contains(active) || active === collapseBtn.value) {
        if (props.showHeader) {
          fullHeaderBtn.value?.focus({ preventScroll: true })
        } else {
          ;(active as HTMLElement).blur?.()
          void nextTick(() => compactHeaderBtn.value?.focus({ preventScroll: true }))
        }
      }
    } else if (!props.showHeader && active === compactHeaderBtn.value) {
      // Compact header is about to become `inert`: hand focus into the expanded body or collapse control.
      compactHeaderBtn.value?.blur()
      void nextTick(() => {
        const target = collapseBtn.value ?? reasoningFoldBody.value
        target?.focus({ preventScroll: true })
      })
    }
  },
  { flush: 'pre' }
)
const reasoningFoldStyle = computed(() => ({
  transitionDuration: `${reasoningFoldDuration.value}ms`,
  transitionTimingFunction: 'var(--motion-layout)',
}))

const collapseFromBody = () => {
  collapseBtn.value?.blur()
  emit('update:collapsed', true)
  void nextTick(() => compactHeaderBtn.value?.focus({ preventScroll: true }))
}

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
        <button
          v-if="showHeader"
          ref="fullHeaderBtn"
          type="button"
          class="flex w-full items-center gap-1.5 mb-1 text-left cursor-pointer select-none rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-mark"
          :aria-expanded="!collapsed"
          :aria-controls="bodyId"
          @click="emit('update:collapsed', !collapsed)"
        >
          <Lightbulb
            class="w-4 h-4 -translate-y-px text-ink-3"
            :class="{ 'animate-pulse motion-reduce:animate-none': isThinking }"
            aria-hidden="true"
          />
          <span class="text-xs text-ink-3">
            {{ isThinking ? t('tools.bubble.thinking') : reasoningTitle }}
          </span>
          <component
            :is="collapsed ? ChevronRight : ChevronDown"
            class="w-3 h-3 text-ink-3"
            aria-hidden="true"
          />
        </button>

        <!-- Compact header grows in while the body folds away, without a header-height jump. -->
        <div
          v-else
          class="grid transition-[grid-template-rows,opacity] motion-reduce:transition-none"
          :style="reasoningFoldStyle"
          :class="collapsed ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0'"
          :inert="!collapsed || undefined"
          :aria-hidden="!collapsed || undefined"
        >
          <div class="min-h-0 overflow-hidden">
            <button
              ref="compactHeaderBtn"
              type="button"
              class="flex w-full items-center gap-1.5 mb-1 text-left cursor-pointer select-none rounded-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-mark"
              :aria-expanded="!collapsed"
              :aria-controls="bodyId"
              @click="emit('update:collapsed', false)"
            >
              <Lightbulb class="w-4 h-4 -translate-y-px text-ink-3" aria-hidden="true" />
              <span class="text-xs text-ink-3">{{ reasoningTitle }}</span>
              <ChevronRight class="w-3 h-3 text-ink-3" aria-hidden="true" />
            </button>
          </div>
        </div>

        <!-- 内容区：grid 高度动画 -->
        <div
          :id="bodyId"
          ref="reasoningFoldBody"
          tabindex="-1"
          class="reasoning-collapse-wrapper grid outline-none"
          :class="collapsed ? 'grid-rows-[0fr]' : 'grid-rows-[1fr]'"
          :inert="collapsed || undefined"
          :aria-hidden="collapsed || undefined"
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
                  <StreamingMarkdown
                    :editor-id="previewId"
                    :markdown="displayReasoning"
                    :freeze="freeze"
                    :hold-freeze="holdFreeze"
                    :active="true"
                    segment-key="reasoning"
                    :live-sanitize="sanitize"
                    :resting-sanitize="restingSanitize"
                    :theme="markdownTheme"
                    :show-code-row-number="false"
                    :on-tail-boundary="onTailBoundary"
                    :on-unchanged-tail="onUnchangedTail"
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

        <!-- 简洁模式展开态：悬浮或聚焦显示的收起按钮 -->
        <button
          v-if="!showHeader && !collapsed && !isThinking"
          ref="collapseBtn"
          type="button"
          class="reasoning-collapse-btn focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-mark"
          :aria-label="t('tools.bubble.collapseReasoning')"
          @click.stop="collapseFromBody"
        >
          <ChevronUp class="w-3.5 h-3.5" aria-hidden="true" />
        </button>
      </div>
    </div>
  </Transition>
</template>

<style scoped src="./styles/index.css"></style>
