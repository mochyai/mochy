import { computed, onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { onAccountReset } from '@/shared/lib/accountReset'
import {
  fetchCloudDownloadTarget,
  fetchPreviewBlob,
  fetchPreviewRange,
  invalidateCloudPreviewUrl,
  loadPdfPreview,
} from '../api/filePreviewApi'
import { decodePreviewText } from '../lib/decodeText'
import { hostUi } from '@/shared/services/hostUi'
import { saveOnHost } from '@/shared/api/hostUiApi'
import { downloadCloudContent } from '@/shared/utils/downloadCloudContent'
import { isApiClientError } from '@/shared/api/errors'
import type { PreviewFile } from '../types'

export const TEXT_CHUNK_BYTES = 256 * 1024
export const MAX_TEXT_BYTES = 2 * 1024 * 1024
export const MAX_BINARY_PREVIEW_BYTES = 50 * 1024 * 1024

const appendBytes = (
  current: Uint8Array<ArrayBuffer>,
  next: Uint8Array<ArrayBuffer>
): Uint8Array<ArrayBuffer> => {
  const merged = new Uint8Array(current.byteLength + next.byteLength)
  merged.set(current)
  merged.set(next, current.byteLength)
  return merged
}

// The server's error body gives the code and its text; any other failure
// is preview_failed and reads as its own message.
const extractError = (error: unknown): { code: string; message: string } => {
  if (isApiClientError(error) && typeof error.code === 'string' && error.code) {
    return { code: error.code, message: error.message }
  }
  const message = error instanceof Error ? error.message : ''
  return { code: 'preview_failed', message: message || 'Preview failed.' }
}

export const downloadPreviewFile = async (file: PreviewFile): Promise<void> => {
  if (file.source === 'cloud-space') {
    return downloadCloudContent(file.id, file.name, () => fetchCloudDownloadTarget(file))
  }
  const blob = await fetchPreviewBlob(file, true)
  if (hostUi.available) {
    await saveOnHost(file.name, blob)
    return
  }
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = file.name
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}

function createFilePreview() {
  const currentFile = ref<PreviewFile | null>(null)
  const isLoading = ref(false)
  const errorCode = ref('')
  const errorMessage = ref('')
  const bytes = ref<Uint8Array<ArrayBuffer>>(new Uint8Array())
  const text = ref('')
  const encoding = ref('')
  const loadedBytes = ref(0)
  const totalBytes = ref(0)
  const blobUrl = ref('')
  const contentUrl = ref('')
  const wrapText = ref(false)
  let controller: AbortController | null = null
  let requestVersion = 0

  const hasMore = computed(
    () =>
      !!currentFile.value &&
      (currentFile.value.previewKind === 'text' || currentFile.value.previewKind === 'markdown') &&
      loadedBytes.value < totalBytes.value &&
      loadedBytes.value < MAX_TEXT_BYTES
  )
  const isTruncated = computed(
    () => totalBytes.value > loadedBytes.value && loadedBytes.value >= MAX_TEXT_BYTES
  )

  const revokeBlobUrl = () => {
    if (blobUrl.value) URL.revokeObjectURL(blobUrl.value)
    blobUrl.value = ''
    contentUrl.value = ''
  }

  const resetContent = () => {
    controller?.abort()
    controller = null
    revokeBlobUrl()
    isLoading.value = false
    errorCode.value = ''
    errorMessage.value = ''
    bytes.value = new Uint8Array()
    text.value = ''
    encoding.value = ''
    loadedBytes.value = 0
    totalBytes.value = 0
  }

  const fail = (code: string, message: string) => {
    errorCode.value = code
    errorMessage.value = message
  }

  const setError = (error: unknown) => {
    const normalized = extractError(error)
    fail(normalized.code, normalized.message)
  }

  const loadTextChunk = async () => {
    const file = currentFile.value
    if (!file || isLoading.value || loadedBytes.value >= MAX_TEXT_BYTES) return
    const version = requestVersion
    const start = loadedBytes.value
    const end = Math.min(start + TEXT_CHUNK_BYTES - 1, MAX_TEXT_BYTES - 1)
    controller = new AbortController()
    isLoading.value = true
    errorCode.value = ''
    errorMessage.value = ''
    try {
      const chunk = await fetchPreviewRange(file, start, end, controller.signal)
      if (version !== requestVersion || currentFile.value !== file) return
      const merged = appendBytes(bytes.value, chunk.bytes)
      const nextLoaded = merged.byteLength
      const allowTrailingPartial = nextLoaded < chunk.total && nextLoaded < MAX_TEXT_BYTES
      const decoded = decodePreviewText(merged, allowTrailingPartial)
      if (!decoded) {
        fail('unsupported_text_encoding', 'This text encoding is not supported.')
        return
      }
      bytes.value = merged
      text.value = decoded.text
      encoding.value = decoded.encoding
      loadedBytes.value = nextLoaded
      totalBytes.value = chunk.total
    } catch (error) {
      if (version === requestVersion && !controller?.signal.aborted) setError(error)
    } finally {
      if (version === requestVersion) isLoading.value = false
    }
  }

  const loadBinary = async () => {
    const file = currentFile.value
    if (!file) return
    if (file.source === 'container' && file.size > MAX_BINARY_PREVIEW_BYTES) {
      fail('preview_too_large', 'This file is too large to preview.')
      return
    }
    if (file.previewKind === 'pdf') {
      const version = requestVersion
      controller = new AbortController()
      isLoading.value = true
      try {
        const pdf = await loadPdfPreview(file, MAX_BINARY_PREVIEW_BYTES, controller.signal)
        if (version !== requestVersion || currentFile.value !== file) return
        if (pdf.kind === 'blob') {
          blobUrl.value = URL.createObjectURL(pdf.blob)
          contentUrl.value = blobUrl.value
          loadedBytes.value = pdf.blob.size
          totalBytes.value = pdf.blob.size
        } else {
          contentUrl.value = pdf.url
          loadedBytes.value = Math.min(1, pdf.total)
          totalBytes.value = pdf.total
        }
      } catch (error) {
        if (version === requestVersion && !controller.signal.aborted) setError(error)
      } finally {
        if (version === requestVersion) isLoading.value = false
      }
      return
    }
    const version = requestVersion
    controller = new AbortController()
    isLoading.value = true
    try {
      const blob = await fetchPreviewBlob(file, false, controller.signal)
      if (version !== requestVersion || currentFile.value !== file) return
      blobUrl.value = URL.createObjectURL(blob)
      loadedBytes.value = blob.size
      totalBytes.value = blob.size
    } catch (error) {
      if (version === requestVersion && !controller?.signal.aborted) setError(error)
    } finally {
      if (version === requestVersion) isLoading.value = false
    }
  }

  const loadCurrent = async () => {
    const file = currentFile.value
    if (!file || file.previewKind === 'unsupported' || !file.previewable) return
    if (file.previewKind === 'text' || file.previewKind === 'markdown') {
      if (file.size === 0) {
        text.value = ''
        encoding.value = 'utf-8'
        return
      }
      await loadTextChunk()
      return
    }
    await loadBinary()
  }

  const open = async (file: PreviewFile) => {
    requestVersion += 1
    resetContent()
    if (file.source === 'cloud-space') {
      invalidateCloudPreviewUrl(file.id)
    }
    currentFile.value = file
    await loadCurrent()
  }

  const close = () => {
    requestVersion += 1
    resetContent()
    currentFile.value = null
  }
  onScopeDispose(onAccountReset(close), true)

  const reload = async () => {
    if (!currentFile.value) return
    requestVersion += 1
    resetContent()
    if (currentFile.value.source === 'cloud-space') {
      invalidateCloudPreviewUrl(currentFile.value.id)
    }
    await loadCurrent()
  }

  const download = async (target?: PreviewFile) => {
    const file = target ?? currentFile.value
    if (!file) return
    await downloadPreviewFile(file)
  }

  return {
    currentFile,
    isLoading,
    errorCode,
    errorMessage,
    text,
    encoding,
    loadedBytes,
    totalBytes,
    blobUrl,
    contentUrl,
    wrapText,
    hasMore,
    isTruncated,
    open,
    close,
    reload,
    loadMore: loadTextChunk,
    download,
  }
}

export const useFilePreviewStore = defineStore('filePreview', createFilePreview)
export const useInspectorPreviewStore = defineStore('inspectorPreview', createFilePreview)
