<script setup lang="ts">
withDefaults(
  defineProps<{
    tight?: boolean
  }>(),
  {
    tight: false,
  }
)
</script>

<template>
  <div
    aria-hidden="true"
    data-testid="tool-well-divider"
    class="tool-well-divider"
    :class="tight ? 'my-1' : 'my-1.5'"
  />
</template>
