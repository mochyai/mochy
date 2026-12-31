import { t } from '@/shared/i18n'
import { useCloudSpaceStore } from '../stores/cloudSpaceStore'
import {
  fetchCloudFiles,
  uploadCloudFile,
  requestUploadPlan,
  commitCloudSpaceUploads,
  deleteCloudFile,
  createCloudFolder,
  deleteCloudFolder,
  moveCloudEntry,
  moveCloudFolder,
  getCloudDeleteImpact,
  deleteCloudWithImpact,
  extractDeleteConflictImpact,
  fetchCloudEntryReferences,
  type DeleteWithImpactOptions,
} from '../api/cloudSpaceApi'
import { downloadCloudFile } from '../lib/download'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { ApiClientError, normalizeApiError } from '@/shared/api/errors'
import { uploadToPresignedUrl } from '@/shared/api/fileUploadApi'
import { canUseProxy } from '@/shared/composables/useFileUpload'
import { sha256File } from '@/shared/lib/sha256'
import type { CloudFile, DeleteImpact, FileReference } from '../types'

export const cloudEntryKey = (file: Pick<CloudFile, 'id' | 'file_id' | 'is_dir'>): string =>
  !file.is_dir && file.file_id ? file.file_id : file.id

export interface SpaceDeleteWithImpactOptions extends DeleteWithImpactOptions {
  path?: string
  fileId?: string
}

export type DeleteWithImpactResult =
  | { ok: true }
  | { ok: false; impact: DeleteImpact; drifted: boolean }

export interface CloudEntryDeletedEvent {
  id: string
  isDir: boolean
  path?: string
  fileId?: string
}

type CloudEntryDeletedListener = (ev: CloudEntryDeletedEvent) => void

const deleteListeners = new Set<CloudEntryDeletedListener>()

export function onCloudEntryDeleted(listener: CloudEntryDeletedListener): () => void {
  deleteListeners.add(listener)
  return () => {
    deleteListeners.delete(listener)
  }
}

function notifyCloudEntryDeleted(ev: CloudEntryDeletedEvent) {
  for (const listener of [...deleteListeners]) {
    try {
      listener(ev)
    } catch (error) {
      console.warn('[cloud-space] delete listener error', error)
    }
  }
}

export interface LoadFilesOptions {
  silent?: boolean
}

export function useCloudSpace() {
  const store = useCloudSpaceStore()

  const loadFiles = async (query?: string, options?: LoadFilesOptions) => {
    const silent = Boolean(options?.silent)
    const gen = store.nextFilesGeneration()
    const offset = (store.page - 1) * store.pageSize
    const path = store.currentPath || undefined
    if (!silent) {
      store.setLoading(true)
      store.setLoadError('')
    }
    try {
      let res = await fetchCloudFiles(query, store.pageSize, offset, path)
      if (!store.isFilesGenerationCurrent(gen)) return
      let targetPage = store.page
      if (res.total === 0 && store.page > 1) {
        targetPage = 1
      } else if (
        store.pageSize > 0 &&
        res.total > 0 &&
        (store.page - 1) * store.pageSize >= res.total
      ) {
        const clampedPage = Math.max(1, Math.ceil(res.total / store.pageSize))
        if (clampedPage !== store.page) {
          res = await fetchCloudFiles(
            query,
            store.pageSize,
            (clampedPage - 1) * store.pageSize,
            path
          )
          if (!store.isFilesGenerationCurrent(gen)) return
          targetPage = clampedPage
        }
      }
      if (store.page !== targetPage) {
        store.page = targetPage
      }
      store.setFiles(res.files)
      store.setTotal(res.total)
      if (silent) {
        store.setLoadError('')
      }
    } catch (error) {
      if (!store.isFilesGenerationCurrent(gen)) return
      if (!silent) {
        store.setFiles([])
        store.setTotal(0)
        store.setLoadError(localizeApiErrorMessage(error, t('files.errLoadDir')))
      }
    } finally {
      if (store.isFilesGenerationCurrent(gen)) {
        store.setLoading(false)
      }
    }
  }

  const reload = (options?: LoadFilesOptions) => loadFiles(store.searchQuery || undefined, options)

  const upload = async (file: File) => {
    const base = store.currentPath
    const path = base || undefined
    const contentType = file.type || 'application/octet-stream'
    let stage: 'presign' | 'put' | 'commit' = 'presign'
    let handledDirect = false

    try {
      const sha256 = await sha256File(file)
      const plan = await requestUploadPlan(base, [
        {
          rel: file.name,
          size: file.size,
          sha256,
          content_type: contentType,
        },
      ])
      const entry = plan.files[0]
      if (entry?.status === 'unchanged') {
        handledDirect = true
      } else if (entry?.status === 'rejected') {
        throw new ApiClientError({
          kind: 'http',
          status: entry.error === 'access denied' ? 403 : 400,
          message: entry.error || 'Upload rejected',
        })
      } else if (
        entry?.status === 'upload' &&
        entry.mode === 'direct' &&
        entry.upload_url &&
        entry.object_id
      ) {
        stage = 'put'
        await uploadToPresignedUrl(entry.upload_url, file, entry.content_type || contentType, {
          headers: entry.headers,
          staged: true,
        })
        stage = 'commit'
        await commitCloudSpaceUploads({ object_ids: [entry.object_id] })
        handledDirect = true
      }
    } catch (error) {
      const normalized = normalizeApiError(error)
      if (stage === 'commit' || !canUseProxy(normalized, stage)) throw normalized
      console.warn(
        `[cloud-space upload] ${stage} failed, falling back to proxy`,
        normalized.status ?? normalized.kind
      )
    }

    if (!handledDirect) {
      await uploadCloudFile(file, path)
    }

    store.page = 1
    await reload()
  }

  const resolveDeletedEvent = (
    id: string,
    isDir: boolean,
    hint?: { path?: string; fileId?: string }
  ): CloudEntryDeletedEvent => {
    const match = store.files.find(
      (f) => f.is_dir === isDir && (f.id === id || (!isDir && f.file_id === id))
    )
    const path = hint?.path || match?.path
    const fileId = hint?.fileId || match?.file_id
    return {
      id,
      isDir,
      ...(path ? { path } : {}),
      ...(fileId ? { fileId } : {}),
    }
  }

  const remove = async (id: string) => {
    const deleted = resolveDeletedEvent(id, false)
    await deleteCloudFile(id)
    notifyCloudEntryDeleted(deleted)
    if (store.files.length === 1 && store.page > 1) {
      store.page--
    }
    await reload()
  }

  const removeFolder = async (id: string) => {
    const deleted = resolveDeletedEvent(id, true)
    await deleteCloudFolder(id)
    notifyCloudEntryDeleted(deleted)
    if (store.files.length === 1 && store.page > 1) {
      store.page--
    }
    await reload()
  }

  const moveEntry = async (id: string, destPath: string): Promise<CloudFile> => {
    const moved = await moveCloudEntry(id, destPath)
    await reload()
    return moved
  }

  const moveFolder = async (id: string, destPath: string) => {
    const moved = await moveCloudFolder(id, destPath)
    await reload()
    return moved
  }

  const getDeleteImpact = async (id: string, isDir: boolean): Promise<DeleteImpact> =>
    getCloudDeleteImpact(id, isDir)

  const deleteWithImpact = async (
    id: string,
    isDir: boolean,
    options: SpaceDeleteWithImpactOptions = {}
  ): Promise<DeleteWithImpactResult> => {
    const deleted = resolveDeletedEvent(id, isDir, {
      path: options.path,
      fileId: options.fileId,
    })
    try {
      await deleteCloudWithImpact(id, isDir, {
        force: options.force,
        impactToken: options.impactToken,
      })
      notifyCloudEntryDeleted(deleted)
      if (store.files.length === 1 && store.page > 1) {
        store.page--
      }
      await reload()
      return { ok: true }
    } catch (error) {
      const conflict = extractDeleteConflictImpact(error)
      if (conflict) {
        return { ok: false, impact: conflict.impact, drifted: conflict.drifted }
      }
      throw error
    }
  }

  const clearReferences = () => {
    store.clearReferences()
  }

  const getReferences = async (id: string): Promise<FileReference[]> => {
    const gen = store.nextReferencesGeneration()
    store.activeReferenceFileId = id
    store.setReferences([])
    store.setReferencesLoading(true)
    try {
      const refs = await fetchCloudEntryReferences(id)
      if (!store.isReferencesGenerationCurrent(gen) || store.activeReferenceFileId !== id) {
        return []
      }
      store.setReferences(refs)
      return refs
    } catch {
      if (store.isReferencesGenerationCurrent(gen) && store.activeReferenceFileId === id) {
        store.setReferences([])
      }
      return []
    } finally {
      if (store.isReferencesGenerationCurrent(gen)) {
        store.setReferencesLoading(false)
      }
    }
  }

  const createFolder = async (name: string) => {
    const fullPath = store.currentPath ? `${store.currentPath}/${name}` : name
    await createCloudFolder(fullPath)
    await reload()
  }

  const navigateInto = (dirPath: string) => {
    store.navigateTo(dirPath.replace(/\/$/, ''))
    reload()
  }

  const navigateToPath = (path: string) => {
    store.navigateTo(path)
    reload()
  }

  const download = async (id: string) => {
    const file = store.files.find((f) => f.id === id || f.file_id === id)
    await downloadCloudFile(id, file?.name ?? '')
  }

  return {
    store,
    loadFiles,
    reload,
    upload,
    remove,
    removeFolder,
    moveEntry,
    moveFolder,
    getDeleteImpact,
    deleteWithImpact,
    getReferences,
    clearReferences,
    createFolder,
    navigateInto,
    navigateToPath,
    download,
  }
}
