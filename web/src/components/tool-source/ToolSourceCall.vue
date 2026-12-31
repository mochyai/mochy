<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { t } from '@/shared/i18n'
import { AlertCircle, Check, Copy } from '@/shared/icons'
import ToolCallImages from '@/components/chat/toolCall/ToolCallImages.vue'
import ToolOutputNotice from '@/components/chat/toolCall/ToolOutputNotice.vue'
import ToolCallFailureBar from '@/components/chat/toolCall/toolFailure/ToolCallFailureBar.vue'
import type { ToolCallState } from '@/features/chat/types'
import ToolSourceText from './ToolSourceText.vue'
import { layoutSource, type SourceLayout } from './sourceLayout'
import { resolveToolSourceStatus } from './toolSourceStatus'

const props = defineProps<{
  call: ToolCallState
  runActive?: boolean
}>()

const status = computed(() => resolveToolSourceStatus(props.call, props.runActive))
// Every image the result carries, an unsigned one included, as the model received them.
const imageCount = computed(() => props.call.imageItems?.length || props.call.images?.length || 0)

const rawArgs = computed(() =>
  typeof props.call.args === 'string'
    ? props.call.args
    : props.call.args === undefined
      ? undefined
      : JSON.stringify(props.call.args)
)

const isReencodedArgs = computed(
  () => props.call.args !== undefined && typeof props.call.args !== 'string'
)

const layouts = computed<{ args: SourceLayout | null; result: SourceLayout | null }>(() => ({
  args:
    rawArgs.value === undefined || rawArgs.value === ''
      ? null
      : layoutSource(rawArgs.value, {
          tool: props.call.name,
          part: 'args',
          streaming: props.call.status === 'running',
        }),
  result:
    props.call.result === undefined || props.call.result === ''
      ? null
      : layoutSource(props.call.result, {
          tool: props.call.name,
          part: 'result',
        }),
}))

type Part = 'args' | 'result'

interface PartMeta {
  title: string
  raw: string | undefined
  layout: SourceLayout | null
  badge: { label: string; warn?: boolean; title?: string } | null
  partial: boolean
}

function buildPartMeta(part: Part): PartMeta {
  const layout = layouts.value[part]
  const raw = part === 'args' ? rawArgs.value : props.call.result
  const title = part === 'args' ? t('tools.source.input') : t('tools.source.output')

  if (part === 'args' && isReencodedArgs.value) {
    return {
      title,
      raw,
      layout,
      badge: {
        label: t('tools.source.reencoded'),
        warn: true,
        title: t('tools.source.reencodedTitle'),
      },
      partial: false,
    }
  }
  if (!layout) {
    return { title, raw, layout: null, badge: null, partial: false }
  }
  if (layout.mode === 'json') {
    return {
      title,
      raw,
      layout,
      badge: { label: layout.style === 'spaced' ? t('tools.source.jsonSpaced') : 'JSON' },
      partial: layout.partial,
    }
  }
  if (layout.mode === 'read') {
    return {
      title,
      raw,
      layout,
      badge: { label: 'Read' },
      partial: false,
    }
  }
  return {
    title,
    raw,
    layout,
    badge: { label: t('tools.source.text') },
    partial: false,
  }
}

const parts = computed(() => [
  { key: 'args' as const, ...buildPartMeta('args') },
  { key: 'result' as const, ...buildPartMeta('result') },
])

const copied = ref<{ key: string; ok: boolean } | null>(null)
let copiedTimer: ReturnType<typeof setTimeout> | undefined
onUnmounted(() => clearTimeout(copiedTimer))

function copyRaw(part: Part, text: string | undefined) {
  if (text === undefined) return
  const key = `${props.call.id}:${part}`
  // Invoked synchronously inside the click handler as Safari requires.
  ;(navigator.clipboard?.writeText(text) ?? Promise.reject()).then(
    () => (copied.value = { key, ok: true }),
    () => (copied.value = { key, ok: false })
  )
  clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => (copied.value = null), 1500)
}

const copyState = (part: Part): 'idle' | 'ok' | 'fail' => {
  const key = `${props.call.id}:${part}`
  if (copied.value?.key !== key) return 'idle'
  return copied.value.ok ? 'ok' : 'fail'
}

const copyText = (part: Part) => {
  const state = copyState(part)
  return state === 'ok'
    ? t('session.banner.copied')
    : state === 'fail'
      ? t('session.banner.copyFailed')
      : t('tools.menu.copy')
}

const copyAriaLabel = (part: Part) => {
  const target = part === 'args' ? t('tools.source.inputRaw') : t('tools.source.outputRaw')
  const state = copyState(part)
  if (state === 'ok') return t('tools.source.copiedTarget', { target })
  if (state === 'fail') return t('tools.source.copyFailedTarget', { target })
  return t('tools.source.copyTarget', { target })
}
</script>

<template>
  <article class="px-4 py-4">
    <!-- Call identity: authoritative single home for tool name, status, and call ID -->
    <div class="min-w-0">
      <div class="flex items-baseline justify-between gap-3">
        <h3 class="min-w-0 break-all font-mono text-sm font-medium text-ink select-text">
          {{ call.name }}
        </h3>
        <span
          class="inline-flex shrink-0 items-center gap-2 text-xs font-medium"
          :class="status.textClass"
        >
          <span class="ms-lamp" :class="status.lampClass" aria-hidden="true" />
          {{ status.label }}
        </span>
      </div>
      <p
        class="mt-1 break-all font-mono text-meta text-ink-3 select-text"
        :title="call.id"
        data-testid="tool-source-call-id"
      >
        {{ call.id }}
      </p>
    </div>

    <!-- Transport/execution error stored directly on the call object -->
    <ToolCallFailureBar v-if="call.error" :text="call.error" expanded framed class="mt-3" />

    <!-- Input & Output recessed wells -->
    <div class="mt-4 space-y-4">
      <section v-for="part in parts" :key="part.key" :aria-label="part.title">
        <div class="tool-source-well tool-code-well overflow-hidden rounded-lg">
          <div class="flex items-center justify-between gap-2 border-b border-line px-3 py-2">
            <div class="flex min-w-0 flex-wrap items-center gap-2">
              <span class="shrink-0 text-xs font-medium text-ink">{{ part.title }}</span>
              <span
                v-if="part.badge"
                :class="part.badge.warn ? 'tool-source-warn-chip' : 'ms-chip'"
                :title="part.badge.title"
              >
                {{ part.badge.label }}
              </span>
              <span v-if="part.partial" class="ms-badge">{{ t('tools.source.receiving') }}</span>
            </div>
            <button
              v-if="part.raw !== undefined"
              type="button"
              class="tool-source-copy inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-2 -mr-1 text-xs font-medium transition-colors duration-(--motion-fade-duration) ease-fade"
              :class="
                copyState(part.key) === 'ok'
                  ? 'text-ok-ink'
                  : copyState(part.key) === 'fail'
                    ? 'text-danger-ink'
                    : 'text-ink-2 hover:bg-fill-1 hover:text-ink'
              "
              :aria-label="copyAriaLabel(part.key)"
              aria-live="polite"
              @click="copyRaw(part.key, part.raw)"
            >
              <Check
                v-if="copyState(part.key) === 'ok'"
                class="h-3.5 w-3.5 shrink-0"
                aria-hidden="true"
              />
              <AlertCircle
                v-else-if="copyState(part.key) === 'fail'"
                class="h-3.5 w-3.5 shrink-0"
                aria-hidden="true"
              />
              <Copy v-else class="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
              <span>{{ copyText(part.key) }}</span>
            </button>
          </div>

          <ToolSourceText v-if="part.layout" :layout="part.layout" />

          <div v-else-if="part.raw === ''" class="px-3 py-2 font-mono text-xs leading-5 text-ink-3">
            <span class="tool-source-empty" :data-empty-label="t('tools.source.empty')" />
          </div>

          <div
            v-else-if="part.key === 'result' && status.kind === 'running'"
            class="flex items-center gap-2 px-3 py-3 text-xs text-ink-3"
          >
            <span class="ms-lamp ms-lamp-run" aria-hidden="true" />
            <span>{{ t('tools.source.waitingResult') }}</span>
          </div>

          <div
            v-else-if="part.key === 'result' && status.kind === 'waiting'"
            class="flex items-center gap-2 px-3 py-3 text-xs text-ink-3"
          >
            <span class="ms-lamp ms-lamp-waiting" aria-hidden="true" />
            <span>{{ t('tools.source.waitingReply') }}</span>
          </div>

          <p v-else class="px-3 py-3 text-xs text-ink-3">
            {{
              part.key === 'args'
                ? t('tools.source.noArgs')
                : status.kind === 'not-executed'
                  ? t('tools.source.notExecuted')
                  : t('tools.source.noResult')
            }}
          </p>
        </div>

        <ToolOutputNotice
          v-if="part.key === 'result' && call.meta?.toolOutput"
          :output="call.meta.toolOutput"
          framed
        />
      </section>

      <!-- Model-visible images section in matching recessed well -->
      <section v-if="imageCount" :aria-label="t('tools.source.images')">
        <div class="tool-source-well tool-code-well overflow-hidden rounded-lg">
          <div class="flex items-center gap-2 border-b border-line px-3 py-2">
            <span class="text-xs font-medium text-ink">{{ t('tools.source.images') }}</span>
            <span class="ms-chip tabular-nums">{{
              t('session.image.countLabel', { count: imageCount })
            }}</span>
          </div>
          <div class="px-3 pb-3 pt-1">
            <ToolCallImages
              :images="call.images ?? []"
              :image-items="call.imageItems"
              :label="t('tools.source.imagesLabel', { count: imageCount })"
            />
          </div>
        </div>
      </section>
    </div>
  </article>
</template>

<style scoped>
.tool-source-well {
  border-radius: var(--radius-lg);
}
.tool-source-empty::before {
  content: attr(data-empty-label);
}
.tool-source-warn-chip {
  flex-shrink: 0;
  padding: 0 6px;
  border-radius: var(--radius-sm);
  font-size: var(--text-meta);
  line-height: 18px;
  background-color: var(--warn-soft);
  color: var(--warn-ink);
}
@media (pointer: coarse) {
  .tool-source-copy {
    min-height: 36px;
  }
}
@media (forced-colors: active) {
  .tool-source-well {
    border: 1px solid CanvasText;
  }
  .tool-source-warn-chip {
    border: 1px solid CanvasText;
  }
}
</style>
