import type { ToolSourceTarget } from '@/features/chat/stores/toolSourceStore'
import type { Point } from './placement'

/** What a message offers in its menu (the menu adds 选择文本 to copy, on touch). */
export type MessageMenuAction =
  | 'preview'
  | 'copy'
  | 'quote'
  | 'download'
  | 'save-space'
  | 'retry'
  | 'edit'
  | 'share'

/** What the bubble a menu opens on shows: the message's text. */
export type MessageMenuSurface = 'user' | 'assistant'

/** A menu asked for on one bubble. */
export interface MessageMenuRequest {
  messageId: string
  kind: MessageMenuSurface
  /** The bubble it was asked for on: a pointer menu sinks it while open; 选择文本 selects it. */
  surface: HTMLElement
  /** The bubble's row in the list: the menu moves with it, and closes when it goes. */
  row: HTMLElement
  /** The row's top when the menu was asked for: the point moves with the row. */
  rowTop: number
  /** Where it was asked for: the finger, the cursor, or the bubble's corner (keyboard). */
  point: Point
  /** A long press opens the touch grid; a right click or the menu key, the list. */
  mode: 'touch' | 'pointer'
  /** Opened from the keyboard: focus goes into it, and back to the bubble when it closes. */
  keyboard: boolean
  /** The part of the bubble's text selected when it opened, which copy/quote uses instead. */
  selection: string
  /** Whether the selection lay inside a preformatted code block. */
  selectionCode?: boolean
  /** Contextual file/image target inside the surface when pressed or hovered. */
  targetId?: string
  /** The tool calls it was asked for on: the card or group pressed, else the bubble's. */
  toolIds: string[]
  /** Same targets with each call's originating message ID when known (merged bubbles). */
  toolTargets: ToolSourceTarget[]
}
