import { inject, shallowRef, type App, type InjectionKey, type ShallowRef } from 'vue'
import {
  createChatActions,
  RECORDED_CHAT_ACTIONS,
  type ChatActions,
  type ShellActions,
} from '@/features/chat/composables/chatActions'
import { useChatStore } from '@/features/chat/stores/chatStore'

export { RECORDED_CHAT_ACTIONS }
export type { ChatActions, ShellActions }

// A replay host provides this slot on its app; the shell fills it, so replayed
// scenario actions invoke the exact same handlers as user clicks.
const CHAT_ACTIONS: InjectionKey<ShallowRef<ChatActions | undefined>> =
  Symbol('motion-lab-chat-actions')

export function provideChatActionsSlot(app: App): ShallowRef<ChatActions | undefined> {
  const slot = shallowRef<ChatActions>()
  app.provide(CHAT_ACTIONS, slot)
  return slot
}

/** Capture the mounted shell's actions for synthetic scenario replay (no recording). */
export function bindReplayChatActions(source: ShellActions): ChatActions {
  const store = useChatStore()
  const base = createChatActions(source)
  const queuedExists = (conversationId: string, localId: string) => {
    if (!store.findQueuedInput(conversationId, localId))
      throw new Error(`回放找不到排队消息：${localId}`)
  }
  const actions: ChatActions = {
    ...base,
    setQueuedDelivery: (conversationId, localId, deliver) => {
      queuedExists(conversationId, localId)
      return base.setQueuedDelivery(conversationId, localId, deliver)
    },
    withdrawQueued: (conversationId, localId) => {
      queuedExists(conversationId, localId)
      return base.withdrawQueued(conversationId, localId)
    },
    retryQueued: (conversationId, localId) => {
      queuedExists(conversationId, localId)
      return base.retryQueued(conversationId, localId)
    },
  }
  const slot = inject(CHAT_ACTIONS, undefined)
  if (slot) slot.value = actions
  return actions
}
