<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { ChevronLeft, ChevronRight } from '@/shared/icons'
import type { MessageBranchInfo } from '@/features/chat'

const props = defineProps<{
  branchInfo?: MessageBranchInfo
  disabled?: boolean
}>()

const emit = defineEmits<{
  branch: [sessionId: string]
}>()

const hasBranches = computed(() => (props.branchInfo?.total ?? 0) > 1)
const branchLabel = computed(() => {
  const branch = props.branchInfo
  if (!branch || branch.total <= 1) return ''
  return `${branch.current}/${branch.total}`
})

const emitBranch = (direction: -1 | 1) => {
  const branch = props.branchInfo
  if (!branch || branch.options.length === 0) return
  const nextIndex = Math.min(Math.max(branch.current - 1 + direction, 0), branch.options.length - 1)
  const target = branch.options[nextIndex]?.sessionId
  if (target) emit('branch', target)
}
</script>

<template>
  <div
    v-if="hasBranches"
    class="inline-flex items-center gap-0.5 text-xs text-ink-2"
    data-share-ui="true"
  >
    <button
      type="button"
      :aria-label="t('tools.bubble.prevBranch')"
      class="branch-step-btn relative grid h-6 w-6 place-items-center rounded-full transition-colors hover:bg-fill-1 hover:text-ink"
      :disabled="disabled || branchInfo?.current === 1"
      :class="disabled || branchInfo?.current === 1 ? 'cursor-not-allowed opacity-35' : ''"
      @click="emitBranch(-1)"
    >
      <ChevronLeft class="h-3 w-3" />
    </button>
    <span class="select-none tabular-nums">{{ branchLabel }}</span>
    <button
      type="button"
      :aria-label="t('tools.bubble.nextBranch')"
      class="branch-step-btn relative grid h-6 w-6 place-items-center rounded-full transition-colors hover:bg-fill-1 hover:text-ink"
      :disabled="disabled || branchInfo?.current === branchInfo?.total"
      :class="
        disabled || branchInfo?.current === branchInfo?.total ? 'cursor-not-allowed opacity-35' : ''
      "
      @click="emitBranch(1)"
    >
      <ChevronRight class="h-3 w-3" />
    </button>
  </div>
</template>

<style scoped>
@media (pointer: coarse) {
  .branch-step-btn::before {
    content: '';
    position: absolute;
    inset: -6px;
  }
}
</style>
