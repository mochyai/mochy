import { createPinia, setActivePinia } from 'pinia'
import { computed, defineComponent, nextTick, ref, type Ref } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useFilePreviewStore, type PreviewFile } from '@/features/file-preview'
import { useContainerTerminalStore } from '@/features/container-terminal'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useToolSourceStore } from '@/features/chat/stores/toolSourceStore'
import { useWorkspaceSlot } from './useWorkspaceSlot'

vi.mock('@/features/container-terminal/api/terminalApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/container-terminal/api/terminalApi')>()),
  preflightTerminal: async () => {},
}))

let revealDone: (() => void) | undefined
const revealCalls: Array<{ shown: boolean; immediate: boolean }> = []
vi.mock('@/features/file-preview', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/file-preview')>()),
  useWorkspaceReveal: (onHidden: () => void) => {
    revealDone = onHidden
    return {
      setRoot: vi.fn(),
      reveal: (shown: boolean, immediate: boolean) => {
        revealCalls.push({ shown, immediate })
      },
    }
  },
}))

let historyLayer: { open: Ref<boolean>; close: () => void } | undefined
vi.mock('@/shared/composables/useHistoryLayer', () => ({
  useHistoryLayer: (_key: string, open: Ref<boolean>, close: () => void) => {
    historyLayer = { open, close }
  },
}))

const fileItem = (id: string): PreviewFile => ({
  source: 'cloud-space',
  id,
  name: `${id}.txt`,
  path: `/${id}.txt`,
  size: 10,
  contentType: 'text/plain',
  previewKind: 'text',
  previewable: true,
})

let mounted: VueWrapper | undefined
afterEach(() => {
  mounted?.unmount()
  mounted = undefined
  revealCalls.length = 0
  revealDone = undefined
  historyLayer = undefined
})

function setup(mobile = false) {
  setActivePinia(createPinia())
  const isMobile = ref(mobile)
  const isDesktop = computed(() => !isMobile.value)
  const conversationId = ref<string | null>('conv-1')
  const draftKey = ref<string | null>(null)
  let slot!: ReturnType<typeof useWorkspaceSlot>
  mounted = mount(
    defineComponent({
      setup() {
        slot = useWorkspaceSlot({
          isMobile,
          isDesktop,
          conversationId,
          draftKey,
        })
        return () => null
      },
    })
  )
  const chatStore = useChatStore()
  const filePreview = useFilePreviewStore()
  const terminal = useContainerTerminalStore()
  const toolSource = useToolSourceStore()
  const openFile = (id = 'f-1') => filePreview.open(fileItem(id))
  const openTerminal = (id = 'c-1') => terminal.open({ id, state: 'running' })
  const openTool = (ids = ['tc-1']) => toolSource.open({ anchorId: 'm-1', ids, keyboard: false })
  return {
    slot,
    isMobile,
    conversationId,
    draftKey,
    chatStore,
    filePreview,
    terminal,
    toolSource,
    openFile,
    openTerminal,
    openTool,
  }
}

describe('useWorkspaceSlot', () => {
  it('stacks panes in open order (LIFO) and promotes a reopened pane to the top', async () => {
    const { slot, openFile, openTerminal, openTool } = setup(false)
    expect(slot.activeWorkspace.value).toBeNull()
    expect(slot.workspaceOpen.value).toBe(false)

    await openFile('f-1')
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('file')

    openTool(['tc-1'])
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('tool')

    // Opening a saved-output preview from inside tool source puts file above tool.
    await openFile('f-2')
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('file')

    await openTerminal('c-1')
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('terminal')

    // Closing pops strictly in reverse open order: terminal -> file -> tool.
    slot.closeTerminal()
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('file')
    expect(slot.previewClosing.value).toBe(false)

    slot.closeFile()
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('tool')
    expect(slot.previewClosing.value).toBe(false)

    // Last pane on desktop holds mounted while sliding out, then releases on hidden.
    slot.closeToolSource()
    await nextTick()
    expect(slot.previewClosing.value).toBe(true)
    expect(slot.toolSourceRequest.value).not.toBeNull()

    revealDone?.()
    await nextTick()
    expect(slot.previewClosing.value).toBe(false)
    expect(slot.toolSourceRequest.value).toBeNull()
    expect(slot.activeWorkspace.value).toBeNull()
  })

  it('closes immediately on mobile and walks the stack on back gestures', async () => {
    const { slot, openFile, openTool, openTerminal } = setup(true)
    expect(historyLayer?.open.value).toBe(false)

    openTool(['tc-1'])
    await nextTick()
    expect(historyLayer?.open.value).toBe(true)
    expect(slot.activeWorkspace.value).toBe('tool')

    await openFile('f-1')
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('file')

    await openTerminal('c-1')
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('terminal')

    historyLayer?.close()
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('file')
    expect(historyLayer?.open.value).toBe(true)

    historyLayer?.close()
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('tool')
    expect(historyLayer?.open.value).toBe(true)

    historyLayer?.close()
    await nextTick()
    expect(slot.activeWorkspace.value).toBeNull()
    expect(historyLayer?.open.value).toBe(false)
  })

  it('cancels a desktop close when the same pane reopens mid-slide, and finishes it when another opens', async () => {
    const { slot, openFile, openTool } = setup(false)

    openTool(['tc-1'])
    await nextTick()
    slot.closeToolSource()
    await nextTick()
    expect(slot.previewClosing.value).toBe(true)

    // Reopening tool source mid-slide cancels the close and keeps the new request.
    openTool(['tc-2'])
    await nextTick()
    expect(slot.previewClosing.value).toBe(false)
    expect(slot.toolSourceRequest.value?.ids).toEqual(['tc-2'])
    expect(slot.activeWorkspace.value).toBe('tool')

    // Opening file preview while tool source slides out finishes closing tool source.
    slot.closeToolSource()
    await nextTick()
    expect(slot.previewClosing.value).toBe(true)

    await openFile('f-1')
    await nextTick()
    expect(slot.previewClosing.value).toBe(false)
    expect(slot.toolSourceRequest.value).toBeNull()
    expect(slot.activeWorkspace.value).toBe('file')
  })

  it('keeps tool source open on delayed treeId hydration and same-tree branch switches, and closes on another tree or draft', async () => {
    const { slot, conversationId, draftKey, chatStore, openFile, openTool } = setup(false)
    await openFile('f-1')
    openTool(['tc-1'])
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('tool')

    // Delayed treeId hydration for the same conversation does not close tool source.
    chatStore.recordBranchTree('conv-1', 'tree-1')
    await nextTick()
    expect(slot.toolSourceRequest.value).not.toBeNull()

    // Branch switch within the same tree keeps tool source open.
    chatStore.recordBranchTree('conv-1-branch', 'tree-1')
    conversationId.value = 'conv-1-branch'
    await nextTick()
    expect(slot.toolSourceRequest.value).not.toBeNull()
    expect(slot.activeWorkspace.value).toBe('tool')

    // Switching to another tree closes tool source while keeping file preview open.
    chatStore.recordBranchTree('conv-2', 'tree-2')
    conversationId.value = 'conv-2'
    await nextTick()
    expect(slot.toolSourceRequest.value).toBeNull()
    expect(slot.activeWorkspace.value).toBe('file')

    // Opening a draft from a conversation closes tool source.
    openTool(['tc-2'])
    await nextTick()
    expect(slot.activeWorkspace.value).toBe('tool')
    conversationId.value = null
    draftKey.value = 'draft-1'
    await nextTick()
    expect(slot.toolSourceRequest.value).toBeNull()
    expect(slot.activeWorkspace.value).toBe('file')

    // Switching to another draft closes tool source too.
    openTool(['tc-3'])
    await nextTick()
    draftKey.value = 'draft-2'
    await nextTick()
    expect(slot.toolSourceRequest.value).toBeNull()
  })

  it('closes every workspace store on unmount', async () => {
    const { filePreview, terminal, toolSource, openFile, openTerminal, openTool } = setup(false)
    await openFile('f-1')
    await openTerminal('c-1')
    openTool(['tc-1'])
    await nextTick()

    mounted?.unmount()
    mounted = undefined
    expect(filePreview.currentFile).toBeNull()
    expect(terminal.hasTabs).toBe(false)
    expect(toolSource.request).toBeNull()
  })

  it('guards unsaved file preview edits on closeFile and mobile back gesture', async () => {
    const { slot, filePreview, openFile } = setup(true)
    await openFile('f-1')
    await nextTick()
    filePreview.text = 'saved'
    filePreview.isEditing = true
    filePreview.draftText = 'unsaved edit'

    historyLayer?.close()
    await nextTick()
    expect(filePreview.discardConfirmOpen).toBe(true)
    expect(slot.activeWorkspace.value).toBe('file')

    filePreview.confirmDiscard()
    await nextTick()
    expect(filePreview.currentFile).toBeNull()
    expect(slot.activeWorkspace.value).toBeNull()
  })
})
