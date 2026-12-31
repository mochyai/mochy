<script setup lang="ts">
// A message's menu: a strip just above the point pressed for a long press, a list at the
// cursor for a right click or the menu key. One for the whole list; it moves with its
// bubble's row while the list moves under it and closes when the row goes.
import { computed, h, nextTick, onBeforeUnmount, ref, watch, type FunctionalComponent } from 'vue'
import { t, type PlainMessageKey } from '@/shared/i18n'
import {
  CheckSquare,
  Code2,
  Copy,
  Download,
  Eye,
  FolderPlus,
  Pencil,
  Quote,
  RotateCcw,
  TextSelect,
} from '@/shared/icons'
import { useToolSourceStore } from '@/features/chat/stores/toolSourceStore'
import { CHECK_SQUARE_CLOSURE, CHECK_SQUARE_MARK } from '@/shared/icons/checkSquareMarks'
import { useEventListener } from '@/shared/composables/useEventListener'
import {
  MENU_GUTTER,
  placePointerMenu,
  placeTouchMenu,
  type Box,
  type MenuPlacement,
} from './placement'
import { selectMessageText } from './selectMessageText'
import { rise, sink } from './sink'
import type { MessageMenuAction, MessageMenuRequest } from './types'

const props = defineProps<{
  request: MessageMenuRequest | null
  actions: MessageMenuAction[]
}>()
const emit = defineEmits<{ choose: [action: MessageMenuAction]; close: [] }>()

// The share preview's check, at rest.
const Multiselect: FunctionalComponent = (_, { attrs }) =>
  h(CheckSquare, attrs, () => [
    h('path', { d: CHECK_SQUARE_CLOSURE }),
    h('path', { d: CHECK_SQUARE_MARK }),
  ])

// 选择文本 is the menu's own: on touch the bubble is not selectable by holding it, so
// whatever can be copied can be selected from here, in place. 工具原文 is too: what it
// shows is the cards the menu was asked for on.
type Item = MessageMenuAction | 'select' | 'source'
const ITEM_DEFS: Record<Item, { labelKey: PlainMessageKey; icon: unknown }> = {
  preview: { labelKey: 'session.image.preview', icon: Eye },
  copy: { labelKey: 'tools.menu.copy', icon: Copy },
  select: { labelKey: 'tools.menu.select', icon: TextSelect },
  quote: { labelKey: 'session.image.quote', icon: Quote },
  download: { labelKey: 'session.image.download', icon: Download },
  'save-space': { labelKey: 'session.image.saveToSpace', icon: FolderPlus },
  source: { labelKey: 'tools.menu.source', icon: Code2 },
  retry: { labelKey: 'tools.menu.retry', icon: RotateCcw },
  edit: { labelKey: 'tools.menu.edit', icon: Pencil },
  share: { labelKey: 'tools.menu.share', icon: Multiselect },
}

const LEAD_ITEMS = new Set<Item>(['preview', 'copy', 'select', 'quote', 'download', 'save-space'])

const touch = computed(() => props.request?.mode === 'touch')
const items = computed(() => {
  const own: Item[] = props.actions.flatMap((action): Item[] =>
    action === 'copy' && touch.value ? [action, 'select'] : [action]
  )
  // After previewing, copying, selecting, quoting and file actions, before what acts on the message.
  if (props.request?.toolIds.length)
    own.splice(own.filter((a) => LEAD_ITEMS.has(a)).length, 0, 'source')
  return own.map((action) => ({
    action,
    label: t(ITEM_DEFS[action].labelKey),
    icon: ITEM_DEFS[action].icon,
  }))
})

const backdrop = ref<HTMLElement | null>(null)
const panel = ref<HTMLElement | null>(null)
const placement = ref<MenuPlacement | null>(null)

const px = (value: string) => parseFloat(value) || 0
// The screen the panel may use: the visible viewport (above a keyboard) within the safe
// area, which the backdrop's padding holds, less the gutter.
function visibleBox(): Box {
  const vv = window.visualViewport
  const left = vv?.offsetLeft ?? 0
  const top = vv?.offsetTop ?? 0
  const safe = backdrop.value ? getComputedStyle(backdrop.value) : null
  return {
    left: Math.max(left, px(safe?.paddingLeft ?? '')) + MENU_GUTTER,
    top: Math.max(top, px(safe?.paddingTop ?? '')) + MENU_GUTTER,
    right:
      Math.min(
        left + (vv?.width ?? window.innerWidth),
        window.innerWidth - px(safe?.paddingRight ?? '')
      ) - MENU_GUTTER,
    bottom:
      Math.min(
        top + (vv?.height ?? window.innerHeight),
        window.innerHeight - px(safe?.paddingBottom ?? '')
      ) - MENU_GUTTER,
  }
}

// The panel moves with its bubble's row, as the point pressed (or clicked) does: the list
// scrolling under it (held to a reply streaming in) carries it along. The row gone or
// off screen, it closes. The row, not the bubble: the bubble sinks while it is open.
let anchorY = 0
// Where the menu was asked for, now: the point moves with its row.
const pointNow = (request: MessageMenuRequest) => ({
  x: request.point.x,
  y: request.point.y + request.row.getBoundingClientRect().top - request.rowTop,
})

function place() {
  const request = props.request
  const el = panel.value
  if (!request || !el) return
  const size = { width: el.offsetWidth, height: el.offsetHeight }
  const view = visibleBox()
  const point = pointNow(request)
  placement.value =
    request.mode === 'touch'
      ? placeTouchMenu(point, size, view)
      : placePointerMenu(point, size, view)
  anchorY = request.row.getBoundingClientRect().top
}

function follow() {
  const request = props.request
  if (!request || !placement.value) return
  if (!request.row.isConnected) return emit('close')
  const rect = request.row.getBoundingClientRect()
  const view = visibleBox()
  if (rect.bottom < view.top || rect.top > view.bottom) return emit('close')
  if (Math.abs(rect.top - anchorY) > 0.5) {
    placement.value = { ...placement.value, top: placement.value.top + rect.top - anchorY }
    anchorY = rect.top
  }
}
useEventListener(() => document, 'scroll', follow, { capture: true, passive: true })

const itemButtons = () =>
  Array.from(panel.value?.querySelectorAll<HTMLButtonElement>('[role="menuitem"]') ?? [])
const focusItem = (index: number) => {
  const list = itemButtons()
  list[(index + list.length) % list.length]?.focus()
}

// The list, opened at the cursor and maybe far from its bubble, marks that bubble by
// keeping it sunk about where it was asked for until it closes. The touch strip's arrow
// points at its bubble, which the hold that opened it keeps down only while the finger
// stays on it (useMessageMenuTrigger).
const setSunk = (request: MessageMenuRequest | null | undefined, sunk: boolean) => {
  if (request?.mode !== 'pointer') return
  if (sunk) sink(request.surface, request.point)
  else rise(request.surface)
}

// Focus goes back where it was, if it moved into the menu (keyboard and pointer).
let returnFocus: HTMLElement | null = null
watch(
  () => props.request,
  async (request, previous) => {
    placement.value = null
    if (previous?.surface !== request?.surface) setSunk(previous, false)
    setSunk(request, true)
    if (previous && !request) {
      const back = returnFocus
      returnFocus = null
      if (back?.isConnected && document.activeElement === document.body)
        back.focus({ preventScroll: true })
    }
    if (!request) return
    await nextTick()
    place()
    if (request.mode === 'touch') return
    // Hidden until placed, and a hidden element takes no focus: once it is shown.
    await nextTick()
    returnFocus ??= document.activeElement as HTMLElement | null
    if (request.keyboard) focusItem(0)
    else panel.value?.focus({ preventScroll: true })
  },
  { flush: 'post' }
)
// The items change while it is open (a run ending offers retry): it keeps its place.
watch(
  () => props.actions.join(),
  async () => {
    if (!props.request) return
    await nextTick()
    place()
  }
)
onBeforeUnmount(() => setSunk(props.request, false))

function onKeydown(event: KeyboardEvent) {
  const list = itemButtons()
  const at = list.indexOf(document.activeElement as HTMLButtonElement)
  const next = touch.value ? 'ArrowRight' : 'ArrowDown'
  const prev = touch.value ? 'ArrowLeft' : 'ArrowUp'
  if (event.key === next) focusItem(at + 1)
  else if (event.key === prev) focusItem(at < 0 ? -1 : at - 1)
  else if (event.key === 'Home') focusItem(0)
  else if (event.key === 'End') focusItem(-1)
  else if (event.key === 'Tab') return emit('close')
  else return
  event.preventDefault()
}
useEventListener<KeyboardEvent>(
  () => document,
  'keydown',
  (event) => {
    if (!props.request || event.key !== 'Escape') return
    // Consumed: closing this is not the first press of the double-Esc stop.
    event.preventDefault()
    emit('close')
  }
)
const close = () => {
  if (props.request) emit('close')
}
useEventListener(() => window, 'resize', close)
useEventListener(() => window, 'blur', close)

// 选择文本 starts at the point pressed, once the menu is off the text there.
async function choose(action: Item) {
  if (action === 'source') {
    const request = props.request
    emit('close')
    if (!request) return
    // Let the menu unmount and restore focus to the bubble before opening the pane,
    // so the pane captures the bubble (not the removed menuitem) for return focus.
    await nextTick()
    useToolSourceStore().open({
      anchorId: request.messageId,
      ids: request.toolIds,
      targets: request.toolTargets,
      keyboard: request.keyboard,
    })
    return
  }
  if (action !== 'select') return emit('choose', action)
  const request = props.request
  emit('close')
  if (!request) return
  await nextTick()
  selectMessageText(request.surface, request.row, pointNow(request))
}

// A tap on an item acts on its release, not its click: iOS drops the click when the
// page changes under the finger (a reply streaming in). The click that may still follow
// is the same tap's, and is cancelled.
function chooseByTouch(event: TouchEvent, action: Item) {
  const touchPoint = event.changedTouches[0]
  const box = (event.currentTarget as HTMLElement).getBoundingClientRect()
  event.preventDefault()
  if (!touchPoint) return
  const { clientX: x, clientY: y } = touchPoint
  if (x >= box.left && x <= box.right && y >= box.top && y <= box.bottom) choose(action)
}
// A tap outside closes it and does nothing else: its click would land on what is below.
function closeByTouch(event: TouchEvent) {
  event.preventDefault()
  close()
}

// It grows from where it was asked for: the arrow's tip on touch, the cursor's point
// for the list (the corner it opened from, or the side it flipped to).
const panelStyle = computed(() => {
  const p = placement.value
  const request = props.request
  if (!p || !request) return { left: '0px', top: '0px', visibility: 'hidden' as const }
  const point = pointNow(request)
  const origin =
    p.side && p.arrowX !== undefined
      ? `${p.arrowX}px ${p.side === 'above' ? '100%' : '0'}`
      : `${point.x - p.left}px ${point.y - p.top}px`
  return { left: `${p.left}px`, top: `${p.top}px`, transformOrigin: origin }
})
// The tab on the panel's edge, pointing at the point pressed.
const ARROW = { width: 12, height: 6 }
const arrowStyle = computed(() => {
  const p = placement.value
  if (!p?.side || p.arrowX === undefined || !panel.value) return null
  const top = p.side === 'above' ? p.top + panel.value.offsetHeight : p.top - ARROW.height
  return {
    left: `${p.left + p.arrowX - ARROW.width / 2}px`,
    top: `${top}px`,
    width: `${ARROW.width}px`,
    height: `${ARROW.height}px`,
  }
})
</script>

<template>
  <Teleport to="body">
    <div
      v-if="request"
      ref="backdrop"
      class="message-menu-backdrop"
      data-testid="message-menu-backdrop"
      @click.self="close"
      @touchend.self="closeByTouch"
      @contextmenu.prevent="close"
      @wheel.prevent
    >
      <Transition name="message-menu" appear>
        <div
          ref="panel"
          class="message-menu workspace-popover"
          :class="touch ? 'message-menu--touch' : 'message-menu--pointer'"
          role="menu"
          :aria-label="t('tools.menu.aria')"
          :aria-orientation="touch ? 'horizontal' : 'vertical'"
          tabindex="-1"
          :style="panelStyle"
          @keydown="onKeydown"
          @contextmenu.prevent
        >
          <button
            v-for="item in items"
            :key="item.action"
            type="button"
            role="menuitem"
            tabindex="-1"
            class="message-menu-item"
            :data-action="item.action"
            @click="choose(item.action)"
            @touchend="chooseByTouch($event, item.action)"
          >
            <component :is="item.icon" class="message-menu-icon" aria-hidden="true" />
            <span>{{ item.label }}</span>
          </button>
        </div>
      </Transition>
      <Transition name="message-menu-arrow" appear>
        <div
          v-if="arrowStyle"
          class="message-menu-arrow"
          :class="placement?.side === 'below' ? 'is-up' : 'is-down'"
          :style="arrowStyle"
          aria-hidden="true"
        />
      </Transition>
    </div>
  </Teleport>
</template>

<style scoped>
/* Covers the screen while open: a tap or click outside only closes it. Its padding is
   the safe area, which the panel stays inside. */
.message-menu-backdrop {
  position: fixed;
  inset: 0;
  z-index: 130;
  touch-action: none;
  padding: env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom)
    env(safe-area-inset-left);
}
.message-menu {
  position: fixed;
  outline: none;
  color: var(--ink);
}
/* The list takes the other popovers' metrics on this material (the model and channel
   pickers: 12px text, 28px rows). A panel's corners are its items' plus its 4px padding,
   concentric. */
.message-menu--touch {
  display: flex;
  gap: 2px;
  padding: 4px;
  border-radius: 14px;
}
.message-menu--pointer {
  display: flex;
  flex-direction: column;
  min-width: 144px;
  padding: 4px;
  border-radius: 12px;
}
.message-menu-item {
  display: flex;
  align-items: center;
  border-radius: 8px;
  cursor: pointer;
  user-select: none;
  -webkit-user-select: none;
  -webkit-touch-callout: none;
  font-weight: 500;
  transition: background-color 150ms ease;
}
.message-menu--touch .message-menu-item {
  flex-direction: column;
  justify-content: center;
  gap: 4px;
  min-width: 56px;
  width: auto;
  height: auto;
  min-height: 48px;
  padding: 6px 8px;
  white-space: nowrap;
  border-radius: 10px;
  font-size: var(--text-meta);
  line-height: 14px;
}
.message-menu--pointer .message-menu-item {
  gap: 8px;
  height: 28px;
  padding: 0 8px;
  font-size: var(--text-xs);
  text-align: left;
  line-height: var(--text-xs--line-height);
}
.message-menu--touch .message-menu-icon {
  width: 18px;
  height: 18px;
  flex-shrink: 0;
}
.message-menu--pointer .message-menu-icon {
  width: 14px;
  height: 14px;
  color: var(--ink-3);
}
.message-menu-item:hover,
.message-menu-item:focus-visible {
  background: var(--fill-1);
  outline: none;
}
.message-menu--touch .message-menu-item:active {
  background: var(--fill-2);
}
/* It pops from where it was asked for (transform-origin, set where it is placed); the
   tab fades in with it. Closing is immediate, as a native menu's. */
.message-menu-enter-active {
  transition:
    scale var(--motion-pop-duration) var(--motion-pop),
    opacity var(--motion-fade-duration) var(--motion-fade);
}
.message-menu-enter-from {
  scale: 0.6;
  opacity: 0;
}
.message-menu-arrow-enter-active {
  transition: opacity var(--motion-fade-duration) var(--motion-fade);
}
.message-menu-arrow-enter-from {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .message-menu-enter-active {
    transition: opacity var(--motion-fade-duration) var(--motion-fade);
  }
  .message-menu-enter-from {
    scale: 1;
  }
}
/* The tab pointing at the bubble: the same glass as the panel, its own element so the
   panel's fade does not make the panel the backdrop root of its blur. */
.message-menu-arrow {
  position: fixed;
  background-color: var(--popover-glass);
  -webkit-backdrop-filter: var(--popover-glass-filter);
  backdrop-filter: var(--popover-glass-filter);
}
@supports not ((backdrop-filter: blur(8px)) or (-webkit-backdrop-filter: blur(8px))) {
  .message-menu-arrow {
    background-color: var(--raised-solid);
  }
}
@media (prefers-reduced-transparency: reduce) {
  .message-menu-arrow {
    background-color: var(--raised-solid);
    -webkit-backdrop-filter: none;
    backdrop-filter: none;
  }
}
@media (forced-colors: active) {
  .message-menu-arrow {
    background-color: Canvas;
    -webkit-backdrop-filter: none;
    backdrop-filter: none;
  }
}
.message-menu-arrow.is-down {
  clip-path: polygon(0 0, 100% 0, 50% 100%);
}
.message-menu-arrow.is-up {
  clip-path: polygon(50% 0, 100% 100%, 0 100%);
}
</style>
