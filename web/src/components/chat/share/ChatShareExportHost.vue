<script setup lang="ts">
import { ref } from 'vue'
import type { Message } from '@/features/chat'
import type { AvatarItem } from '@/features/chat/types'
import type { ChatVirtualRow } from '@/features/chat/utils/todoChapters'
import MessageBubble from '../MessageBubble.vue'
import MessageTimeSeparator from '../MessageTimeSeparator.vue'
import ModelAvatar from '../ModelAvatar.vue'
import TodoChapterRow from '../todoChapter/TodoChapterRow.vue'

interface ShareRowLabel {
  showTime: boolean
  hideLabel: boolean
}

defineProps<{
  theme: 'light' | 'dark'
  themeClass: string
  conversationTitle?: string
  conversationModels: AvatarItem[]
  cropDummyMessage: Message
  rows: readonly ChatVirtualRow[]
  labels: readonly (ShareRowLabel | undefined)[]
  rowKey: (row: ChatVirtualRow) => string | number | undefined
  rowTimestamp: (row: ChatVirtualRow) => number
  followedByTool: (index: number) => boolean
  hideTimestamp: boolean
  showRetries: boolean
  loading?: boolean
}>()

const areaRef = ref<HTMLElement | null>(null)
defineExpose({ areaRef })
</script>

<template>
  <div class="chat-share-export-host" :class="themeClass" aria-hidden="true">
    <div
      ref="areaRef"
      class="chat-share-export-root is-share-exporting chat-share-export-root--shadow-safe"
      :class="themeClass"
      aria-hidden="true"
    >
      <!-- Rendered into the screenshot first, then cropped out. Kept for older Safari
         builds, which can over-darken the box shadows they capture; exported bubbles
         drop their shadow (a drop-shadow on their translucent fill shadowed the text). -->
      <div class="chat-share-crop-dummies" data-share-crop-before="true" data-share-crop-bleed="16">
        <div class="chat-share-crop-dummy chat-share-message-row" data-role="user">
          <MessageBubble :message="cropDummyMessage" :hide-actions="true" :theme-override="theme" />
        </div>
        <div class="chat-share-card chat-share-card--dummy space-y-6"></div>
      </div>

      <div class="chat-share-card space-y-6">
        <div class="chat-share-export-header">
          <div
            class="chat-share-export-title-chip flex h-9 min-w-0 items-center gap-1.5 rounded-full pl-1 pr-3"
          >
            <ModelAvatar :avatars="conversationModels" size="title" class="shrink-0" />
            <h3 class="chat-title-text truncate text-sm font-medium text-ink">
              {{ conversationTitle || 'Chat' }}
            </h3>
          </div>
        </div>

        <div v-for="(shareRow, idx) in rows" :key="rowKey(shareRow)" class="chat-share-message-row">
          <MessageTimeSeparator
            v-if="!hideTimestamp && labels[idx]?.showTime"
            :timestamp="rowTimestamp(shareRow)"
          />
          <TodoChapterRow
            v-if="shareRow.kind === 'chapter'"
            :chapter="shareRow.chapter"
            :label-source="shareRow.labelSource"
            :row-key="shareRow.id"
            :hide-label="labels[idx]?.hideLabel"
            :sharing="true"
            :exporting="true"
            :chosen="true"
          />
          <MessageBubble
            v-else
            :message="shareRow.msg"
            :is-new="false"
            :hide-label="labels[idx]?.hideLabel"
            :followed-by-tool="followedByTool(idx)"
            :hide-actions="true"
            :hide-retries="!showRetries"
            :theme-override="theme"
          />
        </div>

        <div
          v-if="loading"
          class="flex justify-start animate-in fade-in slide-in-from-bottom-2 duration-300"
        >
          <div
            class="message-bubble-surface message-bubble-surface--assistant shadow-bubble border rounded-lg rounded-tl-sm px-4 py-3 flex items-center gap-1"
          >
            <span
              class="w-1.5 h-1.5 bg-foreground/40 rounded-full animate-bounce [animation-delay:-0.3s]"
            ></span>
            <span
              class="w-1.5 h-1.5 bg-foreground/40 rounded-full animate-bounce [animation-delay:-0.15s]"
            ></span>
            <span class="w-1.5 h-1.5 bg-foreground/40 rounded-full animate-bounce"></span>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.chat-title-text {
  position: relative;
  top: -1px;
}

.chat-share-theme-light {
  color-scheme: light;
}

.chat-share-theme-dark {
  color-scheme: dark;
}

/* Export root = the gutter around the card. It stays transparent so the single
   backgroundColor passed to the renderer paints the faint-grey backdrop on every
   side (and the crop's top filler strip), keeping one source of truth for the mat. */
.chat-share-export-host {
  position: fixed;
  left: -10000px;
  top: 0;
  z-index: -1;
  width: min(100vw, 48rem);
  pointer-events: none;
}

.chat-share-export-root.is-share-exporting {
  box-sizing: border-box;
  overflow: visible;
  padding: 1.5rem;
}

.chat-share-card {
  box-sizing: border-box;
  position: relative;
  isolation: isolate;
}

.chat-share-export-root.is-share-exporting .chat-share-card {
  overflow: visible;
  padding: 1.25rem 1.5rem 1.5rem;
  border: 1px solid var(--edge);
  border-radius: 0.75rem;
  background: hsl(var(--background));
  box-shadow: none;
}

.chat-share-export-root--shadow-safe .chat-share-card {
  filter: drop-shadow(0 4px 6px rgb(0 0 0 / 0.1)) drop-shadow(0 2px 4px rgb(0 0 0 / 0.08));
}

.chat-share-export-root.is-share-exporting .chat-share-card::before {
  display: none;
}

.chat-share-card--dummy {
  min-height: 4rem;
}

.chat-share-export-root--shadow-safe .chat-share-card--dummy {
  filter: none;
}

.chat-share-export-header {
  display: flex;
}

.chat-share-export-root.is-share-exporting .chat-share-export-header {
  min-height: 3rem;
  align-items: center;
  justify-content: flex-start;
  margin: -0.25rem 0 -0.125rem;
}

.chat-share-export-title-chip {
  max-width: min(100%, 28rem);
  border: 1px solid var(--edge);
  background: hsl(var(--background));
  color: var(--ink);
  box-shadow: none;
  filter: drop-shadow(0 1px 2px hsl(var(--foreground) / 0.08));
}

.chat-share-export-title-chip::before {
  display: none;
}

.chat-share-export-root.is-share-exporting :deep([data-share-ui='true']) {
  display: none;
}

/* The offscreen copy is photographed once. Never freeze a picture mid-fade
   or at the inline height held by its arrival spring. */
.chat-share-export-root :deep(.chat-image-img) {
  transition: none;
}

.chat-share-export-root :deep(.chat-image-shell) {
  height: auto !important;
}

.chat-share-export-root.is-share-exporting .chat-share-message-row {
  display: block;
  margin: -0.375rem -0.75rem;
  overflow: visible;
  padding: 0.375rem 0.75rem;
}

.chat-share-export-root--shadow-safe .chat-share-message-row :deep(.shadow-bubble) {
  box-shadow: none !important;
}

.chat-share-crop-dummies {
  margin-bottom: 1.5rem;
  pointer-events: none;
}

.chat-share-crop-dummy {
  margin-bottom: 1.5rem;
}
</style>
