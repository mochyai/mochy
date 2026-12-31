<script setup lang="ts">
import { useDeploymentUI } from '@/extensions/ui'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { t as tr } from '@/shared/i18n'
import { ChevronRight } from '@/shared/icons'
import Collapse from '@/shared/ui/Collapse.vue'
import ChannelPicker from './ChannelPicker.vue'
import TroubleAttempts from './TroubleAttempts.vue'
import type { RunTroubleAction } from './runTrouble'
import { isActiveTrouble } from '@/features/chat/composables/runTroubleState'
import type { RunTrouble } from '@/features/chat/types'
import type { RouteHop } from '@/features/provider/types'

// What went wrong on a reply's request path, in the line of the channel-switch
// hint under the reply: a gray status, the newest error under it in red, and
// what the user can do about it. One element changes state in place: retrying →
// switched / recovered, or → stopped. While it retries the user may go on
// ahead of it; once it stopped the way on is theirs, and its first button
// stands out.
export type { RunTroubleAction } from './runTrouble'

// actionable: the line belongs to the run the page can act on now (else it
// shows no buttons). channels: the reply's model's channels, for picking one.
const props = defineProps<{
  trouble: RunTrouble
  actionable?: boolean
  channels: () => Promise<RouteHop[]>
}>()
const emit = defineEmits<{ action: [action: RunTroubleAction, channel?: string] }>()

// The countdown ticks until the retry starts; the call itself shows none.
const now = ref(Date.now())
let timer: ReturnType<typeof setInterval> | undefined
watch(
  () => props.trouble.nextAt,
  (at) => {
    clearInterval(timer)
    now.value = Date.now()
    if (!at || at <= now.value) return
    timer = setInterval(() => {
      now.value = Date.now()
      if (now.value >= at) clearInterval(timer)
    }, 250)
  },
  { immediate: true }
)
onBeforeUnmount(() => clearInterval(timer))

const ui = useDeploymentUI()
const count = computed(() => props.trouble.attempts.length)
const live = computed(() => props.trouble.state === 'retrying')
const active = computed(() => isActiveTrouble(props.trouble))
const stopped = computed(() => props.trouble.state === 'stopped')
// The phrase changes with the state and the retry; it crossfades. The countdown
// ticks beside it without one.
const title = computed(() => {
  const t = props.trouble
  if (t.state === 'retrying' && t.machine === 'waiting') return tr('chatUi.trouble.machineWaiting')
  if (t.slowTtftSec !== undefined)
    return t.slowTtftSec > 0
      ? tr('chatUi.trouble.slowTtftSec', { sec: t.slowTtftSec })
      : tr('chatUi.trouble.slowTtft')
  switch (t.state) {
    case 'retrying':
      if (t.machine === 'reconnected') return tr('chatUi.trouble.machineReconnected')
      return tr('chatUi.trouble.retryingCount', {
        retry: t.retry ?? 0,
        max: t.maxRetries ?? 0,
      })
    case 'switched': {
      const from = t.from || tr('chat.trouble.previousChannel')
      const channel = t.channel || tr('chat.trouble.defaultChannel')
      if (t.switchReason === 'slow_ttft')
        return tr('chatUi.trouble.switchedSlowTtft', { from, channel })
      if (t.switchReason === 'first_frame_timeout')
        return tr('chatUi.trouble.switchedTimeout', { from, channel })
      return tr('chatUi.trouble.switched', { from, channel })
    }
    case 'recovered':
      return t.machine && !count.value
        ? tr('chatUi.trouble.recoveredMachine')
        : tr('chatUi.trouble.recoveredRetries', { count: count.value })
    default:
      // How the run stopped, as the server said: waiting for the user to switch
      // from the channel that failed, or every channel failed. Else any error.
      if (t.stop === 'channel_failed')
        return tr('chatUi.trouble.stoppedChannel', {
          channel: t.channel || tr('chat.trouble.defaultChannel'),
        })
      if (t.stop === 'all_channels_failed') return tr('chatUi.trouble.stoppedAllChannels')
      return tr('chatUi.trouble.stoppedGeneric')
  }
})
const left = computed(() => {
  const ms = live.value && props.trouble.nextAt ? props.trouble.nextAt - now.value : 0
  return ms > 0 ? Math.ceil(ms / 1000) : 0
})

// While it retries or waits for the user the newest error shows; once past it,
// none. The chevron shows them all, and folds back to that; a new state starts
// folded.
const expanded = ref(false)
watch(
  () => props.trouble.state,
  () => (expanded.value = false)
)
const shown = computed(() => live.value || stopped.value)
const toggleable = computed(() => (shown.value ? count.value > 1 : count.value > 0))

// Retrying: go to the next channel now, or to one picked. Stopped waiting for
// the user to switch: the same, or this channel once more. Stopped otherwise:
// continue, or see to the channels.
type Buttons = { next?: RunTroubleAction; pick?: boolean; rest: [RunTroubleAction, string][] }
const buttons = computed<Buttons | null>(() => {
  const t = props.trouble
  if (!props.actionable) return null
  if (active.value) return t.switchable ? { next: 'switch-now', pick: true, rest: [] } : null
  if (!stopped.value) return null
  if (t.stop === 'channel_failed')
    return {
      next: 'switch-continue',
      pick: true,
      rest: [['continue', tr('chatUi.trouble.retryCurrentChannel')]],
    }
  return {
    rest: [
      ['continue', tr('chatUi.trouble.continue')],
      ['open-channels', tr('chatUi.trouble.openChannels')],
    ],
  }
})
const failed = computed(() => [...new Set(props.trouble.attempts.map((a) => a.channel))])
// The list closes once the line stops offering it (its buttons fold away while
// it closes), and a pick that lands after asks for nothing.
const picker = ref<InstanceType<typeof ChannelPicker>>()
watch(
  () => buttons.value?.pick,
  (pick) => !pick && picker.value?.close()
)
const pickChannel = (channel: string) => {
  const next = buttons.value?.next
  if (buttons.value?.pick && next) emit('action', next, channel)
}
const pill =
  'inline-flex h-6 items-center rounded-full px-2.5 text-xs whitespace-nowrap transition-colors'
const strong = 'bg-foreground text-background hover:opacity-90'
const soft = 'bg-fill-1 text-ink hover:bg-fill-2'
</script>

<template>
  <div data-message-chrome data-run-trouble class="ml-1 mt-1 w-[95%] min-w-0 text-xs break-words">
    <div class="trouble-part text-ink-3" style="--part: 0">
      <span class="relative inline-block">
        <Transition name="trouble-phrase">
          <span :key="title" class="inline-block">
            <span :class="active ? 'animate-pulse motion-reduce:animate-none' : ''">{{
              title
            }}</span>
          </span>
        </Transition>
      </span>
      <span v-if="left" class="tabular-nums"> · {{ left }}s</span>
      <button
        v-if="toggleable"
        type="button"
        class="ml-1 hover:text-ink"
        :aria-label="
          expanded ? tr('chatUi.trouble.collapseErrors') : tr('chatUi.trouble.expandErrors')
        "
        :aria-expanded="expanded"
        @click="expanded = !expanded"
      >
        <ChevronRight
          class="inline w-3 h-3 -mt-px transition-transform ease-layout duration-(--motion-layout-duration)"
          :class="expanded ? 'rotate-90' : ''"
        />
      </button>
    </div>
    <Collapse class="trouble-part" style="--part: 1" :open="(shown || expanded) && count > 0">
      <TroubleAttempts class="mt-0.5" :attempts="trouble.attempts" :fold="!expanded" />
    </Collapse>
    <Collapse class="trouble-part" style="--part: 2" :open="!!buttons" :hold="buttons" lazy>
      <template #default="{ held }">
        <div v-if="held" class="pt-1.5 flex flex-wrap items-center gap-1.5">
          <button
            v-if="held.next"
            type="button"
            :class="[pill, stopped ? strong : soft]"
            @click="emit('action', held.next)"
          >
            {{
              held.next === 'switch-now'
                ? tr('chatUi.trouble.switchNow')
                : tr('chatUi.trouble.switchNext')
            }}
          </button>
          <button
            v-for="[id, label] in held.rest"
            :key="id"
            type="button"
            :class="[pill, !held.next && id === 'continue' ? strong : soft]"
            @click="emit('action', id)"
          >
            {{ label }}
          </button>
          <component
            :is="ui.runActions"
            v-if="ui?.runActions"
            :class="[pill, soft]"
            :trouble="trouble"
          />
          <ChannelPicker
            v-if="held.pick"
            ref="picker"
            :load="channels"
            :current="trouble.channel"
            :current-id="trouble.channelId"
            :failed="failed"
            @pick="pickChannel"
          />
        </div>
      </template>
    </Collapse>
  </div>
</template>

<style scoped>
/* A line that comes while the reply streams (its row marked data-trouble-enter):
   as its row opens, each part slides down into place from the reply above, one
   after another (50ms apart, as list rows); in history it is just there. */
[data-trouble-enter] .trouble-part {
  animation:
    trouble-part-in var(--motion-pop-duration) var(--motion-pop) backwards,
    trouble-part-fade var(--motion-fade-duration) var(--motion-fade) backwards;
  animation-delay: calc(var(--part) * 50ms);
}
@keyframes trouble-part-in {
  from {
    transform: translateY(-8px);
  }
}
@keyframes trouble-part-fade {
  from {
    opacity: 0;
  }
}
@media (prefers-reduced-motion: reduce) {
  [data-trouble-enter] .trouble-part {
    animation: none;
  }
}
/* As the run row's phrases: the words that go leave the flow where they were,
   the new ones fade in in their place. */
.trouble-phrase-enter-active {
  transition: opacity var(--motion-layout-duration) var(--motion-layout);
}
.trouble-phrase-leave-active {
  position: absolute;
  inset: 0 auto auto 0;
  white-space: nowrap;
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.trouble-phrase-enter-from,
.trouble-phrase-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .trouble-phrase-enter-active,
  .trouble-phrase-leave-active {
    transition: none;
  }
}
</style>
