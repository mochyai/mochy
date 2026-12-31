<script setup lang="ts">
import { useId } from 'vue'
import { t } from '@/shared/i18n'
import { Code2 } from '@/shared/icons'
import { useRetainedRef } from './retainedState'

defineProps<{
  label: string
  // The message exactly as the model received it.
  raw: string
}>()

const open = useRetainedRef('notice:raw', () => false)
const rawId = useId()
</script>

<template>
  <div class="system-notice" data-testid="system-notice">
    <button
      type="button"
      class="system-notice-pill"
      :aria-expanded="open"
      :aria-controls="rawId"
      :title="open ? t('chatUi.notice.collapseRaw') : t('chatUi.notice.viewRaw')"
      @click="open = !open"
    >
      <span class="system-notice-label">{{ label }}</span>
      <span class="sr-only"
        >{{ t('chatUi.notice.srPrefix')
        }}{{ open ? t('chatUi.notice.collapseRaw') : t('chatUi.notice.viewRaw') }}</span
      >
      <Code2 class="system-notice-icon" aria-hidden="true" />
    </button>
    <div class="system-notice-fold" :class="{ open }">
      <div class="min-h-0 overflow-hidden">
        <!-- Stays rendered so closing can animate; inert keeps it out of reach while folded. -->
        <pre :id="rawId" class="system-notice-raw" :inert="!open || undefined" tabindex="0">{{
          raw
        }}</pre>
      </div>
    </div>
  </div>
</template>

<style scoped>
.system-notice {
  display: flex;
  flex-direction: column;
  align-items: center;
  width: 100%;
}
.system-notice-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  padding: 2px 8px 2px 10px;
  border-radius: 9999px;
  background: var(--fill-1);
  color: var(--ink-3);
  font-size: 12px;
  line-height: 16px;
  transition: background-color 150ms ease-out;
}
.system-notice-pill:hover,
.system-notice-pill[aria-expanded='true'] {
  background: var(--fill-2);
}
.system-notice-pill:focus-visible {
  outline: 2px solid hsl(var(--primary));
  outline-offset: 2px;
}
.system-notice-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* Same code glyph as the tool source menu item; one ink up when hovered or open. */
.system-notice-icon {
  flex-shrink: 0;
  width: 11px;
  height: 11px;
  color: var(--ink-3);
  transition: color 150ms ease-out;
}
.system-notice-pill:hover .system-notice-icon,
.system-notice-pill[aria-expanded='true'] .system-notice-icon {
  color: var(--ink-2);
}
.system-notice-fold {
  display: grid;
  grid-template-rows: 0fr;
  width: 100%;
  transition: grid-template-rows var(--motion-layout-duration) var(--motion-layout);
}
.system-notice-fold.open {
  grid-template-rows: 1fr;
}
.system-notice-raw {
  max-height: 320px;
  margin: 8px auto 0;
  max-width: min(100%, 640px);
  overflow: auto;
  padding: 12px;
  border-radius: 12px;
  background: var(--fill-1);
  color: var(--ink-2);
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
  line-height: 20px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
@media (prefers-reduced-motion: reduce) {
  .system-notice-fold {
    transition: none;
  }
}
</style>
