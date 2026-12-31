<script setup lang="ts">
import { computed, inject, useId, watch } from 'vue'
import { t } from '@/shared/i18n'
import { ChevronRight } from '@/shared/icons'
import CompactSymbol from '../CompactSymbol.vue'
import { detachFromBottomKey } from '../messageBubble/useStickToBottom'
import { provideRetainedRow, useRetainedRef } from '../retainedState'

const props = withDefaults(
  defineProps<{
    state?: 'compacting' | 'completed'
    summary?: string
    rowKey?: string
  }>(),
  { state: 'completed', summary: undefined, rowKey: undefined }
)

if (props.rowKey) provideRetainedRow(props.rowKey)
const open = useRetainedRef('compaction:open', () => false)
const detachFromBottom = inject(detachFromBottomKey, undefined)
const panelId = useId()
const summaryText = computed(() => props.summary?.trim() ?? '')
const expandable = computed(() => props.state === 'completed' && summaryText.value.length > 0)

watch(expandable, (can) => {
  if (!can) open.value = false
})

const toggle = () => {
  if (!expandable.value) return
  if (!open.value) detachFromBottom?.()
  open.value = !open.value
}
</script>

<template>
  <!-- The outer row is what opens in layout; the inner block carries all the height. -->
  <div class="compaction-divider-row" data-testid="compaction-divider" :data-divider-state="state">
    <div class="pb-6 select-none">
      <div
        class="compaction-divider flex items-center gap-3 text-xs leading-5 text-ink-3"
        :class="{ 'animate-pulse motion-reduce:animate-none': state === 'compacting' }"
        :role="expandable ? undefined : 'separator'"
        :aria-label="
          expandable
            ? undefined
            : state === 'compacting'
              ? t('chatUi.compaction.compacting')
              : t('chatUi.compaction.compacted')
        "
      >
        <span data-cd-line class="cd-line cd-line--start" aria-hidden="true" />
        <span
          v-if="state === 'compacting'"
          data-cd-label
          class="inline-flex shrink-0 items-center gap-1"
          role="status"
        >
          <CompactSymbol class="shrink-0" :size="13" :working="true" />
          <span>{{ t('chatUi.compaction.compacting') }}</span>
        </span>
        <button
          v-else-if="expandable"
          type="button"
          data-cd-label
          data-testid="compaction-divider-toggle"
          class="cd-toggle inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-full py-0.5 pl-2.5 pr-2 text-ink-3 transition-colors duration-(--motion-fade-duration) ease-fade hover:bg-fill-1 hover:text-ink-2 motion-reduce:transition-none"
          :aria-expanded="open"
          :aria-controls="panelId"
          :title="
            open ? t('chatUi.compaction.collapseSummary') : t('chatUi.compaction.viewSummary')
          "
          @click="toggle"
        >
          <CompactSymbol class="shrink-0" :size="13" />
          <span>{{ t('chatUi.compaction.compacted') }}</span>
          <ChevronRight
            class="h-3 w-3 shrink-0 transition-transform duration-(--motion-layout-duration) ease-layout motion-reduce:transition-none"
            :class="{ 'rotate-90': open }"
            aria-hidden="true"
          />
        </button>
        <span
          v-else
          data-cd-label
          class="inline-flex shrink-0 items-center gap-1"
          :title="t('chatUi.compaction.tooltip')"
        >
          <CompactSymbol class="shrink-0" :size="13" />
          <span>{{ t('chatUi.compaction.compacted') }}</span>
        </span>
        <span data-cd-line class="cd-line cd-line--end" aria-hidden="true" />
      </div>

      <div
        v-if="expandable"
        class="grid w-full transition-[grid-template-rows] duration-(--motion-layout-duration) ease-layout motion-reduce:transition-none"
        :class="open ? 'grid-rows-[1fr]' : 'grid-rows-[0fr]'"
      >
        <div class="min-h-0 overflow-hidden">
          <!-- Stays rendered so closing can animate; inert keeps it out of reach while folded. -->
          <pre
            :id="panelId"
            data-testid="compaction-summary-panel"
            class="mx-auto mt-2 max-h-80 w-full max-w-2xl select-text overflow-auto rounded-xl bg-fill-1 p-3 font-mono text-xs leading-5 text-ink-2 whitespace-pre-wrap [overflow-wrap:anywhere]"
            :inert="!open || undefined"
            tabindex="0"
            >{{ summaryText }}</pre
          >
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* Fades from a zero-alpha copy of the line, not from transparent: WebKit interpolates an oklch
 * colour towards transparent black, which greys the middle of the fade. */
.cd-line {
  --cd-line-clear: oklch(from var(--line) l c h / 0);
  flex: 1;
  height: 1px;
}
.cd-line--start {
  background: linear-gradient(to right, var(--cd-line-clear), var(--line));
  transform-origin: right center;
}
.cd-line--end {
  background: linear-gradient(to left, var(--cd-line-clear), var(--line));
  transform-origin: left center;
}
.cd-toggle[aria-expanded='true'] {
  background: var(--fill-2);
  color: var(--ink-2);
}
.cd-toggle:focus-visible {
  outline: 2px solid hsl(var(--primary));
  outline-offset: 2px;
}
</style>
