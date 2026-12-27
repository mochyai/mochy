<script setup lang="ts">
import { t } from '@/shared/i18n'
import { WAITING_INDICATOR_ATTR } from './streamWaitingIndicator'
</script>

<template>
  <div
    class="typing-dots"
    :[WAITING_INDICATOR_ATTR]="true"
    :aria-label="t('chatUi.activity.waitingDotsAria')"
    role="status"
  >
    <span></span>
    <span></span>
    <span></span>
  </div>
</template>

<!-- The first-token placeholder and the later stall indicator are one waiting
     state from the reader's point of view. Both use this entity and marker. -->

<!-- The dots style themselves: a parent's scoped styles never reach these spans. -->
<style scoped>
/* 三点明灭：三颗品牌色圆点依次渐隐渐显（不跳动），克制安静的"输入中"信号 */
.typing-dots {
  display: flex;
  align-items: center;
  gap: 5px;
  height: 6px;
}

.typing-dots span {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background-color: hsl(var(--primary));
  animation: typing-dot-fade 1.4s ease-in-out infinite;
}

.typing-dots span:nth-child(2) {
  animation-delay: 0.2s;
}

.typing-dots span:nth-child(3) {
  animation-delay: 0.4s;
}

/* Reduced motion: three steady dots, the middle one brightest. */
@media (prefers-reduced-motion: reduce) {
  .typing-dots span {
    animation: none;
    opacity: 0.45;
  }
  .typing-dots span:nth-child(2) {
    opacity: 0.85;
  }
}

@keyframes typing-dot-fade {
  0%,
  100% {
    opacity: 0.25;
  }
  50% {
    opacity: 1;
  }
}
</style>
