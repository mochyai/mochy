<script setup lang="ts">
import { Copy, Download, Loader2, Moon, Sun } from '@/shared/icons'
import type { ShareSaveState } from '@/features/chat/share/useShareImageExport'
import ShareCheckMark from '../ShareCheckMark.vue'

defineProps<{
  theme: 'light' | 'dark'
  themeClass: string
  hasMessages: boolean
  allSelected: boolean
  hasRetries: boolean
  showRetries: boolean
  statusText: string
  exportState: ShareSaveState
  canExport: boolean
}>()

const emit = defineEmits<{
  'toggle-all': []
  'toggle-retries': []
  'set-theme': [theme: 'light' | 'dark']
  copy: []
  download: []
}>()
</script>

<template>
  <footer
    class="chat-share-shellbar shrink-0 px-2 pb-1 md:px-3"
    :class="themeClass"
    data-share-ui="true"
  >
    <div class="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
      <div class="flex items-center gap-2">
        <button
          type="button"
          data-testid="share-toggle-all"
          class="chat-share-action-button chat-share-check-button flex h-9 items-center justify-center gap-2 rounded-lg border px-3 text-xs font-medium disabled:cursor-not-allowed disabled:opacity-50"
          :class="allSelected ? 'chat-share-check-button--selected' : ''"
          :disabled="!hasMessages"
          :aria-label="allSelected ? '取消全选消息' : '全选消息'"
          @click="emit('toggle-all')"
        >
          <ShareCheckMark :checked="allSelected" />
          {{ allSelected ? '取消全选' : '全选' }}
        </button>
        <button
          v-if="hasRetries"
          type="button"
          data-testid="share-toggle-retries"
          class="chat-share-action-button chat-share-check-button flex h-9 items-center justify-center gap-2 rounded-lg border px-3 text-xs font-medium"
          :class="showRetries ? 'chat-share-check-button--selected' : ''"
          :aria-pressed="showRetries"
          @click="emit('toggle-retries')"
        >
          <ShareCheckMark :checked="showRetries" />
          重试信息
        </button>
        <div
          class="chat-share-theme-segment flex h-9 items-center rounded-lg border p-0.5"
          aria-label="截图主题"
        >
          <button
            type="button"
            data-testid="share-theme-light"
            class="chat-share-theme-button flex h-8 items-center justify-center gap-1.5 rounded-md px-2.5 text-xs font-medium text-ink-2 transition-colors duration-150 hover:text-ink"
            :class="theme === 'light' ? 'chat-share-theme-button--active' : ''"
            :aria-pressed="theme === 'light'"
            aria-label="截图使用白天模式"
            @click="emit('set-theme', 'light')"
          >
            <Sun class="h-3.5 w-3.5" />
            白天
          </button>
          <button
            type="button"
            data-testid="share-theme-dark"
            class="chat-share-theme-button flex h-8 items-center justify-center gap-1.5 rounded-md px-2.5 text-xs font-medium text-ink-2 transition-colors duration-150 hover:text-ink"
            :class="theme === 'dark' ? 'chat-share-theme-button--active' : ''"
            :aria-pressed="theme === 'dark'"
            aria-label="截图使用夜间模式"
            @click="emit('set-theme', 'dark')"
          >
            <Moon class="h-3.5 w-3.5" />
            夜间
          </button>
        </div>
      </div>

      <p
        class="min-h-5 flex-1 text-xs"
        :class="exportState === 'error' ? 'text-destructive' : 'text-ink-2'"
        role="status"
      >
        {{ statusText }}
      </p>

      <div class="flex gap-2">
        <button
          type="button"
          data-testid="share-copy"
          class="chat-share-action-button flex h-9 items-center justify-center gap-2 rounded-lg border px-3 text-xs font-medium transition-colors duration-150 disabled:cursor-not-allowed disabled:opacity-50"
          :disabled="!canExport"
          @click="emit('copy')"
        >
          <Loader2 v-if="exportState === 'rendering'" class="h-4 w-4 animate-spin" />
          <Copy v-else class="h-4 w-4" />
          复制 JPG
        </button>
        <button
          type="button"
          data-testid="share-download"
          class="chat-share-primary-button flex h-9 items-center justify-center gap-2 rounded-lg px-3 text-xs font-medium transition-colors duration-150 disabled:cursor-not-allowed disabled:opacity-50"
          :disabled="!canExport"
          @click="emit('download')"
        >
          <Loader2 v-if="exportState === 'rendering'" class="h-4 w-4 animate-spin" />
          <Download v-else class="h-4 w-4" />
          下载 JPG
        </button>
      </div>
    </div>
  </footer>
</template>

<style scoped>
.chat-share-shellbar {
  animation: share-shellbar-enter 180ms ease-out both;
  color: var(--ink);
}

.chat-share-action-button,
.chat-share-theme-segment {
  border-color: var(--edge);
  background: hsl(var(--background));
  color: var(--ink);
}

.chat-share-action-button {
  transition:
    background-color 150ms ease,
    border-color 150ms ease,
    color 150ms ease;
}

.chat-share-action-button:hover:not(:disabled) {
  background: var(--fill-1);
}

.chat-share-primary-button {
  background: hsl(var(--primary));
  color: hsl(var(--primary-foreground));
}

.chat-share-primary-button:hover:not(:disabled) {
  background: hsl(var(--primary) / 0.9);
}

.chat-share-check-button {
  transition:
    background-color 150ms ease,
    border-color 150ms ease,
    color 150ms ease;
}

.chat-share-theme-button--active {
  background: var(--accent-fill-1);
  color: hsl(var(--primary));
}

.chat-share-theme-light {
  color-scheme: light;
}

.chat-share-theme-dark {
  color-scheme: dark;
}

@keyframes share-shellbar-enter {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}

@media (prefers-reduced-motion: reduce) {
  .chat-share-check-button,
  .chat-share-shellbar {
    animation: none;
    transition: none;
  }
}
</style>
