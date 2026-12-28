import { ref, type Ref } from 'vue'
import { normalizeApiError } from '@/shared/api/errors'
import {
  cloudEntryKey,
  useCloudSpace,
  type CloudFile,
  type DeleteImpact,
} from '@/features/cloud-space'
import type { PreviewFile } from '@/features/file-preview'
import { bumpFileSpaceTree } from './fileSpaceState'

export function useFileSpaceActions(options: {
  activeFileId: Ref<string | null>
  currentFile: Ref<PreviewFile | null>
  menuEntryId: Ref<string | null>
  closeInspector: () => void
}) {
  const { moveEntry, moveFolder, getDeleteImpact, deleteWithImpact, createFolder, download } =
    useCloudSpace()

  const newFolderOpen = ref(false)
  const creatingFolder = ref(false)
  const moveTarget = ref<CloudFile | null>(null)
  const moveMode = ref<'rename' | 'move'>('rename')
  const moving = ref(false)
  const moveError = ref('')
  const deleteTarget = ref<CloudFile | null>(null)
  const deleting = ref(false)
  const deleteImpact = ref<DeleteImpact | null>(null)
  const impactLoading = ref(false)
  const impactError = ref('')
  const impactDrifted = ref(false)
  const actionError = ref('')

  const confirmNewFolder = async (name: string) => {
    creatingFolder.value = true
    actionError.value = ''
    try {
      await createFolder(name)
      bumpFileSpaceTree()
      newFolderOpen.value = false
    } catch (error) {
      actionError.value = normalizeApiError(error, '新建文件夹失败').message
    } finally {
      creatingFolder.value = false
    }
  }

  const openMoveModal = (entry: CloudFile, mode: 'rename' | 'move') => {
    options.menuEntryId.value = null
    moveError.value = ''
    moveMode.value = mode
    moveTarget.value = entry
  }

  const confirmMove = async (payload: { entry: CloudFile; destPath: string }) => {
    moving.value = true
    moveError.value = ''
    try {
      const key = cloudEntryKey(payload.entry)
      if (payload.entry.is_dir) {
        await moveFolder(payload.entry.id, payload.destPath)
      } else {
        await moveEntry(key, payload.destPath)
        if (
          (options.activeFileId.value === payload.entry.id || options.activeFileId.value === key) &&
          options.currentFile.value?.source === 'cloud-space'
        ) {
          const nextName = payload.destPath.split('/').pop() || payload.entry.name
          options.currentFile.value = {
            ...options.currentFile.value,
            name: nextName,
            path: payload.destPath,
          }
        }
      }
      bumpFileSpaceTree()
      moveTarget.value = null
    } catch (error) {
      moveError.value = normalizeApiError(error, '移动失败').message
    } finally {
      moving.value = false
    }
  }

  const openDeleteModal = async (entry: CloudFile) => {
    options.menuEntryId.value = null
    deleteTarget.value = entry
    deleteImpact.value = null
    impactError.value = ''
    impactDrifted.value = false
    impactLoading.value = true
    try {
      const impact = await getDeleteImpact(cloudEntryKey(entry), entry.is_dir)
      if (deleteTarget.value?.id === entry.id) deleteImpact.value = impact
    } catch (error) {
      if (deleteTarget.value?.id === entry.id) {
        impactError.value = normalizeApiError(error, '无法读取引用信息').message
      }
    } finally {
      if (deleteTarget.value?.id === entry.id) impactLoading.value = false
    }
  }

  const closeDeleteModal = () => {
    deleteTarget.value = null
    deleteImpact.value = null
    impactError.value = ''
    impactDrifted.value = false
  }

  const confirmDelete = async (target: CloudFile) => {
    deleting.value = true
    impactError.value = ''
    impactDrifted.value = false
    try {
      const impact = deleteImpact.value
      const result = await deleteWithImpact(cloudEntryKey(target), target.is_dir, {
        force: Boolean(impact && impact.total_refs > 0),
        impactToken: impact?.impact_token,
      })
      if (!result.ok) {
        deleteImpact.value = result.impact
        impactDrifted.value = result.drifted || result.impact.total_refs > 0
        return
      }
      bumpFileSpaceTree()
      if (
        !target.is_dir &&
        (options.activeFileId.value === target.id ||
          options.activeFileId.value === cloudEntryKey(target))
      ) {
        options.closeInspector()
      }
      closeDeleteModal()
    } catch (error) {
      impactError.value = normalizeApiError(error, '删除失败').message
    } finally {
      deleting.value = false
    }
  }

  const downloadEntry = async (entry: CloudFile) => {
    options.menuEntryId.value = null
    actionError.value = ''
    try {
      await download(cloudEntryKey(entry))
    } catch (error) {
      actionError.value = normalizeApiError(error, '下载失败').message
    }
  }

  return {
    newFolderOpen,
    creatingFolder,
    moveTarget,
    moveMode,
    moving,
    moveError,
    deleteTarget,
    deleting,
    deleteImpact,
    impactLoading,
    impactError,
    impactDrifted,
    actionError,
    confirmNewFolder,
    openMoveModal,
    confirmMove,
    openDeleteModal,
    closeDeleteModal,
    confirmDelete,
    downloadEntry,
  }
}
