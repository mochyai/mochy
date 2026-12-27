<script setup lang="ts">
import { t } from '@/shared/i18n'
import { keyboardInsetStyle } from '@/shared/composables/useVisualViewport'
</script>

<template>
  <div class="empty-greeting text-ink-2" :style="keyboardInsetStyle">
    <div class="my-auto">
      <slot>
        <p>{{ t('chatUi.empty.title') }}</p>
        <p class="text-sm">{{ t('chatUi.empty.subtitle') }}</p>
      </slot>
    </div>
  </div>
</template>

<style scoped>
/* An empty conversation's greeting, over the scroll area. The box runs from just below the
   title bar to a third of the pane's height above the same margin, so its middle is at a third
   of the pane's height; a pane too short for that leaves the block at the box's top. The height
   is the pane's without the keyboard (--keyboard-inset, from useVisualViewport): the keyboard
   slides the composer up to the greeting, and the greeting holds still. The text starts where
   the composer's does: .chat-dock's inset, plus ChatInput's margin and padding. */
.empty-greeting {
  /* A third of the pane's height without the keyboard, measured up from its bottom now. */
  --third: calc((100% + var(--keyboard-inset, 0px)) / 3 - var(--keyboard-inset, 0px));
  position: absolute;
  inset: calc(var(--header-clear) + 24px) 0 calc(var(--third) + var(--header-clear) + 24px);
  display: flex;
  flex-direction: column;
  padding-inline: 32px;
  pointer-events: none;
}
@media (max-width: 480px) {
  .empty-greeting {
    padding-inline: 24px;
  }
}
@media (min-width: 768px) {
  .empty-greeting {
    padding-inline: calc(max(0px, (100% - 1488px) / 2) + 40px);
  }
}
</style>
