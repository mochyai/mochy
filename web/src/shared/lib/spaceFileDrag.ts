/** Custom drag-and-drop MIME type for dragging a File Space entry into the chat composer. */
export const SPACE_FILE_DRAG_MIME = 'application/x-mochy-space-file'

export interface SpaceFileDragPayload {
  fileId: string
  name: string
  path: string
  size: number
  contentType: string
}

export const serializeSpaceFileDrag = (payload: SpaceFileDragPayload): string =>
  JSON.stringify(payload)

export const hasSpaceOrFileDrag = (event: DragEvent): boolean =>
  Boolean(
    event.dataTransfer?.types?.includes('Files') ||
    event.dataTransfer?.types?.includes(SPACE_FILE_DRAG_MIME)
  )

export const readSpaceFileDrag = (event: DragEvent): SpaceFileDragPayload | null =>
  typeof event.dataTransfer?.getData === 'function'
    ? parseSpaceFileDrag(event.dataTransfer.getData(SPACE_FILE_DRAG_MIME))
    : null

export const parseSpaceFileDrag = (raw: string): SpaceFileDragPayload | null => {
  if (!raw) return null
  try {
    const parsed = JSON.parse(raw) as Record<string, unknown> | null
    if (!parsed || typeof parsed.fileId !== 'string' || !parsed.fileId) return null
    return {
      fileId: parsed.fileId,
      name: typeof parsed.name === 'string' && parsed.name ? parsed.name : 'file',
      path: typeof parsed.path === 'string' ? parsed.path : '',
      size: typeof parsed.size === 'number' && Number.isFinite(parsed.size) ? parsed.size : 0,
      contentType:
        typeof parsed.contentType === 'string'
          ? parsed.contentType
          : typeof parsed.content_type === 'string'
            ? parsed.content_type
            : 'application/octet-stream',
    }
  } catch {
    return null
  }
}
