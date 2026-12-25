<script setup lang="ts">
import { AlertCircle } from '@/shared/icons'
import ToolCallPanel from '../toolShell/ToolCallPanel.vue'

withDefaults(
  defineProps<{
    text: string
    expanded?: boolean
    framed?: boolean
  }>(),
  { expanded: false, framed: false }
)
</script>

<template>
  <component
    :is="framed ? 'div' : ToolCallPanel"
    v-bind="framed ? {} : { padding: 'bar', tone: 'danger' }"
    role="alert"
    class="flex"
    :class="
      framed
        ? 'items-start gap-2 rounded-lg bg-danger-soft px-3 py-2 text-xs leading-relaxed text-danger-ink'
        : expanded
          ? 'items-start gap-2 leading-relaxed'
          : 'items-center gap-1.5 text-meta leading-4'
    "
  >
    <AlertCircle
      :class="framed || expanded ? 'mt-0.5 h-3.5 w-3.5 shrink-0' : 'h-3 w-3 shrink-0'"
      aria-hidden="true"
    />
    <span
      class="min-w-0 flex-1 font-mono"
      :class="framed || expanded ? 'whitespace-pre-wrap break-words' : 'truncate'"
      >{{ text }}</span
    >
  </component>
</template>
