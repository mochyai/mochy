import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { useToolSourceStore } from '@/features/chat/stores/toolSourceStore'
import { useCloudSpaceStore } from '@/features/cloud-space/stores/cloudSpaceStore'
import { useContainerInspectorStore } from '@/features/container-inspector/stores/containerInspectorStore'
import { useContainerTerminalStore } from '@/features/container-terminal/stores/containerTerminalStore'
import {
  useFilePreviewStore,
  useInspectorPreviewStore,
} from '@/features/file-preview/stores/filePreviewStore'
import { useOfficialChannelStore } from '@/features/provider/stores/officialChannelStore'
import { usePreviewRevocations } from '@/shared/stores/previewRevocations'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useConversationListCache } from '@/features/chat/composables/useConversationListCache'
import { readConversationListCache } from '@/features/chat/conversationListCache'
import {
  fetchBranchEnvironment,
  lastBranchEnvironment,
  lastBranchTrust,
} from '@/features/machines/api/machineApi'
import { chatApiClient } from '@/shared/api/base'

describe('multi-account reset isolation across stores, caches, and debounced writers', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    sessionStorage.clear()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('resets all user-scoped non-chat Pinia stores on account reset', () => {
    const toolSource = useToolSourceStore()
    toolSource.open({ anchorId: 'm1', ids: ['tc1'], keyboard: false })

    const cloudSpace = useCloudSpaceStore()
    cloudSpace.navigateTo('private/docs')
    cloudSpace.setFiles([
      {
        id: 'f1',
        name: 'secret.txt',
        path: 'private/docs/secret.txt',
        is_dir: false,
        size: 12,
        content_type: 'text/plain',
        created_at: '',
      },
    ])
    cloudSpace.activeReferenceFileId = 'f1'
    const prevFilesGen = cloudSpace.nextFilesGeneration()

    const inspector = useContainerInspectorStore()
    inspector.containers = [
      {
        id: 'env-1',
        world_id: 'w-1',
        name: 'Private Env',
        state: 'running',
        trust: 'personal',
        persistent: true,
        created: 1,
      } as never,
    ]
    inspector.expandedId = 'env-1'
    inspector.selectedContainerId = 'env-1'
    const prevReqGen = inspector.nextFilesRequestGeneration()

    const terminal = useContainerTerminalStore()
    terminal.tabs.push({
      containerId: 'env-1',
      label: 'env-1',
      status: 'ready',
      error: '',
      exitCode: null,
      generation: 0,
      scope: 'chat',
    })
    terminal.activeContainerId = 'env-1'

    const filePreview = useFilePreviewStore()
    filePreview.currentFile = {
      source: 'cloud-space',
      id: 'f1',
      name: 'secret.txt',
      path: 'secret.txt',
      size: 10,
      contentType: 'text/plain',
      previewKind: 'text',
      previewable: true,
    }
    const inspectorPreview = useInspectorPreviewStore()
    inspectorPreview.currentFile = filePreview.currentFile

    const official = useOfficialChannelStore()
    official.channels = [{ id: 'ch-1', name: 'Official', balance: 50, position: 0 } as never]
    official.loaded = true

    const revocations = usePreviewRevocations()
    revocations.markInactive('prev-1')

    const prefs = usePreferenceStore()
    prefs.memoryEnabled = true
    prefs.memoryLoaded = true
    prefs.manualChannelSwitch = true

    notifyAccountReset()

    expect(toolSource.request).toBeNull()
    expect(cloudSpace.files).toEqual([])
    expect(cloudSpace.currentPath).toBe('')
    expect(cloudSpace.activeReferenceFileId).toBeNull()
    expect(cloudSpace.isFilesGenerationCurrent(prevFilesGen)).toBe(false)
    expect(inspector.containers).toEqual([])
    expect(inspector.expandedId).toBeNull()
    expect(inspector.selectedContainerId).toBeNull()
    expect(inspector.isFilesRequestCurrent(prevReqGen)).toBe(false)
    expect(terminal.tabs).toEqual([])
    expect(terminal.activeContainerId).toBeNull()
    expect(filePreview.currentFile).toBeNull()
    expect(inspectorPreview.currentFile).toBeNull()
    expect(official.channels).toEqual([])
    expect(official.loaded).toBe(false)
    expect(revocations.revokedPreviewIds).toEqual({})
    expect(prefs.memoryEnabled).toBe(false)
    expect(prefs.memoryLoaded).toBe(false)
    expect(prefs.manualChannelSwitch).toBe(false)
  })

  it('clears machineApi module-level branch environment caches on account reset', async () => {
    vi.spyOn(chatApiClient, 'get').mockResolvedValueOnce({
      data: { branch_id: 'b-1', tree_id: 't-1', trust: 'isolated', mounts: [] },
    } as never)
    await fetchBranchEnvironment('b-1')
    expect(lastBranchTrust('b-1')).toBe('isolated')
    expect(lastBranchEnvironment('b-1')?.tree_id).toBe('t-1')

    notifyAccountReset()
    expect(lastBranchTrust('b-1')).toBeUndefined()
    expect(lastBranchEnvironment('b-1')).toBeUndefined()
  })

  it('cancels pending conversationListCache debounced write on account reset', async () => {
    vi.useFakeTimers()
    const chatStore = useChatStore()
    useConversationListCache(chatStore)

    chatStore.setConversations([
      {
        id: 'b-a',
        treeId: 't-a',
        sessionId: 'b-a',
        title: 'Secret A',
        updatedAt: Date.now(),
        unreadCount: 0,
      },
    ])
    await nextTick()

    notifyAccountReset()
    localStorage.clear()

    await vi.advanceTimersByTimeAsync(500)
    expect(readConversationListCache()).toBeNull()
  })
})
