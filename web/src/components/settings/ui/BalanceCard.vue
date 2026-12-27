<template>
  <!-- A balance: what it is, the amount, and a line under it; the official channel's and a
       known channel's alike. While it is read, a placeholder stands in for the amount. -->
  <div class="ms-balance" :class="low && 'is-empty'" :aria-busy="loading || undefined">
    <div class="flex items-center justify-between gap-2">
      <span class="ms-label">{{ title }}</span>
      <slot name="action" />
    </div>
    <span
      v-if="loading && !value"
      class="ms-skeleton my-1 h-6 w-24 rounded-md"
      :aria-label="t('settings.ui.reading')"
    />
    <span v-else class="ms-balance-value tabular-nums">{{ value || '—' }}</span>
    <slot />
  </div>
</template>

<script setup lang="ts">
import { t } from '@/shared/i18n'

defineProps<{
  title: string
  /** The amount as shown (¥79.37); '' when it could not be read. */
  value: string
  loading?: boolean
  /** Spent: the amount in the warning ink. */
  low?: boolean
}>()
</script>

<style scoped>
.ms-balance {
  display: grid;
  gap: 2px;
  padding: 14px 16px;
  border-radius: 12px;
  background: var(--fill-1);
}
.ms-balance-value {
  font-size: 24px;
  line-height: 32px;
  font-weight: 600;
  color: var(--ink);
}
.ms-balance.is-empty .ms-balance-value {
  color: var(--warn-ink);
}
</style>
