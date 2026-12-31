import { computed, readonly, ref, watch, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import type { SanitizeOptions } from '@/shared/lib/markdownSanitizer'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { parseDeliverableUri, resolveEnvAbsolutePath } from '@/shared/uri/deliverableUri'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import { injectSessionImageRefresh } from '@/features/chat/composables/imageRefreshContext'
import { parseImageItem } from '@/features/chat/mappers/displayMetadata'
import type { ImageAttachment, Message } from '@/features/chat/types'
import { inferAttachmentMime } from '@/features/chat/utils/chatImages'
import type { ResolvedAttachment } from '@/features/chat/wire'
import { cloudFileContentUrl } from '@/features/cloud-space'
import { envFileContentUrl, filePreviewIconKind } from '@/features/file-preview'
import { injectBranchAttachments } from '../image/branchAttachments'
import { envStatusLabel, useActiveFocusEnv } from '../image/deliverableEnvHelpers'
import {
  getSpaceCacheEntry,
  needsSpacePathFetch,
  scheduleSpacePathResolution,
  SPACE_RESOLVE_DEBOUNCE_MS,
} from '../image/spacePathCache'
import { useImageSources } from '../image/useImageSources'
import {
  messageMarkdownImages,
  type MarkdownSegmentFile,
  type MarkdownSegmentImage,
} from './markdownImageSegments'

// References a reply names in a burst (a stream writing several) are asked for together.
export const RESOLVE_DEBOUNCE_MS = SPACE_RESOLVE_DEBOUNCE_MS

export function useMarkdownAttachments(options: { markdown: Ref<string>; message: Ref<Message> }) {
  const split = computed(() => messageMarkdownImages(options.message.value, options.markdown.value))
  const segments = computed(() => split.value.segments)
  const branch = injectBranchAttachments()
  const host = injectSessionImageRefresh()
  const capabilities = useCapabilitiesStore()

  const conversationId = () => options.message.value.conversationId
  const branchId = computed(() => {
    const cid = conversationId()
    return host?.branchOf(cid) || cid || ''
  })

  const allDeliverableRefs = computed(() => {
    const refs = new Set([...split.value.textRefs, ...split.value.textFileRefs])
    for (const part of segments.value) {
      if (part.kind === 'images') for (const image of part.images) refs.add(image.ref)
      else if (part.kind === 'files') for (const file of part.files) refs.add(file.ref)
    }
    return [...refs]
  })

  const hasEnvDeliverables = computed(() =>
    allDeliverableRefs.value.some((ref) => parseDeliverableUri(ref)?.kind === 'env')
  )
  const { focusEnv, unauthView } = useActiveFocusEnv(
    () => branchId.value,
    () => hasEnvDeliverables.value
  )

  const resolvedMeta = (ref: string): ResolvedAttachment | undefined =>
    options.message.value.resolvedAttachments?.[ref] ??
    host?.preview(conversationId(), ref)?.resolved
  const onPage = (ref: string) => {
    const own = options.message.value.resolvedAttachments?.[ref]
    if (own) return own.kind === 'file' ? undefined : parseImageItem({ ...own, ref })
    return branch.value.get(ref)
  }
  const preview = (ref: string) => host?.preview(conversationId(), ref)

  // Only attachment:/ references are resolved through the conversation branch endpoint.
  const missingAttachments = computed(() => {
    if (!host?.branchOf(conversationId())) return []
    return allDeliverableRefs.value.filter((ref) => {
      const parsed = parseDeliverableUri(ref)
      if (parsed?.kind !== 'attachment') return false
      return !onPage(ref) && !resolvedMeta(ref) && !preview(ref)
    })
  })
  watch(
    missingAttachments,
    (refs, _, cleanup) => {
      if (!refs.length) return
      const timer = setTimeout(() => {
        void host?.resolveAttachments(conversationId(), missingAttachments.value).catch((error) => {
          console.warn('[chat] resolving attachment references failed', error)
        })
      }, RESOLVE_DEBOUNCE_MS)
      cleanup(() => clearTimeout(timer))
    },
    { immediate: true }
  )

  // File Space paths resolve exclusively via POST /api/cloud-space/resolve-paths.
  const missingSpacePaths = computed(() => {
    const cid = conversationId()
    if (!capabilities.cloudSpace || unauthView.value || !cid || isEphemeralConversationId(cid)) {
      return []
    }
    const paths: string[] = []
    for (const ref of allDeliverableRefs.value) {
      const parsed = parseDeliverableUri(ref)
      if (parsed?.kind !== 'space') continue
      if (needsSpacePathFetch(parsed.path)) {
        paths.push(parsed.path)
      }
    }
    return paths
  })
  watch(
    missingSpacePaths,
    (paths) => {
      if (paths.length) scheduleSpacePathResolution(paths)
    },
    { immediate: true }
  )

  // Leave an attachment or space pile out until the first lookup settles.
  // Env images NEVER auto-probe: they only emit an image URL when focusEnv is confirmed online.
  function original(ref: string): MessageImageItem | undefined {
    const parsed = parseDeliverableUri(ref)
    if (parsed?.kind === 'space') {
      const cached = getSpaceCacheEntry(parsed.path)
      if (cached?.status === 'resolved' && cached.file) {
        return {
          src: cloudFileContentUrl(cached.file.id),
          ref: parsed.canonical,
          ...(cached.file.file_id ? { fileId: cached.file.file_id } : {}),
          name: cached.file.name || parsed.name,
          mimeType: cached.file.content_type,
          size: cached.file.size,
        }
      }
      if (cached?.status === 'missing' || (capabilities.loaded && !capabilities.cloudSpace)) {
        return { src: '', ref: parsed.canonical, name: parsed.name, deleted: true }
      }
      if (cached?.status === 'error') {
        return { src: '', ref: parsed.canonical, name: parsed.name }
      }
      if (!capabilities.cloudSpace || unauthView.value) {
        return { src: '', ref: parsed.canonical, name: parsed.name }
      }
      return undefined
    }

    if (parsed?.kind === 'env') {
      const env = focusEnv.value
      if (!unauthView.value && env?.status === 'online') {
        const absPath = resolveEnvAbsolutePath(parsed.path, env.workDir)
        return {
          src: envFileContentUrl(env.envId, absPath),
          ref: parsed.canonical,
          name: parsed.name,
          mimeType: inferAttachmentMime({ type: '', name: parsed.name }),
          envStatus: 'online',
        }
      }
      const status = unauthView.value ? 'unavailable' : (env?.status ?? 'unavailable')
      return {
        src: '',
        ref: parsed.canonical,
        name: parsed.name,
        envStatus: status,
        unavailableReason: envStatusLabel(status),
      }
    }

    const shown = onPage(ref)
    if (shown) return shown
    const entry = preview(ref)
    if (entry?.item) return entry.item
    if (!host?.branchOf(conversationId()) || (entry && (!entry.pending || entry.sources.size))) {
      return { src: '', ref }
    }
  }

  const sources = useImageSources(conversationId, () =>
    split.value.textRefs.flatMap((ref) => original(ref) ?? [])
  )
  const picture = (ref: string) => {
    const item = original(ref)
    return item && sources.display(item)
  }
  const imagesOf = (images: readonly MarkdownSegmentImage[]): MessageImageItem[] =>
    images.flatMap(({ ref, alt }) => {
      const item = picture(ref)
      return item ? [alt ? { ...item, alt } : item] : []
    })

  const fileFromResolved = (
    ref: string,
    fallbackLabel?: string,
    fallbackSpacePath?: string
  ): ImageAttachment => {
    const parsed = parseDeliverableUri(ref)
    const trimmedLabel = fallbackLabel?.trim() || ''

    if (parsed?.kind === 'space') {
      const spacePath = fallbackSpacePath || parsed.path
      const cached = getSpaceCacheEntry(spacePath)
      const file = cached?.status === 'resolved' ? cached.file : undefined
      const actualName =
        file?.name || parsed.name || trimmedLabel || t('session.image.fileFallback')
      const mimeType = file?.content_type || inferAttachmentMime({ type: '', name: actualName })
      const missing = Boolean(
        cached?.status === 'missing' || (capabilities.loaded && !capabilities.cloudSpace)
      )
      return {
        kind: 'file',
        mimeType,
        data: '',
        name: actualName,
        ...(trimmedLabel && trimmedLabel !== actualName ? { displayName: trimmedLabel } : {}),
        spacePath: file?.path || spacePath,
        ...(file?.id ? { spaceEntryId: file.id } : {}),
        ...(file?.file_id ? { fileId: file.file_id } : {}),
        ...(file?.size !== undefined ? { size: file.size } : {}),
        ...(missing ? { missing: true } : {}),
      }
    }

    if (parsed?.kind === 'env') {
      const env = focusEnv.value
      const absPath = resolveEnvAbsolutePath(parsed.path, env?.workDir)
      const actualName = parsed.name || trimmedLabel || t('session.image.fileFallback')
      const mimeType = inferAttachmentMime({ type: '', name: actualName })
      return {
        kind: 'file',
        mimeType,
        data: '',
        name: actualName,
        ...(trimmedLabel && trimmedLabel !== actualName ? { displayName: trimmedLabel } : {}),
        envPath: absPath,
        ...(env?.envId ? { envId: env.envId } : {}),
        ...(env?.name ? { envName: env.name } : {}),
        envStatus: unauthView.value ? 'unavailable' : (env?.status ?? 'unavailable'),
      }
    }

    const meta = resolvedMeta(ref)
    const entry = preview(ref)
    const actualName = meta?.name || trimmedLabel || t('session.image.fileFallback')
    const mimeType = meta?.mime || inferAttachmentMime({ type: '', name: actualName })
    const deleted = Boolean(meta?.deleted || entry?.deleted)
    return {
      kind: 'file',
      mimeType,
      data: '',
      name: actualName,
      ...(trimmedLabel && trimmedLabel !== actualName ? { displayName: trimmedLabel } : {}),
      ...(meta?.size !== undefined ? { size: meta.size } : {}),
      ...(meta?.file_id ? { fileId: meta.file_id } : {}),
      ...(meta?.key ? { s3Key: meta.key } : {}),
      ...(meta?.url ? { url: meta.url } : {}),
      ...(parsed?.kind === 'attachment' ? { ref: parsed.canonical } : {}),
      ...(deleted ? { deleted: true } : {}),
    }
  }

  const filesOf = (files: readonly MarkdownSegmentFile[]): ImageAttachment[] =>
    files.map((file) => fileFromResolved(file.ref, file.label, file.spacePath))

  const deliverableOf = (ref: string, fallbackLabel?: string): ImageAttachment | undefined => {
    const parsed = parseDeliverableUri(ref)
    if (!parsed) return undefined
    return fileFromResolved(
      parsed.canonical,
      fallbackLabel,
      parsed.kind === 'space' ? parsed.path : undefined
    )
  }

  // Identifiers already rendered as standalone file cards in Markdown segments so
  // MessageBubble does not duplicate them from message.attachments.
  const renderedFileIds = computed<Set<string>>(() => {
    const ids = new Set<string>()
    for (const part of segments.value) {
      if (part.kind !== 'files') continue
      for (const file of part.files) {
        ids.add(file.ref)
        const parsed = parseDeliverableUri(file.ref)
        if (parsed?.kind === 'space') {
          const cached = getSpaceCacheEntry(parsed.path)
          if (cached?.file?.file_id) ids.add(cached.file.file_id)
          if (cached?.file?.id) ids.add(cached.file.id)
          continue
        }
        const meta = resolvedMeta(file.ref)
        if (meta?.file_id) ids.add(meta.file_id)
      }
    }
    return ids
  })

  // Inline images live inside md-editor's sanitized HTML. Ignore unrelated markup
  // and events from an old rendering of the same attachment.
  const onTextImageEvent = (event: Event) => {
    const img = event.target
    if (!(img instanceof HTMLImageElement)) return
    const ref = img.dataset.attachmentRef
    if (!ref || !split.value.textRefs.includes(ref)) return
    const item = picture(ref)
    if (!item?.src || item.src !== img.getAttribute('src')) return
    if (event.type === 'load') sources.onLoad(item)
    else sources.onError(item)
  }
  const failedTextImages = computed(() =>
    sources.items.value.filter(
      (item) =>
        !sources.deleted(item) &&
        (!item.envStatus || item.envStatus === 'online') &&
        sources.unavailable(item) &&
        !sources.refreshing(item)
    )
  )
  const retryTextImages = () => failedTextImages.value.forEach((item) => void sources.retry(item))
  // Match the pile: withhold a broken source until retry. Restoring even the
  // same inline bytes then changes md-editor's key and creates a new image.
  // Inline deliverable links also re-key when async metadata or focus env status settles.
  const textVersion = computed(() => {
    const imageVer = sources.items.value
      .map((item) => (sources.unavailable(item) ? '' : `${item.src}:${sources.revision(item)}`))
      .join('\n')
    const envVer = focusEnv.value
      ? `${focusEnv.value.envId}:${focusEnv.value.status}:${focusEnv.value.workDir}`
      : ''
    const fileVer = split.value.textFileRefs
      .map((ref) => {
        const parsed = parseDeliverableUri(ref)
        if (parsed?.kind === 'space') {
          const entry = getSpaceCacheEntry(parsed.path)
          return entry
            ? `${ref}:${entry.status}:${entry.file?.id ?? ''}:${entry.file?.name ?? ''}`
            : capabilities.loaded && !capabilities.cloudSpace
              ? `${ref}:disabled`
              : ''
        }
        if (parsed?.kind === 'env') {
          return `${ref}:${envVer}`
        }
        const meta = resolvedMeta(ref)
        return meta
          ? `${ref}:${meta.name ?? ''}:${meta.mime ?? ''}:${meta.deleted ? '1' : '0'}`
          : ''
      })
      .join('|')
    return fileVer ? `${imageVer}\n${fileVer}` : imageVer
  })
  const sanitize: SanitizeOptions = {
    allowDeliverableLinks: true,
    resolveDeliverableLink(ref, label) {
      const item = deliverableOf(ref, label)
      const name = item?.name || label || t('session.image.fileFallback')
      const icon = filePreviewIconKind(name, item?.mimeType)
      const cleanLabel = label.trim()
      const hint = item?.spacePath || item?.envPath || item?.name || ''
      const unavailableReason = item?.missing
        ? t('deliverable.fileMissing')
        : item?.deleted
          ? t('session.image.deletedText')
          : item?.envPath && item.envStatus !== 'online'
            ? envStatusLabel(item.envStatus)
            : undefined
      const baseTitle = hint && hint !== cleanLabel ? hint : ''
      const title = unavailableReason
        ? baseTitle
          ? `${baseTitle} · ${unavailableReason}`
          : unavailableReason
        : baseTitle || undefined
      return {
        icon,
        title,
        ...(unavailableReason ? { unavailable: true, unavailableReason } : {}),
      }
    },
    resolveAttachmentSrc(ref) {
      const item = picture(ref)
      if (!item || sources.unavailable(item)) return
      return sources.proxyFor(item) ? { objectUrl: item.src } : item.src
    },
  }

  // Pictures requested during a stream can still arrive after it ends.
  const streaming = () => options.message.value.status === 'streaming'
  const live = ref(streaming())
  watch(streaming, (on) => {
    if (on) live.value = true
  })
  return {
    segments,
    imagesOf,
    filesOf,
    deliverableOf,
    renderedFileIds,
    sanitize,
    textVersion,
    live: readonly(live),
    onTextImageEvent,
    failedTextImages,
    retryTextImages,
  }
}
