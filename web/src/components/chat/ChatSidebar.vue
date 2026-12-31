<script setup lang="ts">
import { ref, computed, watch, nextTick, onMounted, onBeforeUnmount } from 'vue'
import { storeToRefs } from 'pinia'
import { t } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { PanelLeft, Search, Plus, Loader2 } from '@/shared/icons'
import { usePullToRefresh } from '@/shared/composables/usePullToRefresh'
import type { ActivityFeedState } from '@/features/chat/composables/useConversationActivity'
import { useVirtualizer } from '@tanstack/vue-virtual'
import type { Conversation } from '@/features/chat'
import type { ConversationActivity } from '@/features/chat/wire'
import { useSidebarLoadMore } from '@/features/chat/composables/useSidebarLoadMore'
import { useSidebarSearch } from '@/features/chat/composables/useSidebarSearch'
import ConversationSidebarItem from './ConversationSidebarItem.vue'
import LineToggleChip from './LineToggleChip.vue'
import {
  buildSidebarListItems,
  buildSidebarRows,
  collapsedConversationSidebarWidth,
  compareConversationOrder,
  computePinnedGroups,
  conversationRowGapRem,
  conversationRowHeightRem,
  conversationTimeClass,
  nestedConversationRowHeightRem,
  subagentStarter,
  formatTime,
  type SidebarListItem,
  type SidebarRowPlace,
} from './conversationListDisplay'
import SwipeConversationRow from './SwipeConversationRow.vue'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import { springValue, type SpringValue } from '@/shared/motion/springValue'
import { SHELL_CHROME } from '@/shared/theme/shell'

const props = withDefaults(
  defineProps<{
    conversations: Conversation[]
    // Run state per entry id (chatStore.activities), the one copy of it.
    activities: Record<string, ConversationActivity>
    activeId: string | null
    collapsed?: boolean
    actionPendingId?: string | null
    // When true, the list appears at its end-state with no enter transition/stagger.
    // Used for a native gesture back, where iOS already animated the page snapshot —
    // a second reveal here would flicker. See ChatLayout's instantBack.
    skipEnterAnimation?: boolean
    // Base delay (ms) before list items start their stagger. On mobile this is the
    // slide-in duration so items only begin animating once the panel has arrived —
    // before that the panel shows the expanded-but-empty skeleton (no icon state).
    enterDelayBase?: number
    // The list header offers the hide toggle (desktop, beside an open conversation).
    collapsible?: boolean
    // The account feed the list follows: its state shows beside the title. Given sync
    // (the phone list), a pull from the top reconnects it; it resolves on the snapshot.
    feedState?: ActivityFeedState
    sync?: () => Promise<void>
  }>(),
  {
    collapsed: false,
    skipEnterAnimation: false,
    enterDelayBase: 80,
    feedState: 'live',
    sync: undefined,
  }
)

const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'create'): void
  (e: 'pin', id: string, pinned: boolean): void
  (e: 'read', id: string, read: boolean): void
  (e: 'delete', id: string): void
  (e: 'hide'): void
}>()

const chatStore = useChatStore()
const { conversationListCompact, hideSubagentConversations: hideSubagents } =
  storeToRefs(usePreferenceStore())
// The rail's header content box (its footprint less the shell chrome and the 16px
// header insets). The rail centres its buttons in it by a fixed offset: one taken
// from the list's live width would bulge past its end while that width shrinks.
const railStyle = computed(() => ({
  '--rail-inner': `${collapsedConversationSidebarWidth(conversationListCompact.value) - SHELL_CHROME - 32}px`,
}))
const searchQuery = ref('')
const openRowId = ref<string | null>(null)
watch([searchQuery, hideSubagents, () => props.collapsed, conversationListCompact], () => {
  openRowId.value = null
})
// The open conversation stays listed even when sub-agent conversations are hidden.
const sortedConversations = computed(() =>
  props.conversations
    .filter((c) => !hideSubagents.value || !c.origin || c.id === props.activeId)
    .sort((a, b) => compareConversationOrder(a, b, a.updatedAt, b.updatedAt))
)

const starter = (c: Conversation) =>
  c.origin ? subagentStarter(c, props.conversations) : undefined

const search = useSidebarSearch({
  query: searchQuery,
  collapsed: () => props.collapsed,
  hideSubagents,
  activeId: () => props.activeId,
  feedState: () => props.feedState,
})
const searching = search.searching
const activeActivities = computed(() =>
  searching.value ? { ...search.resultActivities.value, ...props.activities } : props.activities
)
const selectConversationRow = (id: string) => {
  if (searching.value) search.selectResult(id)
  emit('select', id)
}
const expandedLines = ref(new Set<string>())
const toggleLine = (key: string) => {
  const next = new Set(expandedLines.value)
  if (!next.delete(key)) next.add(key)
  expandedLines.value = next
}
const linedRows = computed(() =>
  buildSidebarRows({
    searching: searching.value,
    searchResults: search.results.value,
    sortedConversations: sortedConversations.value,
    activities: props.activities,
    activeId: props.activeId,
    collapsed: props.collapsed,
    expandedLines: expandedLines.value,
  })
)
const visibleConversations = computed(() => linedRows.value.rows)
const placeOf = (c: Conversation): SidebarRowPlace =>
  linedRows.value.places.get(c.id) ?? { nested: false, underPin: !!c.pinned, time: c.updatedAt }
// Keep a deleted row in its original slot until its exit finishes.
const leavingRows = ref<{ conversation: Conversation; index: number }[]>([])
const displayedConversations = computed(() => {
  const rows = [...visibleConversations.value]
  for (const { conversation, index } of [...leavingRows.value].sort((a, b) => a.index - b.index)) {
    if (!rows.some((row) => row.id === conversation.id)) rows.splice(index, 0, conversation)
  }
  return rows
})
const leavingIds = computed(
  () => new Set(leavingRows.value.map(({ conversation }) => conversation.id))
)

const listItems = computed(() => buildSidebarListItems(displayedConversations.value, placeOf))
const pendingPinIds = ref(new Set<string>())
const pinAnimationIds = ref(new Set<string>())
const pinTimers = new Map<string, ReturnType<typeof setTimeout>>()
const playPinAnimation = (id: string) => {
  if (!pendingPinIds.value.delete(id)) return
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
  pinAnimationIds.value.add(id)
  pinTimers.set(
    id,
    setTimeout(() => {
      pinAnimationIds.value.delete(id)
      pinTimers.delete(id)
    }, 400)
  )
}
const exitAnimations = new Set<Animation>()
const listElement = ref<HTMLElement | null>(null)
// A manual pull shows a spinner above the list; an automatic reconnect shows inline status
// beside the title (only when it takes longer than 1s, to avoid flicker).
const manualSyncing = ref(false)
const { pulling: pullActive } = usePullToRefresh(listElement, async () => {
  if (manualSyncing.value || !props.sync) return
  manualSyncing.value = true
  try {
    await props.sync()
  } finally {
    manualSyncing.value = false
  }
})
const feedStatus = computed(() => {
  if (manualSyncing.value) return undefined
  return props.feedState === 'offline'
    ? { kind: 'offline', label: t('chatUi.sidebar.offline') }
    : props.feedState !== 'live'
      ? { kind: 'syncing', label: t('chatUi.sidebar.syncing') }
      : undefined
})
// A reordered row glides from where it was on the layout spring. A reorder during a
// glide bends it from where the row is on screen, keeping its speed.
const glides = new Map<string, { row: HTMLElement; spring: SpringValue }>()
const glideOffset = (key: string, row: HTMLElement) => {
  const glide = glides.get(key)
  return glide?.row === row ? glide.spring.state().at : 0
}
const glide = (key: string, row: HTMLElement, from: number) => {
  let entry = glides.get(key)
  if (entry?.row !== row) {
    entry?.spring.stop()
    const spring = springValue((y) => (row.style.transform = y ? `translateY(${y}px)` : ''), {
      motion: 'layout',
      onRest: () => {
        glides.delete(key)
        row.style.transform = ''
        playPinAnimation(key)
      },
    })
    glides.set(key, (entry = { row, spring }))
  }
  // `from` is measured against the new layout; a running glide keeps its speed.
  entry.spring.to(0, { from })
}
let reorderVersion = 0
onBeforeUnmount(() => {
  reorderVersion++
  for (const { spring } of glides.values()) spring.stop()
  for (const spring of plateSprings) spring.stop()
  for (const timer of pinTimers.values()) clearTimeout(timer)
  for (const animation of exitAnimations) animation.cancel()
})

watch(
  () => ({
    searching: searching.value,
    items: visibleConversations.value.map((conversation) => ({
      conversation,
      pinned: !!conversation.pinned,
    })),
  }),
  async ({ searching: isSearching, items: next }, { searching: wasSearching, items: previous }) => {
    const pinnedIds = new Set(
      next.filter(({ pinned }) => pinned).map(({ conversation }) => conversation.id)
    )
    for (const id of new Set([...pendingPinIds.value, ...pinAnimationIds.value])) {
      if (pinnedIds.has(id)) continue
      pendingPinIds.value.delete(id)
      pinAnimationIds.value.delete(id)
      clearTimeout(pinTimers.get(id))
      pinTimers.delete(id)
    }
    if (!listElement.value || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    const previousPins = new Map(
      previous.map(({ conversation, pinned }) => [conversation.id, pinned])
    )
    for (const { conversation, pinned } of next) {
      if (!pinned || previousPins.get(conversation.id) !== false) continue
      const id = conversation.id
      clearTimeout(pinTimers.get(id))
      pinAnimationIds.value.delete(id)
      // Reserve the icon's space, but reveal it only once this row settles.
      pendingPinIds.value.add(id)
    }
    // Search results come from the server and may live outside `props.conversations`:
    // never treat search transitions as row deletions.
    if (isSearching || wasSearching) return
    // Only rows removed from the data leave animated: not filtered ones, nor a spent draft's,
    // nor one that only left the loaded window.
    const listed = new Set(props.conversations.map(({ id }) => id))
    const removed = previous.flatMap(({ conversation }, index) =>
      listed.has(conversation.id) ||
      leavingIds.value.has(conversation.id) ||
      conversation.draft ||
      !chatStore.leftData(conversation)
        ? []
        : [{ conversation, index }]
    )
    if (!removed.length) return
    leavingRows.value.push(...removed)
    await nextTick()
    for (const { conversation } of removed) {
      const row = Array.from(
        listElement.value?.querySelectorAll<HTMLElement>('[data-conversation-id]') ?? []
      ).find((element) => element.dataset.conversationId === conversation.id)
      if (!row) {
        leavingRows.value = leavingRows.value.filter(
          (item) => item.conversation.id !== conversation.id
        )
        continue
      }
      const animation = row.animate(
        [
          { translate: '0px 0px', opacity: 1 },
          { translate: `${-row.offsetWidth - 16}px 0px`, opacity: 0 },
        ],
        { duration: 180, easing: 'cubic-bezier(0.4, 0, 1, 1)', fill: 'forwards' }
      )
      exitAnimations.add(animation)
      animation.onfinish = () => {
        leavingRows.value = leavingRows.value.filter(
          (item) => item.conversation.id !== conversation.id
        )
        // Keep the final invisible frame until Vue removes the row.
        void nextTick(() => {
          exitAnimations.delete(animation)
          animation.cancel()
        })
      }
    }
  }
)

// Rows can change pinned groups, so measure by key across both groups; day rules glide too.
// Animate the outer row; horizontal swipe motion remains on the inner track.
watch(
  () => displayedConversations.value.map(({ id, pinned }) => ({ id, pinned: !!pinned })),
  async (next, previous) => {
    const previousPins = new Map(previous.map(({ id, pinned }) => [id, pinned]))
    const pinChanged = next.some(
      ({ id, pinned }) => previousPins.has(id) && previousPins.get(id) !== pinned
    )
    const nextIds = new Set(next.map(({ id }) => id))
    const rowRemoved = previous.some(({ id }) => !nextIds.has(id))
    if (!pinChanged && !rowRemoved) return
    const list = listElement.value
    if (!list || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    const version = ++reorderVersion
    const positions = new Map<string, number>()
    for (const row of list.querySelectorAll<HTMLElement>('[data-flip-key]')) {
      const key = row.dataset.flipKey
      if (key !== undefined) positions.set(key, row.getBoundingClientRect().top)
    }
    const plates = platesOnScreen()
    await nextTick()
    if (version !== reorderVersion || listElement.value !== list) return
    glidePlates(plates)
    const mountedIds = new Set<string>()
    for (const row of list.querySelectorAll<HTMLElement>('[data-flip-key]')) {
      const key = row.dataset.flipKey
      if (key === undefined) continue
      mountedIds.add(key)
      const previousTop = positions.get(key)
      // Scrolled into the window by the reorder: nothing to glide from.
      if (previousTop === undefined) {
        playPinAnimation(key)
        continue
      }
      // Where the row now sits, without the glide it may still carry.
      const distance = previousTop - (row.getBoundingClientRect().top - glideOffset(key, row))
      if (Math.abs(distance) < 1 && !glides.get(key)?.spring.running) {
        playPinAnimation(key)
        continue
      }
      glide(key, row, distance)
    }
    // A pinned row that landed outside the window reveals its icon without animation.
    for (const id of pendingPinIds.value) if (!mountedIds.has(id)) pendingPinIds.value.delete(id)
  }
)

// Only rows near the viewport are mounted: with hundreds of sessions a full render costs
// cold-start time and resident memory (a bigger footprint gets the backgrounded PWA evicted
// sooner). Rows render the fixed height from conversationRowHeightRem (collapsed keeps it) and
// day rules a fixed RULE_SIZE, so the estimate is exact and no per-row measuring is needed.
const rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16
const rowGap = rem * conversationRowGapRem
const rowSize = computed(() => rem * conversationRowHeightRem(conversationListCompact.value))
// The prototype rule: 12px above the 16px label, 4px below it.
const RULE_SIZE = 32
const nestedRowSize = rem * nestedConversationRowHeightRem
const itemSize = (item: SidebarListItem | undefined) =>
  item?.kind === 'rule' ? RULE_SIZE : item?.place.nested ? nestedRowSize : rowSize.value
const virtualizer = useVirtualizer(
  computed(() => ({
    count: listItems.value.length,
    getScrollElement: () => listElement.value,
    estimateSize: (index: number) => itemSize(listItems.value[index]),
    gap: rowGap,
    overscan: 6,
    getItemKey: (index: number) => listItems.value[index]?.key ?? index,
  }))
)
const virtualItems = computed(() =>
  virtualizer.value.getVirtualItems().flatMap(({ index, start }) => {
    const item = listItems.value[index]
    return item ? [{ item, index, start, onPlate: item.kind === 'row' && item.place.underPin }] : []
  })
)
// Sizes are cached per key, so a row-height change must invalidate them.
watch(rowSize, () => virtualizer.value.measure())
watch([searchQuery, hideSubagents], () => virtualizer.value.scrollToOffset(0))
const { loadingMoreSessions, onListScroll } = useSidebarLoadMore({
  listElement,
  collapsed: () => props.collapsed,
  searching,
  itemCount: () => listItems.value.length,
  conversationCount: () => props.conversations.length,
  totalSize: () => virtualizer.value.getTotalSize(),
  lastVisibleIndex: () => virtualItems.value.at(-1)?.index ?? -1,
})
// Start the expand stagger at the top visible row. Snapshot it on toggle so scrolling
// doesn't change every mounted row's prop and re-render it.
const staggerStart = ref(0)
watch(
  () => props.collapsed,
  () => {
    staggerStart.value = virtualizer.value.range?.startIndex ?? 0
  }
)

// Rows are absolutely positioned, so each run of consecutive pinned rows gets one
// background box spanning the run (gaps included) behind the rows, mounted or not.
const pinnedGroups = computed(() => computePinnedGroups(listItems.value, itemSize, rowGap))
// A plate's top and height glide with the rows a reorder moves in or out of it (the
// same spring, started on the same frame). At rest it follows pinnedGroups.
type Plate = { top: number; height: number }
const plateMotion = ref<(Plate | null)[]>([])
const plateSprings: SpringValue[] = []
const plateAt = (index: number, group: Plate): Plate => plateMotion.value[index] ?? group
// Read before the reorder renders: pinnedGroups already holds the new layout.
const platesOnScreen = (): Plate[] => {
  const list = listElement.value?.firstElementChild
  if (!list) return []
  const origin = list.getBoundingClientRect().top
  return Array.from(list.querySelectorAll<HTMLElement>(':scope > .pinned-conversations'), (el) => {
    const r = el.getBoundingClientRect()
    return { top: r.top - origin, height: r.height }
  })
}
const plateSpring = (index: number, side: keyof Plate) => {
  const at = index * 2 + (side === 'top' ? 0 : 1)
  return (plateSprings[at] ??= springValue(
    (value) => {
      const plate = plateMotion.value[index]
      if (plate) plateMotion.value[index] = { ...plate, [side]: value }
    },
    {
      motion: 'layout',
      onRest: () => {
        // at is always index*2 (even for top) or index*2+1 (odd for height).
        // Flip to the partner slot: toggle the last bit, which is safe because every
        // even index's partner is the next slot and vice versa.
        const other = plateSprings[at % 2 === 0 ? at + 1 : at - 1]
        if (!other?.running) plateMotion.value[index] = null
      },
    }
  ))
}
const glidePlates = (previous: Plate[]) => {
  pinnedGroups.value.forEach((target, index) => {
    const from = previous[index]
    if (!from) return
    if (Math.abs(from.top - target.top) < 1 && Math.abs(from.height - target.height) < 1) return
    plateMotion.value[index] ??= { ...from }
    for (const side of ['top', 'height'] as const) {
      const spring = plateSpring(index, side)
      if (spring.running || Math.abs(from[side] - target[side]) >= 1)
        spring.to(target[side], spring.running ? {} : { from: from[side] })
    }
  })
}

// Size the time column to the actual pinned labels, with no fixed safety padding.
const pinnedTimeMeasure = ref<HTMLElement | null>(null)
const pinnedTimeWidth = ref(0)
const pinnedTimeLabels = computed(() =>
  displayedConversations.value
    .filter((conversation) => conversation.pinned)
    .map((conversation) => formatTime(placeOf(conversation).time))
)
let pinnedTimeObserver: ResizeObserver | undefined
onMounted(() => {
  const measure = pinnedTimeMeasure.value
  if (!measure) return
  const updateWidth = () => {
    pinnedTimeWidth.value = Math.ceil(measure.getBoundingClientRect().width)
  }
  pinnedTimeObserver = new ResizeObserver(updateWidth)
  pinnedTimeObserver.observe(measure)
  updateWidth()
})
onBeforeUnmount(() => pinnedTimeObserver?.disconnect())
</script>

<template>
  <div
    class="chat-sidebar flex flex-col h-full workspace-material relative workspace-material-mobile-flat workspace-material-desktop-bare"
    :class="{ 'skip-enter': skipEnterAnimation, 'sidebar-is-collapsed': collapsed }"
    :style="railStyle"
  >
    <!-- Header -->
    <div class="sidebar-header flex-shrink-0">
      <div class="sidebar-header-actions relative">
        <h2
          class="sidebar-heading absolute flex items-baseline gap-2"
          :aria-hidden="collapsed || undefined"
        >
          {{ t('chatUi.sidebar.title') }}
          <span
            v-if="feedStatus"
            class="sidebar-feed-status"
            :class="`is-${feedStatus.kind}`"
            role="status"
          >
            <Loader2
              v-if="feedStatus.kind !== 'offline'"
              class="sidebar-feed-spinner"
              aria-hidden="true"
            />
            <span>{{ feedStatus.label }}</span>
          </span>
        </h2>
        <button
          v-if="collapsible && !collapsed"
          type="button"
          class="sidebar-toggle absolute"
          :title="t('chatUi.sidebar.hideList')"
          :aria-label="t('chatUi.sidebar.hideList')"
          @click="emit('hide')"
        >
          <PanelLeft aria-hidden="true" />
        </button>
        <button
          type="button"
          class="sidebar-create absolute"
          :title="t('chatUi.sidebar.newChat')"
          :aria-label="t('chatUi.sidebar.newChat')"
          @click="emit('create')"
        >
          <Plus aria-hidden="true" />
        </button>
      </div>
      <div class="sidebar-search relative">
        <input
          v-model="searchQuery"
          type="text"
          role="searchbox"
          :placeholder="t('chatUi.sidebar.searchPlaceholder')"
          :aria-label="t('chatUi.sidebar.searchPlaceholder')"
          :aria-hidden="collapsed || undefined"
          :tabindex="collapsed ? -1 : 0"
          :inert="collapsed || undefined"
          class="sidebar-search-input surface-input w-full h-full pl-9 pr-4 py-2 rounded-md text-sm placeholder:text-ink-3"
        />
        <button
          v-if="collapsed"
          type="button"
          class="absolute inset-0 rounded-md hover:bg-fill-1"
          :title="t('chatUi.sidebar.search')"
          :aria-label="t('chatUi.sidebar.search')"
        />
        <Search
          class="sidebar-search-icon absolute top-1/2 -translate-y-1/2 w-4 h-4 text-ink-3 pointer-events-none"
          aria-hidden="true"
        />
      </div>
    </div>

    <span
      ref="pinnedTimeMeasure"
      aria-hidden="true"
      class="pointer-events-none invisible absolute left-0 top-0 w-max whitespace-nowrap tabular-nums"
      :class="conversationTimeClass"
    >
      <span v-for="(label, index) in pinnedTimeLabels" :key="index" class="block">{{ label }}</span>
    </span>

    <!-- Manual refresh indicator: a spinner that appears above the list and takes space. -->
    <transition name="manual-refresh">
      <div
        v-if="manualSyncing || pullActive"
        class="manual-refresh-slot"
        role="status"
        aria-live="polite"
      >
        <Loader2 class="manual-refresh-spinner" aria-hidden="true" />
        <span class="sr-only">{{
          manualSyncing ? t('chatUi.sidebar.refreshing') : t('chatUi.sidebar.pullToRefresh')
        }}</span>
      </div>
    </transition>

    <!-- List -->
    <div
      ref="listElement"
      data-testid="sidebar-scroll-list"
      :class="[
        'sidebar-list-motion sidebar-list-bare flex-1 overflow-y-auto pb-[calc(env(safe-area-inset-bottom)+var(--mobile-nav-clearance))] md:pb-2',
        collapsed ? 'px-0.5' : 'px-2 md:px-0',
      ]"
      @scroll.passive="onListScroll"
    >
      <div class="relative" :style="{ height: `${virtualizer.getTotalSize()}px` }">
        <div
          v-for="(group, groupIndex) in pinnedGroups"
          :key="group.key"
          class="pinned-conversations absolute inset-x-0 top-0 rounded-md bg-fill-1"
          :style="{
            transform: `translateY(${plateAt(groupIndex, group).top}px)`,
            height: `${plateAt(groupIndex, group).height}px`,
          }"
        />
        <!-- Position on a wrapper: FLIP and exit animate the row itself. -->
        <div
          v-for="{ item, index, start, onPlate } in virtualItems"
          :key="item.key"
          :class="['absolute inset-x-0 top-0', { '[--ink-3:var(--ink-2)]': onPlate }]"
          :style="{ transform: `translateY(${start}px)` }"
        >
          <div
            v-if="item.kind === 'rule'"
            :data-flip-key="item.key"
            class="sidebar-day-rule flex items-center gap-2 px-2 pt-3 pb-1 text-xs text-ink-3"
            :style="{ height: `${RULE_SIZE}px` }"
          >
            <span class="sidebar-day-rule-label">{{ item.label }}</span>
            <span class="sidebar-day-rule-line" aria-hidden="true" />
          </div>
          <SwipeConversationRow
            v-else
            :data-conversation-id="item.conversation.id"
            :data-flip-key="item.key"
            :inert="leavingIds.has(item.conversation.id)"
            :aria-hidden="leavingIds.has(item.conversation.id) || undefined"
            :open="openRowId === item.conversation.id"
            :pinned="!!item.conversation.pinned"
            :compact="conversationListCompact || item.place.nested"
            :unread="!!activeActivities[item.conversation.id]?.has_unread"
            :disabled="
              collapsed ||
              isEphemeralConversationId(item.conversation.id) ||
              !!item.conversation.draft
            "
            :busy="!!actionPendingId"
            @update:open="(open: boolean) => (openRowId = open ? item.conversation.id : null)"
            @select="selectConversationRow(item.conversation.id)"
            @pin="emit('pin', item.conversation.id, !item.conversation.pinned)"
            @read="
              emit(
                'read',
                item.conversation.id,
                !!activeActivities[item.conversation.id]?.has_unread
              )
            "
            @delete="emit('delete', item.conversation.id)"
          >
            <ConversationSidebarItem
              :conversation="item.conversation"
              :activity="activeActivities[item.conversation.id]"
              :active="activeId === item.conversation.id"
              :collapsed="collapsed"
              :compact="conversationListCompact"
              :nested="item.place.nested"
              :time="item.place.time"
              :line="item.place.line"
              :skip-enter-animation="skipEnterAnimation"
              :enter-delay-base="enterDelayBase"
              :index="Math.max(0, index - staggerStart)"
              :pin-pending="pendingPinIds.has(item.conversation.id)"
              :pin-animating="pinAnimationIds.has(item.conversation.id)"
              :pinned-time-width="pinnedTimeWidth"
              :starter="starter(item.conversation)"
              :search-query="searching ? searchQuery : ''"
            />
            <!-- Laid over the place the row keeps for it (same chip), outside the row's button. -->
            <template v-if="!collapsed && item.place.line" #accessory>
              <div class="line-toggle-slot" :class="{ 'is-compact': conversationListCompact }">
                <button
                  type="button"
                  class="line-toggle"
                  :aria-expanded="item.place.line.expanded"
                  :aria-label="
                    item.place.line.expanded
                      ? t('chatUi.sidebar.collapseBranches')
                      : t('chatUi.sidebar.expandBranchesCount', { count: item.place.line.count })
                  "
                  :title="
                    item.place.line.expanded
                      ? t('chatUi.sidebar.collapseBranches')
                      : t('chatUi.sidebar.expandBranches')
                  "
                  @click.stop="toggleLine(item.place.line.key)"
                >
                  <LineToggleChip
                    :branches="item.place.line.count"
                    :expanded="item.place.line.expanded"
                  />
                </button>
              </div>
            </template>
          </SwipeConversationRow>
        </div>
      </div>

      <div
        v-if="!collapsed && !searching && loadingMoreSessions"
        data-testid="sidebar-load-more"
        class="flex items-center justify-center py-3 text-ink-3"
        role="status"
        aria-live="polite"
      >
        <Loader2 class="sidebar-feed-spinner" aria-hidden="true" />
        <span class="sr-only">{{ t('chatUi.sidebar.loadingMore') }}</span>
      </div>

      <div
        v-if="!collapsed && searching && search.loading.value && search.results.value.length === 0"
        data-testid="sidebar-search-loading"
        class="flex items-center justify-center p-4 text-ink-3 text-xs gap-1.5"
        role="status"
      >
        <Loader2 class="sidebar-feed-spinner" aria-hidden="true" />
        <span>{{ t('chatUi.sidebar.searching') }}</span>
      </div>
      <div
        v-else-if="!collapsed && searching && search.error.value"
        data-testid="sidebar-search-error"
        class="p-4 text-center text-ink-3 text-xs"
        role="status"
      >
        {{
          search.error.value === 'offline'
            ? t('chatUi.sidebar.searchOffline')
            : t('chatUi.sidebar.searchFailed')
        }}
      </div>
      <div
        v-else-if="!collapsed && displayedConversations.length === 0"
        class="p-4 text-center text-ink-3 text-xs"
      >
        {{ t('chatUi.sidebar.noConversations') }}
      </div>
    </div>
  </div>
</template>

<style scoped>
.sidebar-list-motion {
  transition: padding-inline var(--motion-layout-duration) var(--motion-layout);
}
/* The branch toggle sits where the row keeps its place: the meta grid's second
   line (a 20px and a 16px line 2px apart, centred), or the compact row's line end. */
.line-toggle-slot {
  position: absolute;
  inset: 0 8px 0 auto;
  display: grid;
  grid-template-rows: 1.25rem 1rem;
  row-gap: 0.125rem;
  align-content: center;
  justify-items: end;
  pointer-events: none;
}
.line-toggle-slot.is-compact {
  grid-template-rows: auto;
}
.line-toggle {
  grid-row: -2;
  display: flex;
  align-items: center;
  border-radius: 9999px;
  pointer-events: auto;
}
.line-toggle:hover :deep(.line-toggle-chip) {
  color: var(--ink);
  background: var(--fill-2);
}
.line-toggle[aria-expanded='true'] :deep(.line-toggle-chip) {
  color: var(--ink);
  background: var(--fill-2);
}
.line-toggle:focus-visible {
  outline: 2px solid var(--mark);
  outline-offset: 1px;
}
.sidebar-day-rule-line {
  flex: 1;
  height: 1px;
  background: var(--line);
}
.sidebar-day-rule-label {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.sidebar-is-collapsed .sidebar-day-rule-label {
  opacity: 0;
}
/* The header's geometry lives here, in one place. The base is the mobile page and the
   collapsed rail (36px icon buttons, 16px insets); the only variant is the desktop list
   when expanded, which takes the prototype's: a 48px row, 8px title inset, 32px ghost
   buttons 4px in from the right, a 32px search field. "+" keeps the accent in every state. */
.sidebar-header {
  padding: max(1rem, env(safe-area-inset-top)) 1rem 1rem;
}
.sidebar-header-actions {
  height: 36px;
  margin-bottom: 16px;
}
.sidebar-search {
  height: 40px;
}
.sidebar-header,
.sidebar-header-actions,
.sidebar-search {
  transition:
    padding var(--motion-layout-duration) var(--motion-layout),
    height var(--motion-layout-duration) var(--motion-layout),
    margin var(--motion-layout-duration) var(--motion-layout);
}
.sidebar-heading {
  left: 0;
  top: 50%;
  translate: 0 -50%;
  opacity: 1;
  font-size: var(--text-xl);
  line-height: var(--text-xl--line-height);
  font-weight: 600;
  letter-spacing: -0.025em;
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    translate var(--motion-layout-duration) var(--motion-layout);
}
.sidebar-feed-status {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-size: var(--text-xs);
  font-weight: 500;
  line-height: 1;
  letter-spacing: 0;
  color: var(--ink-2);
  opacity: 0;
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.sidebar-feed-status.is-offline {
  opacity: 1;
  color: var(--danger-ink);
}
/* An unrequested reconnect usually lands within a second: show it only past that. */
.sidebar-feed-status.is-syncing {
  animation: sidebar-feed-receive var(--motion-fade-duration) var(--motion-fade) 1s both;
}
@keyframes sidebar-feed-receive {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}
.sidebar-feed-spinner {
  width: 12px;
  height: 12px;
  animation: sidebar-feed-spin 0.9s linear infinite;
}
@keyframes sidebar-feed-spin {
  to {
    rotate: 360deg;
  }
}
.manual-refresh-slot {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  height: 28px;
  overflow: hidden;
}
.manual-refresh-enter-active,
.manual-refresh-leave-active {
  transition:
    height var(--motion-layout-duration) var(--motion-layout),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.manual-refresh-enter-from,
.manual-refresh-leave-to {
  height: 0;
  opacity: 0;
}
.manual-refresh-spinner {
  width: 20px;
  height: 20px;
  flex-shrink: 0;
  color: var(--accent-ink);
  animation: sidebar-feed-spin 0.9s linear infinite;
}
@media (prefers-reduced-motion: reduce) {
  .manual-refresh-enter-active,
  .manual-refresh-leave-active {
    transition: none;
  }
  .sidebar-feed-spinner,
  .manual-refresh-spinner {
    animation: none;
  }
}
.sidebar-create,
.sidebar-toggle {
  top: 0;
  width: 36px;
  height: 36px;
  display: grid;
  place-items: center;
  border-radius: var(--radius-md);
  transition:
    top var(--motion-layout-duration) var(--motion-layout),
    right var(--motion-layout-duration) var(--motion-layout),
    width var(--motion-layout-duration) var(--motion-layout),
    height var(--motion-layout-duration) var(--motion-layout),
    background-color 150ms,
    color 150ms;
}
.sidebar-create {
  right: 0;
  color: var(--accent-ink);
}
.sidebar-toggle {
  right: 36px;
  color: var(--ink-2);
}
.sidebar-create:hover,
.sidebar-toggle:hover {
  background: var(--fill-1);
}
.sidebar-toggle:hover {
  color: var(--ink);
}
.sidebar-create > svg {
  width: 20px;
  height: 20px;
}
.sidebar-toggle > svg {
  width: 16px;
  height: 16px;
}
@media (max-width: 767.98px) {
  .sidebar-toggle {
    display: none;
  }
}
@media (min-width: 768px) {
  .chat-sidebar:not(.sidebar-is-collapsed) .sidebar-header {
    padding: 10px 0 8px;
  }
  .chat-sidebar:not(.sidebar-is-collapsed) .sidebar-header-actions {
    height: 48px;
    margin-bottom: 4px;
  }
  .chat-sidebar:not(.sidebar-is-collapsed) .sidebar-search {
    height: 32px;
  }
  .chat-sidebar:not(.sidebar-is-collapsed) .sidebar-heading {
    left: 8px;
    font-size: var(--text-base);
    line-height: var(--text-base--line-height);
    font-weight: 500;
    letter-spacing: normal;
  }
  .chat-sidebar:not(.sidebar-is-collapsed) :is(.sidebar-create, .sidebar-toggle) {
    top: 8px;
    width: 32px;
    height: 32px;
  }
  .chat-sidebar:not(.sidebar-is-collapsed) .sidebar-create {
    right: 4px;
  }
  .chat-sidebar:not(.sidebar-is-collapsed) .sidebar-create > svg {
    width: 16px;
    height: 16px;
  }
}
.sidebar-search-icon {
  left: 12px;
  transition:
    left var(--motion-layout-duration) var(--motion-layout),
    width var(--motion-layout-duration) var(--motion-layout),
    height var(--motion-layout-duration) var(--motion-layout);
}
.sidebar-search-input {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.sidebar-is-collapsed .sidebar-heading {
  opacity: 0;
  translate: -8px -50%;
  pointer-events: none;
}
.sidebar-is-collapsed .sidebar-create {
  right: calc(var(--rail-inner) / 2 - 18px);
}
.sidebar-is-collapsed .sidebar-search-icon {
  left: calc(var(--rail-inner) / 2 - 10px);
  width: 20px;
  height: 20px;
}
.sidebar-is-collapsed .sidebar-search-input {
  opacity: 0;
  pointer-events: none;
}
@media (prefers-reduced-motion: reduce) {
  .sidebar-list-motion,
  .sidebar-header,
  .sidebar-header-actions,
  .sidebar-search,
  .sidebar-heading,
  .sidebar-create,
  .sidebar-toggle,
  .sidebar-search-icon,
  .sidebar-search-input,
  .sidebar-day-rule-label {
    transition: none !important;
  }
}
@media (max-width: 767.98px) {
  .skip-enter :deep(.row-detail-enter-active),
  .skip-enter :deep(.row-detail-leave-active) {
    transition: none !important;
    transition-delay: 0ms !important;
  }
  .skip-enter :deep(.row-detail-enter-from) {
    opacity: 1;
    transform: none;
  }
}

/* Transition for text content */
.fade-slide-enter-active,
.fade-slide-leave-active {
  transition:
    opacity 0.2s ease,
    transform 0.2s ease;
}

.fade-slide-enter-from {
  opacity: 0;
  transform: translateX(-10px);
}

.fade-slide-leave-to {
  opacity: 0;
  transform: translateX(-10px);
}

.fade-slide-enter-to,
.fade-slide-leave-from {
  opacity: 1;
  transform: translateX(0);
}

/* Gesture back (ChatLayout instantBack): the whole sidebar is already on screen via
   iOS's swipe snapshot, so every fade-slide here (list items AND the search box's
   out-in) must appear at end-state with NO transition — any animation replays as a
   flicker after the swipe settles. Applied at the root so it covers both regions.
   `!important` + the start-state override beat Vue's transient enter classes
   regardless of when the :css option would have been read. */
.skip-enter :deep(.fade-slide-enter-active),
.skip-enter :deep(.fade-slide-leave-active) {
  transition: none !important;
  transition-delay: 0ms !important;
}

.skip-enter :deep(.fade-slide-enter-from) {
  opacity: 1;
  transform: translateX(0);
}
</style>
