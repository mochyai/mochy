import { computed, ref, type Ref } from 'vue'
import { uploadFileToS3 } from '@/shared/composables/useFileUpload'
import { normalizeApiError } from '@/shared/api/errors'
import { randomUUID } from '@/shared/utils/randomUUID'
import { MAX_IMAGE_COUNT } from '@/shared/models/imageCapabilities'
import {
  CHAT_IMAGE_REFUSAL,
  chatImageType,
  inferAttachmentMime,
  isChatImageAttachment,
  normalizeComposerFile,
} from '@/features/chat/utils/chatImages'
import { cloudFileContentUrl } from '@/features/cloud-space'
import { attachmentSrc } from '@/features/chat/utils/imageQuote'
import type { ImageReferenceResult } from '@/features/chat/composables/useImageReference'
import type {
  ImageAttachment,
  ComposerImageAttachment as SelectedImage,
} from '@/features/chat/types'

/** Max non-image file attachments per composer turn (decoupled from model image caps). */
export const MAX_FILE_ATTACHMENTS = 20

export interface SpacePickedAttachment {
  fileId?: string
  s3Key?: string
  name: string
  mimeType: string
  size: number
  kind: 'image' | 'file'
  spacePath?: string
  previewUrl?: string
}

export interface AddSpaceAttachmentsResult {
  added: number
  duplicate: boolean
  error?: string
}

/** Normalizes any File Space entry or attachment descriptor into a SpacePickedAttachment. */
export const buildPickedAttachment = (input: {
  fileId?: string
  s3Key?: string
  name: string
  contentType?: string
  size?: number
  spacePath?: string
  previewUrl?: string
}): SpacePickedAttachment => {
  const mimeType = inferAttachmentMime({ type: input.contentType || '', name: input.name })
  const isImage = !!chatImageType({ type: mimeType, name: input.name })
  const cleanPath = input.spacePath
    ? input.spacePath.replace(/^space:\/+/i, '').replace(/^\/+/, '')
    : undefined
  return {
    ...(input.fileId ? { fileId: input.fileId } : {}),
    ...(input.s3Key ? { s3Key: input.s3Key } : {}),
    name: input.name || '文件',
    mimeType,
    size: input.size ?? 0,
    kind: isImage ? 'image' : 'file',
    ...(cleanPath ? { spacePath: cleanPath } : {}),
    ...(input.previewUrl ? { previewUrl: input.previewUrl } : {}),
  }
}

/** Converts a picked attachment into a ready-to-send ComposerImageAttachment (zero re-upload). */
export const toComposerPickedAttachment = (item: SpacePickedAttachment): SelectedImage => {
  const previewUrl =
    item.kind === 'image'
      ? item.previewUrl || (item.fileId ? cloudFileContentUrl(item.fileId) : undefined)
      : undefined
  const isImage = item.kind === 'image' && Boolean(previewUrl)
  return {
    id: randomUUID(),
    ...(isImage ? {} : { kind: 'file' as const }),
    ...(item.fileId ? { fileId: item.fileId } : {}),
    ...(item.s3Key ? { s3Key: item.s3Key } : {}),
    ...(item.spacePath ? { spacePath: item.spacePath } : {}),
    name: item.name,
    mimeType: item.mimeType || (isImage ? 'image/png' : 'application/octet-stream'),
    data: '',
    size: item.size,
    ...(previewUrl ? { previewUrl } : {}),
  }
}

export const formatImageSize = (size: number) => {
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  return `${(size / (1024 * 1024)).toFixed(1)} MB`
}

export const uploadLabel = (image: SelectedImage) => {
  if (!image.file) return '正在读取…'
  if (image.uploadProgress === 100) return '正在确认…'
  if (image.uploadProgress == null) return '正在上传…'
  return `上传 ${image.uploadProgress}%`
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
        ? '原始图片不可用，请重新选择'
        : '原始文件不可用，请重新选择'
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
  ...(image.spacePath ? { spacePath: image.spacePath } : {}),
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

  const imageCount = computed(() => selectedImages.value.filter(isChatImageAttachment).length)
  const fileCount = computed(
    () => selectedImages.value.filter((image) => !isChatImageAttachment(image)).length
  )

  const hasUnsupportedFiles = computed(
    () =>
      !acceptsAnyFile.value && selectedImages.value.some((image) => !isChatImageAttachment(image))
  )

  const unsupportedFileError = computed(() =>
    hasUnsupportedFiles.value ? '当前模式仅支持图片附件，请移除非图片文件或切换回 Agent 模式' : ''
  )

  const imageLimitError = computed(() => {
    if (imageCount.value > 0) {
      if (effectiveMaxImages.value === 0) {
        return '当前模型不支持图片输入，请移除图片或切换支持图片的模型'
      }
      if (imageCount.value > effectiveMaxImages.value) {
        return `当前模型最多支持 ${effectiveMaxImages.value} 张参考图，请先移除多余图片`
      }
    }
    if (fileCount.value > MAX_FILE_ATTACHMENTS) {
      return `最多添加 ${MAX_FILE_ATTACHMENTS} 个文件附件，请先移除多余文件`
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
    effectiveMaxImages.value > 0 && imageCount.value < effectiveMaxImages.value

  const canUploadFiles = () => acceptsAnyFile.value && fileCount.value < MAX_FILE_ATTACHMENTS

  const canAddAnyAttachment = () => canUploadImages() || canUploadFiles()

  const abortUploads = () => {
    for (const image of selectedImages.value) {
      if (!image.uploading) continue
      image.uploading = false
      image.uploadError = '上传已中断，请重试'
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
        if (!response.ok) throw new Error(`读取原图失败（HTTP ${response.status}）`)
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
        const label = image.name || (isChatImageAttachment(image) ? '图片' : '文件')
        image.uploadError = `${label}：${normalizeApiError(error, '上传失败').message}`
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
    if (!acceptsAnyFile.value && effectiveMaxImages.value === 0) {
      selectionError.value = '当前模型不支持上传图片'
      return
    }
    for (const original of files) {
      const file = normalizeComposerFile(original, acceptsAnyFile.value)
      if (!file) {
        selectionError.value = `${original.name}：${CHAT_IMAGE_REFUSAL}`
        continue
      }
      const isImage = isChatImageAttachment({ mimeType: file.type })
      if (isImage) {
        if (effectiveMaxImages.value === 0) {
          selectionError.value = '当前模型不支持上传图片'
          continue
        }
        if (!canUploadImages()) {
          selectionError.value = `最多添加 ${effectiveMaxImages.value} 张图片`
          continue
        }
      } else if (!canUploadFiles()) {
        selectionError.value = `最多添加 ${MAX_FILE_ATTACHMENTS} 个文件附件`
        continue
      }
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

  const addSpaceAttachments = (items: SpacePickedAttachment[]): AddSpaceAttachmentsResult => {
    if (items.length === 0) return { added: 0, duplicate: false }
    selectionError.value = ''
    let added = 0
    let duplicate = false
    for (const item of items) {
      if (!item.fileId && !item.s3Key) continue
      const alreadyPresent = selectedImages.value.some((existing) =>
        item.s3Key
          ? existing.s3Key === item.s3Key
          : Boolean(item.fileId && !existing.s3Key && existing.fileId === item.fileId)
      )
      if (alreadyPresent) {
        duplicate = true
        continue
      }
      const isImage = item.kind === 'image'
      if (isImage) {
        if (effectiveMaxImages.value === 0) {
          selectionError.value = '当前模型不支持图片输入'
          continue
        }
        if (!canUploadImages()) {
          selectionError.value = `最多添加 ${effectiveMaxImages.value} 张图片`
          continue
        }
      } else {
        if (!acceptsAnyFile.value) {
          selectionError.value = '当前模式仅支持图片附件，请切换回 Agent 模式'
          continue
        }
        if (!canUploadFiles()) {
          selectionError.value = `最多添加 ${MAX_FILE_ATTACHMENTS} 个文件附件`
          continue
        }
      }
      selectedImages.value.push(toComposerPickedAttachment(item))
      added++
    }
    return { added, duplicate, ...(selectionError.value ? { error: selectionError.value } : {}) }
  }

  const addReferenceImage = (attachment: ImageAttachment): ImageReferenceResult => {
    selectionError.value = ''
    if (effectiveMaxImages.value === 0) {
      return { ok: false, notice: '当前模型不支持参考图，请先切换到支持图生图的模型' }
    }
    if (imageCount.value >= effectiveMaxImages.value) {
      return { ok: false, notice: `最多添加 ${effectiveMaxImages.value} 张图片` }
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
    imageCount,
    fileCount,
    selectionError,
    effectiveMaxImages,
    unsupportedFileError,
    imageLimitError,
    imageError,
    canUploadImages,
    canUploadFiles,
    canAddAnyAttachment,
    abortUploads,
    uploadImage,
    uploadUrlImages,
    addImageFiles,
    addSpaceAttachments,
    addReferenceImage,
    moveImage,
    removeImage,
  }
}
