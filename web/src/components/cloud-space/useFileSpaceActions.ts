import { ref, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import {
  cloudEntryKey,
  resolveCloudSpacePaths,
  useCloudSpace,
  type CloudFile,
  type DeleteImpact,
} from '@/features/cloud-space'
import {
  useFilePreviewStore,
  useInspectorPreviewStore,
  type MovedCloudEntryMeta,
} from '@/features/file-preview'
import { bumpFileSpaceTree, normalizeSpacePath } from './fileSpaceState'

const parentDirOf = (raw?: string | null): string => {
  const clean = normalizeSpacePath(raw)
  const idx = clean.lastIndexOf('/')
  return idx < 0 ? '' : clean.slice(0, idx)
}

const resolveMovedPathMeta = async (path: string): Promise<MovedCloudEntryMeta | null> => {
  const files = await resolveCloudSpacePaths([path])
  const match = files[path] ?? files[`/${path}`]
  if (!match) return null
  return {
    id: match.id,
    ...(match.file_id ? { fileId: match.file_id } : {}),
    ...(match.entry_token ? { entryToken: match.entry_token } : {}),
    ...(match.version !== undefined ? { version: match.version } : {}),
    name: match.name,
    path: match.path,
  }
}

export function useFileSpaceActions(options: {
  activeFileId?: Ref<string | null>
  menuEntryId: Ref<string | null>
}) {
  const {
    store,
    moveEntry,
    moveFolder,
    getDeleteImpact,
    deleteWithImpact,
    createFolder,
    download,
  } = useCloudSpace()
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
      const dir = normalizeSpacePath(store?.currentPath)
      bumpFileSpaceTree({ detailSynced: true, paths: [dir || '.'] })
      newFolderOpen.value = false
    } catch (error) {
      actionError.value = localizeApiErrorMessage(error, t('files.errCreateFolder'))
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
      let bumpPaths: string[]
      if (payload.entry.is_dir) {
        const movedFolder = await moveFolder(payload.entry.id, payload.destPath)
        const nextDirPath = movedFolder?.path || payload.destPath
        const src = normalizeSpacePath(payload.entry.path)
        const dst = normalizeSpacePath(nextDirPath)
        bumpPaths = [src ? `${src}/` : '/', dst ? `${dst}/` : '/']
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
            ? { fileId: moved.file_id }
            : payload.entry.file_id
              ? { fileId: payload.entry.file_id }
              : {}),
          ...(moved?.entry_token ? { entryToken: moved.entry_token } : {}),
          ...(moved?.version !== undefined ? { version: moved.version } : {}),
          name: moved?.name || fallbackName,
          path: moved?.path || payload.destPath,
        }
        const srcDir = parentDirOf(payload.entry.path)
        const dstDir = parentDirOf(movedTarget.path)
        bumpPaths =
          srcDir === dstDir ? [dstDir || '.'] : [srcDir ? `${srcDir}/.` : '.', dstDir || '.']
        for (const previewStore of [inspectorPreview, chatPreview]) {
          previewStore.syncMovedCloudEntry(
            { id: payload.entry.id, fileId: payload.entry.file_id, path: payload.entry.path },
            movedTarget
          )
        }
        if (
          options.activeFileId &&
          (options.activeFileId.value === payload.entry.id || options.activeFileId.value === key)
        ) {
          options.activeFileId.value = movedTarget.id
        }
      }
      bumpFileSpaceTree({ detailSynced: true, paths: bumpPaths })
      moveTarget.value = null
    } catch (error) {
      moveError.value = localizeApiErrorMessage(error, t('files.errMove'))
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
        impactError.value = localizeApiErrorMessage(error, t('files.errLoadRefs'))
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
      const clean = normalizeSpacePath(target.path)
      const deleteScope = target.is_dir
        ? clean
          ? `${clean}/`
          : '/'
        : (() => {
            const dir = parentDirOf(clean)
            return dir ? `${dir}/.` : '.'
          })()
      bumpFileSpaceTree({ detailSynced: true, paths: [deleteScope] })
      for (const previewStore of [inspectorPreview, chatPreview]) {
        previewStore.syncDeletedCloudEntry({
          id: target.id,
          ...(target.file_id ? { fileId: target.file_id } : {}),
          path: target.path,
          isDir: target.is_dir,
        })
      }
      closeDeleteModal()
    } catch (error) {
      impactError.value = localizeApiErrorMessage(error, t('files.errDelete'))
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
      actionError.value = localizeApiErrorMessage(error, t('env.downloadFailed'))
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
