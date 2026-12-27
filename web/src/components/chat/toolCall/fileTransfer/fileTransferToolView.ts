import { t } from '@/shared/i18n'
import type {
  DeleteToolDisplayMeta,
  ToolDisplayMeta,
  ToolProgressMeta,
} from '@/features/chat/types'
import { getBooleanField, getNumberField, getStringField, isPlainObject } from '../toolCallFormat'
import { displayFilePath, resourcePathBadge } from '../toolFilePath'
import { getUrlHost } from '../webSearch/webSearchResults'

export type FriendlyCloudSyncDirection = 'pull' | 'push' | 'copy'

export interface FriendlyCloudSyncView {
  kind: 'cloud-sync'
  displayName: string
  direction: FriendlyCloudSyncDirection
  source: string
  target: string
  scopeBadge?: string
  hasResult: boolean
  newCount: number
  updatedCount: number
  unchangedCount: number
  errorCount: number
  files: string[]
  createdEnvironment: boolean
  progress?: ToolProgressMeta
}

export type FriendlyCloudObjectAction = 'link' | 'info' | 'delete'

export interface FriendlyCloudObjectView {
  kind: 'cloud-object'
  displayName: string
  action: FriendlyCloudObjectAction
  path: string
  scopeBadge?: string
  fileId?: string
  // Only http(s) or app-relative /api links; anything else is not rendered as a link.
  url: string
  host: string
  expiresInSeconds: number
  permanent?: boolean
  size: number
  contentType: string
  modTime: string
  hasResult: boolean
}

export interface FriendlyFileMoveView {
  kind: 'file-move'
  displayName: string
  source: string
  target: string
  scopeBadge: string
  overwrite: boolean
  movedFiles: number
  isDir: boolean
  hasResult: boolean
}

export interface FriendlyFileDeleteView {
  kind: 'file-delete'
  displayName: string
  filePath: string
  displayPath: string
  scopeBadge: string
  recursive: boolean
  isDir: boolean
  deletedCount?: number
  hasResult: boolean
}

export type UnifiedFileToolView =
  | FriendlyCloudSyncView
  | FriendlyCloudObjectView
  | FriendlyFileMoveView
  | FriendlyFileDeleteView

const COPY_TOOL_NAMES = new Set(['copy'])
const MOVE_TOOL_NAMES = new Set(['move'])
const DELETE_TOOL_NAMES = new Set(['delete', 'delete_file', 'deletefile'])
const FILE_INFO_TOOL_NAMES = new Set(['fileinfo', 'file_info'])
const FILE_DOWNLOAD_LINK_TOOL_NAMES = new Set(['filedownloadlink', 'file_download_link'])

const DIR_DELETE_RE = /^Directory deleted successfully: .+?\((\d+)\s+files?\)/i
const FILE_DELETE_RE = /^File deleted successfully:\s*(.+)$/i

function safeDownloadUrl(value: string): { url: string; host: string } {
  const trimmed = value.trim()
  if (!trimmed) return { url: '', host: '' }
  if (trimmed.startsWith('/') && !trimmed.startsWith('//')) {
    const host =
      typeof window !== 'undefined' && window.location?.host
        ? window.location.host
        : t('tools.name.downloadLinkHost')
    return { url: trimmed, host }
  }
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') {
      return { url: parsed.href, host: getUrlHost(parsed.href) }
    }
  } catch {
    // Reject non-HTTP(S) schemes such as javascript:.
  }
  return { url: '', host: '' }
}

function buildCopyView(
  parsedArgs: unknown,
  parsedResult: unknown,
  progress: ToolProgressMeta | undefined
): FriendlyCloudSyncView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : null
  const rawSource =
    (result && getStringField(result, ['source']).trim()) ||
    getStringField(args, ['source', 'src']).trim()
  const rawDest =
    (result && getStringField(result, ['dest']).trim()) ||
    getStringField(args, ['dest', 'dst']).trim()
  const files = result
    ? getStringField(result, ['details'])
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => line && !line.startsWith('... and '))
    : []

  return {
    kind: 'cloud-sync',
    displayName: t('tools.name.fileCopy'),
    direction: 'copy',
    source: rawSource ? displayFilePath(rawSource) : '',
    target: rawDest ? displayFilePath(rawDest) : '',
    scopeBadge: resourcePathBadge(rawSource) || resourcePathBadge(rawDest),
    hasResult: result !== null,
    newCount: result ? getNumberField(result, ['new']) : 0,
    updatedCount: result ? getNumberField(result, ['updated']) : 0,
    unchangedCount: result ? getNumberField(result, ['unchanged']) : 0,
    errorCount: result ? getNumberField(result, ['errors']) : 0,
    files,
    createdEnvironment: !!result && !!getStringField(result, ['created_env_id']),
    ...(progress ? { progress } : {}),
  }
}

function buildMoveView(parsedArgs: unknown, parsedResult: unknown): FriendlyFileMoveView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : null
  const rawSource =
    (result && getStringField(result, ['source']).trim()) ||
    getStringField(args, ['source', 'src']).trim()
  const rawDest =
    (result && getStringField(result, ['dest']).trim()) ||
    getStringField(args, ['dest', 'dst']).trim()
  const isDir = result ? getBooleanField(result, ['is_dir']) : false
  const movedFiles = result ? getNumberField(result, ['moved_files']) : 0

  return {
    kind: 'file-move',
    displayName: isDir ? t('tools.name.dirMove') : t('tools.name.fileMove'),
    source: rawSource ? displayFilePath(rawSource) : '',
    target: rawDest ? displayFilePath(rawDest) : '',
    scopeBadge: resourcePathBadge(rawSource) || resourcePathBadge(rawDest),
    overwrite: getBooleanField(args, ['overwrite']),
    movedFiles,
    isDir,
    hasResult: result !== null && ('moved_files' in result || 'dest' in result),
  }
}

function buildDeleteView(
  parsedArgs: unknown,
  parsedResult: unknown,
  toolDisplay?: DeleteToolDisplayMeta
): FriendlyFileDeleteView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const recursive = getBooleanField(args, ['recursive'])

  if (toolDisplay) {
    const rawPath =
      toolDisplay.target || getStringField(args, ['file_path', 'filePath', 'path']).trim()
    const isDir = toolDisplay.is_dir === true
    return {
      kind: 'file-delete',
      displayName: isDir ? t('tools.name.dirDelete') : t('tools.name.fileDelete'),
      filePath: rawPath,
      displayPath: rawPath ? displayFilePath(rawPath) : '',
      scopeBadge: resourcePathBadge(rawPath),
      recursive,
      isDir,
      deletedCount: toolDisplay.deleted_count,
      hasResult: true,
    }
  }

  const rawPath = getStringField(args, ['file_path', 'filePath', 'path']).trim()
  const text = typeof parsedResult === 'string' ? parsedResult.trim() : ''
  const dirMatch = text ? DIR_DELETE_RE.exec(text) : null
  const fileMatch = text ? FILE_DELETE_RE.exec(text) : null
  const isDir = recursive || !!dirMatch
  const deletedCount = dirMatch ? Number(dirMatch[1]) : fileMatch ? 1 : 0

  return {
    kind: 'file-delete',
    displayName: isDir ? t('tools.name.dirDelete') : t('tools.name.fileDelete'),
    filePath: rawPath,
    displayPath: rawPath ? displayFilePath(rawPath) : '',
    scopeBadge: resourcePathBadge(rawPath),
    recursive,
    isDir,
    deletedCount,
    hasResult: Boolean(dirMatch || fileMatch),
  }
}

function buildFileInfoView(parsedArgs: unknown, parsedResult: unknown): FriendlyCloudObjectView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : {}
  const rawPath = getStringField(result, ['path']) || getStringField(args, ['path', 'file_path'])
  const hasResult = 'size' in result && ('path' in result || 'content_type' in result)

  return {
    kind: 'cloud-object',
    displayName: t('tools.name.fileInfo'),
    action: 'info',
    path: rawPath ? displayFilePath(rawPath) : '',
    scopeBadge: resourcePathBadge(rawPath),
    fileId: getStringField(result, ['file_id']) || undefined,
    url: '',
    host: '',
    expiresInSeconds: 0,
    size: getNumberField(result, ['size']),
    contentType: getStringField(result, ['content_type']),
    modTime: getStringField(result, ['mod_time']),
    hasResult,
  }
}

function buildFileDownloadLinkView(
  parsedArgs: unknown,
  parsedResult: unknown
): FriendlyCloudObjectView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : {}
  const rawPath = getStringField(result, ['path']) || getStringField(args, ['path', 'file_path'])
  const { url, host } = safeDownloadUrl(getStringField(result, ['url']))
  const expiresInSeconds = getNumberField(result, ['expires_in'])

  return {
    kind: 'cloud-object',
    displayName: t('tools.name.downloadLink'),
    action: 'link',
    path: rawPath ? displayFilePath(rawPath) : '',
    scopeBadge: resourcePathBadge(rawPath),
    url,
    host,
    expiresInSeconds,
    permanent: Boolean(url) && expiresInSeconds === 0 && !('expires_in' in result),
    size: 0,
    contentType: '',
    modTime: '',
    hasResult: Boolean(url),
  }
}

export function buildUnifiedFileToolView(
  normalizedName: string,
  parsedArgs: unknown,
  parsedResult: unknown,
  options: {
    status?: string
    requireComplete: boolean
    settled: boolean
    progress?: ToolProgressMeta
    toolDisplay?: ToolDisplayMeta
  }
): UnifiedFileToolView | null {
  if (COPY_TOOL_NAMES.has(normalizedName)) {
    const view = buildCopyView(parsedArgs, parsedResult, options.progress)
    if (options.requireComplete && (!view.source || !view.target)) return null
    if (options.settled && !view.hasResult) return null
    return view
  }

  if (MOVE_TOOL_NAMES.has(normalizedName)) {
    const view = buildMoveView(parsedArgs, parsedResult)
    if (options.requireComplete && (!view.source || !view.target)) return null
    if (options.settled && !view.hasResult) return null
    return view
  }

  if (DELETE_TOOL_NAMES.has(normalizedName)) {
    const deleteDisplay = options.toolDisplay?.kind === 'delete' ? options.toolDisplay : undefined
    const view = buildDeleteView(parsedArgs, parsedResult, deleteDisplay)
    if (options.requireComplete && !view.filePath) return null
    if (options.settled && !view.hasResult) return null
    return view
  }

  if (FILE_INFO_TOOL_NAMES.has(normalizedName)) {
    const view = buildFileInfoView(parsedArgs, parsedResult)
    return options.settled && !view.hasResult ? null : view
  }

  if (FILE_DOWNLOAD_LINK_TOOL_NAMES.has(normalizedName)) {
    const view = buildFileDownloadLinkView(parsedArgs, parsedResult)
    return options.settled && !view.hasResult ? null : view
  }

  return null
}
