import { ref, shallowRef, type Component } from 'vue'
import { BookOpenText, Code2, Download, FileText, Folder, Image, Upload, Zap } from '@/shared/icons'
import { locale, t } from '@/shared/i18n'
import type { CloudFile, UploadProgress } from '@/features/cloud-space'
import type { SpaceChangedEvent } from '@/shared/lib/spaceEvents'
import { formatSpaceUri as escapeSpaceUri } from '@/shared/uri/resourceUri'

export const HOME_FOLDER_ORDER = ['Documents', 'Pictures', 'Projects', 'Downloads', 'Uploads']

const SPACE_FOLDER_ICONS: Record<string, Component> = {
  Documents: FileText,
  Pictures: Image,
  Projects: Code2,
  Downloads: Download,
  Uploads: Upload,
  memories: BookOpenText,
  skills: Zap,
}

export const spaceFolderIcon = (name: string): Component => SPACE_FOLDER_ICONS[name] ?? Folder

export interface UploadFolderTreeActivity {
  readonly unchanged?: boolean
  readonly deleted?: boolean
  readonly version: number
  readonly branches: readonly { readonly primary?: boolean; readonly title?: string }[]
}

/**
 * Resolves the live title for a server-bound conversation upload folder (`session_tree`).
 * Returns `''` when the entry is not a bound conversation folder, has been deleted, or has no title.
 */
export const resolveUploadFolderTitle = (
  entry: Pick<CloudFile, 'is_dir' | 'session_tree' | 'session_title' | 'session_version'>,
  treeActivities: Readonly<Record<string, UploadFolderTreeActivity | undefined>>
): string => {
  if (!entry.session_tree || !entry.is_dir) return ''
  const tree = treeActivities[entry.session_tree]
  if (!tree || tree.unchanged || tree.version < (entry.session_version ?? 0)) {
    return entry.session_title || ''
  }
  if (tree.deleted) return ''
  const branch = tree.branches.find((b) => b.primary) ?? tree.branches[0]
  return branch?.title || ''
}

/** Shared hidden-files toggle (Finder Cmd+Shift+. mental model) across master tree & detail view. */
export const fileSpaceShowHidden = ref(false)

/** Shared flag indicating an active File Space folder upload so both detail & tree pause mid-upload refreshes. */
export const fileSpaceUploading = ref(false)

/** Bumped on local mutations so FileSpaceMasterTree, composer picker, and path cache refresh. */
export const fileSpaceTreeRevision = ref(0)

/** Bumped only when an external caller mutates File Space without already reloading the detail view. */
export const fileSpaceDetailRevision = ref(0)

/** Optional directory scope event paired with the most recent local bump (empty = whole space). */
export const fileSpaceLastBumpEvent = shallowRef<SpaceChangedEvent>({})

export const bumpFileSpaceTree = (options?: {
  detailSynced?: boolean
  paths?: readonly string[]
}) => {
  fileSpaceLastBumpEvent.value = options?.paths?.length ? { paths: [...options.paths] } : {}
  fileSpaceTreeRevision.value += 1
  if (!options?.detailSynced) {
    fileSpaceDetailRevision.value += 1
  }
}

export const toggleFileSpaceHidden = () => {
  fileSpaceShowHidden.value = !fileSpaceShowHidden.value
}

export const normalizeSpacePath = (raw?: string | null): string => {
  if (!raw) return ''
  return raw.replace(/^\/+|\/+$/g, '')
}

export const splitSpacePath = (raw?: string | null): string[] => {
  const norm = normalizeSpacePath(raw)
  return norm ? norm.split('/').filter(Boolean) : []
}

export const formatSpaceUri = (raw?: string | null): string =>
  escapeSpaceUri(normalizeSpacePath(raw))

export const formatSpaceBytes = (bytes: number): string => {
  const safe = Math.max(0, bytes)
  if (safe < 1024) return `${Math.round(safe)} B`
  if (safe < 1024 * 1024) return `${(safe / 1024).toFixed(1)} KB`
  if (safe < 1024 * 1024 * 1024) return `${(safe / (1024 * 1024)).toFixed(1)} MB`
  return `${(safe / (1024 * 1024 * 1024)).toFixed(1)} GB`
}

export const formatSpaceUploadProgress = (
  progress: UploadProgress
): { pct: number; label: string } => {
  const done = progress.uploaded + progress.skipped + progress.failed
  const ratio =
    progress.totalBytes > 0
      ? progress.loadedBytes / progress.totalBytes
      : progress.total > 0
        ? done / progress.total
        : 0
  const pct = Math.min(100, Math.max(0, Math.floor(ratio * 100)))
  const countPart = progress.total > 1 ? ` ${done}/${progress.total}` : ''
  const sizePart =
    progress.totalBytes > 0
      ? ` · ${formatSpaceBytes(progress.loadedBytes)} / ${formatSpaceBytes(progress.totalBytes)}`
      : ''
  return {
    pct,
    label: t('files.uploadingWithMeta', { count: countPart, size: sizePart }),
  }
}

export const isHiddenSegment = (name: string): boolean => name.startsWith('.')

export const isHiddenSpacePath = (raw?: string | null): boolean =>
  splitSpacePath(raw).some(isHiddenSegment)

export const getAgentSpaceKind = (raw?: string | null): 'memories' | 'skills' | null => {
  const segs = splitSpacePath(raw)
  if (segs.length < 2 || segs[0] !== '.agents') return null
  if (segs[1] === 'memories') return 'memories'
  if (segs[1] === 'skills') return 'skills'
  return null
}

export const isSpaceEntryVisible = (
  entry: Pick<CloudFile, 'name' | 'path'>,
  includeHidden: boolean
): boolean => {
  if (includeHidden) return true
  if (isHiddenSegment(entry.name)) return false
  const agentKind = getAgentSpaceKind(entry.path)
  if (agentKind) {
    const segs = splitSpacePath(entry.path)
    return !segs.slice(2).some(isHiddenSegment)
  }
  return !isHiddenSpacePath(entry.path)
}

export const sortSpaceEntries = (entries: readonly CloudFile[], isRoot: boolean): CloudFile[] => {
  return [...entries].sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    const aHidden = isHiddenSegment(a.name) ? 1 : 0
    const bHidden = isHiddenSegment(b.name) ? 1 : 0
    if (aHidden !== bHidden) return aHidden - bHidden
    if (isRoot && a.is_dir && !aHidden) {
      const ai = HOME_FOLDER_ORDER.indexOf(a.name)
      const bi = HOME_FOLDER_ORDER.indexOf(b.name)
      if (ai !== -1 || bi !== -1) {
        if (ai === -1) return 1
        if (bi === -1) return -1
        return ai - bi
      }
    }
    return a.name.localeCompare(b.name, locale.value)
  })
}
