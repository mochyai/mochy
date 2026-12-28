import { defineStore } from 'pinia'
import { onScopeDispose, shallowRef } from 'vue'
import { onAccountReset } from '@/shared/lib/accountReset'

/** One tool call targeted by a message menu, optionally scoped to its originating message. */
export interface ToolSourceTarget {
  id: string
  messageId?: string
}

/** The tool calls whose raw text the workspace shows, as asked for from a message menu. */
export interface ToolSourceRequest {
  /** The message the menu opened on: the calls are looked up in its turn. */
  anchorId: string
  ids: string[]
  /** Per-call targets carrying each call's originating message ID for duplicate-ID disambiguation. */
  targets?: ToolSourceTarget[]
  /** Opened from the keyboard: focus goes into the pane and back when it closes. */
  keyboard: boolean
  /** Each opening is new, even of the same calls: the pane goes back to the top. */
  opening: number
}

export const useToolSourceStore = defineStore('toolSource', () => {
  const request = shallowRef<ToolSourceRequest | null>(null)
  let openings = 0
  const open = (next: Omit<ToolSourceRequest, 'opening'>) => {
    request.value = { ...next, opening: ++openings }
  }
  const close = () => {
    request.value = null
  }
  onScopeDispose(onAccountReset(close), true)
  return { request, open, close }
})
