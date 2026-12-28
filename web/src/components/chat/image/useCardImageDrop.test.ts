import { describe, expect, it, vi } from 'vitest'
import { SPACE_FILE_DRAG_MIME, serializeSpaceFileDrag } from '@/shared/lib/spaceFileDrag'
import { useCardImageDrop } from './useCardImageDrop'

const makeDragEvent = (overrides: {
  types?: string[]
  files?: File[]
  spaceRaw?: string
  currentTarget?: EventTarget | null
  relatedTarget?: EventTarget | null
}) => {
  const preventDefault = vi.fn()
  const event = {
    preventDefault,
    currentTarget: overrides.currentTarget ?? null,
    relatedTarget: overrides.relatedTarget ?? null,
    dataTransfer: {
      types: overrides.types ?? [],
      files: overrides.files ?? [],
      getData: (mime: string) => (mime === SPACE_FILE_DRAG_MIME ? (overrides.spaceRaw ?? '') : ''),
    },
  } as unknown as DragEvent
  return { event, preventDefault }
}

describe('useCardImageDrop', () => {
  it('sets drag-over state only for file or space-file drags and clears it when leaving the card', () => {
    const { isDragOverCard, handleCardDragOver, handleCardDragLeave } = useCardImageDrop(() => null)

    const textDrag = makeDragEvent({ types: ['text/plain'] })
    handleCardDragOver(textDrag.event)
    expect(textDrag.preventDefault).not.toHaveBeenCalled()
    expect(isDragOverCard.value).toBe(false)

    const fileDrag = makeDragEvent({ types: ['Files'] })
    handleCardDragOver(fileDrag.event)
    expect(fileDrag.preventDefault).toHaveBeenCalledTimes(1)
    expect(isDragOverCard.value).toBe(true)

    // Missing currentTarget is ignored
    handleCardDragLeave(makeDragEvent({ currentTarget: null }).event)
    expect(isDragOverCard.value).toBe(true)

    // Moving onto a descendant inside the card keeps drag-over active
    const card = document.createElement('div')
    const child = document.createElement('span')
    const outside = document.createElement('div')
    card.appendChild(child)
    handleCardDragLeave(makeDragEvent({ currentTarget: card, relatedTarget: child }).event)
    expect(isDragOverCard.value).toBe(true)

    // Leaving to an outside element clears drag-over
    handleCardDragLeave(makeDragEvent({ currentTarget: card, relatedTarget: outside }).event)
    expect(isDragOverCard.value).toBe(false)

    // Leaving with null relatedTarget also clears drag-over
    const spaceDrag = makeDragEvent({ types: [SPACE_FILE_DRAG_MIME] })
    handleCardDragOver(spaceDrag.event)
    expect(isDragOverCard.value).toBe(true)
    handleCardDragLeave(makeDragEvent({ currentTarget: card, relatedTarget: null }).event)
    expect(isDragOverCard.value).toBe(false)
  })

  it('routes dropped File Space payloads to addSpaceAttachments and OS files to addImageFiles', async () => {
    const addImageFiles = vi.fn(async () => {})
    const addSpaceAttachments = vi.fn()
    let target: {
      addImageFiles: (files: File[]) => Promise<void>
      addSpaceAttachments?: typeof addSpaceAttachments
    } | null = {
      addImageFiles,
      addSpaceAttachments,
    }
    const { isDragOverCard, handleCardDragOver, handleCardDrop } = useCardImageDrop(() => target)

    // Unrelated drop does nothing
    const ignored = makeDragEvent({ types: ['text/plain'] })
    await handleCardDrop(ignored.event)
    expect(ignored.preventDefault).not.toHaveBeenCalled()
    expect(addImageFiles).not.toHaveBeenCalled()
    expect(addSpaceAttachments).not.toHaveBeenCalled()

    // Dropping a File Space entry converts and forwards to addSpaceAttachments
    const spacePayload = serializeSpaceFileDrag({
      fileId: 'f-42',
      name: 'notes.md',
      path: 'Documents/notes.md',
      size: 320,
      contentType: 'text/markdown',
    })
    const spaceDrop = makeDragEvent({ types: [SPACE_FILE_DRAG_MIME], spaceRaw: spacePayload })
    handleCardDragOver(spaceDrop.event)
    expect(isDragOverCard.value).toBe(true)
    await handleCardDrop(spaceDrop.event)
    expect(spaceDrop.preventDefault).toHaveBeenCalledTimes(2)
    expect(isDragOverCard.value).toBe(false)
    expect(addSpaceAttachments).toHaveBeenCalledWith([
      {
        fileId: 'f-42',
        name: 'notes.md',
        mimeType: 'text/markdown',
        size: 320,
        kind: 'file',
        spacePath: 'Documents/notes.md',
      },
    ])
    expect(addImageFiles).not.toHaveBeenCalled()

    // Dropping an empty OS file list resets drag state without calling addImageFiles
    const emptyDrop = makeDragEvent({ types: ['Files'], files: [] })
    await handleCardDrop(emptyDrop.event)
    expect(emptyDrop.preventDefault).toHaveBeenCalledTimes(1)
    expect(addImageFiles).not.toHaveBeenCalled()

    // Dropping OS files forwards the file array to addImageFiles
    const file = new File(['hello'], 'photo.png', { type: 'image/png' })
    const osDrop = makeDragEvent({ types: ['Files'], files: [file] })
    await handleCardDrop(osDrop.event)
    expect(osDrop.preventDefault).toHaveBeenCalledTimes(1)
    expect(addImageFiles).toHaveBeenCalledWith([file])

    // Null target handles both space and OS drops gracefully
    target = null
    await handleCardDrop(spaceDrop.event)
    await handleCardDrop(osDrop.event)
    expect(addImageFiles).toHaveBeenCalledTimes(1)
    expect(addSpaceAttachments).toHaveBeenCalledTimes(1)
  })
})
