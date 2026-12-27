import { computed, ref, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import { uploadFileToS3 } from '@/shared/composables/useFileUpload'
import { normalizeApiError } from '@/shared/api/errors'
import { randomUUID } from '@/shared/utils/randomUUID'
import { MAX_IMAGE_COUNT } from '@/shared/models/imageCapabilities'
import {
  chatImageRefusal,
  isChatImageAttachment,
  normalizeComposerFile,
} from '@/features/chat/utils/chatImages'
import { attachmentSrc } from '@/features/chat/utils/imageQuote'
import type { ImageReferenceResult } from '@/features/chat/composables/useImageReference'
import type {
  ImageAttachment,
  ComposerImageAttachment as SelectedImage,
} from '@/features/chat/types'

export const formatImageSize = (size: number) => {
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  return `${(size / (1024 * 1024)).toFixed(1)} MB`
}

export const uploadLabel = (image: SelectedImage) => {
  if (!image.file) return t('session.image.uploadReading')
  if (image.uploadProgress === 100) return t('session.image.uploadConfirming')
  if (image.uploadProgress == null) return t('session.image.uploadUploading')
  return t('session.image.uploadPercent', { percent: image.uploadProgress })
}

// A quote is sent by what it quotes, so it needs neither bytes nor a stored key.
const needsUpload = (image: ImageAttachment) =>
  !image.quotedRef && !image.s3Key && !image.objectId && !image.fileId && !image.data

export const toSelectedImage = (image: ImageAttachment, id: string): SelectedImage => ({
  ...image,
  id,
  size: image.size ?? 0,
  previewUrl: isChatImageAttachment(image) ? attachmentSrc(image) || undefined : undefined,
  uploadError:
    needsUpload(image) && (!image.url || image.url.startsWith('blob:'))
      ? isChatImageAttachment(image)
        ? t('session.image.sourceImageUnavailable')
        : t('session.image.sourceFileUnavailable')
      : undefined,
})

/**
 * What a composer attachment sends or keeps as a draft: its content and quote, without local
 * upload state. url is the preview to keep, if any.
 */
export const toImageAttachment = (image: SelectedImage, url?: string): ImageAttachment => ({
  ...(image.kind ? { kind: image.kind } : {}),
  mimeType: image.mimeType,
  data: image.data,
  name: image.name,
  ...(image.size > 0 ? { size: image.size } : {}),
  ...(image.fileId ? { fileId: image.fileId } : {}),
  ...(image.objectId ? { objectId: image.objectId } : {}),
  s3Key: image.s3Key,
  ...(url ? { url } : {}),
  ...(image.quotedRef ? { quotedRef: image.quotedRef } : {}),
})

export const revokePreviewUrl = (img: SelectedImage) => {
  if (img.file && img.previewUrl?.startsWith('blob:')) URL.revokeObjectURL(img.previewUrl)
}

export function useComposerAttachments(options: {
  maxImages: () => number | undefined
  allowAnyFile?: () => boolean
  selectedImages?: Ref<SelectedImage[]>
}) {
  const selectedImages = options.selectedImages ?? ref<SelectedImage[]>([])
  const selectionError = ref('')
  const uploads = new Map<string, AbortController>()
  let referenceSeq = 0

  const acceptsAnyFile = computed(() => Boolean(options.allowAnyFile?.()))

  const effectiveMaxImages = computed(() => {
    const raw = options.maxImages()
    if (raw === undefined) return MAX_IMAGE_COUNT
    return Math.max(0, Math.min(MAX_IMAGE_COUNT, Math.floor(raw)))
  })

  const hasUnsupportedFiles = computed(
    () =>
      !acceptsAnyFile.value && selectedImages.value.some((image) => !isChatImageAttachment(image))
  )

  const unsupportedFileError = computed(() =>
    hasUnsupportedFiles.value ? t('session.image.onlyImagesMode') : ''
  )

  const imageLimitError = computed(() => {
    const count = selectedImages.value.length
    if (count === 0) return ''
    if (effectiveMaxImages.value === 0) {
      return t('session.image.modelNoImageInput')
    }
    if (count > effectiveMaxImages.value) {
      return t('session.image.tooManyRefImages', { max: effectiveMaxImages.value })
    }
    return ''
  })

  const imageError = computed(
    () =>
      unsupportedFileError.value ||
      imageLimitError.value ||
      selectionError.value ||
      selectedImages.value.find((image) => image.uploadError)?.uploadError
  )

  const canUploadImages = () =>
    effectiveMaxImages.value > 0 && selectedImages.value.length < effectiveMaxImages.value

  const abortUploads = () => {
    for (const image of selectedImages.value) {
      if (!image.uploading) continue
      image.uploading = false
      image.uploadError = t('session.image.uploadInterrupted')
    }
    for (const controller of uploads.values()) controller.abort()
    uploads.clear()
  }

  const uploadImage = async (imageId: string) => {
    const image = selectedImages.value.find((item) => item.id === imageId)
    if (!image || (!image.file && !image.url) || image.uploading) return
    image.uploading = true
    image.uploadProgress = 0
    image.uploadError = undefined
    const controller = new AbortController()
    uploads.set(imageId, controller)
    try {
      // Legacy history can contain a URL without a durable key or inline bytes.
      // Read its original bytes before resending through the same upload path.
      if (!image.file) {
        if (!image.url) return
        const response = await fetch(image.url, { signal: controller.signal })
        if (!response.ok)
          throw new Error(t('session.image.readOriginalFailedHttp', { status: response.status }))
        const blob = await response.blob()
        if (controller.signal.aborted) return
        image.file = new File([blob], image.name || 'image', { type: image.mimeType })
        image.size = image.file.size
        if (isChatImageAttachment(image)) image.previewUrl = URL.createObjectURL(image.file)
      }
      if (isChatImageAttachment(image)) image.previewUrl ||= URL.createObjectURL(image.file)
      const { s3Key, objectId } = await uploadFileToS3(image.file, undefined, image.file.name, {
        measured: true,
        signal: controller.signal,
        onProgress: (percent) => {
          if (!controller.signal.aborted) image.uploadProgress = percent
        },
      })
      if (!controller.signal.aborted) {
        image.s3Key = s3Key
        if (objectId) image.objectId = objectId
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        const label =
          image.name ||
          (isChatImageAttachment(image)
            ? t('chat.error.imageFileFallback')
            : t('session.image.fileFallback'))
        image.uploadError = t('chat.error.imageFileRefusal', {
          name: label,
          reason: normalizeApiError(error, t('session.image.uploadFailed')).message,
        })
      }
    } finally {
      if (uploads.get(imageId) === controller) {
        image.uploading = false
        uploads.delete(imageId)
      }
    }
  }

  const uploadUrlImages = () => {
    for (const image of selectedImages.value) {
      if (image.url && needsUpload(image) && !image.uploadError) void uploadImage(image.id)
    }
  }

  const addImageFiles = async (files: File[]) => {
    if (files.length === 0) return
    selectionError.value = ''
    if (effectiveMaxImages.value === 0) {
      selectionError.value = acceptsAnyFile.value
        ? t('session.image.modelNoAttachments')
        : t('chatUi.card.modelNoImageUpload')
      return
    }
    for (const original of files) {
      if (!canUploadImages()) {
        selectionError.value = acceptsAnyFile.value
          ? t('session.image.maxAttachments', { max: effectiveMaxImages.value })
          : t('session.image.maxImages', { max: effectiveMaxImages.value })
        break
      }
      const file = normalizeComposerFile(original, acceptsAnyFile.value)
      if (!file) {
        selectionError.value = t('chat.error.imageFileRefusal', {
          name: original.name,
          reason: chatImageRefusal(),
        })
        continue
      }
      const isImage = isChatImageAttachment({ mimeType: file.type })
      const imageId = randomUUID()
      selectedImages.value.push({
        id: imageId,
        ...(isImage ? {} : { kind: 'file' as const }),
        name: file.name,
        mimeType: file.type,
        data: '',
        size: file.size,
        file,
      })
      void uploadImage(imageId)
    }
  }

  const addReferenceImage = (attachment: ImageAttachment): ImageReferenceResult => {
    selectionError.value = ''
    if (effectiveMaxImages.value === 0) {
      return { ok: false, notice: t('session.imageRef.modelUnsupported') }
    }
    if (selectedImages.value.length >= effectiveMaxImages.value) {
      return {
        ok: false,
        notice: t('session.image.maxImages', { max: effectiveMaxImages.value }),
      }
    }
    const next = toSelectedImage(attachment, `ref-${referenceSeq++}`)
    selectedImages.value.push(next)
    if (!next.s3Key) uploadUrlImages()
    return { ok: true }
  }

  // Moves an attachment one place earlier or later; the order is the order it is sent in.
  const moveImage = (id: string, delta: -1 | 1) => {
    const list = selectedImages.value
    const from = list.findIndex((item) => item.id === id)
    const to = from + delta
    if (from < 0 || to < 0 || to >= list.length) return
    const next = [...list]
    const fromItem = next[from]
    const toItem = next[to]
    if (!fromItem || !toItem) return
    next[from] = toItem
    next[to] = fromItem
    selectedImages.value = next
  }

  const removeImage = (id: string) => {
    uploads.get(id)?.abort()
    uploads.delete(id)
    const img = selectedImages.value.find((item) => item.id === id)
    if (img) revokePreviewUrl(img)
    selectedImages.value = selectedImages.value.filter((item) => item.id !== id)
    selectionError.value = ''
  }

  return {
    selectedImages,
    selectionError,
    effectiveMaxImages,
    unsupportedFileError,
    imageLimitError,
    imageError,
    canUploadImages,
    abortUploads,
    uploadImage,
    uploadUrlImages,
    addImageFiles,
    addReferenceImage,
    moveImage,
    removeImage,
  }
}
