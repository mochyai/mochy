import { ref } from 'vue'
import { locale } from '@/shared/i18n'
import type { CloudFile } from '@/features/cloud-space'

export const HOME_FOLDER_ORDER = ['Documents', 'Pictures', 'Projects', 'Downloads', 'Uploads']

/** Shared hidden-files toggle (Finder Cmd+Shift+. mental model) across master tree & detail view. */
export const fileSpaceShowHidden = ref(false)

/** Bumped on folder create/delete so FileSpaceMasterTree refreshes its cached directory children. */
export const fileSpaceTreeRevision = ref(0)

export const bumpFileSpaceTree = () => {
  fileSpaceTreeRevision.value += 1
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

export const formatSpaceUri = (raw?: string | null): string => {
  const norm = normalizeSpacePath(raw)
  return norm ? `space:/${norm}` : 'space:/'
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
