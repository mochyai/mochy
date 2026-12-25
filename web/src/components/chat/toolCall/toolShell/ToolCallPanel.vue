<script setup lang="ts">
import { computed, inject, provide, type InjectionKey } from 'vue'

const TOOL_PANEL_NESTED: InjectionKey<boolean> = Symbol('tool-panel-nested')

const props = withDefaults(
  defineProps<{
    as?: 'div' | 'section' | 'button'
    padding?: 'default' | 'bar' | 'lines' | 'diff'
    tone?: 'default' | 'danger' | 'warn'
    mono?: boolean
  }>(),
  {
    as: 'div',
    padding: 'default',
    tone: 'default',
    mono: false,
  }
)

const isNested = inject(TOOL_PANEL_NESTED, false)
provide(TOOL_PANEL_NESTED, true)

// Nested default-tone content panels inherit the outer ToolCallPanel surface and padding
// directly instead of stacking a second --surface-code fill or CSS descendant overrides.
const flatten = computed(() => isNested && props.tone === 'default' && props.as !== 'button')
</script>

<template>
  <component
    :is="as"
    :type="as === 'button' ? 'button' : undefined"
    class="min-w-0 text-xs leading-5"
    :class="[
      flatten
        ? ['[--fold-bleed-x:0px]', (padding === 'lines' || padding === 'diff') && 'pt-1.5']
        : [
            'tool-panel',
            `tool-panel--${tone}`,
            `tool-panel--pad-${padding}`,
            tone === 'default' && 'tool-code-well',
          ],
      mono && 'font-mono',
    ]"
  >
    <slot />
  </component>
</template>
