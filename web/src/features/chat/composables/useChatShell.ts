import { provideChatActions, wrapChatActions } from './chatActions'
import { useConversationSync } from './useConversationSync'
import { useConversationActivity } from './useConversationActivity'
import { createSessionImageRefresh, provideSessionImageRefresh } from './imageRefreshContext'
import { provideChatPagination } from './chatPaginationContext'
import { computed, onMounted, ref, watch } from 'vue'
import { useNavButton } from '@/shared/composables/useNavButton'
import { useChat, isEphemeralConversationId } from '@/features/chat/composables/useChat'
import { writeAppStorage, removeAppStorage } from '@/shared/lib/storage/appStorage'
import { fetchAttachmentContent, resolveBranchAttachments } from '@/features/chat/api/chatApi'
import { fetchBranchFiles } from '@/features/chat/api/branchFilesApi'
import { provideSessionFilesHost } from './sessionFilesContext'
import { useChatStore } from '@/features/chat/stores/chatStore'

export function useChatShell() {
  const chat = useChat()
  // The UI and the replayer share this one recorded instance; the shell's
  // descendants (queue controls, question cards) inject it.
  const actions = wrapChatActions(chat)
  provideChatActions(actions)
  const {
    sendMessage,
    regenerateMessage,
    continueRun,
    editMessage,
    switchMessageBranch,
    selectMapTarget,
    stopStreaming,
  } = actions
  const {
    conversations,
    activities,
    messages,
    displayMessages,
    activeConversationId,
    pinConversation,
    markConversationRead,
    deleteConversation,
    selectConversation,
    loadSessions,
    loadMoreSessions,
    loadOlderMessages,
    syncActiveActivity,
    isLoadingMessages,
    isStreaming,
    isConversationStreaming,
    isConversationRunning,
  } = chat

  const chatStore = useChatStore()
  const activityFeed = useConversationActivity()
  useConversationSync(syncActiveActivity, activityFeed.snapshots)
  const onServer = (id?: string | null) => {
    const target = id ?? activeConversationId.value
    return target && !isEphemeralConversationId(target) ? target : undefined
  }
  // A map node's path can belong to another branch of the same tree.
  const branchOf = (id?: string | null) => {
    const target = onServer(id)
    return target && (chatStore.viewOf(target)?.session ?? target)
  }
  provideSessionImageRefresh(
    createSessionImageRefresh(
      branchOf,
      resolveBranchAttachments,
      async (id) => {
        const target = onServer(id)
        if (target) await chat.loadSessionMessages(target, { force: true })
      },
      fetchAttachmentContent
    )
  )
  provideSessionFilesHost({
    branchOf,
    fetchFiles: async (id, signal) => {
      const branch = branchOf(id)
      return branch ? fetchBranchFiles(branch, signal) : []
    },
  })
  provideChatPagination({ loadMoreSessions, loadOlderMessages })

  const { isExpanded, handleMouseEnter, handleMouseLeave } = useNavButton()
  const showChatSidebar = ref(true)
  const sidebarView = ref<'conversations' | 'cloud-space' | 'containers'>('conversations')

  const setSidebarView = (view: 'conversations' | 'cloud-space' | 'containers') => {
    sidebarView.value = view
  }

  // Persist the open conversation: a cold start reopens it (router/restoreLastConversation)
  // instead of dropping the user on the list. A draft, or the demo, is not reopened.
  // The history cache is independent: leaving for the list keeps it until another
  // conversation replaces it.
  watch(activeConversationId, (id) => {
    if (id && !isEphemeralConversationId(id)) {
      writeAppStorage('lastConversationId', id)
    } else {
      removeAppStorage('lastConversationId')
    }
  })

  onMounted(() => void loadSessions())

  const activeConversation = computed(() =>
    conversations.value.find((conversation) => conversation.id === activeConversationId.value)
  )

  const currentMessages = computed(() => {
    if (!activeConversationId.value) return []
    return displayMessages(activeConversationId.value) ?? []
  })

  const toggleSidebar = () => {
    showChatSidebar.value = !showChatSidebar.value
  }

  return {
    conversations,
    activities,
    messages,
    displayMessages,
    activeConversationId,
    sendMessage,
    regenerateMessage,
    continueRun,
    editMessage,
    switchMessageBranch,
    selectMapTarget,
    pinConversation,
    markConversationRead,
    deleteConversation,
    // Exposed so ChatLayout's useConversationRoute can drive route → store sync.
    selectConversation,
    isLoadingMessages,
    isStreaming,
    isConversationStreaming,
    isConversationRunning,
    stopStreaming,
    isExpanded,
    handleMouseEnter,
    handleMouseLeave,
    showChatSidebar,
    sidebarView,
    setSidebarView,
    activityFeed,
    activeConversation,
    currentMessages,
    toggleSidebar,
  }
}
