import { t } from '@/shared/i18n'
import { parseResourceUri } from '@/shared/uri/resourceUri'

const WORKSPACE = '/workspace/'

// The path a file tool card shows: a resource reference, well formed or not, as
// written; a file in the sandbox workspace relative to it; otherwise the path as
// given without its leading slashes.
export const displayFilePath = (path: string): string => {
  if (parseResourceUri(path).kind !== 'path') return path
  const workspaceIndex = path.indexOf(WORKSPACE)
  if (workspaceIndex >= 0) return path.slice(workspaceIndex + WORKSPACE.length)
  return path.replace(/^\/+/, '') || path
}

/** Short scope badge for resource URIs shown in file tool headers; empty for native paths. */
export const resourcePathBadge = (path: string): string => {
  const parsed = parseResourceUri(path)
  if (parsed.kind === 'space') return t('session.panel.fileSpace')
  if (parsed.kind === 'attachment') return t('session.panel.sessionAttachment')
  return ''
}
