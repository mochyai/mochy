import type { Ref } from 'vue'
import type { ToolSourceTarget } from '@/features/chat/stores/toolSourceStore'
import { useEventListener } from '@/shared/composables/useEventListener'
import type { Point } from './placement'
import { formatInlineDeliverableTargetId } from './menuTargetActions'
import { rise, sink } from './sink'
import type { MessageMenuRequest, MessageMenuSurface } from './types'

/** A press held this long on a bubble opens its menu: Android's own long press timeout
 * (ViewConfiguration). */
export const LONG_PRESS_MS = 400
/** A press that moves farther than this is a scroll or a drag, not a hold. */
export const LONG_PRESS_SLOP = 10

// What keeps its own native menu inside a bubble: an external link (open it, copy its
// address). Inline file deliverables open the unified file menu instead.
const NATIVE = 'a[href]:not([data-deliverable-ref])'
// A control inside a bubble (a tool card's buttons, a question's options): a press on
// it is the control's own, not the bubble's. One marked data-message-press (a picture's
// zoom button) only takes the tap; a long press on it is the message's, as anywhere.
const CONTROL = 'button, [role="button"], input, label'

/** The bubble a menu would open for at `target`, unless that spot keeps the native one. */
export function menuSurfaceAt(target: EventTarget | null) {
  if (!(target instanceof Element) || target.closest(NATIVE)) return null
  const surface = target.closest<HTMLElement>('[data-message-surface]')
  const row = surface?.closest<HTMLElement>('[data-message-id]')
  const messageId = row?.dataset.messageId
  if (!surface || !row || !messageId || surface.dataset.selecting !== undefined) return null
  const directTargetId = directMenuTargetId(target, surface, messageId)
  const targetId = directTargetId ?? resolveSurfaceMenuTargetId(surface)
  const toolTargets = toolTargetsAt(target, surface, Boolean(directTargetId))
  return {
    surface,
    row,
    messageId,
    kind: surface.dataset.messageSurface as MessageMenuSurface,
    targetId,
    toolIds: [...new Set(toolTargets.map((item) => item.id))],
    toolTargets,
  }
}

function directMenuTargetId(
  target: Element,
  surface: HTMLElement,
  messageId: string
): string | undefined {
  const direct = target.closest<HTMLElement>('[data-menu-target-id]')
  if (direct && surface.contains(direct)) return direct.dataset.menuTargetId || undefined
  const inlineLink = target.closest<HTMLAnchorElement>('a[data-deliverable-ref]')
  if (inlineLink && surface.contains(inlineLink)) {
    const ref = inlineLink.dataset.deliverableRef
    if (!ref) return undefined
    const label =
      inlineLink.querySelector('[data-deliverable-label]')?.textContent?.trim() ||
      inlineLink.textContent?.trim() ||
      ''
    return formatInlineDeliverableTargetId(messageId, ref, label)
  }
  return undefined
}

function resolveSurfaceMenuTargetId(surface: HTMLElement): string | undefined {
  if (surface.querySelector('[data-message-text]')) return undefined
  const all = surface.querySelectorAll<HTMLElement>('[data-menu-target-id]')
  return all.length === 1 ? all[0]?.dataset.menuTargetId || undefined : undefined
}

const leafToolNodes = (root: ParentNode) =>
  [...root.querySelectorAll<HTMLElement>('[data-tool-ids]')].filter(
    (el) => !el.querySelector('[data-tool-ids]')
  )

// The calls a press is on: the nearest card, group or group entry; on the bubble's
// text, its handle or by the menu key, every card in it. Direct hits on a file/image
// target outside tool cards behave like standalone media bubbles (no tool source item).
function toolTargetsAt(
  target: Element,
  surface: HTMLElement,
  hasDirectMediaTarget: boolean
): ToolSourceTarget[] {
  const own = target.closest<HTMLElement>('[data-tool-ids]')
  if (hasDirectMediaTarget && !own) return []
  const marked = (() => {
    if (own && surface.contains(own)) {
      if (own.dataset.toolMessageId) return [own]
      const nested = leafToolNodes(own)
      return nested.length ? nested : [own]
    }
    return leafToolNodes(surface)
  })()
  const seen = new Set<string>()
  const targets: ToolSourceTarget[] = []
  for (const el of marked) {
    const messageId = el.dataset.toolMessageId
    for (const id of (el.dataset.toolIds ?? '').split(' ').filter(Boolean)) {
      const key = `${messageId ?? ''}\0${id}`
      if (seen.has(key)) continue
      seen.add(key)
      targets.push(messageId ? { id, messageId } : { id })
    }
  }
  return targets
}

export type MenuSurfaceHit = NonNullable<ReturnType<typeof menuSurfaceAt>>

/** A menu asked for on `hit` at `point`: the row's top now, which the point moves with. */
export const menuRequest = (
  hit: MenuSurfaceHit,
  point: Point,
  mode: MessageMenuRequest['mode'],
  keyboard = false,
  selection = '',
  selectionCode = false
): MessageMenuRequest => ({
  ...hit,
  rowTop: hit.row.getBoundingClientRect().top,
  point,
  mode,
  keyboard,
  selection,
  selectionCode,
})

/** The selection, if it lies within `surface`: its text, and whether it is in a code block. */
export function selectionWithin(surface: HTMLElement) {
  const selection = document.getSelection()
  if (!selection || selection.isCollapsed || selection.rangeCount === 0) return null
  const node = selection.getRangeAt(0).commonAncestorContainer
  if (!surface.contains(node)) return null
  const element = node instanceof Element ? node : node.parentElement
  return { text: selection.toString(), code: !!element?.closest('pre') }
}

const isMenuKey = (event: KeyboardEvent) =>
  event.key === 'ContextMenu' || (event.key === 'F10' && event.shiftKey)

/**
 * Opens a bubble's menu from what is done on it, delegated from the list: a right click
 * (Shift keeps the browser's own), a long press on touch, the menu key or Shift+F10 on a
 * focused bubble.
 */
export function useMessageMenuTrigger(
  root: Ref<HTMLElement | null>,
  enabled: () => boolean,
  open: (request: MessageMenuRequest) => void
) {
  // The touch on a bubble, from its press until it lifts: `timer` opens the menu once it
  // has been held, and the bubble stays down under it from then until it lifts.
  let press:
    | {
        pointerId: number
        start: Point
        surface: HTMLElement
        timer: ReturnType<typeof setTimeout>
      }
    | undefined
  // The touch whose hold opened the menu: its release is not a tap.
  let pressOpened = false
  // What was selected before the mouse press that opens the menu (the right button, or
  // Control-click on macOS): Safari and Chrome on macOS select the word under it first.
  let mousePress: { selection: ReturnType<typeof selectionWithin> } | undefined

  const request = (...args: Parameters<typeof menuRequest>) => open(menuRequest(...args))

  const release = () => {
    if (!press) return
    clearTimeout(press.timer)
    rise(press.surface)
    press = undefined
  }

  useEventListener<PointerEvent>(root, 'pointerdown', (event) => {
    pressOpened = false
    if (event.pointerType === 'mouse') {
      const hit = event.button === 2 || event.ctrlKey ? menuSurfaceAt(event.target) : null
      mousePress = hit ? { selection: selectionWithin(hit.surface) } : undefined
      return
    }
    release()
    const control = event.target instanceof Element ? event.target.closest(CONTROL) : null
    const onControl = !!control && !control.hasAttribute('data-message-press')
    const hit = enabled() && event.isPrimary && !onControl ? menuSurfaceAt(event.target) : null
    if (!hit) return
    const start = { x: event.clientX, y: event.clientY }
    // Until it is a hold the bubble does not move: a tap, or a scroll setting out from
    // it, leaves it be. Held, it goes down under the finger at once, as its menu opens.
    press = {
      pointerId: event.pointerId,
      start,
      surface: hit.surface,
      timer: setTimeout(() => {
        sink(hit.surface, start, true)
        pressOpened = true
        request(hit, start, 'touch')
      }, LONG_PRESS_MS),
    }
  })
  useEventListener<PointerEvent>(root, 'pointermove', (event) => {
    if (!press || pressOpened || event.pointerId !== press.pointerId) return
    const dx = event.clientX - press.start.x
    const dy = event.clientY - press.start.y
    if (Math.hypot(dx, dy) > LONG_PRESS_SLOP) release()
  })
  useEventListener(root, 'pointerup', release)
  useEventListener(root, 'pointercancel', release)
  // A tap's click comes from touchend; the hold that opened the menu leaves none.
  useEventListener<TouchEvent>(
    root,
    'touchend',
    (event) => {
      if (!pressOpened) return
      pressOpened = false
      event.preventDefault()
    },
    { passive: false }
  )

  useEventListener<MouseEvent>(root, 'mousedown', (event) => {
    if (
      !enabled() ||
      event.shiftKey ||
      !(event.button === 2 || (event.button === 0 && event.ctrlKey))
    )
      return
    const hit = menuSurfaceAt(event.target)
    if (hit?.targetId) {
      event.preventDefault()
      document.getSelection()?.removeAllRanges()
    }
  })

  useEventListener<MouseEvent>(root, 'contextmenu', (event) => {
    const pressed = mousePress
    mousePress = undefined
    if (!enabled() || event.shiftKey) return
    const hit = menuSurfaceAt(event.target)
    if (!hit) return
    // A touch's own long press (Android's) only keeps the platform's menu away: the
    // hold opens ours on its own timer, the same on every platform.
    const pointerType = (event as PointerEvent).pointerType
    if (press || pressOpened || pointerType === 'touch' || pointerType === 'pen') {
      event.preventDefault()
      return
    }
    const kept = hit.targetId ? null : pressed ? pressed.selection : selectionWithin(hit.surface)
    // Text selected in a code block keeps the browser's menu (look up, search).
    if (kept?.code) return
    event.preventDefault()
    // Copy copies the whole message then: no word selected by the right click remains.
    if (!kept) document.getSelection()?.removeAllRanges()
    request(
      hit,
      { x: event.clientX, y: event.clientY },
      'pointer',
      false,
      kept?.text ?? '',
      kept?.code ?? false
    )
  })

  useEventListener<KeyboardEvent>(root, 'keydown', (event) => {
    if (!isMenuKey(event) || !enabled()) return
    const hit = menuSurfaceAt(event.target)
    if (!hit || event.target !== hit.surface) return
    event.preventDefault()
    const box = hit.surface.getBoundingClientRect()
    const sel = selectionWithin(hit.surface)
    request(
      hit,
      { x: box.left, y: box.bottom },
      'pointer',
      true,
      sel?.text ?? '',
      sel?.code ?? false
    )
  })
}
