import type { PreviewFile } from '../types'

export interface MovedCloudEntryTarget {
  id: string
  fileId?: string
  path: string
}

export interface MovedCloudEntryResult {
  id: string
  fileId?: string
  entryToken?: string
  version?: number
  name: string
  path: string
}

export interface MovedCloudEntryMeta {
  id?: string
  fileId?: string
  entryToken?: string
  version?: number
  name?: string
  path?: string
}

export interface DeletedCloudEntryTarget {
  id: string
  fileId?: string
  path: string
  isDir?: boolean
}

export type CloudPathMetaResolver = (
  path: string
) => Promise<MovedCloudEntryMeta | null | undefined>

export const normalizeCloudPath = (raw?: string | null): string =>
  (raw ?? '').replace(/^\/+|\/+$/g, '')

const parseEntryToken = (token?: string): { objectId: string; version: number } => {
  if (!token) return { objectId: '', version: 0 }
  const sep = token.indexOf(':')
  if (sep <= 0) return { objectId: token, version: 0 }
  const version = Number.parseInt(token.slice(sep + 1), 10)
  return {
    objectId: token.slice(0, sep),
    version: Number.isFinite(version) && version > 0 ? version : 0,
  }
}

export const sameEntryContentObject = (a?: string, b?: string): boolean => {
  const pa = parseEntryToken(a)
  const pb = parseEntryToken(b)
  return Boolean(pa.objectId && pb.objectId && pa.objectId === pb.objectId)
}

export const pickFresherSameObjectToken = (existing: string, incoming: string): string => {
  if (!existing || !incoming) return incoming || existing
  const pe = parseEntryToken(existing)
  const pi = parseEntryToken(incoming)
  if (pe.objectId && pe.objectId === pi.objectId && pe.version > pi.version) {
    return existing
  }
  return incoming
}

export const resolveCloudFileId = (id?: string, fileId?: string, fallback?: string): string =>
  fileId || fallback || (id?.startsWith('f_') ? id : '')

export const isSameCloudPreviewTarget = (
  current: PreviewFile | null,
  file: PreviewFile,
  entryFileId: string
): boolean => {
  if (!current || current.source !== file.source) return false
  if (current.source !== 'cloud-space') return current.id === file.id
  const curFid = resolveCloudFileId(current.id, current.fileId, entryFileId)
  const nextFid = resolveCloudFileId(file.id, file.fileId)
  if (curFid && nextFid) return curFid === nextFid
  if (current.id === file.id) return true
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
  const curFid = resolveCloudFileId(current.id, current.fileId, entryFileId)
  const oldFid = resolveCloudFileId(oldEntry.id, oldEntry.fileId)
  if (curFid && oldFid) return curFid === oldFid
  if (current.id === oldEntry.id) return true
  const curPath = normalizeCloudPath(current.path)
  const oldPath = normalizeCloudPath(oldEntry.path)
  return Boolean(oldPath) && curPath === oldPath
}

export const matchesDeletedCloudEntry = (
  current: PreviewFile | null,
  target: DeletedCloudEntryTarget,
  entryFileId: string
): current is PreviewFile => {
  if (!current || current.source !== 'cloud-space') return false
  if (target.isDir) {
    const normDir = normalizeCloudPath(target.path)
    const normCur = normalizeCloudPath(current.path)
    return Boolean(normDir) && (normCur === normDir || normCur.startsWith(`${normDir}/`))
  }
  return matchesMovedCloudEntry(current, target, entryFileId)
}

export const applyMovedCloudEntry = (
  current: PreviewFile,
  moved: MovedCloudEntryResult,
  nextEntryToken?: string
): PreviewFile => {
  const nextId = current.id.startsWith('f_') ? moved.fileId || current.id : moved.id
  return {
    ...current,
    id: nextId,
    ...(moved.fileId ? { fileId: moved.fileId } : {}),
    name: moved.name,
    path: moved.path,
    ...(nextEntryToken ? { entryToken: nextEntryToken } : {}),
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

export const applyCloudMetaRefresh = (
  current: PreviewFile,
  meta: MovedCloudEntryMeta,
  nextEntryToken?: string
): PreviewFile => {
  const nextId = current.id.startsWith('f_') ? meta.fileId || current.id : meta.id || current.id
  return {
    ...current,
    id: nextId,
    ...(meta.fileId ? { fileId: meta.fileId } : {}),
    ...(meta.name ? { name: meta.name } : {}),
    ...(meta.path ? { path: meta.path } : {}),
    ...(nextEntryToken ? { entryToken: nextEntryToken } : {}),
    ...(meta.version !== undefined ? { version: meta.version } : {}),
  }
}
