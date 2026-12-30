import { computed, onScopeDispose, reactive, ref, watch, watchEffect, type Ref } from 'vue'
import { normalizeApiError } from '@/shared/api/errors'
import { t } from '@/shared/i18n'
import { saveOnHost } from '@/shared/api/hostUiApi'
import { hostUi } from '@/shared/services/hostUi'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { downloadCloudContent } from '@/shared/utils/downloadCloudContent'
import { onAccountReset } from '@/shared/lib/accountReset'
import { parseAttachmentUri } from '@/shared/uri/resourceUri'
import { resolveEnvAbsolutePath } from '@/shared/uri/deliverableUri'
import { fetchAttachmentBlob } from '@/features/chat/api/branchFilesApi'
import { injectSessionImageRefresh } from '@/features/chat/composables/imageRefreshContext'
import type { ImageAttachment, Message } from '@/features/chat/types'
import {
  cloudEntryKey,
  onCloudEntryDeleted,
  saveAttachmentToCloudSpace,
  uploadCloudFile,
} from '@/features/cloud-space'
import {
  fetchCloudDownloadTarget,
  fetchPreviewBlob,
  normalizePreviewKind,
  probeEnvFileSize,
  useFilePreviewStore,
} from '@/features/file-preview'
import { bumpFileSpaceTree } from '@/components/cloud-space/fileSpaceState'
import { injectMenuTargetRegistry, type MenuTargetHandler } from '../messageMenu/menuTargetActions'
import { injectComposerFileQuote } from './composerFileQuote'
import { buildPickedAttachment } from './useComposerAttachments'
import {
  envStatusLabel,
  formatEnvFileError,
  MAX_ENV_SAVE_BYTES,
  useActiveFocusEnv,
} from './deliverableEnvHelpers'

type EnvSaveOutcome =
  | { ok: true; fileId?: string; path?: string; name: string }
  | { ok: false; aborted?: boolean; message: string }

interface InFlightEnvSave {
  envId: string
  controller: AbortController
  promise: Promise<EnvSaveOutcome>
}

// Shared across standalone file cards and inline file links in the same session,
// cleared on account reset so saved status stays synchronized without leaking across accounts.
const sharedSavedKeys = reactive(new Set<string>())
const sharedSavedFileIds = reactive(new Map<string, string>())
const sharedSavedPaths = reactive(new Map<string, string>())
const inFlightEnvSaves = new Map<string, InFlightEnvSave>()
const inFlightEnvSaveCount = ref(0)

onAccountReset(() => {
  for (const entry of inFlightEnvSaves.values()) entry.controller.abort()
  inFlightEnvSaves.clear()
  inFlightEnvSaveCount.value = 0
  sharedSavedKeys.clear()
  sharedSavedFileIds.clear()
  sharedSavedPaths.clear()
})

function normalizeCloudPath(path: string): string {
  return path.replace(/^\/+/, '').replace(/\/+$/, '')
}

onCloudEntryDeleted((ev) => {
  const normEvPath = ev.path ? normalizeCloudPath(ev.path) : ''
  const dirPrefix = ev.isDir && normEvPath ? `${normEvPath}/` : ''
  const keysToEvict = new Set<string>()
  const allKeys = new Set<string>([
    ...sharedSavedKeys,
    ...sharedSavedFileIds.keys(),
    ...sharedSavedPaths.keys(),
  ])

  for (const key of allKeys) {
    const savedId = sharedSavedFileIds.get(key)
    const savedPath = sharedSavedPaths.get(key)
    const normSavedPath = savedPath ? normalizeCloudPath(savedPath) : ''
    if (ev.isDir) {
      if (
        dirPrefix &&
        normSavedPath &&
        (normSavedPath === normEvPath || normSavedPath.startsWith(dirPrefix))
      ) {
        keysToEvict.add(key)
      }
      continue
    }
    const idMatches = Boolean(
      savedId && (savedId === ev.id || (ev.fileId && savedId === ev.fileId))
    )
    if (idMatches) {
      keysToEvict.add(key)
      continue
    }
    if (savedId && ev.fileId && savedId !== ev.fileId) {
      continue
    }
    const pathMatches = Boolean(normEvPath && normSavedPath && normSavedPath === normEvPath)
    if (pathMatches) {
      keysToEvict.add(key)
    }
  }

  for (const key of keysToEvict) {
    sharedSavedKeys.delete(key)
    sharedSavedFileIds.delete(key)
    sharedSavedPaths.delete(key)
  }
})

function abortEnvSavesForEnv(targetEnvId: string) {
  if (!targetEnvId) return
  for (const entry of inFlightEnvSaves.values()) {
    if (entry.envId === targetEnvId) entry.controller.abort()
  }
}

type DeliverableSourceKind = 'env' | 'attachment' | 'space' | 'other'

function sourceKindOf(item: ImageAttachment): DeliverableSourceKind {
  if (item.envPath) return 'env'
  if (item.ref && parseAttachmentUri(item.ref)) return 'attachment'
  if (item.spacePath || item.spaceEntryId || item.fileId) return 'space'
  return 'other'
}

/**
 * Resolves the File Space read/download identifier for a `space:/` or user-quoted File Space
 * item. Path-addressed `space:/` deliverables always use `spaceEntryId` (path-encoded `CloudFile.id`)
 * so they never silently follow renamed/moved files via `file_id`.
 */
function spaceReadIdOf(item: ImageAttachment): string | undefined {
  return item.spaceEntryId || item.fileId
}

/**
 * Canonical deduplication key shared between standalone cards, inline links, and `sharedSaved*`.
 * Environment items include `scopeId` (message id when available), `envId`, and `envPath` so
 * identical paths on different messages or machines never collide.
 */
export function deliverableItemKey(
  item: ImageAttachment,
  fallbackIndex = 0,
  scopeId?: string | number
): string {
  if (item.envPath) {
    return scopeId !== undefined && scopeId !== ''
      ? `env:${scopeId}:${item.envId ?? ''}:${item.envPath}`
      : `env:${item.envId ?? ''}:${item.envPath}`
  }
  return (
    item.ref ||
    item.spaceEntryId ||
    item.spacePath ||
    item.fileId ||
    item.s3Key ||
    `${item.name ?? 'file'}-${fallbackIndex}`
  )
}

function unavailableReasonOf(item: ImageAttachment): string {
  if (item.missing) return t('deliverable.fileMissing')
  if (item.deleted) return t('session.image.deletedText')
  if (item.envPath && item.envStatus !== 'online') return envStatusLabel(item.envStatus)
  return t('deliverable.fileUnavailable')
}

function isDeletedError(error: unknown): boolean {
  const { status, code } = normalizeApiError(error)
  return status === 410 || code === 'attachment_deleted'
}

function triggerBrowserBlobDownload(filename: string, blob: Blob) {
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = filename
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}

export function useFileDeliverableActions(options: {
  conversationId: () => string | null | undefined
  enabled?: () => boolean
}) {
  const capabilities = useCapabilitiesStore()
  const filePreview = useFilePreviewStore()
  const refreshHost = injectSessionImageRefresh()
  const quoteHost = injectComposerFileQuote()

  const deletedKeys = reactive(new Set<string>())
  const busyAction = reactive(new Map<string, 'download' | 'save'>())
  const savedKeys = sharedSavedKeys
  const savedFileIds = sharedSavedFileIds
  const savedPaths = sharedSavedPaths
  const errorByKey = reactive(new Map<string, string>())

  const branchId = computed(() => {
    const cid = options.conversationId()
    return refreshHost?.branchOf(cid) || cid || ''
  })

  const { focusEnv, unauthView } = useActiveFocusEnv(() => branchId.value, options.enabled)

  const activeEnvDownloads = ref(0)
  let envDownloadController = new AbortController()
  const resetEnvDownloads = () => {
    envDownloadController.abort()
    envDownloadController = new AbortController()
  }
  // Only track focus-env transitions while an env download or save is active so idle
  // messages incur zero watcher work; unchanged-status refreshes never abort transfers.
  watch(
    () =>
      activeEnvDownloads.value > 0 || inFlightEnvSaveCount.value > 0
        ? `${branchId.value}\0${focusEnv.value?.envId ?? ''}\0${focusEnv.value?.status ?? ''}`
        : '',
    (next, prev) => {
      if (!prev || !next) return
      resetEnvDownloads()
      const [, prevEnvId] = prev.split('\0')
      const [, nextEnvId, nextStatus] = next.split('\0')
      if (prevEnvId && (prevEnvId !== nextEnvId || nextStatus !== 'online')) {
        abortEnvSavesForEnv(prevEnvId)
      }
    },
    { flush: 'sync' }
  )
  onScopeDispose(() => {
    envDownloadController.abort()
  })

  const effectiveFileId = (item: ImageAttachment, key: string): string | undefined =>
    item.fileId || savedFileIds.get(key)

  const effectiveSpacePath = (item: ImageAttachment, key: string): string | undefined =>
    item.spacePath || savedPaths.get(key)

  const isDeleted = (item: ImageAttachment, key: string): boolean =>
    Boolean(item.deleted || item.missing || deletedKeys.has(key))

  const recheckLiveEnv = (
    item: ImageAttachment
  ): { ok: true; envId: string; absPath: string; name: string } | { ok: false; reason: string } => {
    if (!item.envPath) return { ok: false, reason: t('deliverable.envUnavailable') }
    if (unauthView.value) return { ok: false, reason: t('deliverable.envUnauthView') }
    const live = focusEnv.value
    if (!live) return { ok: false, reason: t('deliverable.envUnavailable') }
    if (live.status === 'online') {
      return {
        ok: true,
        envId: live.envId,
        absPath: resolveEnvAbsolutePath(item.envPath, live.workDir),
        name: live.name,
      }
    }
    return { ok: false, reason: envStatusLabel(live.status) }
  }

  const canPreview = (item: ImageAttachment, key: string): boolean => {
    if (isDeleted(item, key)) return false
    const kind = normalizePreviewKind(undefined, item.name || '', item.mimeType)
    if (kind === 'unsupported') return false
    const source = sourceKindOf(item)
    if (source === 'env') {
      return Boolean(!unauthView.value && item.envId && item.envStatus === 'online')
    }
    if (source === 'attachment') {
      return Boolean(item.ref && branchId.value)
    }
    if (source === 'space') {
      return Boolean(spaceReadIdOf(item) && capabilities.cloudSpace)
    }
    return false
  }

  const canDownload = (item: ImageAttachment, key: string): boolean => {
    if (isDeleted(item, key)) return false
    const source = sourceKindOf(item)
    if (source === 'env') {
      return Boolean(!unauthView.value && item.envId && item.envStatus === 'online')
    }
    if (source === 'attachment') {
      return Boolean((item.ref && branchId.value) || item.url)
    }
    if (source === 'space') {
      return Boolean((spaceReadIdOf(item) && capabilities.cloudSpace) || item.url)
    }
    return Boolean(item.url)
  }

  const canQuote = (item: ImageAttachment, key: string): boolean => {
    if (isDeleted(item, key) || !quoteHost?.canQuote()) return false
    const source = sourceKindOf(item)
    if (source === 'env') return Boolean(savedFileIds.get(key))
    return Boolean(effectiveFileId(item, key) || item.s3Key)
  }

  const canSaveToSpace = (item: ImageAttachment, key: string): boolean => {
    if (isDeleted(item, key) || !capabilities.cloudSpace || savedKeys.has(key)) return false
    const source = sourceKindOf(item)
    if (source === 'env') {
      return Boolean(!unauthView.value && item.envId && item.envStatus === 'online')
    }
    if (source === 'attachment') {
      return Boolean(!item.fileId && !item.spacePath && item.ref && branchId.value)
    }
    return false
  }

  const canOpen = (item: ImageAttachment, key: string): boolean =>
    canPreview(item, key) || canDownload(item, key)

  function preview(item: ImageAttachment, key: string) {
    if (!canPreview(item, key)) return
    errorByKey.delete(key)
    const name = item.name || t('session.image.attachmentFallback')
    const previewKind = normalizePreviewKind(undefined, name, item.mimeType)
    const size = item.size !== undefined ? item.size : -1
    const source = sourceKindOf(item)

    if (source === 'env') {
      const live = recheckLiveEnv(item)
      if (!live.ok) {
        errorByKey.set(key, live.reason)
        quoteHost?.notify?.(live.reason, 'error')
        return
      }
      filePreview.requestOpen({
        source: 'container',
        id: `${live.envId}:${live.absPath}`,
        containerId: live.envId,
        name,
        path: live.absPath,
        size,
        contentType: item.mimeType || 'application/octet-stream',
        previewKind,
        previewable: previewKind !== 'unsupported',
      })
      return
    }

    if (source === 'attachment' && item.ref && branchId.value) {
      filePreview.requestOpen({
        source: 'attachment',
        id: item.ref,
        branchId: branchId.value,
        ref: item.ref,
        name,
        path: item.ref,
        size,
        contentType: item.mimeType || 'application/octet-stream',
        previewKind,
        previewable: previewKind !== 'unsupported',
      })
      return
    }

    const readId = spaceReadIdOf(item)
    if (readId && capabilities.cloudSpace) {
      filePreview.requestOpen({
        source: 'cloud-space',
        id: readId,
        name,
        path: effectiveSpacePath(item, key) || name,
        size,
        contentType: item.mimeType || 'application/octet-stream',
        previewKind,
        previewable: previewKind !== 'unsupported',
      })
    }
  }

  function quote(item: ImageAttachment, key: string) {
    const fileId = effectiveFileId(item, key)
    if ((!fileId && !item.s3Key) || !quoteHost?.canQuote()) return
    const preserveAttachmentSnapshot = sourceKindOf(item) === 'attachment' && Boolean(item.s3Key)
    quoteHost.quoteSpaceFile(
      buildPickedAttachment({
        fileId: preserveAttachmentSnapshot ? item.fileId : fileId,
        s3Key: preserveAttachmentSnapshot ? item.s3Key : fileId ? undefined : item.s3Key,
        name: item.name || t('session.image.fileFallback'),
        contentType: item.mimeType,
        size: item.size,
        spacePath: effectiveSpacePath(item, key),
        previewUrl: preserveAttachmentSnapshot ? item.url : fileId ? undefined : item.url,
      })
    )
  }

  async function download(item: ImageAttachment, key: string) {
    if (busyAction.has(key)) return
    errorByKey.delete(key)
    const source = sourceKindOf(item)
    const filename = item.name || 'attachment'

    if (source === 'env') {
      const live = recheckLiveEnv(item)
      if (!live.ok) {
        errorByKey.set(key, live.reason)
        quoteHost?.notify?.(live.reason, 'error')
        return
      }
      const { signal } = envDownloadController
      activeEnvDownloads.value += 1
      busyAction.set(key, 'download')
      try {
        const blob = await fetchPreviewBlob(
          {
            source: 'container',
            id: `${live.envId}:${live.absPath}`,
            containerId: live.envId,
            name: filename,
            path: live.absPath,
            size: item.size ?? -1,
            contentType: item.mimeType || 'application/octet-stream',
            previewKind: 'unsupported',
            previewable: false,
          },
          true,
          signal
        )
        if (signal.aborted) return
        if (hostUi.available) {
          await saveOnHost(filename, blob)
          return
        }
        triggerBrowserBlobDownload(filename, blob)
      } catch (error) {
        if (!signal.aborted) {
          const msg = formatEnvFileError(error, t('session.image.downloadFailed'))
          errorByKey.set(key, msg)
          quoteHost?.notify?.(msg, 'error')
        }
      } finally {
        activeEnvDownloads.value = Math.max(0, activeEnvDownloads.value - 1)
        busyAction.delete(key)
      }
      return
    }

    busyAction.set(key, 'download')
    try {
      if (source === 'space') {
        const readId = spaceReadIdOf(item)
        if (readId && capabilities.cloudSpace) {
          await downloadCloudContent(readId, filename, () =>
            fetchCloudDownloadTarget({
              source: 'cloud-space',
              id: readId,
              name: filename,
              path: effectiveSpacePath(item, key) || filename,
              size: item.size ?? -1,
              contentType: item.mimeType || 'application/octet-stream',
              previewKind: 'unsupported',
              previewable: false,
            })
          )
          return
        }
      }
      let blob: Blob
      if (item.ref && branchId.value) {
        blob = await fetchAttachmentBlob(branchId.value, item.ref)
      } else if (item.url) {
        const response = await fetch(item.url)
        if (response.status === 410) {
          deletedKeys.add(key)
          return
        }
        if (!response.ok)
          throw new Error(t('session.image.downloadFailedHttp', { status: response.status }))
        blob = await response.blob()
      } else {
        return
      }
      if (hostUi.available) {
        await saveOnHost(filename, blob)
        return
      }
      triggerBrowserBlobDownload(filename, blob)
    } catch (error) {
      if (isDeletedError(error)) {
        deletedKeys.add(key)
      } else {
        const normalized = normalizeApiError(error, t('session.image.downloadFailed'))
        const msg =
          normalized.status === 404 || normalized.code === 'file_not_found'
            ? t('deliverable.fileMissing')
            : normalized.message
        errorByKey.set(key, msg)
        quoteHost?.notify?.(msg, 'error')
      }
    } finally {
      busyAction.delete(key)
    }
  }

  async function saveToSpace(item: ImageAttachment, key: string) {
    if (busyAction.has(key) || !capabilities.cloudSpace) return
    errorByKey.delete(key)
    const source = sourceKindOf(item)

    if (source === 'env') {
      const live = recheckLiveEnv(item)
      if (!live.ok) {
        errorByKey.set(key, live.reason)
        quoteHost?.notify?.(live.reason, 'error')
        return
      }
      const dedupeKey = `${live.envId}:${live.absPath}`
      const existing = inFlightEnvSaves.get(dedupeKey)
      if (existing) {
        busyAction.set(key, 'save')
        try {
          const outcome = await existing.promise
          if (outcome.ok) {
            if (outcome.fileId) savedFileIds.set(key, outcome.fileId)
            if (outcome.path) savedPaths.set(key, outcome.path)
            savedKeys.add(key)
          } else if (!outcome.aborted) {
            errorByKey.set(key, outcome.message)
          }
        } finally {
          busyAction.delete(key)
        }
        return
      }

      // Detached from any single component unmount; only aborted on account reset or focus change.
      const controller = new AbortController()
      const { signal } = controller
      busyAction.set(key, 'save')
      const baseName = (item.name || live.absPath.split('/').pop() || 'file').replace(/^\/+/, '')
      const promise: Promise<EnvSaveOutcome> = (async () => {
        try {
          if (item.size !== undefined && item.size > MAX_ENV_SAVE_BYTES) {
            return { ok: false, message: t('deliverable.errSaveTooLarge') }
          }
          const probed = await probeEnvFileSize(live.envId, live.absPath, signal)
          if (signal.aborted) return { ok: false, aborted: true, message: '' }
          if (probed.total > MAX_ENV_SAVE_BYTES) {
            return { ok: false, message: t('deliverable.errSaveTooLarge') }
          }
          const blob = probed.empty
            ? new Blob([], { type: item.mimeType || 'application/octet-stream' })
            : await fetchPreviewBlob(
                {
                  source: 'container',
                  id: dedupeKey,
                  containerId: live.envId,
                  name: baseName,
                  path: live.absPath,
                  size: probed.total,
                  contentType: item.mimeType || 'application/octet-stream',
                  previewKind: 'unsupported',
                  previewable: false,
                },
                true,
                signal
              )
          if (signal.aborted) return { ok: false, aborted: true, message: '' }
          if (blob.size > MAX_ENV_SAVE_BYTES) {
            return { ok: false, message: t('deliverable.errSaveTooLarge') }
          }
          const file = new File([blob], baseName, {
            type: blob.type || item.mimeType || 'application/octet-stream',
          })
          const saved = await uploadCloudFile(file, 'Downloads', { conflict: 'rename' })
          if (signal.aborted) return { ok: false, aborted: true, message: '' }
          const fid = cloudEntryKey(saved)
          const savedName = saved.name || baseName
          if (fid) savedFileIds.set(key, fid)
          if (saved.path) savedPaths.set(key, saved.path)
          savedKeys.add(key)
          bumpFileSpaceTree()
          return { ok: true, fileId: fid, path: saved.path, name: savedName }
        } catch (error) {
          if (signal.aborted) return { ok: false, aborted: true, message: '' }
          return {
            ok: false,
            message: formatEnvFileError(error, t('session.image.saveFileFailed')),
          }
        }
      })()
      const entry: InFlightEnvSave = { envId: live.envId, controller, promise }
      inFlightEnvSaves.set(dedupeKey, entry)
      inFlightEnvSaveCount.value = inFlightEnvSaves.size
      try {
        const outcome = await promise
        if (outcome.ok) {
          quoteHost?.notify?.(
            t('deliverable.savedToSpaceNotice', { name: outcome.name }),
            'success'
          )
        } else if (!outcome.aborted) {
          errorByKey.set(key, outcome.message)
          quoteHost?.notify?.(outcome.message, 'error')
        }
      } finally {
        if (inFlightEnvSaves.get(dedupeKey) === entry) {
          inFlightEnvSaves.delete(dedupeKey)
          inFlightEnvSaveCount.value = inFlightEnvSaves.size
        }
        busyAction.delete(key)
      }
      return
    }

    if (!item.ref || !branchId.value) return
    busyAction.set(key, 'save')
    try {
      const filename = (item.name || 'attachment').replace(/^\/+/, '')
      const saved = await saveAttachmentToCloudSpace({
        branch_id: branchId.value,
        ref: item.ref,
        dest_path: `Downloads/${filename}`,
        conflict: 'rename',
      })
      const fid = cloudEntryKey(saved)
      if (fid) savedFileIds.set(key, fid)
      if (saved.path) savedPaths.set(key, saved.path)
      savedKeys.add(key)
      bumpFileSpaceTree()
      quoteHost?.notify?.(
        t('deliverable.savedToSpaceNotice', { name: saved.name || filename }),
        'success'
      )
    } catch (error) {
      if (isDeletedError(error)) {
        deletedKeys.add(key)
      } else {
        const msg = normalizeApiError(error, t('session.image.saveFileFailed')).message
        errorByKey.set(key, msg)
        quoteHost?.notify?.(msg, 'error')
      }
    } finally {
      busyAction.delete(key)
    }
  }

  function activate(item: ImageAttachment, key: string) {
    if (isDeleted(item, key)) return
    if (canPreview(item, key)) {
      preview(item, key)
    } else if (canDownload(item, key)) {
      void download(item, key)
    }
  }

  function menuHandlerOf(
    getItem: () => ImageAttachment | undefined,
    getKey: (item: ImageAttachment) => string = (item) => deliverableItemKey(item)
  ): MenuTargetHandler {
    const resolve = () => {
      const item = getItem()
      if (!item) return undefined
      return { item, key: getKey(item) }
    }
    return {
      kind: 'file',
      canPreview: () => {
        const current = resolve()
        return Boolean(
          current && !isDeleted(current.item, current.key) && canPreview(current.item, current.key)
        )
      },
      preview: () => {
        const current = resolve()
        if (current) preview(current.item, current.key)
      },
      canQuote: () => {
        const current = resolve()
        return Boolean(
          current && !isDeleted(current.item, current.key) && canQuote(current.item, current.key)
        )
      },
      quote: () => {
        const current = resolve()
        if (current) quote(current.item, current.key)
      },
      canDownload: () => {
        const current = resolve()
        return Boolean(
          current &&
          !isDeleted(current.item, current.key) &&
          canDownload(current.item, current.key) &&
          busyAction.get(current.key) !== 'download'
        )
      },
      download: () => {
        const current = resolve()
        if (current) void download(current.item, current.key)
      },
      canSaveSpace: () => {
        const current = resolve()
        return Boolean(
          current &&
          !isDeleted(current.item, current.key) &&
          canSaveToSpace(current.item, current.key) &&
          busyAction.get(current.key) !== 'save'
        )
      },
      saveSpace: () => {
        const current = resolve()
        if (current) void saveToSpace(current.item, current.key)
      },
    }
  }

  return {
    busyAction,
    errorByKey,
    focusEnv,
    effectiveFileId,
    effectiveSpacePath,
    isDeleted,
    canPreview,
    canDownload,
    canQuote,
    canSaveToSpace,
    canOpen,
    activate,
    preview,
    quote,
    download,
    saveToSpace,
    menuHandlerOf,
  }
}

export function useInlineFileDeliverables(options: {
  message: Ref<Message>
  deliverableOf: (ref: string, fallbackLabel?: string) => ImageAttachment | undefined
}) {
  const actions = useFileDeliverableActions({
    conversationId: () => options.message.value.conversationId,
    // useMarkdownAttachments on the same bubble already drives lazy container loading when env links exist.
    enabled: () => false,
  })
  const menuTargets = injectMenuTargetRegistry()
  const quoteHost = injectComposerFileQuote()

  watchEffect((onCleanup) => {
    const id = options.message.value.id
    if (!menuTargets || !id) return
    menuTargets.registerDeliverableResolver(id, (ref, label) => {
      const initial = options.deliverableOf(ref, label || undefined)
      if (!initial) return undefined
      return actions.menuHandlerOf(
        () => options.deliverableOf(ref, label || undefined) ?? initial,
        (item) => deliverableItemKey(item, 0, id)
      )
    })
    onCleanup(() => {
      menuTargets.unregisterDeliverableResolver(id)
    })
  })

  function onMarkdownClick(event: MouseEvent) {
    const target = event.target instanceof Element ? event.target : null
    const anchor = target?.closest<HTMLAnchorElement>('a[data-deliverable-ref]')
    if (!anchor) return
    event.preventDefault()
    event.stopPropagation()
    const ref = anchor.dataset.deliverableRef
    if (!ref) return
    const label =
      anchor.querySelector('[data-deliverable-label]')?.textContent?.trim() ||
      anchor.textContent?.trim()
    const item = options.deliverableOf(ref, label)
    if (!item) return
    const key = deliverableItemKey(item, 0, options.message.value.id)
    if (actions.isDeleted(item, key) || !actions.canOpen(item, key)) {
      quoteHost?.notify?.(unavailableReasonOf(item), 'error')
      return
    }
    actions.activate(item, key)
  }

  return { onMarkdownClick }
}
