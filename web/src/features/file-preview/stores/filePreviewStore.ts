import { computed, onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { hasCustomAuthHeader } from '@/shared/api/base'
import { t } from '@/shared/i18n'
import { onAccountReset } from '@/shared/lib/accountReset'
import {
  buildPreviewContentUrl,
  DIRECT_PREVIEW_THRESHOLD_BYTES,
  fetchBoundedPreviewBlob,
  fetchCloudDownloadTarget,
  fetchCloudEntryMeta,
  fetchPreviewBlob,
  fetchPreviewRange,
  loadImagePreview,
  loadPdfPreview,
  saveCloudPreviewContent,
} from '../api/filePreviewApi'
import {
  applyCloudMetaRefresh,
  applyMovedCloudEntry,
  isSameCloudPreviewTarget,
  matchesDeletedCloudEntry,
  matchesMovedCloudEntry,
  normalizeCloudPath,
  pickFresherSameObjectToken,
  resolveCloudFileId,
  resolveMovedFolderFilePath,
  sameEntryContentObject,
  type CloudPathMetaResolver,
  type DeletedCloudEntryTarget,
  type MovedCloudEntryMeta,
  type MovedCloudEntryResult,
  type MovedCloudEntryTarget,
} from '../lib/cloudEntrySync'
import { decodePreviewText } from '../lib/decodeText'
import { hostUi } from '@/shared/services/hostUi'
import { saveOnHost } from '@/shared/api/hostUiApi'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { downloadCloudContent } from '@/shared/utils/downloadCloudContent'
import { preconnectStorageOrigin } from '@/shared/utils/signedUrl'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { isApiClientError } from '@/shared/api/errors'
import { isAgentsSpacePath } from '@/shared/uri/deliverableUri'
import type { PreviewFile } from '../types'

export const TEXT_CHUNK_BYTES = 256 * 1024
export const MAX_TEXT_BYTES = 2 * 1024 * 1024
export const MAX_BINARY_PREVIEW_BYTES = 50 * 1024 * 1024
export { DIRECT_PREVIEW_THRESHOLD_BYTES }

export type {
  CloudPathMetaResolver,
  DeletedCloudEntryTarget,
  MovedCloudEntryMeta,
  MovedCloudEntryResult,
  MovedCloudEntryTarget,
}

const appendBytes = (
  current: Uint8Array<ArrayBuffer>,
  next: Uint8Array<ArrayBuffer>
): Uint8Array<ArrayBuffer> => {
  const merged = new Uint8Array(current.byteLength + next.byteLength)
  merged.set(current)
  merged.set(next, current.byteLength)
  return merged
}

// The server's error body gives the code; its display text is localized from the
// structured code with fallback to the server/error message.
const extractError = (error: unknown): { code: string; message: string } => {
  const message = localizeApiErrorMessage(error, t('preview.errFailed'))
  if (isApiClientError(error) && typeof error.code === 'string' && error.code) {
    return { code: error.code, message }
  }
  return { code: 'preview_failed', message }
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
  const entryFileId = ref('')
  const isEditing = ref(false)
  const draftText = ref('')
  const isSaving = ref(false)
  const saveError = ref('')
  const conflictDetected = ref(false)
  const markdownEditTab = ref<'edit' | 'preview'>('edit')
  const discardConfirmOpen = ref(false)
  let pendingDiscardAction: (() => void) | null = null
  let controller: AbortController | null = null
  let requestVersion = 0
  let imageUrlKind: 'direct' | 'stream' | null = null
  let imageErrorStage: 'none' | 'streamed' | 'done' = 'none'

  const isProtectedCloudPath = computed(() => isAgentsSpacePath(currentFile.value?.path ?? ''))
  const hasUnsavedChanges = computed(
    () => isEditing.value && (draftText.value !== text.value || conflictDetected.value)
  )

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

  const clearPendingDiscard = () => {
    discardConfirmOpen.value = false
    pendingDiscardAction = null
  }

  const resetEditState = () => {
    clearPendingDiscard()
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
    imageUrlKind = null
    imageErrorStage = 'none'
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
    entryFileId.value = ''
  }

  const isSamePreviewTarget = (file: PreviewFile): boolean =>
    isSameCloudPreviewTarget(currentFile.value, file, entryFileId.value)

  const guardUnsaved = (action: () => void) => {
    if (!hasUnsavedChanges.value) {
      action()
      return
    }
    pendingDiscardAction = action
    discardConfirmOpen.value = true
  }

  const confirmDiscard = () => {
    const action = pendingDiscardAction
    clearPendingDiscard()
    resetEditState()
    action?.()
  }

  const cancelDiscard = () => {
    clearPendingDiscard()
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
      const active = currentFile.value
      if (version !== requestVersion || !active) return
      if (
        start > 0 &&
        ((entryToken.value &&
          chunk.entryToken &&
          !sameEntryContentObject(entryToken.value, chunk.entryToken)) ||
          (entryFileId.value && chunk.fileId && chunk.fileId !== entryFileId.value))
      ) {
        fail('file_changed_during_load', t('preview.errChangedDuringLoad'))
        return
      }
      const merged = appendBytes(bytes.value, chunk.bytes)
      const nextLoaded = merged.byteLength
      const allowTrailingPartial = nextLoaded < chunk.total
      const decoded = decodePreviewText(merged, allowTrailingPartial)
      if (!decoded) {
        fail('unsupported_text_encoding', t('preview.errUnsupportedEncoding'))
        return
      }
      bytes.value = merged
      text.value = decoded.text
      encoding.value = decoded.encoding
      loadedBytes.value = nextLoaded
      totalBytes.value = chunk.total
      active.size = chunk.total
      if (chunk.entryToken && (start === 0 || !entryToken.value)) {
        const nextTok =
          start === 0
            ? pickFresherSameObjectToken(entryToken.value, chunk.entryToken)
            : chunk.entryToken
        entryToken.value = nextTok
        active.entryToken = nextTok
      }
      if (chunk.fileId && (start === 0 || !entryFileId.value)) {
        entryFileId.value = chunk.fileId
        active.fileId = chunk.fileId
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
            const meta = await fetchCloudEntryMeta(currentFile.value?.id || file.id)
            const active = currentFile.value
            if (version !== requestVersion || !active) return
            if (meta?.size === 0) {
              const curFid = resolveCloudFileId(active.id, active.fileId, entryFileId.value)
              if (curFid && meta.fileId && curFid !== meta.fileId) return
              active.size = 0
              text.value = ''
              encoding.value = 'utf-8'
              loadedBytes.value = 0
              totalBytes.value = 0
              if (meta.entryToken) {
                const nextTok = pickFresherSameObjectToken(entryToken.value, meta.entryToken)
                entryToken.value = nextTok
                active.entryToken = nextTok
              }
              if (meta.fileId && !curFid) {
                entryFileId.value = meta.fileId
                active.fileId = meta.fileId
              }
              return
            }
          } catch {
            // Fall through to read-only empty display or error below.
          }
        } else {
          const active = currentFile.value
          if (active) active.size = 0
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

  const applyImageBlob = (active: PreviewFile, blob: Blob, total?: number) => {
    blobUrl.value = URL.createObjectURL(blob)
    loadedBytes.value = blob.size
    const resolvedTotal = total ?? blob.size
    totalBytes.value = resolvedTotal
    if (total !== undefined || !Number.isFinite(active.size) || active.size < 0) {
      active.size = resolvedTotal
    }
  }

  const loadBinary = async () => {
    const file = currentFile.value
    if (!file) return
    if (file.source === 'container' && file.size > MAX_BINARY_PREVIEW_BYTES) {
      fail('preview_too_large', t('preview.errTooLarge'))
      return
    }
    if (file.previewKind === 'pdf') {
      const version = requestVersion
      controller = new AbortController()
      isLoading.value = true
      try {
        const pdf = await loadPdfPreview(file, MAX_BINARY_PREVIEW_BYTES, controller.signal)
        const active = currentFile.value
        if (version !== requestVersion || !active) return
        if (pdf.kind === 'blob') {
          blobUrl.value = URL.createObjectURL(pdf.blob)
          contentUrl.value = blobUrl.value
          loadedBytes.value = pdf.blob.size
          totalBytes.value = pdf.blob.size
          if (!Number.isFinite(active.size) || active.size < 0) active.size = pdf.blob.size
        } else {
          contentUrl.value = pdf.url
          loadedBytes.value = Math.min(1, pdf.total)
          totalBytes.value = pdf.total
          active.size = pdf.total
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
      if (file.previewKind === 'image') {
        const allowDirect =
          file.source === 'cloud-space' && useCapabilitiesStore().blobPublicUrl === true
        const img = await loadImagePreview(file, {
          allowDirect,
          maxBlobBytes: MAX_BINARY_PREVIEW_BYTES,
          signal: controller.signal,
        })
        const active = currentFile.value
        if (version !== requestVersion || !active) return
        if (img.kind === 'direct' || img.kind === 'stream') {
          imageUrlKind = img.kind
          contentUrl.value = img.url
          if (img.total !== undefined) {
            active.size = img.total
            totalBytes.value = img.total
          } else if (Number.isFinite(active.size) && active.size >= 0) {
            totalBytes.value = active.size
          }
          return
        }
        applyImageBlob(active, img.blob, img.total)
        return
      }
      const blob = await fetchPreviewBlob(file, false, controller.signal)
      const active = currentFile.value
      if (version !== requestVersion || !active) return
      applyImageBlob(active, blob)
    } catch (error) {
      if (version === requestVersion && !controller?.signal.aborted) setError(error)
    } finally {
      if (version === requestVersion) isLoading.value = false
    }
  }

  const handleImageError = async () => {
    const file = currentFile.value
    if (!file || file.previewKind !== 'image') return
    if (!contentUrl.value || blobUrl.value || imageErrorStage === 'done') return
    const version = requestVersion
    controller?.abort()
    controller = new AbortController()
    isLoading.value = true
    errorCode.value = ''
    errorMessage.value = ''
    try {
      const probe = await fetchPreviewRange(file, 0, 0, controller.signal)
      const active = currentFile.value
      if (version !== requestVersion || !active) return
      if (imageUrlKind === 'direct' && imageErrorStage === 'none') {
        if (!hasCustomAuthHeader() && probe.total > DIRECT_PREVIEW_THRESHOLD_BYTES) {
          imageUrlKind = 'stream'
          imageErrorStage = 'streamed'
          contentUrl.value = buildPreviewContentUrl(file)
          active.size = probe.total
          totalBytes.value = probe.total
          return
        }
        imageErrorStage = 'done'
        contentUrl.value = ''
        const bounded = await fetchBoundedPreviewBlob(
          file,
          MAX_BINARY_PREVIEW_BYTES,
          controller.signal
        )
        const latest = currentFile.value
        if (version !== requestVersion || !latest) return
        applyImageBlob(latest, bounded.blob, probe.total)
        return
      }
      imageErrorStage = 'done'
      contentUrl.value = ''
      fail('preview_failed', t('preview.errFailed'))
    } catch (error) {
      if (version === requestVersion && !controller?.signal.aborted) {
        imageErrorStage = 'done'
        contentUrl.value = ''
        setError(error)
      }
    } finally {
      if (version === requestVersion) isLoading.value = false
    }
  }

  const loadCurrent = async (forceFetch = false) => {
    const file = currentFile.value
    if (!file) return
    if (!forceFetch) {
      if (file.entryToken) entryToken.value = file.entryToken
      if (file.fileId) entryFileId.value = file.fileId
      else if (file.id.startsWith('f_')) entryFileId.value = file.id
    } else if (file.id.startsWith('f_')) {
      entryFileId.value = file.id
    }
    if (file.previewKind === 'unsupported' || !file.previewable) return
    if (file.previewKind === 'text' || file.previewKind === 'markdown') {
      const hasKnownSize = Number.isFinite(file.size) && file.size >= 0
      if (!forceFetch && hasKnownSize && file.size === 0) {
        text.value = ''
        encoding.value = 'utf-8'
        if (file.source === 'cloud-space' && !entryToken.value) {
          const version = requestVersion
          try {
            const meta = await fetchCloudEntryMeta(file.id)
            const active = currentFile.value
            if (version !== requestVersion || !active) return
            if (meta?.size !== undefined && meta.size > 0) {
              active.size = meta.size
              await loadTextChunk()
              return
            }
            const curFid = resolveCloudFileId(active.id, active.fileId, entryFileId.value)
            if (curFid && meta?.fileId && curFid !== meta.fileId) return
            if (meta?.entryToken) {
              const nextTok = pickFresherSameObjectToken(entryToken.value, meta.entryToken)
              entryToken.value = nextTok
              active.entryToken = nextTok
            }
            if (meta?.fileId && !curFid) {
              entryFileId.value = meta.fileId
              active.fileId = meta.fileId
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
    const expectedFileId =
      entryFileId.value || file.fileId || (file.id.startsWith('f_') ? file.id : '')
    const version = requestVersion
    const submittedText = draftText.value
    isSaving.value = true
    saveError.value = ''
    conflictDetected.value = false
    try {
      const saved = expectedFileId
        ? await saveCloudPreviewContent(file.id, submittedText, token, expectedFileId)
        : await saveCloudPreviewContent(file.id, submittedText, token)
      const active = currentFile.value
      if (version !== requestVersion || !active) return false
      const encoded = new TextEncoder().encode(submittedText)
      bytes.value = encoded
      text.value = submittedText
      encoding.value = 'utf-8'
      loadedBytes.value = encoded.byteLength
      totalBytes.value = saved.size ?? encoded.byteLength
      active.size = saved.size ?? encoded.byteLength
      if (saved.entry_token) {
        entryToken.value = saved.entry_token
        active.entryToken = saved.entry_token
      }
      if (saved.file_id) {
        entryFileId.value = saved.file_id
        active.fileId = saved.file_id
      }
      if (saved.version !== undefined) {
        active.version = saved.version
      }
      isEditing.value = false
      markdownEditTab.value = 'edit'
      return true
    } catch (error) {
      if (version !== requestVersion || !currentFile.value) return false
      if (isApiClientError(error) && (error.status === 409 || error.code === 'version_conflict')) {
        conflictDetected.value = true
        saveError.value = t('preview.errConflict')
        return false
      }
      saveError.value = localizeApiErrorMessage(error, t('preview.errSaveFailed'))
      return false
    } finally {
      if (version === requestVersion) isSaving.value = false
    }
  }

  const syncMovedCloudEntry = (oldEntry: MovedCloudEntryTarget, moved: MovedCloudEntryResult) => {
    const current = currentFile.value
    if (!matchesMovedCloudEntry(current, oldEntry, entryFileId.value)) return
    const curFid = resolveCloudFileId(current.id, current.fileId, entryFileId.value)
    if (curFid && moved.fileId && curFid !== moved.fileId) return
    const prevToken = entryToken.value || current.entryToken || ''
    const nextToken =
      moved.entryToken && (!prevToken || sameEntryContentObject(prevToken, moved.entryToken))
        ? pickFresherSameObjectToken(prevToken, moved.entryToken)
        : undefined
    currentFile.value = applyMovedCloudEntry(current, moved, nextToken)
    if (nextToken) {
      entryToken.value = nextToken
    }
    if (!curFid && moved.fileId) {
      entryFileId.value = moved.fileId
    }
  }

  const syncMovedCloudFolder = async (
    oldDirPath: string,
    newDirPath: string,
    resolvePathMeta?: CloudPathMetaResolver
  ): Promise<void> => {
    const current = currentFile.value
    if (!current || current.source !== 'cloud-space') return
    const nextPath = resolveMovedFolderFilePath(current.path, oldDirPath, newDirPath)
    if (!nextPath) return

    const version = requestVersion
    const updated: PreviewFile = {
      ...current,
      path: nextPath,
    }
    currentFile.value = updated

    const isStillCurrent = () =>
      version === requestVersion &&
      !!currentFile.value &&
      normalizeCloudPath(currentFile.value.path) === nextPath

    try {
      const meta = updated.id.startsWith('f_')
        ? await fetchCloudEntryMeta(updated.id)
        : resolvePathMeta
          ? await resolvePathMeta(nextPath)
          : null
      if (!isStillCurrent() || !meta || !currentFile.value) return
      const latest = currentFile.value
      const curFid = resolveCloudFileId(latest.id, latest.fileId, entryFileId.value)
      if (curFid && meta.fileId && curFid !== meta.fileId) return
      const prevToken = entryToken.value || latest.entryToken || ''
      const nextToken =
        meta.entryToken && (!prevToken || sameEntryContentObject(prevToken, meta.entryToken))
          ? pickFresherSameObjectToken(prevToken, meta.entryToken)
          : undefined
      currentFile.value = applyCloudMetaRefresh(latest, meta, nextToken)
      if (nextToken) entryToken.value = nextToken
      if (!curFid && meta.fileId) entryFileId.value = meta.fileId
    } catch {
      // Keep the moved path and active edit state intact; user can reload or retry save later.
    }
  }

  const syncDeletedCloudEntry = (target: DeletedCloudEntryTarget) => {
    if (matchesDeletedCloudEntry(currentFile.value, target, entryFileId.value)) {
      close()
    }
  }

  const open = async (file: PreviewFile) => {
    if (isEditing.value && isSamePreviewTarget(file)) return
    requestVersion += 1
    resetContent()
    if (file.source === 'cloud-space') {
      preconnectStorageOrigin(useCapabilitiesStore().blobPublicOrigin)
    }
    currentFile.value = file
    await loadCurrent()
  }

  const requestOpen = (file: PreviewFile) => {
    if (currentFile.value && isSamePreviewTarget(file) && !errorCode.value) return
    guardUnsaved(() => {
      void open(file)
    })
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
      file.fileId = file.id.startsWith('f_') ? file.id : undefined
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
    entryFileId,
    canEdit,
    isEditing,
    hasUnsavedChanges,
    discardConfirmOpen,
    draftText,
    isSaving,
    saveError,
    conflictDetected,
    markdownEditTab,
    hasMore,
    isTruncated,
    isSamePreviewTarget,
    guardUnsaved,
    confirmDiscard,
    cancelDiscard,
    requestOpen,
    syncMovedCloudEntry,
    syncMovedCloudFolder,
    syncDeletedCloudEntry,
    open,
    close,
    reload,
    loadMore: loadTextChunk,
    handleImageError,
    download,
    startEdit,
    cancelEdit,
    saveEdit,
  }
}

export const useFilePreviewStore = defineStore('filePreview', createFilePreview)
export const useInspectorPreviewStore = defineStore('inspectorPreview', createFilePreview)
