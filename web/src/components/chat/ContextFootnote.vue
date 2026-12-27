<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { formatPercent, formatTokens, type ConversationUsage } from '@/features/chat/usage'
import { Database } from '@/shared/icons'

const props = defineProps<{ usage?: ConversationUsage }>()

// Icons and numbers only on screen; the words go to assistive tech and the tooltip. The
// line is about the context: without a context figure it shows nothing.
const label = computed(() => {
  const u = props.usage
  if (!u || u.context === undefined) return ''
  const used = formatTokens(u.context)
  const parts = [
    u.share !== undefined && u.limit
      ? t('chatUi.context.usedWithLimit', {
          used,
          limit: formatTokens(u.limit),
          share: formatPercent(u.share),
        })
      : t('chatUi.context.used', { used }),
  ]
  if (u.threshold && u.window && u.threshold < u.window) {
    parts.push(t('chatUi.context.modelWindow', { window: formatTokens(u.window) }))
  }
  if (u.cacheRate !== undefined) {
    parts.push(t('chatUi.context.cacheRate', { rate: formatPercent(u.cacheRate) }))
  }
  return parts.join(t('chatUi.notice.srPrefix'))
})
const R = 4.75
const C = 2 * Math.PI * R
</script>

<template>
  <!-- Details live in the header's "more" panel. -->
  <div class="context-footnote" :class="{ 'is-warn': usage?.warn }">
    <p
      v-if="usage && label"
      class="footnote-line text-glass"
      data-testid="context-footnote"
      :title="label"
    >
      <span class="sr-only">{{ label }}</span>
      <span
        v-if="usage.context !== undefined"
        class="footnote-item footnote-context"
        aria-hidden="true"
      >
        <!-- No window: a dashed ring, since an empty one would read as 0%. -->
        <svg
          class="footnote-ring"
          :class="{ 'is-unknown': usage.share === undefined }"
          viewBox="0 0 12 12"
        >
          <circle class="ring-track" cx="6" cy="6" :r="R" />
          <circle
            v-if="usage.share !== undefined"
            class="ring-arc"
            cx="6"
            cy="6"
            :r="R"
            :stroke-dasharray="C"
            :stroke-dashoffset="C * (1 - usage.share)"
          />
        </svg>
        {{ formatTokens(usage.context) }}
      </span>
      <span v-if="usage.cacheRate !== undefined" class="footnote-item" aria-hidden="true">
        <Database :size="11" :stroke-width="1.5" />{{ formatPercent(usage.cacheRate) }}
      </span>
    </p>
  </div>
</template>

<style scoped>
.context-footnote {
  /* ChatCard places it in the timing row above the composer. */
  display: flex;
}
.footnote-line {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  padding: 0 6px;
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  font-variant-numeric: tabular-nums;
  color: var(--ink-3);
  pointer-events: auto;
}
.footnote-item {
  display: inline-flex;
  align-items: center;
  gap: 3.5px;
}
.is-warn .footnote-context {
  color: var(--warn-ink);
}
.footnote-ring {
  width: 11px;
  height: 11px;
  transform: rotate(-90deg);
}
.ring-track,
.ring-arc {
  fill: none;
  stroke-width: 1.5;
}
.ring-track {
  stroke: var(--line);
}
.footnote-ring.is-unknown .ring-track {
  stroke: currentColor;
  stroke-dasharray: 2 2;
}
.ring-arc {
  stroke: currentColor;
  stroke-linecap: round;
  transition: stroke-dashoffset var(--motion-layout-duration) var(--motion-layout);
}
.is-warn .ring-arc {
  stroke: var(--warn);
}
@media (prefers-reduced-motion: reduce) {
  .ring-arc {
    transition: none;
  }
}
</style>
