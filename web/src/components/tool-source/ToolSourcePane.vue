<script setup lang="ts">
// 工具原文: the raw input and output of the tool calls a message menu was opened on,
// in the workspace (beside the chat on desktop, full-screen over it on mobile). It holds
// the resolved call objects, which streaming and history reconciling mutate in place, so
// the view stays live without auto-scrolling.
import { t } from '@/shared/i18n'
import { computed, nextTick, onUnmounted, ref, shallowRef, toRaw, watch } from 'vue'
import { Info, X } from '@/shared/icons'
import Collapse from '@/shared/ui/Collapse.vue'
import { useToolSourceStore, type ToolSourceTarget } from '@/features/chat/stores/toolSourceStore'
import type { Message, ToolCallState } from '@/features/chat/types'
import ToolSourceCall from './ToolSourceCall.vue'
import ToolSourceLegend from './ToolSourceLegend.vue'
import { resolveToolSourceStatus } from './toolSourceStatus'

const props = withDefaults(
  defineProps<{
    messages: Message[]
    mobile?: boolean
    closing?: boolean
    hosted?: boolean
    runActive?: boolean
  }>(),
  { mobile: false, closing: false, hosted: false, runActive: undefined }
)
const emit = defineEmits<{ close: [] }>()

const store = useToolSourceStore()
const calls = shallowRef<ToolCallState[]>([])
const activeIndex = ref(0)
const legendOpen = ref(false)
const paneRef = ref<HTMLElement | null>(null)
const scroller = ref<HTMLElement | null>(null)
const tabRefs = ref<Array<HTMLButtonElement | null>>([])
let returnFocus: HTMLElement | null = null

function restoreFocus() {
  if (returnFocus?.isConnected) returnFocus.focus({ preventScroll: true })
  returnFocus = null
}

/**
 * Resolves the requested tool calls in order, honoring per-target originating `messageId`
 * first (so duplicate call IDs across merged messages stay distinct), then the anchor's turn,
 * then any remaining message.
 */
function resolveCalls(
  messages: Message[],
  anchorId: string,
  ids: string[],
  targets?: ToolSourceTarget[]
): ToolCallState[] {
  const at = messages.findIndex((m) => m.id === anchorId)
  let searchOrder: Message[]
  if (at >= 0) {
    let from = at
    while (from > 0 && messages[from - 1]?.role !== 'user') from--
    let to = at + 1
    while (to < messages.length && messages[to]?.role !== 'user') to++
    const anchor = messages[at]
    searchOrder = [
      ...(anchor ? [anchor] : []),
      ...messages.slice(from, at).reverse(),
      ...messages.slice(at + 1, to),
    ]
  } else {
    searchOrder = [...messages].reverse()
  }
  const list: ToolSourceTarget[] = targets?.length ? targets : ids.map((id) => ({ id }))
  const seen = new Set<ToolCallState>()
  const resolved: ToolCallState[] = []
  const pickFrom = (message: Message | undefined, id: string): ToolCallState | undefined =>
    message?.tool_calls?.find((tc) => tc.id === id && !seen.has(toRaw(tc)))

  for (const target of list) {
    let match = target.messageId
      ? pickFrom(
          messages.find((m) => m.id === target.messageId),
          target.id
        )
      : undefined
    if (!match) {
      for (const message of searchOrder) {
        match = pickFrom(message, target.id)
        if (match) break
      }
    }
    if (match) {
      seen.add(toRaw(match))
      resolved.push(match)
    }
  }
  return resolved
}

const safeIndex = computed(() =>
  calls.value.length ? Math.min(Math.max(activeIndex.value, 0), calls.value.length - 1) : 0
)
const activeCall = computed<ToolCallState | null>(() => calls.value[safeIndex.value] ?? null)

watch(
  () => calls.value.length,
  (length) => {
    tabRefs.value.length = length
    if (length === 0) activeIndex.value = 0
    else if (activeIndex.value >= length) activeIndex.value = length - 1
  }
)

watch(
  () => props.closing,
  (closing) => {
    if (closing) restoreFocus()
  }
)

onUnmounted(restoreFocus)

watch(
  () => store.request,
  async (request, previous) => {
    if (!request) {
      calls.value = []
      activeIndex.value = 0
      legendOpen.value = false
      if (previous) restoreFocus()
      return
    }
    calls.value = resolveCalls(props.messages, request.anchorId, request.ids, request.targets)
    activeIndex.value = 0
    await nextTick()
    if (store.request !== request || props.closing || !paneRef.value) return
    scroller.value?.scrollTo?.({ top: 0 })
    // A phone's keyboard would cover the text; focus moves in on mobile or when opened via
    // keyboard so neither user is left in the covered chat.
    if (props.mobile || request.keyboard) {
      const active = document.activeElement
      if (request.keyboard && active instanceof HTMLElement && !paneRef.value?.contains(active)) {
        returnFocus = active
      } else if (!request.keyboard) {
        returnFocus = null
      }
      if (props.mobile && active instanceof HTMLElement) active.blur()
      scroller.value?.focus({ preventScroll: true })
    } else {
      returnFocus = null
    }
  },
  { immediate: true }
)

function setTabRef(index: number, el: unknown) {
  tabRefs.value[index] = el instanceof HTMLButtonElement ? el : null
}

function selectCall(index: number) {
  if (index < 0 || index >= calls.value.length) return
  activeIndex.value = index
  scroller.value?.scrollTo?.({ top: 0 })
  tabRefs.value[index]?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
}

function onTablistKeydown(event: KeyboardEvent) {
  const count = calls.value.length
  if (count <= 1) return
  const from = safeIndex.value
  const target: Record<string, number> = {
    ArrowRight: (from + 1) % count,
    ArrowLeft: (from - 1 + count) % count,
    Home: 0,
    End: count - 1,
  }
  const next = target[event.key]
  if (next === undefined) return
  event.preventDefault()
  selectCall(next)
  tabRefs.value[next]?.focus()
}

// Esc closes from inside and is consumed so the composer's double-Esc stop never fires.
function onKeydown(event: KeyboardEvent) {
  if (event.key !== 'Escape' || event.defaultPrevented) return
  event.preventDefault()
  event.stopPropagation()
  emit('close')
}
</script>

<template>
  <aside
    ref="paneRef"
    class="tool-source-pane flex h-full min-h-0 flex-col overflow-hidden text-ink"
    :class="[
      hosted
        ? 'tool-source-pane--hosted'
        : 'border border-transparent workspace-material workspace-material-mobile-flat',
      { 'is-closing': closing },
    ]"
    :aria-hidden="closing || undefined"
    :inert="closing || undefined"
    aria-labelledby="tool-source-title"
    @keydown="onKeydown"
  >
    <header
      class="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-line pl-4 pr-2 md:pr-3"
    >
      <div class="flex min-w-0 items-baseline gap-2">
        <h2 id="tool-source-title" class="truncate text-base font-medium text-ink">
          {{ t('tools.menu.source') }}
        </h2>
        <span
          v-if="calls.length > 1"
          class="shrink-0 text-xs text-ink-3 tabular-nums"
          data-testid="tool-source-counter"
        >
          {{ safeIndex + 1 }} / {{ calls.length }}
        </span>
      </div>
      <div class="flex shrink-0 items-center gap-1">
        <button
          type="button"
          class="header-chip grid h-11 w-11 shrink-0 place-items-center rounded-full transition-colors duration-(--motion-fade-duration) ease-fade md:h-8 md:w-8"
          :class="legendOpen ? 'bg-fill-2 text-ink' : 'text-ink-2 hover:bg-fill-1 hover:text-ink'"
          :title="t('tools.source.legendTitle')"
          :aria-label="t('tools.source.legendTitle')"
          :aria-expanded="legendOpen"
          aria-controls="tool-source-legend"
          @click="legendOpen = !legendOpen"
        >
          <Info class="h-5 w-5 md:h-4 md:w-4" aria-hidden="true" />
        </button>
        <button
          type="button"
          class="header-chip grid h-11 w-11 shrink-0 place-items-center rounded-full text-ink-2 transition-colors duration-(--motion-fade-duration) ease-fade hover:bg-fill-1 hover:text-ink md:h-8 md:w-8"
          :title="t('tools.source.close')"
          :aria-label="t('tools.source.closePane')"
          @click="emit('close')"
        >
          <X class="h-5 w-5 md:h-4 md:w-4" aria-hidden="true" />
        </button>
      </div>
    </header>

    <!-- Pinned above the scroll region so readers can consult rules from any line -->
    <Collapse id="tool-source-legend" :open="legendOpen" lazy>
      <ToolSourceLegend />
    </Collapse>

    <!-- Multi-call switcher strip: only shown when multiple calls are open -->
    <div
      v-if="calls.length > 1"
      role="tablist"
      :aria-label="t('tools.source.callListAria')"
      class="tool-source-tabs flex shrink-0 items-center gap-1 overflow-x-auto border-b border-line px-4 py-2"
      @keydown="onTablistKeydown"
    >
      <button
        v-for="(tc, index) in calls"
        :id="`tool-source-tab-${index}`"
        :key="`${tc.id}:${index}`"
        :ref="(el) => setTabRef(index, el)"
        type="button"
        role="tab"
        :aria-selected="index === safeIndex"
        :aria-controls="`tool-source-panel-${index}`"
        :tabindex="index === safeIndex ? 0 : -1"
        class="tool-source-tab inline-flex h-8 shrink-0 items-center gap-2 rounded-md px-2 font-mono text-xs transition-colors duration-(--motion-fade-duration) ease-fade md:h-7"
        :class="
          index === safeIndex
            ? 'tool-source-tab-active bg-fill-2 font-medium text-ink shadow-0'
            : 'text-ink-2 hover:bg-fill-1 hover:text-ink'
        "
        @click="selectCall(index)"
      >
        <span
          class="ms-lamp"
          :class="resolveToolSourceStatus(tc, runActive).lampClass"
          aria-hidden="true"
        />
        <span class="text-ink-3 tabular-nums">{{ index + 1 }}</span>
        <span class="max-w-40 truncate">{{ tc.name }}</span>
      </button>
    </div>

    <div
      ref="scroller"
      class="tool-source-scroll min-h-0 flex-1 overflow-y-auto focus-visible:outline-none"
      tabindex="0"
      role="region"
      aria-labelledby="tool-source-title"
    >
      <div
        v-if="activeCall"
        :id="calls.length > 1 ? `tool-source-panel-${safeIndex}` : undefined"
        :role="calls.length > 1 ? 'tabpanel' : undefined"
        :aria-labelledby="calls.length > 1 ? `tool-source-tab-${safeIndex}` : undefined"
      >
        <ToolSourceCall
          :key="`${activeCall.id}:${safeIndex}`"
          :call="activeCall"
          :run-active="runActive"
        />
      </div>

      <div v-else class="flex h-full min-h-40 items-center justify-center p-6 text-xs text-ink-3">
        {{ t('tools.source.notFound') }}
      </div>
    </div>
  </aside>
</template>

<style scoped>
.tool-source-pane:not(.tool-source-pane--hosted) {
  position: fixed;
  inset: 0;
  z-index: 90;
  padding-top: env(safe-area-inset-top);
  padding-left: env(safe-area-inset-left);
  padding-right: env(safe-area-inset-right);
}
.tool-source-pane--hosted {
  position: static;
  width: 100%;
  height: 100%;
  background: transparent;
}
.tool-source-scroll {
  padding-bottom: env(safe-area-inset-bottom);
}
.tool-source-tabs {
  scrollbar-width: none;
}
.tool-source-tabs::-webkit-scrollbar {
  display: none;
}
@media (max-width: 767px) {
  .tool-source-pane:not(.tool-source-pane--hosted) {
    /* Opaque full-screen backing on mobile so the chat composer cannot ghost behind code. */
    background-color: var(--plate-solid);
    -webkit-backdrop-filter: none;
    backdrop-filter: none;
  }
}
@media (pointer: coarse) {
  .tool-source-tab {
    min-height: 36px;
  }
}
@media (min-width: 768px) {
  .tool-source-pane:not(.tool-source-pane--hosted) {
    padding-top: 0;
    padding-left: 0;
    padding-right: 0;
    position: absolute;
    inset: var(--shell-edge) var(--shell-edge) var(--shell-edge) auto;
    z-index: 40;
    height: auto;
    width: var(--inspector-width, var(--file-preview-width, 420px));
    border-radius: var(--radius-2xl);
    opacity: var(--workspace-reveal, 1);
    transform: translateX(calc((1 - var(--workspace-reveal, 1)) * (100% + var(--shell-edge))));
  }
  .tool-source-pane.is-closing {
    pointer-events: none;
  }
}
@media (forced-colors: active) {
  .tool-source-tab-active:not(:focus-visible) {
    outline: 2px solid Highlight;
    outline-offset: -2px;
  }
}
</style>
