import { isReadonly, ref, type Ref } from 'vue'
import { normalizeApiError } from '@/shared/api/errors'
import {
  cloudEntryKey,
  resolveCloudSpacePaths,
  useCloudSpace,
  type CloudFile,
  type DeleteImpact,
} from '@/features/cloud-space'
import { useFilePreviewStore, useInspectorPreviewStore } from '@/features/file-preview'
import { bumpFileSpaceTree } from './fileSpaceState'

const resolveMovedPathMeta = async (path: string) => {
  const files = await resolveCloudSpacePaths([path])
  return files[path] ?? files[`/${path}`] ?? null
}

export function useFileSpaceActions(options: {
  activeFileId: Ref<string | null>
  menuEntryId: Ref<string | null>
  closeInspector: () => void
}) {
  const { moveEntry, moveFolder, getDeleteImpact, deleteWithImpact, createFolder, download } =
    useCloudSpace()
  const inspectorPreview = useInspectorPreviewStore()
  const chatPreview = useFilePreviewStore()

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
        const movedFolder = await moveFolder(payload.entry.id, payload.destPath)
        const nextDirPath = movedFolder?.path || payload.destPath
        for (const previewStore of [inspectorPreview, chatPreview]) {
          void previewStore.syncMovedCloudFolder(
            payload.entry.path,
            nextDirPath,
            resolveMovedPathMeta
          )
        }
      } else {
        const moved = await moveEntry(key, payload.destPath)
        const fallbackName = payload.destPath.split('/').pop() || payload.entry.name
        const movedTarget = {
          id: moved?.id || payload.entry.id,
          ...(moved?.file_id
            ? { file_id: moved.file_id }
            : payload.entry.file_id
              ? { file_id: payload.entry.file_id }
              : {}),
          ...(moved?.entry_token ? { entry_token: moved.entry_token } : {}),
          ...(moved?.version !== undefined ? { version: moved.version } : {}),
          name: moved?.name || fallbackName,
          path: moved?.path || payload.destPath,
        }
        for (const previewStore of [inspectorPreview, chatPreview]) {
          previewStore.syncMovedCloudEntry(
            { id: payload.entry.id, file_id: payload.entry.file_id, path: payload.entry.path },
            movedTarget
          )
        }
        if (
          !isReadonly(options.activeFileId) &&
          (options.activeFileId.value === payload.entry.id || options.activeFileId.value === key)
        ) {
          options.activeFileId.value = movedTarget.id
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
        ...(target.path ? { path: target.path } : {}),
        ...(!target.is_dir && target.file_id ? { fileId: target.file_id } : {}),
      })
      if (!result.ok) {
        deleteImpact.value = result.impact
        impactDrifted.value = result.drifted || result.impact.total_refs > 0
        return
      }
      bumpFileSpaceTree()
      if (!target.is_dir) {
        const openFile = inspectorPreview.currentFile
        const openFid =
          inspectorPreview.entryFileId ||
          openFile?.fileId ||
          (openFile?.id.startsWith('f_') ? openFile.id : '')
        const targetFid = target.file_id || (target.id.startsWith('f_') ? target.id : '')
        const matchesInspector =
          openFid && targetFid
            ? openFid === targetFid
            : options.activeFileId.value === target.id ||
              options.activeFileId.value === cloudEntryKey(target)
        if (matchesInspector) {
          options.closeInspector()
        }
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
