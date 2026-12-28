import {
  Code2,
  Database,
  File,
  FileAudio,
  FileBraces,
  FileSpreadsheet,
  FileTerminal,
  FileText,
  FileVideo,
  FileZip,
  Image,
  Presentation,
} from '@/shared/icons'
import { classifyDeliverableIcon, type DeliverableIconKind } from '@/shared/icons/markdownIcons'
import { normalizePreviewKind } from './fileKinds'

const MIME_LABELS: Record<string, string> = {
  'application/pdf': 'PDF',
  'text/markdown': 'MD',
  'text/csv': 'CSV',
  'application/json': 'JSON',
  'application/zip': 'ZIP',
}

export function filePreviewIconKind(
  name: string,
  contentType?: string,
  previewKind?: string
): DeliverableIconKind {
  const classified = classifyDeliverableIcon(name, contentType ?? '')
  if (classified !== 'file') return classified
  const kind = normalizePreviewKind(previewKind, name, contentType ?? '')
  if (kind === 'markdown' || kind === 'pdf') return 'doc'
  if (kind === 'text') return 'code'
  if (kind === 'image') return 'image'
  return 'file'
}

const ICON_COMPONENTS = {
  doc: FileText,
  sheet: FileSpreadsheet,
  slide: Presentation,
  code: Code2,
  config: FileBraces,
  script: FileTerminal,
  db: Database,
  archive: FileZip,
  image: Image,
  audio: FileAudio,
  video: FileVideo,
  file: File,
} as const

export function filePreviewIcon(name: string, contentType?: string, previewKind?: string) {
  return ICON_COMPONENTS[filePreviewIconKind(name, contentType, previewKind)]
}

export function fileTypeLabel(name: string, contentType?: string): string {
  const base = name.trim().replace(/\/+$/, '')
  const dot = base.lastIndexOf('.')
  if (dot > 0 && dot < base.length - 1) {
    const ext = base.slice(dot + 1).toUpperCase()
    if (/^[A-Z0-9]{1,8}$/.test(ext)) return ext
  }
  const bareMime = (contentType ?? '').split(';')[0]?.trim().toLowerCase() ?? ''
  return MIME_LABELS[bareMime] ?? ''
}
