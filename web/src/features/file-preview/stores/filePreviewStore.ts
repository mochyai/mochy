import { computed, onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { onAccountReset } from '@/shared/lib/accountReset'
import {
  fetchCloudDownloadTarget,
  fetchCloudEntryMeta,
  fetchPreviewBlob,
  fetchPreviewRange,
  invalidateCloudPreviewUrl,
  loadPdfPreview,
  saveCloudPreviewContent,
} from '../api/filePreviewApi'
import { decodePreviewText } from '../lib/decodeText'
import { hostUi } from '@/shared/services/hostUi'
import { saveOnHost } from '@/shared/api/hostUiApi'
import { downloadCloudContent } from '@/shared/utils/downloadCloudContent'
import { isApiClientError } from '@/shared/api/errors'
import { isAgentsSpacePath } from '@/shared/uri/deliverableUri'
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
  const entryToken = ref('')
  const isEditing = ref(false)
  const draftText = ref('')
  const isSaving = ref(false)
  const saveError = ref('')
  const conflictDetected = ref(false)
  const markdownEditTab = ref<'edit' | 'preview'>('edit')
  let controller: AbortController | null = null
  let requestVersion = 0

  const isProtectedCloudPath = computed(() => isAgentsSpacePath(currentFile.value?.path ?? ''))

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

  const canEdit = computed(() => {
    const file = currentFile.value
    if (!file || file.source !== 'cloud-space' || isProtectedCloudPath.value) return false
    if (file.previewKind !== 'text' && file.previewKind !== 'markdown') return false
    if (!Number.isFinite(file.size) || file.size < 0) return false
    if (isLoading.value || errorCode.value || hasMore.value || isTruncated.value) return false
    if (loadedBytes.value < totalBytes.value || totalBytes.value > MAX_TEXT_BYTES) return false
    return Boolean(entryToken.value || file.entryToken)
  })

  const resetEditState = () => {
    isEditing.value = false
    draftText.value = ''
    isSaving.value = false
    saveError.value = ''
    conflictDetected.value = false
    markdownEditTab.value = 'edit'
  }

  const revokeBlobUrl = () => {
    if (blobUrl.value) URL.revokeObjectURL(blobUrl.value)
    blobUrl.value = ''
    contentUrl.value = ''
  }

  const resetContent = () => {
    controller?.abort()
    controller = null
    revokeBlobUrl()
    resetEditState()
    isLoading.value = false
    errorCode.value = ''
    errorMessage.value = ''
    bytes.value = new Uint8Array()
    text.value = ''
    encoding.value = ''
    loadedBytes.value = 0
    totalBytes.value = 0
    entryToken.value = ''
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
      if (
        start > 0 &&
        entryToken.value &&
        chunk.entryToken &&
        chunk.entryToken !== entryToken.value
      ) {
        fail('file_changed_during_load', '文件在加载期间已更新，请重新加载后再查看或编辑。')
        return
      }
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
      file.size = chunk.total
      if (chunk.entryToken && (start === 0 || !entryToken.value)) {
        entryToken.value = chunk.entryToken
        file.entryToken = chunk.entryToken
      }
    } catch (error) {
      if (version !== requestVersion || controller?.signal.aborted) return
      // A file whose size is unknown (or that was truncated to 0 bytes before reload) answers 416
      // to Range 0-N. Confirm true 0-byte size via metadata before admitting editing.
      if (
        start === 0 &&
        isApiClientError(error) &&
        (error.status === 416 || error.code === 'range_not_satisfiable')
      ) {
        if (file.source === 'cloud-space') {
          try {
            const meta = await fetchCloudEntryMeta(file.id)
            if (version !== requestVersion || currentFile.value !== file) return
            if (meta?.size === 0) {
              file.size = 0
              text.value = ''
              encoding.value = 'utf-8'
              loadedBytes.value = 0
              totalBytes.value = 0
              if (meta.entryToken) {
                entryToken.value = meta.entryToken
                file.entryToken = meta.entryToken
              }
              return
            }
          } catch {
            // Fall through to read-only empty display or error below.
          }
        } else {
          file.size = 0
          text.value = ''
          encoding.value = 'utf-8'
          loadedBytes.value = 0
          totalBytes.value = 0
          return
        }
      }
      setError(error)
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
          if (!Number.isFinite(file.size) || file.size < 0) file.size = pdf.blob.size
        } else {
          contentUrl.value = pdf.url
          loadedBytes.value = Math.min(1, pdf.total)
          totalBytes.value = pdf.total
          if (!Number.isFinite(file.size) || file.size < 0) file.size = pdf.total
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
      if (!Number.isFinite(file.size) || file.size < 0) file.size = blob.size
    } catch (error) {
      if (version === requestVersion && !controller?.signal.aborted) setError(error)
    } finally {
      if (version === requestVersion) isLoading.value = false
    }
  }

  const loadCurrent = async (forceFetch = false) => {
    const file = currentFile.value
    if (!file || file.previewKind === 'unsupported' || !file.previewable) return
    if (!forceFetch && file.entryToken) entryToken.value = file.entryToken
    if (file.previewKind === 'text' || file.previewKind === 'markdown') {
      const hasKnownSize = Number.isFinite(file.size) && file.size >= 0
      if (!forceFetch && hasKnownSize && file.size === 0) {
        text.value = ''
        encoding.value = 'utf-8'
        if (file.source === 'cloud-space' && !entryToken.value) {
          const version = requestVersion
          try {
            const meta = await fetchCloudEntryMeta(file.id)
            if (version !== requestVersion || currentFile.value !== file) return
            if (meta?.size !== undefined && meta.size > 0) {
              file.size = meta.size
              await loadTextChunk()
              return
            }
            if (meta?.entryToken) {
              entryToken.value = meta.entryToken
              file.entryToken = meta.entryToken
            }
          } catch {
            // Leave read-only if metadata probe fails on an empty file.
          }
        }
        return
      }
      await loadTextChunk()
      return
    }
    await loadBinary()
  }

  const startEdit = () => {
    if (!canEdit.value) return
    draftText.value = text.value
    saveError.value = ''
    conflictDetected.value = false
    markdownEditTab.value = 'edit'
    isEditing.value = true
  }

  const cancelEdit = () => {
    if (isSaving.value) return
    resetEditState()
  }

  const saveEdit = async (): Promise<boolean> => {
    const file = currentFile.value
    const token = entryToken.value || file?.entryToken || ''
    if (!file || file.source !== 'cloud-space' || !token || isSaving.value) return false
    const version = requestVersion
    const submittedText = draftText.value
    isSaving.value = true
    saveError.value = ''
    conflictDetected.value = false
    try {
      const saved = await saveCloudPreviewContent(file.id, submittedText, token)
      if (version !== requestVersion || currentFile.value !== file) return false
      const encoded = new TextEncoder().encode(submittedText)
      bytes.value = encoded
      text.value = submittedText
      encoding.value = 'utf-8'
      loadedBytes.value = encoded.byteLength
      totalBytes.value = saved.size ?? encoded.byteLength
      file.size = saved.size ?? encoded.byteLength
      if (saved.entry_token) {
        entryToken.value = saved.entry_token
        file.entryToken = saved.entry_token
      }
      if (saved.version !== undefined) {
        file.version = saved.version
      }
      isEditing.value = false
      markdownEditTab.value = 'edit'
      return true
    } catch (error) {
      if (version !== requestVersion || currentFile.value !== file) return false
      if (isApiClientError(error) && (error.status === 409 || error.code === 'version_conflict')) {
        conflictDetected.value = true
        saveError.value = '该文件已被其他操作更新，请先复制你的修改再重新加载最新内容。'
        return false
      }
      const normalized = extractError(error)
      saveError.value = normalized.message || '保存失败，请重试。'
      return false
    } finally {
      if (version === requestVersion) isSaving.value = false
    }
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
    const file = currentFile.value
    if (!file) return
    requestVersion += 1
    resetContent()
    file.entryToken = undefined
    if (file.source === 'cloud-space') {
      invalidateCloudPreviewUrl(file.id)
    }
    await loadCurrent(true)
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
    entryToken,
    canEdit,
    isEditing,
    draftText,
    isSaving,
    saveError,
    conflictDetected,
    markdownEditTab,
    hasMore,
    isTruncated,
    open,
    close,
    reload,
    loadMore: loadTextChunk,
    download,
    startEdit,
    cancelEdit,
    saveEdit,
  }
}

export const useFilePreviewStore = defineStore('filePreview', createFilePreview)
export const useInspectorPreviewStore = defineStore('inspectorPreview', createFilePreview)
