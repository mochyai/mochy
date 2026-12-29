import { afterEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import {
  MAX_FILE_ATTACHMENTS,
  buildPickedAttachment,
  formatImageSize,
  revokePreviewUrl,
  toComposerPickedAttachment,
  toImageAttachment,
  toSelectedImage,
  uploadLabel,
  useComposerAttachments,
  type SpacePickedAttachment,
} from './useComposerAttachments'
import type { ComposerImageAttachment, ImageAttachment } from '@/features/chat/types'

vi.mock('@/shared/composables/useFileUpload', () => ({
  uploadFileToS3: vi.fn(async () => ({ s3Key: 'images/uploaded/x.png', method: 'direct' })),
}))

const upload = (key: string): ImageAttachment => ({
  mimeType: 'image/png',
  data: '',
  url: `https://signed/${key}`,
  s3Key: key,
})
const quote: ImageAttachment = {
  mimeType: 'image/png',
  data: '',
  url: 'https://signed/orig',
  quotedRef: 'attachment:/n1/0',
}

describe('composer images', () => {
  it('takes a quote as ready to send: no upload, no missing-original error', () => {
    const selected = toSelectedImage(quote, 'q')
    expect(selected.uploadError).toBeUndefined()
    expect(selected.previewUrl).toBe('https://signed/orig')
    expect(toImageAttachment(selected, selected.previewUrl)).toEqual(quote)
  })

  it('still refuses an image that has nothing to send', () => {
    expect(toSelectedImage({ mimeType: 'image/png', data: '' }, 'x').uploadError).toBe(
      '原始图片不可用，请重新选择'
    )
  })

  it('keeps no preview it is not given and no quote an upload does not have', () => {
    const selected = toSelectedImage(upload('a'), 'a')
    expect(toImageAttachment(selected)).toEqual({
      mimeType: 'image/png',
      data: '',
      name: undefined,
      s3Key: 'a',
    })
  })

  it('moves an image one place at a time, keeping every image as it was', () => {
    const { selectedImages, addReferenceImage, moveImage } = useComposerAttachments({
      maxImages: () => 4,
    })
    addReferenceImage(upload('a'))
    addReferenceImage(quote)
    addReferenceImage(upload('b'))
    const ids = () => selectedImages.value.map((image) => image.s3Key ?? image.quotedRef)

    const quoteId = selectedImages.value[1]!.id
    moveImage(quoteId, -1)
    expect(ids()).toEqual(['attachment:/n1/0', 'a', 'b'])
    // At the edge it stays.
    moveImage(quoteId, -1)
    expect(ids()).toEqual(['attachment:/n1/0', 'a', 'b'])
    moveImage(quoteId, 1)
    moveImage(quoteId, 1)
    expect(ids()).toEqual(['a', 'b', 'attachment:/n1/0'])
    moveImage(quoteId, 1)
    expect(ids()).toEqual(['a', 'b', 'attachment:/n1/0'])
    expect(selectedImages.value[2]).toMatchObject({ quotedRef: 'attachment:/n1/0' })
    moveImage('missing', 1)
    expect(ids()).toEqual(['a', 'b', 'attachment:/n1/0'])
  })

  describe('space picked attachments and composer limits', () => {
    afterEach(() => {
      vi.unstubAllGlobals()
    })

    it('builds normalized picked attachments for images and generic files', () => {
      expect(
        buildPickedAttachment({
          fileId: 'f-img',
          s3Key: 'k-img',
          name: 'diagram.png',
          contentType: '',
          size: 512,
          spacePath: 'space:///Pictures/diagram.png',
          previewUrl: 'https://cdn.example/diagram.png',
        })
      ).toEqual({
        fileId: 'f-img',
        s3Key: 'k-img',
        name: 'diagram.png',
        mimeType: 'image/png',
        size: 512,
        kind: 'image',
        spacePath: 'Pictures/diagram.png',
        previewUrl: 'https://cdn.example/diagram.png',
      })

      expect(
        buildPickedAttachment({
          name: '',
          spacePath: '/Documents/spec.pdf',
        })
      ).toEqual({
        name: '文件',
        mimeType: 'application/octet-stream',
        size: 0,
        kind: 'file',
        spacePath: 'Documents/spec.pdf',
      })

      expect(
        buildPickedAttachment({
          fileId: 'f-doc',
          name: 'notes.md',
          contentType: '',
        })
      ).toEqual({
        fileId: 'f-doc',
        name: 'notes.md',
        mimeType: 'text/markdown',
        size: 0,
        kind: 'file',
      })
    })

    it('converts picked attachments into ready-to-send composer entries', () => {
      const imgWithFileId = toComposerPickedAttachment({
        fileId: 'f/1',
        name: 'shot.png',
        mimeType: 'image/png',
        size: 120,
        kind: 'image',
        spacePath: 'Pictures/shot.png',
      })
      expect(imgWithFileId.id).toBeTruthy()
      expect(imgWithFileId.kind).toBeUndefined()
      expect(imgWithFileId.fileId).toBe('f/1')
      expect(imgWithFileId.spacePath).toBe('Pictures/shot.png')
      expect(imgWithFileId.previewUrl).toContain('/api/cloud-space/files/f%2F1/content')

      const imgWithExplicitPreview = toComposerPickedAttachment({
        s3Key: 'uploads/shot.png',
        name: 'shot.png',
        mimeType: '',
        size: 120,
        kind: 'image',
        previewUrl: 'https://signed/shot.png',
      })
      expect(imgWithExplicitPreview.kind).toBeUndefined()
      expect(imgWithExplicitPreview.mimeType).toBe('image/png')
      expect(imgWithExplicitPreview.previewUrl).toBe('https://signed/shot.png')

      // An image without fileId or previewUrl falls back to a file card
      const imgWithoutPreview = toComposerPickedAttachment({
        s3Key: 'uploads/no-preview.png',
        name: 'no-preview.png',
        mimeType: '',
        size: 120,
        kind: 'image',
      })
      expect(imgWithoutPreview.kind).toBe('file')
      expect(imgWithoutPreview.mimeType).toBe('application/octet-stream')
      expect(imgWithoutPreview.previewUrl).toBeUndefined()

      const docItem = toComposerPickedAttachment({
        fileId: 'f-pdf',
        name: 'report.pdf',
        mimeType: 'application/pdf',
        size: 2048,
        kind: 'file',
        spacePath: 'Documents/report.pdf',
      })
      expect(docItem.kind).toBe('file')
      expect(docItem.previewUrl).toBeUndefined()
      expect(docItem.fileId).toBe('f-pdf')
    })

    it('admits, deduplicates, and enforces image and file caps in addSpaceAttachments', () => {
      const maxImages = ref(2)
      const allowAnyFile = ref(false)
      const composer = useComposerAttachments({
        maxImages: () => maxImages.value,
        allowAnyFile: () => allowAnyFile.value,
      })

      expect(composer.addSpaceAttachments([])).toEqual({ added: 0, duplicate: false })

      // Items lacking both fileId and s3Key are ignored
      expect(
        composer.addSpaceAttachments([
          { name: 'orphan.txt', mimeType: 'text/plain', size: 1, kind: 'file' },
        ])
      ).toEqual({ added: 0, duplicate: false })

      // Non-image rejected when allowAnyFile is false
      const docItem: SpacePickedAttachment = {
        fileId: 'f-doc',
        name: 'spec.md',
        mimeType: 'text/markdown',
        size: 100,
        kind: 'file',
        spacePath: 'Documents/spec.md',
      }
      expect(composer.addSpaceAttachments([docItem])).toEqual({
        added: 0,
        duplicate: false,
        error: '当前模式仅支持图片附件，请切换回 Agent 模式',
      })

      // Images rejected when maxImages === 0
      maxImages.value = 0
      const img1: SpacePickedAttachment = {
        fileId: 'f-img-1',
        name: 'a.png',
        mimeType: 'image/png',
        size: 10,
        kind: 'image',
      }
      expect(composer.addSpaceAttachments([img1])).toEqual({
        added: 0,
        duplicate: false,
        error: '当前模型不支持图片输入',
      })

      // Enable images (cap 2) and arbitrary files
      maxImages.value = 2
      allowAnyFile.value = true
      expect(composer.canUploadImages()).toBe(true)
      expect(composer.canUploadFiles()).toBe(true)
      expect(composer.canAddAnyAttachment()).toBe(true)

      const img2: SpacePickedAttachment = {
        s3Key: 's3-img-2',
        name: 'b.png',
        mimeType: 'image/png',
        size: 20,
        kind: 'image',
        previewUrl: 'https://signed/b.png',
      }
      const img3: SpacePickedAttachment = {
        fileId: 'f-img-3',
        name: 'c.png',
        mimeType: 'image/png',
        size: 30,
        kind: 'image',
      }
      expect(composer.addSpaceAttachments([img1, img1, img2, img2, img3])).toEqual({
        added: 2,
        duplicate: true,
        error: '最多添加 2 张图片',
      })
      expect(composer.imageCount.value).toBe(2)
      expect(composer.canUploadImages()).toBe(false)

      // Add up to MAX_FILE_ATTACHMENTS non-image files, then verify cap refusal
      const docs: SpacePickedAttachment[] = Array.from(
        { length: MAX_FILE_ATTACHMENTS + 1 },
        (_, i) => ({
          fileId: `f-doc-${i}`,
          name: `file-${i}.txt`,
          mimeType: 'text/plain',
          size: 10,
          kind: 'file',
        })
      )
      expect(composer.addSpaceAttachments(docs)).toEqual({
        added: MAX_FILE_ATTACHMENTS,
        duplicate: false,
        error: `最多添加 ${MAX_FILE_ATTACHMENTS} 个文件附件`,
      })
      expect(composer.fileCount.value).toBe(MAX_FILE_ATTACHMENTS)
      expect(composer.canUploadFiles()).toBe(false)
      expect(composer.canAddAnyAttachment()).toBe(false)

      // Switching back to Chat mode surfaces unsupportedFileError via imageError
      allowAnyFile.value = false
      expect(composer.unsupportedFileError.value).toContain('当前模式仅支持图片附件')
      expect(composer.imageError.value).toBe(composer.unsupportedFileError.value)

      // Removing an item clears selectionError and revokes blob preview URLs
      const revokeObjectURL = vi.fn()
      vi.stubGlobal(
        'URL',
        class extends URL {
          static revokeObjectURL = revokeObjectURL
        }
      )
      const blobEntry: ComposerImageAttachment = {
        id: 'blob-1',
        name: 'local.png',
        mimeType: 'image/png',
        data: '',
        size: 5,
        file: new File(['x'], 'local.png', { type: 'image/png' }),
        previewUrl: 'blob:local-1',
        uploading: true,
      }
      composer.selectedImages.value.push(blobEntry)
      composer.abortUploads()
      expect(blobEntry.uploading).toBe(false)
      expect(blobEntry.uploadError).toBe('上传已中断，请重试')

      composer.removeImage('blob-1')
      expect(revokeObjectURL).toHaveBeenCalledWith('blob:local-1')
      expect(composer.selectionError.value).toBe('')
      revokePreviewUrl({ ...blobEntry, previewUrl: 'https://example.com/a.png' })
      expect(revokeObjectURL).toHaveBeenCalledTimes(1)
    })

    it('allows attaching both a historical snapshot (s3Key + fileId) and the live File Space entry (fileId only)', () => {
      const composer = useComposerAttachments({
        maxImages: () => 4,
        allowAnyFile: () => true,
      })

      const snapshot: SpacePickedAttachment = {
        fileId: 'file-1',
        s3Key: 'u/snap-1/spec.pdf',
        name: 'spec.pdf',
        mimeType: 'application/pdf',
        size: 1024,
        kind: 'file',
      }
      const liveEntry: SpacePickedAttachment = {
        fileId: 'file-1',
        name: 'spec.pdf',
        mimeType: 'application/pdf',
        size: 2048,
        kind: 'file',
        spacePath: 'Documents/spec.pdf',
      }
      const snapshot2: SpacePickedAttachment = {
        fileId: 'file-1',
        s3Key: 'u/snap-2/spec.pdf',
        name: 'spec.pdf',
        mimeType: 'application/pdf',
        size: 1536,
        kind: 'file',
      }

      // Snapshot first, then live entry with the same fileId: both allowed.
      expect(composer.addSpaceAttachments([snapshot])).toEqual({ added: 1, duplicate: false })
      expect(composer.addSpaceAttachments([liveEntry])).toEqual({ added: 1, duplicate: false })
      // Re-adding the same live entry or the same snapshot is deduped.
      expect(composer.addSpaceAttachments([liveEntry])).toEqual({ added: 0, duplicate: true })
      expect(composer.addSpaceAttachments([snapshot])).toEqual({ added: 0, duplicate: true })
      // Another distinct historical snapshot of the same fileId (different s3Key) is also allowed.
      expect(composer.addSpaceAttachments([snapshot2])).toEqual({ added: 1, duplicate: false })
      expect(composer.selectedImages.value.map((a) => [a.fileId, a.s3Key])).toEqual([
        ['file-1', 'u/snap-1/spec.pdf'],
        ['file-1', undefined],
        ['file-1', 'u/snap-2/spec.pdf'],
      ])

      // Reverse order: live entry first, then historical snapshot with the same fileId.
      const reverse = useComposerAttachments({
        maxImages: () => 4,
        allowAnyFile: () => true,
      })
      expect(reverse.addSpaceAttachments([liveEntry])).toEqual({ added: 1, duplicate: false })
      expect(reverse.addSpaceAttachments([snapshot])).toEqual({ added: 1, duplicate: false })
      expect(reverse.addSpaceAttachments([liveEntry])).toEqual({ added: 0, duplicate: true })
      expect(reverse.addSpaceAttachments([snapshot])).toEqual({ added: 0, duplicate: true })
      expect(reverse.selectedImages.value.map((a) => [a.fileId, a.s3Key])).toEqual([
        ['file-1', undefined],
        ['file-1', 'u/snap-1/spec.pdf'],
      ])
    })

    it('formats attachment sizes and upload progress labels', () => {
      expect(formatImageSize(512)).toBe('512 B')
      expect(formatImageSize(2048)).toBe('2.0 KB')
      expect(formatImageSize(3 * 1024 * 1024)).toBe('3.0 MB')

      const base = { id: '1', name: 'a.png', mimeType: 'image/png', data: '', size: 1 }
      expect(uploadLabel(base)).toBe('正在读取…')
      const withFile = { ...base, file: new File(['a'], 'a.png', { type: 'image/png' }) }
      expect(uploadLabel(withFile)).toBe('正在上传…')
      expect(uploadLabel({ ...withFile, uploadProgress: 42 })).toBe('上传 42%')
      expect(uploadLabel({ ...withFile, uploadProgress: 100 })).toBe('正在确认…')
    })
  })
})
