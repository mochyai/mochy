<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { Pin } from '@/shared/icons'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { Conversation } from '@/features/chat'
import type { ConversationActivity } from '@/features/chat/wire'
import { cn } from '@/shared/lib/utils'
import ModelAvatar from './ModelAvatar.vue'
import LineToggleChip from './LineToggleChip.vue'
import {
  conversationRowHeightRem,
  conversationAgentState,
  conversationTimeClass,
  formatTime,
  nestedConversationRowHeightRem,
} from './conversationListDisplay'
import { conversationTitle, matchedFormerTitle } from '@/features/chat/utils/conversationPreview'
import { resolveAvatarModels } from '@/features/chat/utils/responders'
import { useModelCatalogStore } from '@/features/provider/stores/modelCatalogStore'

const props = defineProps<{
  conversation: Conversation
  activity?: ConversationActivity
  active: boolean
  collapsed: boolean
  compact?: boolean
  skipEnterAnimation: boolean
  enterDelayBase: number
  pinPending: boolean
  pinAnimating: boolean
  pinnedTimeWidth: number
  index: number
  // Who started this sub-agent conversation (subagentStarter).
  starter?: string
  // A branch listed under its line's row: indented, its preview on one line.
  nested?: boolean
  // The time shown, when not its own (a line's row shows the line's newest).
  time?: number
  // A line's row: its branch count. The row keeps the chip's place; the toggle
  // laid over it lives outside the row's button (ChatSidebar).
  line?: { count: number; expanded: boolean }
  // Active sidebar search query; when non-empty, a matched former title is shown.
  searchQuery?: string
}>()
const rowHeightRem = computed(() =>
  props.nested ? nestedConversationRowHeightRem : conversationRowHeightRem(!!props.compact)
)
// A nested row takes the compact avatar whatever the density.
const smallAvatar = computed(() => !!props.compact || !!props.nested)
// One line of text: a compact row, or a nested one, which shows its preview alone.
const oneLine = computed(() => !!props.compact || !!props.nested)
const preview = computed(
  () => props.conversation.lastMessage?.content || t('chatUi.sidebar.noMessagesYet')
)
const formerTitle = computed(() => matchedFormerTitle(props.conversation, props.searchQuery))
const rowTooltip = computed(() => {
  if (props.nested) return preview.value
  const title = conversationTitle(props.conversation)
  if (props.compact && formerTitle.value)
    return t('chatUi.sidebar.formerTitleInline', { title, former: formerTitle.value })
  return props.collapsed || props.compact ? title : undefined
})
const preferences = usePreferenceStore()
const { resolveModelKey } = useModelCatalogStore()
const resolvedAvatars = computed(() =>
  resolveAvatarModels(props.conversation.avatars, resolveModelKey)
)
const showRunningHalo = computed(
  () => !!props.activity?.running && preferences.conversationRunningHalo
)
const showStatus = computed(() =>
  props.activity?.running ? !preferences.conversationRunningHalo : !!props.activity?.has_unread
)
const subagentLabel = computed(() =>
  props.starter
    ? t('chatUi.sidebar.subagentStarter', { starter: props.starter })
    : t('chatUi.sidebar.subagent')
)
const setItemEnterDelay = (el: Element) => {
  if (props.skipEnterAnimation || !window.matchMedia('(max-width: 767.98px)').matches) return
  ;(el as HTMLElement).style.transitionDelay =
    `${props.enterDelayBase + Math.min(props.index * 30, 220)}ms`
}
const clearTransitionDelay = (el: Element) => {
  ;(el as HTMLElement).style.transitionDelay = ''
}
</script>

<template>
  <div
    :class="
      cn(
        'conversation-sidebar-item nav-row swipe-surface group flex items-center rounded-md cursor-pointer sidebar-row-motion',
        collapsed ? 'gap-0 sidebar-row-collapsed' : 'gap-3',
        nested && !collapsed && 'sidebar-row-nested',
        compact && 'sidebar-row-compact',
        active && 'nav-selected'
      )
    "
    :style="{ height: `${rowHeightRem}rem` }"
    :title="rowTooltip"
  >
    <!-- Avatar - 始终保持在左侧固定位置 -->
    <div class="relative flex flex-shrink-0 items-center">
      <div
        class="conversation-avatar"
        :class="{
          'avatar-is-running': showRunningHalo,
          'avatar-is-compact': smallAvatar,
        }"
      >
        <span
          v-if="showRunningHalo"
          class="avatar-running-halo"
          role="status"
          :aria-label="t('chatUi.sidebar.running')"
          :title="t('chatUi.sidebar.running')"
        />
        <div class="conversation-avatar-icon">
          <ModelAvatar
            :avatars="resolvedAvatars"
            :size="smallAvatar ? 'md' : 'sm'"
            :state="conversationAgentState(activity, active)"
          />
        </div>
      </div>
      <Transition name="collapsed-status">
        <div
          v-if="collapsed"
          class="collapsed-conversation-status absolute left-full top-1/2 ml-1 -translate-y-1/2 flex h-3 w-3 items-center justify-center"
        >
          <span
            v-if="showStatus"
            class="flex h-3 w-3 items-center justify-center"
            :title="activity?.running ? t('chatUi.sidebar.running') : t('chatUi.sidebar.unread')"
            :aria-label="
              activity?.running ? t('chatUi.sidebar.running') : t('chatUi.sidebar.unread')
            "
            role="status"
          >
            <svg
              v-if="activity?.running"
              class="h-3 w-3 animate-spin motion-reduce:animate-none"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2.75"
              aria-hidden="true"
            >
              <circle cx="12" cy="12" r="10" class="text-foreground/15" />
              <path d="M12 2a10 10 0 1 0 10 10" class="text-run-ink dark:text-lamp-run" />
            </svg>
            <span v-else class="h-1.5 w-1.5 rounded-full bg-mark" />
          </span>
        </div>
      </Transition>
    </div>

    <!-- Text Content - 收起时隐藏 -->
    <div
      class="conversation-details flex-1 min-w-0 overflow-hidden"
      :inert="collapsed || undefined"
    >
      <Transition
        name="row-detail"
        @before-enter="setItemEnterDelay"
        @after-enter="clearTransitionDelay"
      >
        <div v-if="!collapsed" class="flex items-center gap-2 text-left">
          <p v-if="nested" class="min-w-0 flex-1 truncate text-xs leading-4 text-ink-2">
            {{ preview }}
          </p>
          <div v-else class="min-w-0 flex-1">
            <!-- Over a summary the title is 500 where other list names are 400: in light mode
                 ink and ink-2 differ by about a tenth in stroke darkness, so the weight is what
                 lifts it over that line. A compact row has no summary and stays 400. -->
            <div
              class="flex min-w-0 items-center gap-1.5 text-sm leading-5 text-ink"
              :class="{ 'mb-1 font-medium': !compact }"
            >
              <span
                v-if="conversation.origin"
                class="shrink-0 rounded-sm bg-fill-2 px-1 py-0.5 text-meta font-normal leading-none text-ink-2"
                :title="subagentLabel"
              >
                {{ t('chatUi.sidebar.subagent') }}
              </span>
              <span class="min-w-0 truncate">{{ conversationTitle(conversation) }}</span>
              <span
                v-if="compact && formerTitle"
                class="min-w-0 shrink truncate text-xs font-normal text-ink-3"
              >
                {{ t('chatUi.sidebar.formerTitlePrefix', { former: formerTitle }) }}
              </span>
            </div>
            <p v-if="!compact" class="truncate text-xs leading-4 text-ink-2">
              {{
                formerTitle
                  ? t('chatUi.sidebar.formerTitlePrefix', { former: formerTitle })
                  : preview
              }}
            </p>
          </div>
          <div
            class="conversation-meta shrink-0 text-ink-3 whitespace-nowrap"
            :class="[
              conversationTimeClass,
              oneLine
                ? 'flex items-center gap-1.5'
                : 'grid grid-cols-[auto_auto] grid-rows-[1.25rem_1rem] items-center gap-x-1 gap-y-0.5',
            ]"
          >
            <span
              v-if="showStatus"
              class="flex h-3 w-3 items-center justify-center"
              :class="{
                'col-start-2 row-start-2 justify-self-end': !oneLine && !line,
                'col-start-1 row-start-2 justify-self-end': !oneLine && line,
              }"
              :title="activity?.running ? t('chatUi.sidebar.running') : t('chatUi.sidebar.unread')"
              :aria-label="
                activity?.running ? t('chatUi.sidebar.running') : t('chatUi.sidebar.unread')
              "
              role="status"
            >
              <svg
                v-if="activity?.running"
                class="h-3 w-3 animate-spin motion-reduce:animate-none"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                stroke-width="2.75"
                aria-hidden="true"
              >
                <circle cx="12" cy="12" r="10" class="text-foreground/15" />
                <path d="M12 2a10 10 0 1 0 10 10" class="text-run-ink dark:text-lamp-run" />
              </svg>
              <span v-else class="h-1.5 w-1.5 rounded-full bg-mark" />
            </span>
            <span
              v-if="conversation.pinned"
              class="flex h-3 w-3 text-primary"
              :class="{
                'col-start-1 row-start-1': !oneLine,
                'pin-pending': pinPending,
                'pin-insert': pinAnimating,
              }"
              role="img"
              :aria-label="t('chatUi.sidebar.pinned')"
            >
              <Pin class="conversation-pin h-3 w-3" />
            </span>
            <span
              class="conversation-time"
              :class="{
                'tabular-nums': conversation.pinned,
                'col-start-2 row-start-1 justify-self-end': !oneLine,
              }"
              :style="conversation.pinned ? { minWidth: `${pinnedTimeWidth}px` } : undefined"
              >{{ formatTime(time ?? conversation.updatedAt) }}</span
            >
            <!-- The toggle's place: ChatSidebar lays the real one over it. -->
            <LineToggleChip
              v-if="line"
              class="line-toggle-place invisible"
              :class="{ 'col-start-2 row-start-2 justify-self-end': !oneLine }"
              :branches="line.count"
              :expanded="line.expanded"
              aria-hidden="true"
            />
            <span v-else-if="!oneLine" class="col-start-1 row-start-2 h-4" aria-hidden="true" />
          </div>
        </div>
      </Transition>
    </div>
  </div>
</template>

<style scoped>
.sidebar-row-motion {
  padding-inline: 8px;
  transition:
    padding-inline var(--motion-layout-duration) var(--motion-layout),
    column-gap var(--motion-layout-duration) var(--motion-layout),
    background-color 200ms,
    box-shadow 200ms;
}
.sidebar-row-collapsed {
  padding-inline: 4px 20px;
}
/* Under its line's row: its avatar starts where the row's 32px avatar ends. */
.sidebar-row-nested {
  padding-left: 40px;
}
.collapsed-status-enter-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade) 100ms,
    translate var(--motion-layout-duration) var(--motion-layout);
}
.collapsed-status-leave-active {
  transition:
    opacity 100ms ease,
    translate 200ms ease-in-out;
}
.collapsed-status-enter-from,
.collapsed-status-leave-to {
  opacity: 0;
  translate: 6px 0;
}
@media (prefers-reduced-motion: reduce) {
  .sidebar-row-motion,
  .collapsed-status-enter-active,
  .collapsed-status-leave-active,
  .row-detail-enter-active,
  .row-detail-leave-active {
    transition: none !important;
    transition-delay: 0ms !important;
  }
}

/* Agent and model share one circle, so one ring: diameter - 2 × (ring + 1px gap). */
.conversation-avatar {
  /* 32px - 2 × (2px + 1px) = 26px image. */
  --running-icon-scale: calc(26 / 32);
  --halo-ring-width: 2px;
  position: relative;
  display: grid;
  flex-shrink: 0;
}

.avatar-is-compact {
  /* 24px - 2 × (1.5px + 1px) = 19px image. */
  --running-icon-scale: calc(19 / 24);
  --halo-ring-width: 1.5px;
}

.conversation-avatar-icon {
  position: relative;
  /* Above the halo, so wherever the corner mark meets the ring it covers it. */
  z-index: 2;
  display: grid;
  transform: scale(1);
  transition: transform var(--motion-layout-duration) var(--motion-layout);
}

/* The mark rides the shrink inward but counter-scales about its own centre to stay full-size. */
.conversation-avatar-icon > :deep(.agent-avatar > .agent-mark) {
  transform: scale(1);
  transition: transform var(--motion-layout-duration) var(--motion-layout);
}
.avatar-is-running .conversation-avatar-icon > :deep(.agent-avatar > .agent-mark) {
  transform: scale(calc(1 / var(--running-icon-scale)));
}

.avatar-is-running .conversation-avatar-icon {
  /* Scale the icon within the fixed outer circle; compact rows keep a 1px gap. */
  transform: scale(var(--running-icon-scale));
}

@starting-style {
  .avatar-is-running .conversation-avatar-icon,
  .avatar-is-running .conversation-avatar-icon > :deep(.agent-avatar > .agent-mark) {
    transform: scale(1);
  }
}

.avatar-running-halo {
  /* Running reads in the run lamp's blue in every preset, as the run lamps do. Its glow is the
     one run glow: no elevation, so html.no-shadow keeps it. The small spinners' arcs take the
     deeper run ink of that hue in light instead: the lamp blue falls under 3:1 on the light
     rows, and the spinner, shown only with the halo off, is then what marks the row as running. */
  --halo-color: var(--lamp-run);
  filter: drop-shadow(0 0 3px var(--lamp-run-glow));
  position: absolute;
  inset: 0;
  z-index: 1;
  border-radius: 50%;
  pointer-events: none;
  animation: avatar-halo-orbit 0.85s linear infinite;
}

.avatar-running-halo::after {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
  padding: var(--halo-ring-width);
  background: conic-gradient(
    from 0deg,
    color-mix(in srgb, var(--halo-color) 20%, transparent) 0deg,
    color-mix(in srgb, var(--halo-color) 28%, transparent) 60deg,
    color-mix(in srgb, var(--halo-color) 55%, transparent) 120deg,
    color-mix(in srgb, var(--halo-color) 85%, transparent) 180deg,
    var(--halo-color) 230deg,
    color-mix(in srgb, var(--halo-color) 65%, transparent) 280deg,
    color-mix(in srgb, var(--halo-color) 28%, transparent) 330deg,
    color-mix(in srgb, var(--halo-color) 20%, transparent) 360deg
  );
  -webkit-mask:
    linear-gradient(#fff 0 0) content-box,
    linear-gradient(#fff 0 0);
  -webkit-mask-composite: xor;
  mask-composite: exclude;
}

/* Covered by the open conversation (the list is inert under it): nothing to see. */
[inert] .avatar-running-halo {
  animation-play-state: paused;
}

@keyframes avatar-halo-orbit {
  to {
    transform: rotate(360deg);
  }
}

@media (prefers-reduced-motion: reduce) {
  .avatar-running-halo {
    animation: none;
  }
  .conversation-avatar-icon,
  .conversation-avatar-icon > :deep(.agent-avatar > .agent-mark) {
    transition: none;
  }
}
/* Forced colours drop the ring's gradient and would leave the halo blank: the ring is drawn
   solid in CanvasText, and the run glow, which would tint it, is dropped. */
@media (forced-colors: active) {
  .avatar-running-halo {
    filter: none;
  }
  .avatar-running-halo::after {
    background: CanvasText;
  }
}

/* Hugeicons draws the pin leaning 45° with its needle at the bottom-left. Stand the glyph
   upright about its own centre, so the wrapper's motion below is the original upright one. */
.conversation-pin {
  rotate: -45deg;
}
/* Aim, accelerate into contact, then absorb the impact with a sub-pixel settle.
   The pivot is the upright pin's needle, low on the centre line. */
.pin-pending {
  opacity: 0;
}
.pin-insert {
  transform-origin: 50% 94%;
  animation: pin-insert 360ms both;
}
@keyframes pin-insert {
  0% {
    opacity: 0;
    transform: translateY(-4px) rotate(-35deg);
    animation-timing-function: cubic-bezier(0.2, 0, 0.2, 1);
  }
  /* Reveal the tilted silhouette before rotating so the turn is perceptible. */
  15% {
    opacity: 1;
    transform: translateY(-4px) rotate(-35deg);
    animation-timing-function: cubic-bezier(0.4, 0, 0.2, 1);
  }
  55% {
    opacity: 1;
    transform: translateY(-3px) rotate(0deg);
    animation-timing-function: cubic-bezier(0.45, 0, 0.8, 0.45);
  }
  78% {
    transform: translateY(1px) scale(1.05, 0.9);
    animation-timing-function: cubic-bezier(0.4, 0, 0.2, 1);
  }
  90% {
    transform: translateY(-0.5px) scale(0.99, 1.02);
    animation-timing-function: cubic-bezier(0.2, 0, 0.2, 1);
  }
  100% {
    opacity: 1;
    transform: translateY(0) rotate(0deg) scale(1);
  }
}
@media (prefers-reduced-motion: reduce) {
  .pin-insert {
    animation: none;
  }
}

/* Transition for text content */
.row-detail-enter-active,
.row-detail-leave-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-layout-duration) var(--motion-layout);
}

.row-detail-enter-from {
  opacity: 0;
  transform: translateX(-10px);
}

.row-detail-leave-to {
  opacity: 0;
  transform: translateX(-10px);
}

.row-detail-enter-to,
.row-detail-leave-from {
  opacity: 1;
  transform: translateX(0);
}
</style>
