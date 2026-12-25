<script setup lang="ts">
import { BranchFork, ChevronDown } from '@/shared/icons'

// A line row's branch count: the visible toggle and the space the row keeps
// for it render this same chip, so the two cannot drift apart. `branches` are
// the ones under the row; the chip counts the row too.
defineProps<{ branches: number; expanded: boolean }>()
</script>

<template>
  <span class="line-toggle-chip">
    <BranchFork :stroke-width="1.65" class="line-toggle-icon" aria-hidden="true" />
    <span class="tabular-nums">{{ branches + 1 }}</span>
    <ChevronDown
      class="line-toggle-chevron"
      :class="{ 'is-expanded': expanded }"
      aria-hidden="true"
    />
  </span>
</template>

<style scoped>
.line-toggle-chip {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9999px;
  background: var(--fill-1);
  font-size: var(--text-meta);
  line-height: 1;
  white-space: nowrap;
  color: var(--ink-2);
  transition:
    color 150ms,
    background-color 150ms;
}
.line-toggle-icon {
  width: 12px;
  height: 12px;
  color: var(--ink-3);
}
.line-toggle-chevron {
  width: 11px;
  height: 11px;
  transition: rotate 200ms ease;
}
.line-toggle-chevron.is-expanded {
  rotate: 180deg;
}
@media (prefers-reduced-motion: reduce) {
  .line-toggle-chip,
  .line-toggle-chevron {
    transition: none;
  }
}
</style>
