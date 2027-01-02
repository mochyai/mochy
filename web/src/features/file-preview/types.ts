export type PreviewSource = 'cloud-space' | 'container' | 'attachment'

export type PreviewKind = 'text' | 'markdown' | 'image' | 'pdf' | 'unsupported'

export interface PreviewFile {
  source: PreviewSource
  id: string
  fileId?: string
  entryToken?: string
  version?: number
  containerId?: string
  branchId?: string
  ref?: string
  name: string
  path: string
  size: number
  contentType: string
  previewKind: PreviewKind
  previewable: boolean
}

export interface PreviewChunk {
  bytes: Uint8Array<ArrayBuffer>
  contentType: string
  start: number
  end: number
  total: number
  entryToken?: string
  fileId?: string
}

export interface CloudEntryMeta {
  fileId?: string
  entryToken?: string
  version?: number
  size?: number
  contentType?: string
}

export type PdfPreviewResult =
  | { kind: 'blob'; blob: Blob }
  | { kind: 'stream'; total: number; url: string }

export type ImagePreviewResult =
  | { kind: 'blob'; blob: Blob; total: number }
  | { kind: 'direct'; url: string; total?: number }
  | { kind: 'stream'; url: string; total?: number }
