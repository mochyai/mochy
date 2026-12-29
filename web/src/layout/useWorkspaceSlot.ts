import { computed, onUnmounted, ref, watch, type ComputedRef, type Ref } from 'vue'
import { storeToRefs } from 'pinia'
import { useFilePreviewStore, useWorkspaceReveal } from '@/features/file-preview'
import { useContainerTerminalStore } from '@/features/container-terminal'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useToolSourceStore } from '@/features/chat/stores/toolSourceStore'
import { useHistoryLayer } from '@/shared/composables/useHistoryLayer'

export type WorkspaceKind = 'file' | 'terminal' | 'tool'

interface WorkspaceConversation {
  id: string | null
  treeId?: string | null
  draftKey?: string | null
}

function sameWorkspaceConversation(a: WorkspaceConversation, b: WorkspaceConversation): boolean {
  if (a.id && b.id && a.id === b.id) return true
  if (a.treeId && b.treeId && a.treeId === b.treeId) return true
  if (!a.id && !b.id && (a.draftKey ?? null) === (b.draftKey ?? null)) return true
  return false
}

interface ClosingTarget {
  kind: WorkspaceKind
  close: () => void
  terminal?: string
}

/**
 * Manages the workspace column (third column on desktop, full-screen layer on mobile) as
 * an open-order LIFO stack over the file preview, container terminal, and tool source
 * panes. Closing the top pane reveals the next held pane beneath it without sliding the
 * column away; only closing the last pane slides the column shut on desktop.
 */
export function useWorkspaceSlot(options: {
  isMobile: Ref<boolean>
  isDesktop: ComputedRef<boolean>
  conversationId?: Readonly<Ref<string | null>>
  draftKey?: Readonly<Ref<string | null>>
  active?: Readonly<Ref<boolean>>
  historyKey?: 'workspace-chat' | 'workspace-files' | 'workspace-env'
}) {
  const filePreviewStore = useFilePreviewStore()
  const { currentFile: previewFile } = storeToRefs(filePreviewStore)
  const terminalStore = useContainerTerminalStore()
  const { hasTabs: hasTerminalTabs, activationToken: terminalActivationToken } =
    storeToRefs(terminalStore)
  const toolSourceStore = useToolSourceStore()
  const { request: toolSourceRequest } = storeToRefs(toolSourceStore)

  const stack = ref<WorkspaceKind[]>([])
  const isHeld = (kind: WorkspaceKind): boolean => {
    if (kind === 'file') return !!previewFile.value
    if (kind === 'terminal') return hasTerminalTabs.value
    return !!toolSourceRequest.value
  }
  const push = (kind: WorkspaceKind) => {
    stack.value = [...stack.value.filter((item) => item !== kind), kind]
  }
  const drop = (kind: WorkspaceKind) => {
    if (stack.value.includes(kind)) stack.value = stack.value.filter((item) => item !== kind)
  }

  const activeWorkspace = computed<WorkspaceKind | null>(() => {
    for (let i = stack.value.length - 1; i >= 0; i--) {
      const kind = stack.value[i]
      if (kind && isHeld(kind)) return kind
    }
    return null
  })
  const workspaceOpen = computed(() => activeWorkspace.value !== null)
  const hasBelow = (kind: WorkspaceKind) =>
    stack.value.some((item) => item !== kind && isHeld(item))

  // Closing the last pane on desktop holds its content mounted until the slide-out finishes.
  const previewClosing = ref(false)
  let closing: ClosingTarget | null = null
  const cancelClose = () => {
    previewClosing.value = false
    closing = null
  }
  const finishClose = () => {
    if (!previewClosing.value) return
    closing?.close()
    cancelClose()
  }
  const holdUntilHidden = (next: ClosingTarget) => {
    if (!options.isDesktop.value) {
      next.close()
      return
    }
    closing = next
    previewClosing.value = true
  }

  const workspaceReveal = useWorkspaceReveal(finishClose)
  watch(
    () => workspaceOpen.value && options.isDesktop.value && !previewClosing.value,
    (shown) =>
      workspaceReveal.reveal(
        shown,
        !options.isDesktop.value || window.matchMedia('(prefers-reduced-motion: reduce)').matches
      ),
    { flush: 'sync', immediate: true }
  )

  watch(
    previewFile,
    (file, previous) => {
      if (file) {
        push('file')
        if (previewClosing.value && file !== previous) {
          if (closing?.kind === 'file') cancelClose()
          else finishClose()
        }
      } else {
        drop('file')
        if (previewClosing.value && closing?.kind === 'file') cancelClose()
      }
    },
    { immediate: true }
  )

  watch(terminalActivationToken, () => {
    if (!hasTerminalTabs.value) return
    push('terminal')
    if (!previewClosing.value) return
    if (closing?.kind === 'terminal' && closing.terminal === terminalStore.activeContainerId) {
      cancelClose()
    } else {
      finishClose()
    }
  })
  watch(
    hasTerminalTabs,
    (hasTabs) => {
      if (hasTabs) {
        if (!stack.value.includes('terminal')) push('terminal')
      } else {
        drop('terminal')
        if (previewClosing.value && closing?.kind === 'terminal') cancelClose()
      }
    },
    { immediate: true }
  )

  watch(
    toolSourceRequest,
    (request, previous) => {
      if (request) {
        push('tool')
        if (previewClosing.value && request !== previous) {
          if (closing?.kind === 'tool') cancelClose()
          else finishClose()
        }
      } else {
        drop('tool')
        if (previewClosing.value && closing?.kind === 'tool') cancelClose()
      }
    },
    { immediate: true }
  )

  if (options.conversationId || options.draftKey) {
    const chatStore = useChatStore()
    const conversation = computed<WorkspaceConversation>(() => {
      const id = options.conversationId?.value ?? null
      return {
        id,
        treeId: chatStore.treeIdOf(id) || undefined,
        draftKey: options.draftKey?.value ?? null,
      }
    })
    // Tool source calls belong to the conversation tree on screen; branch switches within
    // the same tree keep the pane open while switching trees or drafts closes it.
    watch(conversation, (next, previous) => {
      if (previous && !sameWorkspaceConversation(previous, next)) toolSourceStore.close()
    })
  }

  watch(options.isMobile, () => {
    if (previewClosing.value) finishClose()
  })

  const closeFile = () => {
    if (!previewFile.value || previewClosing.value) return
    filePreviewStore.guardUnsaved(() => {
      if (hasBelow('file')) filePreviewStore.close()
      else holdUntilHidden({ kind: 'file', close: () => filePreviewStore.close() })
    })
  }

  // The terminal pane asks to close with its last tab still open, so the shell shows
  // while it slides out.
  const closeTerminal = () => {
    const terminal = terminalStore.activeContainerId
    if (previewClosing.value || !terminal) return
    const close = () => terminalStore.close(terminal)
    if (hasBelow('terminal') || terminalStore.chatTabs.length > 1) close()
    else holdUntilHidden({ kind: 'terminal', close, terminal })
  }

  const closeToolSource = () => {
    if (!toolSourceRequest.value || previewClosing.value) return
    if (hasBelow('tool')) toolSourceStore.close()
    else holdUntilHidden({ kind: 'tool', close: () => toolSourceStore.close() })
  }

  // On mobile the workspace covers the whole screen, so back closes whichever pane is on top.
  // Scoped per destination so files/env/chat layers never collide.
  useHistoryLayer(
    options.historyKey ?? 'workspace-chat',
    computed(
      () => options.isMobile.value && workspaceOpen.value && (options.active?.value ?? true)
    ),
    () => {
      if (activeWorkspace.value === 'file') closeFile()
      else if (activeWorkspace.value === 'tool') closeToolSource()
      else closeTerminal()
    }
  )

  onUnmounted(() => {
    filePreviewStore.close()
    terminalStore.closeAll()
    toolSourceStore.close()
  })

  return {
    activeWorkspace,
    workspaceOpen,
    previewClosing,
    previewFile,
    hasTerminalTabs,
    toolSourceRequest,
    closeFile,
    closeTerminal,
    closeToolSource,
    setRoot: workspaceReveal.setRoot,
  }
}
