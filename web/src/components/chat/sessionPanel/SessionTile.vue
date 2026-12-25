<script setup lang="ts">
import type { Component } from 'vue'

// One quick tile: icon, a label, and the value that says the current state.
defineProps<{
  icon: Component
  label: string
  value: string
  /** Lit: the thing it stands for is on (a computer mounted, tools enabled). */
  on?: boolean
  lamp?: 'ok' | 'off' | 'run'
  /** Static status note when there is no secondary menu to open (e.g. single host/workspace). */
  note?: string
  disabled?: boolean
}>()
const lampClass = {
  ok: 'ms-lamp-ok',
  off: 'ms-lamp-off',
  run: 'ms-lamp-run',
}
</script>

<template>
  <button
    type="button"
    class="session-tile"
    :class="{ 'is-on': on, 'is-noted': !!note && !disabled }"
    :disabled="disabled || !!note"
  >
    <span class="tile-icon"><component :is="icon" :size="16" /></span>
    <span class="tile-text">
      <span class="tile-label">{{ label }}</span>
      <span class="tile-value">
        <span v-if="lamp" class="ms-lamp" :class="lampClass[lamp]" aria-hidden="true" />
        <span class="tile-value-text" :class="{ 'is-note': !!note }">{{ note || value }}</span>
      </span>
    </span>
  </button>
</template>

<style scoped>
.session-tile {
  position: relative;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 10px 12px;
  border-radius: 12px;
  text-align: left;
  background: var(--fill-1);
  transition: background-color 160ms ease;
}
.session-tile:hover:not(:disabled) {
  background: var(--fill-2);
}
.session-tile:disabled {
  opacity: 0.45;
  pointer-events: none;
}
/* A single-environment note is non-interactive because there is nothing to switch, not unavailable:
 * keep it crisp and readable without any blur veil. */
.session-tile.is-noted:disabled {
  opacity: 1;
}
@media (forced-colors: active) {
  .session-tile:not(:focus-visible) {
    outline: 1px solid CanvasText;
    outline-offset: -1px;
  }
}
.tile-icon {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 18px;
  height: 18px;
  color: var(--ink-3);
}
.session-tile.is-on .tile-icon {
  color: var(--accent-ink);
}
.tile-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.tile-label {
  font-size: var(--text-meta);
  line-height: var(--text-meta--line-height);
  color: var(--ink-2);
}
.tile-value {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
  font-weight: 500;
  white-space: nowrap;
  color: var(--ink);
}
/* Only the words are cut, with an ellipsis, at the tile's edge: the lamp before them, which
 * breathes past its own box while running, is not clipped. */
.tile-value-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.tile-value-text.is-note {
  color: var(--ink-soft);
}
</style>
