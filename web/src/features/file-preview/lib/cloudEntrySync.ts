import type { CloudEntryMeta, PreviewFile } from '../types'

export interface MovedCloudEntryTarget {
  id: string
  file_id?: string
  path: string
}

export interface MovedCloudEntryResult {
  id: string
  file_id?: string
  entry_token?: string
  version?: number
  name: string
  path: string
}

export interface MovedCloudEntryMeta {
  id?: string
  file_id?: string
  entry_token?: string
  version?: number
  name?: string
  path?: string
}

export type CloudPathMetaResolver = (
  path: string
) => Promise<MovedCloudEntryMeta | null | undefined>

export const normalizeCloudPath = (raw?: string | null): string =>
  (raw ?? '').replace(/^\/+|\/+$/g, '')

export const isSameCloudPreviewTarget = (
  current: PreviewFile | null,
  file: PreviewFile,
  entryFileId: string
): boolean => {
  if (!current || current.source !== file.source) return false
  if (current.id === file.id) return true
  if (current.source !== 'cloud-space') return false
  if (
    (file.fileId &&
      (file.fileId === current.id ||
        file.fileId === current.fileId ||
        file.fileId === entryFileId)) ||
    (current.fileId && current.fileId === file.id) ||
    (entryFileId && entryFileId === file.id)
  ) {
    return true
  }
  const curPath = normalizeCloudPath(current.path)
  const nextPath = normalizeCloudPath(file.path)
  return Boolean(curPath && nextPath && curPath === nextPath)
}

export const matchesMovedCloudEntry = (
  current: PreviewFile | null,
  oldEntry: MovedCloudEntryTarget,
  entryFileId: string
): current is PreviewFile => {
  if (!current || current.source !== 'cloud-space') return false
  if (current.id === oldEntry.id) return true
  if (
    oldEntry.file_id &&
    (current.id === oldEntry.file_id || current.fileId === oldEntry.file_id)
  ) {
    return true
  }
  if (entryFileId && (entryFileId === oldEntry.id || entryFileId === oldEntry.file_id)) {
    return true
  }
  const curPath = normalizeCloudPath(current.path)
  const oldPath = normalizeCloudPath(oldEntry.path)
  return Boolean(oldPath) && curPath === oldPath
}

export const applyMovedCloudEntry = (
  current: PreviewFile,
  moved: MovedCloudEntryResult
): PreviewFile => {
  const nextId = current.id.startsWith('f_') ? moved.file_id || current.id : moved.id
  return {
    ...current,
    id: nextId,
    ...(moved.file_id ? { fileId: moved.file_id } : {}),
    name: moved.name,
    path: moved.path,
    ...(moved.entry_token ? { entryToken: moved.entry_token } : {}),
    ...(moved.version !== undefined ? { version: moved.version } : {}),
  }
}

export const resolveMovedFolderFilePath = (
  currentPath: string,
  oldDirPath: string,
  newDirPath: string
): string | null => {
  const normOld = normalizeCloudPath(oldDirPath)
  const normNew = normalizeCloudPath(newDirPath)
  const normCur = normalizeCloudPath(currentPath)
  if (!normOld || !normCur.startsWith(`${normOld}/`)) return null
  const suffix = normCur.slice(normOld.length)
  return normNew ? `${normNew}${suffix}` : suffix.replace(/^\/+/, '')
}

export const applyCloudEntryMetaRefresh = (
  current: PreviewFile,
  meta: CloudEntryMeta
): PreviewFile => ({
  ...current,
  ...(meta.fileId ? { fileId: meta.fileId } : {}),
  ...(meta.entryToken ? { entryToken: meta.entryToken } : {}),
  ...(meta.version !== undefined ? { version: meta.version } : {}),
})

export const applyResolvedCloudMetaRefresh = (
  current: PreviewFile,
  resolved: MovedCloudEntryMeta
): PreviewFile => {
  const nextId = current.id.startsWith('f_')
    ? resolved.file_id || current.id
    : resolved.id || current.id
  return {
    ...current,
    id: nextId,
    ...(resolved.file_id ? { fileId: resolved.file_id } : {}),
    ...(resolved.name ? { name: resolved.name } : {}),
    ...(resolved.path ? { path: resolved.path } : {}),
    ...(resolved.entry_token ? { entryToken: resolved.entry_token } : {}),
    ...(resolved.version !== undefined ? { version: resolved.version } : {}),
  }
}
