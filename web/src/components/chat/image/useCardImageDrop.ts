import { ref } from 'vue'
import { hasSpaceOrFileDrag, readSpaceFileDrag } from '@/shared/lib/spaceFileDrag'
import { buildPickedAttachment, type SpacePickedAttachment } from './useComposerAttachments'

export function useCardImageDrop(
  getTarget: () =>
    | {
        addImageFiles: (files: File[]) => Promise<void>
        addSpaceAttachments?: (items: SpacePickedAttachment[]) => unknown
      }
    | null
    | undefined
) {
  const isDragOverCard = ref(false)

  const handleCardDragOver = (event: DragEvent) => {
    if (!hasSpaceOrFileDrag(event)) return
    event.preventDefault()
    isDragOverCard.value = true
  }

  const handleCardDragLeave = (event: DragEvent) => {
    if (!event.currentTarget) return
    const currentTarget = event.currentTarget as HTMLElement
    const relatedTarget = event.relatedTarget as Node | null
    if (!relatedTarget || !currentTarget.contains(relatedTarget)) {
      isDragOverCard.value = false
    }
  }

  const handleCardDrop = async (event: DragEvent) => {
    if (!hasSpaceOrFileDrag(event)) return
    event.preventDefault()
    isDragOverCard.value = false
    const parsed = readSpaceFileDrag(event)
    if (parsed) {
      getTarget()?.addSpaceAttachments?.([
        buildPickedAttachment({
          fileId: parsed.fileId,
          name: parsed.name,
          contentType: parsed.contentType,
          size: parsed.size,
          spacePath: parsed.path,
        }),
      ])
      return
    }
    const files = Array.from(event.dataTransfer?.files || [])
    if (files.length === 0) return
    await getTarget()?.addImageFiles(files)
  }

  return { isDragOverCard, handleCardDragOver, handleCardDragLeave, handleCardDrop }
}
