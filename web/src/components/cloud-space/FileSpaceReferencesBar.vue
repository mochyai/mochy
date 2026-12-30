<script setup lang="ts">
import { ArrowUpRight, Loader2, MessageSquare } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import type { FileReference } from '@/features/cloud-space'

const { t } = useI18n()

defineProps<{
  references: readonly FileReference[]
  loading?: boolean
}>()

const emit = defineEmits<{
  openConversation: [branchId: string]
}>()
</script>

<template>
  <section
    v-if="loading || references.length > 0"
    data-testid="file-space-references"
    class="references-bar shrink-0 px-4 py-2"
    :aria-label="t('files.refsSectionAria')"
  >
    <div class="mb-1 flex items-center gap-1.5 text-meta text-ink-3">
      <MessageSquare :size="12" aria-hidden="true" />
      <span>{{
        references.length === 1
          ? t('files.referencedByOne')
          : t('files.referencedByCount', { count: references.length })
      }}</span>
      <Loader2 v-if="loading" :size="12" class="animate-spin" aria-hidden="true" />
    </div>
    <ul v-if="references.length" class="flex flex-wrap gap-1.5" role="list">
      <li v-for="ref in references" :key="`${ref.branch_id}:${ref.node_id}`">
        <button
          type="button"
          data-testid="file-reference-link"
          class="inline-flex max-w-52 items-center gap-1 rounded-md bg-fill-1 px-2 py-1 text-xs text-ink-soft hover:bg-fill-2 hover:text-ink"
          :title="ref.title || ref.branch_id"
          @click="emit('openConversation', ref.branch_id)"
        >
          <span class="truncate">{{ ref.title || t('files.untitledConversation') }}</span>
          <ArrowUpRight :size="12" class="shrink-0 text-ink-3" aria-hidden="true" />
        </button>
      </li>
    </ul>
  </section>
</template>

<style scoped>
.references-bar {
  position: relative;
}
.references-bar::before {
  content: '';
  position: absolute;
  top: 0;
  left: 16px;
  right: 16px;
  height: 1px;
  background: linear-gradient(
    90deg,
    transparent 0%,
    var(--line) 10%,
    var(--line) 90%,
    transparent 100%
  );
  pointer-events: none;
}
</style>
