<script setup lang="ts">
// Structured visual reference for ToolSourcePane: explains how every formatted cue maps
// back to exact raw characters, using styled specimens that match ToolSourceText.
import { t } from '@/shared/i18n'
</script>

<template>
  <div class="border-b border-line bg-fill-1 px-4 py-3 text-meta">
    <dl class="grid grid-cols-1 gap-y-2 text-ink-2">
      <div class="grid grid-cols-[6.25rem_minmax(0,1fr)] items-baseline gap-x-3">
        <dt class="legend-sample justify-self-start font-mono text-ink-3" aria-hidden="true">
          {{ t('tools.source.legendLineNumSample') }}
        </dt>
        <dd class="min-w-0">{{ t('tools.source.legendLineNumDesc') }}</dd>
      </div>
      <div class="grid grid-cols-[6.25rem_minmax(0,1fr)] items-baseline gap-x-3">
        <dt class="legend-sample justify-self-start font-mono text-ink-3" aria-hidden="true">
          Read / –
        </dt>
        <dd class="min-w-0">{{ t('tools.source.legendReadDesc') }}</dd>
      </div>
      <div class="grid grid-cols-[6.25rem_minmax(0,1fr)] items-baseline gap-x-3">
        <dt
          class="legend-sample legend-rail justify-self-start font-mono text-ink-2"
          aria-hidden="true"
        >
          {{ t('tools.source.text') }}
        </dt>
        <dd class="min-w-0">{{ t('tools.source.legendTextDesc') }}</dd>
      </div>
      <div class="grid grid-cols-[6.25rem_minmax(0,1fr)] items-baseline gap-x-3">
        <dt class="legend-sample justify-self-start font-mono text-ink-2" aria-hidden="true">
          {{ t('tools.source.legendJsonSample') }}
        </dt>
        <dd class="min-w-0">{{ t('tools.source.legendJsonDesc') }}</dd>
      </div>
      <div class="grid grid-cols-[6.25rem_minmax(0,1fr)] items-baseline gap-x-3">
        <dt class="legend-sample justify-self-start font-mono text-ink-3" aria-hidden="true">
          → / ·
        </dt>
        <dd class="min-w-0">{{ t('tools.source.legendWhitespaceDesc') }}</dd>
      </div>
      <div class="grid grid-cols-[6.25rem_minmax(0,1fr)] items-baseline gap-x-3">
        <dt class="legend-pill justify-self-start font-mono" aria-hidden="true">␍ / ‹U+200B›</dt>
        <dd class="min-w-0">{{ t('tools.source.legendControlDesc') }}</dd>
      </div>
      <div class="grid grid-cols-[6.25rem_minmax(0,1fr)] items-baseline gap-x-3">
        <dt class="legend-sample justify-self-start font-mono text-ink-2" aria-hidden="true">
          &#xFFFD;
        </dt>
        <dd class="min-w-0">{{ t('tools.source.legendInvalidDesc') }}</dd>
      </div>
    </dl>
  </div>
</template>

<style scoped>
.legend-sample {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 2.25rem;
  padding: 0 4px;
  border-radius: var(--radius-sm);
  background-color: var(--surface-subtle);
  border: 1px solid var(--line);
  line-height: 1rem;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.legend-rail {
  position: relative;
  overflow: hidden;
  padding-left: 8px;
}
.legend-rail::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 0;
  width: 2px;
  background-color: var(--line-strong);
}
.legend-pill {
  display: inline-flex;
  align-items: center;
  padding: 0 4px;
  border-radius: var(--radius-sm);
  background-color: var(--warn-soft);
  color: var(--warn-ink);
  font-size: var(--text-label-sm);
  line-height: 1rem;
  white-space: nowrap;
}
@media (forced-colors: active) {
  .legend-sample,
  .legend-pill {
    border: 1px solid CanvasText;
  }
  .legend-rail::before {
    background-color: CanvasText;
  }
}
</style>
