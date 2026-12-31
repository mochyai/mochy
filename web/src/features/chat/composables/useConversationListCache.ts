import { onScopeDispose, watch } from 'vue'
import {
  activityCacheSignature,
  readConversationListCache,
  writeConversationListCache,
} from '@/features/chat/conversationListCache'
import {
  createLocalDemoConversations,
  createLocalDemoMessages,
  syncLocalDemoLocale,
} from '@/features/chat/demoConversation'
import type { useChatStore } from '@/features/chat/stores/chatStore'
import { locale } from '@/shared/i18n'
import { onAccountReset } from '@/shared/lib/accountReset'
import { debounce } from '@/shared/lib/debounce'

/**
 * Hydrates the chat store from v4 local cache on cold start and mirrors top-window
 * conversation and tree-version changes back to storage without deep reactive traversal.
 */
export function useConversationListCache(chatStore: ReturnType<typeof useChatStore>) {
  const cachedList = readConversationListCache()
  chatStore.hydrate(
    cachedList?.conversations.length
      ? [...cachedList.conversations, ...createLocalDemoConversations()]
      : createLocalDemoConversations(),
    createLocalDemoMessages(),
    cachedList ? { trees: cachedList.trees, windowTail: cachedList.windowTail } : undefined
  )

  let accountVersion = 0
  let skipResetPersist = false
  const writeNow = () => {
    writeConversationListCache(
      chatStore.conversations,
      chatStore.treeActivities,
      chatStore.activityWindowTail
    )
  }
  const persistDebounced = debounce((version: number) => {
    if (version !== accountVersion) return
    writeNow()
  }, 300)

  watch(
    () =>
      activityCacheSignature(
        chatStore.conversations,
        chatStore.treeActivities,
        chatStore.activityWindowTail,
        chatStore.activityPageCount
      ),
    () => {
      if (skipResetPersist) {
        skipResetPersist = false
        if (chatStore.conversations.length === 0) return
      }
      persistDebounced(accountVersion)
    }
  )

  const stopLocaleSync = watch(locale, () => {
    syncLocalDemoLocale(chatStore.conversations, chatStore.messages)
  })

  // Cancel any queued write on account reset or teardown so a logout / account switch
  // can't be undone by a pending debounce firing afterwards and contaminating the next user.
  // chatStore registers its reset listener before this composable, so conversations may
  // already be empty by the time this callback runs; set skipResetPersist unconditionally.
  const stopAccountReset = onAccountReset(() => {
    accountVersion++
    persistDebounced.cancel()
    skipResetPersist = true
  })

  // failSilently: useChat runs inside component setup in production, but several
  // unit tests call it bare (no active scope) — don't warn there.
  onScopeDispose(() => {
    stopLocaleSync()
    stopAccountReset()
    persistDebounced.cancel()
  }, true)

  const flushConversationCache = () => {
    persistDebounced.cancel()
    writeNow()
  }

  return { flushConversationCache }
}
