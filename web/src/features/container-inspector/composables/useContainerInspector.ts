import { useContainerInspectorStore } from '../stores/containerInspectorStore'
import { fetchContainerFiles } from '../api/containerApi'
import {
  environmentTargetId,
  isUserMachine,
  type ContainerDetail,
  type ContainerFileEntry,
} from '../types'
import { reconcileKeyedList } from '@/shared/lib/reconcileList'

const FILES_PAGE_SIZE = 100

export function useContainerInspector() {
  const store = useContainerInspectorStore()

  const loadContainers = () => store.loadContainers()

  const toggleExpand = (id: string) => {
    store.expandedId = store.expandedId === id ? null : id
  }

  const loadFiles = async (containerId: string, path = '/', append = false) => {
    if (append && store.isFilesLoading && store.selectedContainerId === containerId) return
    const gen = store.nextFilesRequestGeneration()
    const cursor = append ? store.nextCursor || undefined : undefined
    const sameDirectory =
      !append && store.selectedContainerId === containerId && store.currentPath === path
    if (!append && !sameDirectory) {
      store.selectedContainerId = containerId
      store.currentPath = path
      store.parentPath = '/'
      store.entries = []
      store.nextCursor = ''
      store.directoryTruncated = false
    }
    store.isFilesLoading = true
    store.filesError = ''
    try {
      if (append) {
        const response = await fetchContainerFiles(containerId, path, FILES_PAGE_SIZE, cursor)
        if (!store.isFilesRequestCurrent(gen) || store.selectedContainerId !== containerId) return
        store.currentPath = response.current_path
        store.parentPath = response.parent_path
        store.entries = [...store.entries, ...response.entries]
        store.nextCursor = response.next_cursor
        store.directoryTruncated = response.truncated
        return
      }
      const targetCount = sameDirectory
        ? Math.max(FILES_PAGE_SIZE, store.entries.length)
        : FILES_PAGE_SIZE
      const collected: ContainerFileEntry[] = []
      let pageCursor: string | undefined
      let currentPath = path
      let parentPath = store.parentPath
      let nextCursor = ''
      let truncated = false
      let pageLen = 0
      do {
        const response = await fetchContainerFiles(containerId, path, FILES_PAGE_SIZE, pageCursor)
        if (!store.isFilesRequestCurrent(gen) || store.selectedContainerId !== containerId) return
        currentPath = response.current_path
        parentPath = response.parent_path
        collected.push(...response.entries)
        pageLen = response.entries.length
        nextCursor = response.next_cursor
        truncated = response.truncated
        pageCursor = nextCursor || undefined
      } while (pageCursor && pageLen > 0 && collected.length < targetCount)
      store.currentPath = currentPath
      store.parentPath = parentPath
      store.entries = reconcileKeyedList(store.entries, collected, (e) => e.path)
      store.nextCursor = nextCursor
      store.directoryTruncated = truncated
    } catch (error) {
      if (!store.isFilesRequestCurrent(gen)) return
      store.filesError = error instanceof Error ? error.message : 'Failed to load files.'
    } finally {
      if (store.isFilesRequestCurrent(gen)) {
        store.isFilesLoading = false
      }
    }
  }

  /**
   * Opens the file browser for a sandbox environment. If the environment is stopped,
   * wakes it transparently first so users see a lightweight waking state instead of an error.
   */
  const openContainer = async (containerOrId: ContainerDetail | string) => {
    const env =
      typeof containerOrId === 'string'
        ? store.containers.find((c) => c.id === containerOrId || c.world_id === containerOrId)
        : containerOrId
    if (env && !isUserMachine(env) && env.state !== 'running') {
      const woken = await store.wake(env)
      if (!woken) return
      await loadFiles(environmentTargetId(woken), '/')
      return
    }
    const targetId =
      typeof containerOrId === 'string' ? containerOrId : environmentTargetId(containerOrId)
    await loadFiles(targetId, '/')
  }

  const navigateToPath = (path: string) => {
    if (!store.selectedContainerId) return Promise.resolve()
    return loadFiles(store.selectedContainerId, path)
  }

  const loadMoreFiles = () => {
    if (!store.selectedContainerId || !store.nextCursor) return Promise.resolve()
    return loadFiles(store.selectedContainerId, store.currentPath, true)
  }

  const closeFiles = () => {
    store.nextFilesRequestGeneration()
    store.isFilesLoading = false
    store.selectedContainerId = null
    store.currentPath = '/'
    store.parentPath = '/'
    store.entries = []
    store.nextCursor = ''
    store.directoryTruncated = false
    store.filesError = ''
  }

  return {
    store,
    loadContainers,
    toggleExpand,
    loadFiles,
    openContainer,
    navigateToPath,
    loadMoreFiles,
    closeFiles,
  }
}
