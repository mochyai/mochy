<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { t } from '@/shared/i18n'
import { ArrowDownToLine, Image, ListEnd, Loader2, RefreshCw, Zap } from '@/shared/icons'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { injectChatActions } from '@/features/chat/composables/chatActions'
import { useSessionInbox } from '@/features/chat/composables/sessionInbox'
import type { QueuedInput } from '@/features/chat/types'
import type { WorkMode } from '@/features/agent/sessionTypes'
import { attachmentSrc } from '@/features/chat/utils/imageQuote'
import { useFlowEnterMotion } from './useFlowEnterMotion'
import { USER_BUBBLE_WIDTH_CLASS } from './messageBubble/bubbleWidth'
import { scaledUp } from './image/imageShape'
import { FLOW_EASING, MOTION } from '@/shared/motion/tokens'
import { springDriver, type SpringDriver } from '@/shared/motion/springAnimate'
import { useModelCatalogStore } from '@/features/provider/stores/modelCatalogStore'
import { formatImageParamsSummary } from '@/shared/models/imageCapabilities'

const props = defineProps<{
  conversationId: string
  // The conversation already shows a turn from this queued input. Asked of the
  // messages, not the DOM: the list is virtualized and that row may be unmounted.
  delivered: (inboxId: number) => boolean
  /** A pure-image run is active: it has no step to deliver a turn at before it ends. */
  hideSendNow?: boolean
  /** Current composer settings; a plain queued turn matching them needs no meta line. */
  activeModel?: string
  activeMode?: WorkMode
}>()

const modelCatalog = useModelCatalogStore()
const isolatedNote = computed(() => t('chatUi.queue.isolatedNote'))
const imageRunNote = computed(() => t('chatUi.queue.imageRunNote'))
const frozenSummary = (item: QueuedInput): string => {
  const params = formatImageParamsSummary(item.imageParams)
  const itemMode: WorkMode | undefined = item.agent
    ? item.agent.chat
      ? 'chat'
      : 'agent'
    : undefined
  const modelDiffers = !!item.model && !!props.activeModel && item.model !== props.activeModel
  const modeDiffers = !!itemMode && !!props.activeMode && itemMode !== props.activeMode
  if (!params && !modelDiffers && !modeDiffers) return ''

  const parts: string[] = []
  if (modeDiffers) parts.push(itemMode === 'agent' ? 'Agent' : 'Chat')
  if (item.model) parts.push(modelCatalog.modelName(item.model))
  if (params) parts.push(params)
  return parts.join(' · ')
}

const chatStore = useChatStore()
// Recorded controls: the chat shell's one action instance, which replay also
// drives. Without a shell (demo pages) nothing records and the inbox acts directly.
const actions =
  injectChatActions() ??
  (() => {
    const inbox = useSessionInbox()
    return {
      setQueuedDelivery: inbox.setDelivery,
      withdrawQueued: inbox.withdraw,
      retryQueued: inbox.retry,
      reconcileQueue: (id: string) => inbox.reconcile(id),
    }
  })()
const entry = useFlowEnterMotion()
const items = computed(() => chatStore.shownQueuedInputs(props.conversationId))
const shown = computed(
  () => items.value.length > 0 || !!chatStore.inboxErrors[props.conversationId]
)

const media = window.matchMedia('(prefers-reduced-motion: reduce)')

// The header's height on the layout spring: toward its content while turns are
// queued, toward 0 once none are. Clipped while it moves or is closed, so its label
// can't paint over the first turn; at rest open it is its content's height.
const header = ref<HTMLElement>()
const headerContent = ref<HTMLElement>()
let headerDriver: SpringDriver | undefined
let headerObserver: ResizeObserver | undefined
const contentHeight = () =>
  headerContent.value ? parseFloat(getComputedStyle(headerContent.value).height) || 0 : 0
const restHeader = (el: HTMLElement) => {
  Object.assign(
    el.style,
    shown.value ? { height: '', overflow: '' } : { height: '0px', overflow: 'clip' }
  )
}
const moveHeader = () => {
  const el = header.value
  if (!el || !headerContent.value) return
  const target = shown.value ? contentHeight() : 0
  if (media.matches || !el.animate) {
    headerDriver?.stop()
    restHeader(el)
    return
  }
  // At rest it is open (its content's height) or closed (0).
  const from = headerDriver?.running
    ? undefined
    : { height: el.style.height ? parseFloat(el.style.height) : contentHeight() }
  el.style.overflow = 'clip'
  headerDriver ??= springDriver((v) => (el.style.height = `${v.height}px`), {
    motion: 'layout',
    from: from ?? { height: 0 },
    onRest: () => restHeader(el),
  })
  headerDriver.to({ height: target }, from)
}
watch(shown, moveHeader, { flush: 'post' })
onMounted(() => {
  if (header.value) restHeader(header.value)
  if (typeof ResizeObserver === 'undefined' || !headerContent.value) return
  // Content that changes while it moves bends the motion toward its new height.
  headerObserver = new ResizeObserver(moveHeader)
  headerObserver.observe(headerContent.value)
})
onBeforeUnmount(() => {
  headerObserver?.disconnect()
  headerDriver?.stop()
})

// The section's space is its children's: the header and every turn open and close
// on the layout spring, together, so the conversation's height never steps. Only its
// tint, which reaches the bottom of the scroll area whatever its height, fades with
// them; it is hidden once they have closed.
let tint: Animation | undefined
const fadeTint = (element: Element, done: () => void, to: number) => {
  const el = element as HTMLElement
  // Turned back halfway, it carries on from where it is.
  const at = tint ? parseFloat(getComputedStyle(el).opacity) : NaN
  const from = Number.isFinite(at) ? at : 1 - to
  tint?.cancel()
  if (media.matches || !el.animate) {
    done()
    return
  }
  tint = el.animate([{ opacity: from }, { opacity: to }], {
    duration: MOTION.layout.duration,
    easing: FLOW_EASING.layout,
    // Faded out, it stays out until hidden.
    fill: to ? 'none' : 'forwards',
  })
  tint.finished.then(done, () => {})
}
const showTint = (element: Element, done: () => void) => fadeTint(element, done, 1)
const hideTint = (element: Element, done: () => void) => fadeTint(element, done, 0)

// Turns whose bubble is playing its entrance. Part of the class binding: a class added
// by hand is dropped by the next patch (a status change), cutting the entrance short.
const entering = reactive(new Set<string>())
const localIdOf = (element: Element) => (element as HTMLElement).dataset.queuedLocalId ?? ''

const enter = (element: Element, done: () => void) => {
  entry.enter(element, done)
  if (!media.matches) entering.add(localIdOf(element))
}

// The entrance is a rise and a fade of different lengths: done once neither runs.
const finishBubbleEntry = (event: AnimationEvent, localId: string) => {
  const bubble = event.currentTarget as HTMLElement
  if (bubble.getAnimations?.().some((a) => a.playState === 'running')) return
  entering.delete(localId)
}

// A withdrawn bubble drops back into the composer. The composer lives outside
// the scroll area, so a fixed clone makes the trip instead of the clipped row.
const dropIntoComposer = (row: HTMLElement) => {
  const bubble = row.querySelector<HTMLElement>('.queued-turn-bubble')
  const target = row
    .closest('.chat-main-content')
    ?.querySelector<HTMLElement>('[data-keyboard-composer] textarea')
  if (!bubble || !target || media.matches || !bubble.animate) return
  const from = bubble.getBoundingClientRect()
  const to = target.getBoundingClientRect()
  const ghost = bubble.cloneNode(true) as HTMLElement
  Object.assign(ghost.style, {
    position: 'fixed',
    left: `${from.left}px`,
    top: `${from.top}px`,
    width: `${from.width}px`,
    margin: '0',
    pointerEvents: 'none',
    zIndex: '60',
  })
  ghost.setAttribute('aria-hidden', 'true')
  document.body.append(ghost)
  const dx = to.left - from.left
  const dy = to.top - from.top
  // It travels on the layout spring and fades out over the last part of the way.
  ghost.style.transformOrigin = 'top left'
  const travel = ghost.animate(
    [{ transform: 'none' }, { transform: `translate(${dx}px, ${dy}px) scale(0.9)` }],
    { duration: MOTION.layout.duration, easing: FLOW_EASING.layout, fill: 'forwards' }
  )
  ghost.animate([{ opacity: 1 }, { opacity: 0 }], {
    delay: MOTION.layout.duration * 0.3,
    duration: MOTION.fade.duration,
    easing: FLOW_EASING.fade,
    fill: 'both',
  })
  travel.finished.catch(() => {}).finally(() => ghost.remove())
}

const leave = (element: Element, done: () => void) => {
  const row = element as HTMLElement
  entering.delete(localIdOf(row))
  const inboxId = Number(row.dataset.queuedInboxId)
  // Delivered: the real bubble carries on from here (useQueuedHandoff); the space it
  // leaves closes while the real row opens.
  if (props.delivered(inboxId)) row.style.visibility = 'hidden'
  // Only a turn handed back to the composer drops into it.
  else if (chatStore.settledInbox.get(props.conversationId)?.get(inboxId) !== 'delivered')
    dropIntoComposer(row)
  entry.leave(row, done)
}

const label = (item: QueuedInput) => {
  if (item.status === 'uncertain') return t('chatUi.queue.statusUncertain')
  if (item.status === 'withdrawing') return t('chatUi.queue.statusWithdrawing')
  if (item.status === 'sending') return t('chatUi.queue.statusSending')
  if (item.changing === 'now') return t('chatUi.queue.statusSendingNow')
  return item.deliver === 'run_end'
    ? t('chatUi.queue.deliverRunEnd')
    : t('chatUi.queue.deliverNextCall')
}
const settled = (item: QueuedInput) => item.status === 'queued' && !item.changing
// Pictures the tile would scale up to fill it: shown at their own size instead.
const smallPreviews = reactive(new Set<string>())
const onPreviewLoad = (src: string, event: Event) => {
  if (scaledUp(event.target as HTMLImageElement)) smallPreviews.add(src)
}

const sendNow = (item: QueuedInput) =>
  void actions.setQueuedDelivery(props.conversationId, item.localId, 'now')
const toggleRunEnd = (item: QueuedInput) =>
  void actions.setQueuedDelivery(
    props.conversationId,
    item.localId,
    item.deliver === 'run_end' ? 'next_call' : 'run_end'
  )
const withdraw = (item: QueuedInput) =>
  void actions.withdrawQueued(props.conversationId, item.localId)
</script>

<template>
  <!-- Everything under the dashed line is not in the conversation yet: the tint
       bleeds through the scroll area's side padding and down to its bottom edge. -->
  <Transition :css="false" @enter="showTint" @leave="hideTint">
    <section
      v-show="shown"
      class="queued-turns -mx-4 flex flex-col px-4"
      :aria-label="t('chatUi.queue.sectionAria')"
    >
      <!-- The dashed line and the label open and close like a turn; always mounted, so
           a turn queued while they close turns them back from where they are. -->
      <div ref="header" class="-mx-4 flow-root">
        <div
          ref="headerContent"
          class="border-t border-dashed border-muted-foreground/35 px-4 pt-2"
        >
          <p class="text-xs text-ink-2 select-none">{{ t('chatUi.queue.header') }}</p>
          <div
            v-if="chatStore.inboxErrors[conversationId]"
            class="mt-2 flex items-center gap-2 text-xs"
            role="alert"
          >
            <span>{{ chatStore.inboxErrors[conversationId] }}</span>
            <button
              type="button"
              class="shrink-0 underline"
              @click="actions.reconcileQueue(conversationId)"
            >
              {{ t('chatUi.queue.refreshStatus') }}
            </button>
          </div>
        </div>
      </div>
      <TransitionGroup
        tag="ul"
        class="ml-auto flex w-full flex-col items-end"
        :class="USER_BUBBLE_WIDTH_CLASS"
        :css="false"
        @before-enter="entry.beforeEnter"
        @enter="enter"
        @enter-cancelled="entry.cancel"
        @leave="leave"
      >
        <li
          v-for="item in items"
          :key="item.localId"
          class="flow-root w-full"
          :data-queued-inbox-id="item.inboxId"
          :data-queued-local-id="item.localId"
        >
          <div class="flex flex-col items-end pt-1">
            <div
              v-if="item.attachments?.length"
              class="mb-1 flex flex-wrap justify-end gap-1 opacity-70"
            >
              <template v-for="(image, i) in item.attachments" :key="i">
                <img
                  v-if="attachmentSrc(image)"
                  :src="attachmentSrc(image)"
                  :alt="image.name || t('chatUi.queue.queuedImage')"
                  class="h-12 w-12 rounded-md grayscale-[40%]"
                  :class="smallPreviews.has(attachmentSrc(image)) ? 'object-none' : 'object-cover'"
                  @load="onPreviewLoad(attachmentSrc(image), $event)"
                />
                <!-- A picture whose link could not be signed: it is still sent. -->
                <span
                  v-else
                  data-testid="queued-image-missing"
                  class="flex h-12 w-12 items-center justify-center rounded-md bg-fill-1"
                  role="img"
                  :aria-label="image.name || t('chatUi.queue.queuedImage')"
                >
                  <Image :size="16" class="text-ink-3" aria-hidden="true" />
                </span>
              </template>
            </div>
            <div
              v-if="item.text"
              class="queued-turn-bubble bubble-text max-w-full whitespace-pre-wrap break-words rounded-lg rounded-br-sm bg-background/60 px-4 py-2 text-sm text-ink-2 line-clamp-6"
              :class="[
                item.status === 'queued' || item.status === 'delivered' ? '' : 'opacity-60',
                { 'user-bubble-animate': entering.has(item.localId) },
              ]"
              @animationend="finishBubbleEntry($event, item.localId)"
            >
              {{ item.text }}
            </div>
            <p v-if="item.error" class="mt-1 max-w-full text-xs text-destructive" role="alert">
              {{ item.error }}
            </p>
            <p
              v-if="frozenSummary(item)"
              data-testid="queued-turn-meta"
              class="mr-1 mt-1 max-w-full truncate text-meta text-ink-3"
            >
              {{ frozenSummary(item) }}
            </p>
            <div class="mr-1 mt-1 flex items-center justify-end gap-1 text-ink-2">
              <span class="mr-1 text-xs text-ink-2" role="status">
                {{ label(item) }}
              </span>
              <button
                v-if="item.status === 'uncertain'"
                type="button"
                :aria-label="t('chatUi.queue.confirmAria')"
                :title="t('chatUi.queue.confirmTitle')"
                class="grid h-7 w-7 place-items-center rounded-full hover:bg-accent-fill-1"
                @click="actions.retryQueued(conversationId, item.localId)"
              >
                <RefreshCw class="h-3.5 w-3.5" />
              </button>
              <!-- A control with nothing to offer stays in place, disabled, its title saying
                   why: an isolated turn waits for the run to end (the server refuses any
                   other delivery), and a pure-image run has no step to send a turn at. -->
              <button
                type="button"
                :aria-label="t('chatUi.queue.sendNowAria')"
                :title="
                  item.isolated
                    ? isolatedNote
                    : hideSendNow
                      ? imageRunNote
                      : t('chatUi.queue.sendNowTitle')
                "
                class="grid h-7 w-7 place-items-center rounded-full transition-colors hover:bg-accent-fill-1 hover:text-ink disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="!settled(item) || item.isolated || hideSendNow"
                @click="sendNow(item)"
              >
                <Loader2 v-if="item.changing === 'now'" class="h-3.5 w-3.5 animate-spin" />
                <Zap v-else class="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                :aria-label="t('chatUi.queue.deliverRunEnd')"
                :aria-pressed="item.deliver === 'run_end'"
                :title="
                  item.isolated
                    ? isolatedNote
                    : item.deliver === 'run_end'
                      ? t('chatUi.queue.toggleToNextCall')
                      : t('chatUi.queue.toggleToRunEnd')
                "
                class="grid h-7 w-7 place-items-center rounded-full transition-colors hover:text-ink disabled:cursor-not-allowed disabled:opacity-40"
                :class="
                  item.deliver === 'run_end'
                    ? 'bg-accent-fill-1 hover:bg-accent-fill-2 text-ink'
                    : 'hover:bg-accent-fill-1'
                "
                :disabled="!settled(item) || item.isolated"
                @click="toggleRunEnd(item)"
              >
                <ListEnd class="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                :aria-label="t('chatUi.queue.withdrawAria')"
                :title="t('chatUi.queue.withdrawTitle')"
                class="grid h-7 w-7 place-items-center rounded-full transition-colors hover:bg-accent-fill-1 hover:text-ink disabled:cursor-not-allowed disabled:opacity-40"
                :disabled="item.status !== 'queued'"
                @click="withdraw(item)"
              >
                <Loader2
                  v-if="item.status === 'withdrawing' || item.status === 'sending'"
                  class="h-3.5 w-3.5 animate-spin"
                />
                <ArrowDownToLine v-else class="h-3.5 w-3.5" />
              </button>
            </div>
          </div>
        </li>
      </TransitionGroup>
    </section>
  </Transition>
</template>

<style scoped src="./messageBubble/styles/text-entry.css"></style>

<style scoped>
/* A queued turn is a placeholder, not a sent message: it rises into place without
 * the pop's give. Its delivery is the move that lands (useQueuedHandoff). */
.user-bubble-animate {
  animation:
    queued-turn-rise var(--motion-layout-duration) var(--motion-flow-layout) backwards,
    message-surface-fade var(--motion-fade-duration) var(--motion-flow-fade) backwards;
  transform-origin: bottom right;
}
@keyframes queued-turn-rise {
  from {
    transform: scale(0.85) translateY(16px);
  }
}
@media (prefers-reduced-motion: reduce) {
  .user-bubble-animate {
    animation: none;
  }
}

/* A shadow tints below the section without adding scrollable overflow; the clip
 * keeps it from spilling above the dashed line. */
.queued-turns {
  background: var(--fill-1);
  box-shadow: 0 0 0 100vmax var(--fill-1);
  clip-path: inset(0 -100vmax -100vmax -100vmax);
}
</style>
