<script setup lang="ts">
defineProps<{
  label?: string
}>()
</script>

<template>
  <div class="flex min-w-0 items-start gap-2.5 text-xs leading-5">
    <slot name="label">
      <span v-if="label" class="shrink-0 text-ink-3">{{ label }}</span>
    </slot>
    <div class="min-w-0 flex-1 text-ink-soft [--fold-bleed-x:0px] [--fold-edge-gap:4px]">
      <slot />
    </div>
  </div>
</template>
