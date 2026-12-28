import { describe, expect, it, vi } from 'vitest'
import {
  SPACE_FILE_DRAG_MIME,
  hasSpaceOrFileDrag,
  parseSpaceFileDrag,
  readSpaceFileDrag,
  serializeSpaceFileDrag,
  type SpaceFileDragPayload,
} from './spaceFileDrag'

const makeDragEvent = (dataTransfer?: Partial<DataTransfer>): DragEvent =>
  ({ dataTransfer }) as unknown as DragEvent

describe('spaceFileDrag', () => {
  it('serializes and parses a valid space-file drag payload', () => {
    const payload: SpaceFileDragPayload = {
      fileId: 'file-1',
      name: 'report.pdf',
      path: 'Documents/report.pdf',
      size: 4096,
      contentType: 'application/pdf',
    }
    const raw = serializeSpaceFileDrag(payload)
    expect(parseSpaceFileDrag(raw)).toEqual(payload)
  })

  it('normalizes optional and legacy fields and rejects malformed payloads', () => {
    expect(parseSpaceFileDrag('')).toBeNull()
    expect(parseSpaceFileDrag('{not-json')).toBeNull()
    expect(parseSpaceFileDrag('null')).toBeNull()
    expect(parseSpaceFileDrag(JSON.stringify({ name: 'missing-id.txt' }))).toBeNull()
    expect(parseSpaceFileDrag(JSON.stringify({ fileId: '' }))).toBeNull()

    expect(
      parseSpaceFileDrag(
        JSON.stringify({
          fileId: 'f-legacy',
          name: '',
          path: 123,
          size: Number.NaN,
          content_type: 'text/markdown',
        })
      )
    ).toEqual({
      fileId: 'f-legacy',
      name: 'file',
      path: '',
      size: 0,
      contentType: 'text/markdown',
    })

    expect(parseSpaceFileDrag(JSON.stringify({ fileId: 'f-minimal' }))).toEqual({
      fileId: 'f-minimal',
      name: 'file',
      path: '',
      size: 0,
      contentType: 'application/octet-stream',
    })
  })

  it('detects file or space-file drags via DataTransfer types', () => {
    expect(hasSpaceOrFileDrag(makeDragEvent(undefined))).toBe(false)
    expect(hasSpaceOrFileDrag(makeDragEvent({ types: ['text/plain'] }))).toBe(false)
    expect(hasSpaceOrFileDrag(makeDragEvent({ types: ['Files'] }))).toBe(true)
    expect(hasSpaceOrFileDrag(makeDragEvent({ types: [SPACE_FILE_DRAG_MIME] }))).toBe(true)
  })

  it('reads space-file drag payloads from DragEvent DataTransfer safely', () => {
    expect(readSpaceFileDrag(makeDragEvent(undefined))).toBeNull()
    expect(readSpaceFileDrag(makeDragEvent({}))).toBeNull()

    const payload: SpaceFileDragPayload = {
      fileId: 'f-2',
      name: 'photo.png',
      path: 'Pictures/photo.png',
      size: 512,
      contentType: 'image/png',
    }
    const getData = vi.fn((mime: string) =>
      mime === SPACE_FILE_DRAG_MIME ? serializeSpaceFileDrag(payload) : ''
    )
    expect(readSpaceFileDrag(makeDragEvent({ getData }))).toEqual(payload)
    expect(getData).toHaveBeenCalledWith(SPACE_FILE_DRAG_MIME)

    const emptyGetData = vi.fn(() => '')
    expect(readSpaceFileDrag(makeDragEvent({ getData: emptyGetData }))).toBeNull()
  })
})
