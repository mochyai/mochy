import { computed, reactive, watch } from 'vue'
import { injectSessionImageRefresh } from '@/features/chat/composables/imageRefreshContext'
import { canonicalAttachmentRef } from '@/features/chat/utils/imageQuote'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import { parseDeliverableUri } from '@/shared/uri/deliverableUri'
import { retrySpacePath } from './spacePathCache'

const local = (src: string) => /^(?:blob|data):/i.test(src)
// A Read preview has its own ref. Its sourceRef is for quoting the original.
const reference = (item: MessageImageItem) => !local(item.src) && canonicalAttachmentRef(item.ref)
const isNonAttachmentDeliverable = (ref: string | undefined): boolean => {
  const kind = parseDeliverableUri(ref)?.kind
  return kind === 'space' || kind === 'env'
}

export function useImageSources(
  conversationId: () => string | null | undefined,
  originals: () => MessageImageItem[]
) {
  const host = injectSessionImageRefresh()
  const branch = computed(() => host?.branchOf(conversationId()))
  const state = (item: MessageImageItem) => {
    const ref = reference(item)
    return ref ? host?.preview(conversationId(), ref) : undefined
  }
  const deleted = (item: MessageImageItem): boolean => {
    if (item.deleted) return true
    const entry = state(item)
    return !!(entry?.deleted || entry?.item?.deleted)
  }
  const attempt = (item: MessageImageItem) => state(item)?.sources.get(item.src)
  const display = (item: MessageImageItem) => {
    if (deleted(item)) return { ...item, src: '', deleted: true }
    const entry = state(item)
    if (!item.src && entry?.proxy) return { ...item, src: entry.proxy.url }
    const image = entry?.sources.get(item.src)?.replacement ?? (!item.src ? entry?.item : undefined)
    return image ? { ...image, ...item, src: image.src } : item
  }
  const items = computed(() => originals().map(display))
  // Each rendering can fail independently, but a fresh signature or an explicit
  // retry also recovers other copies which failed at the same address.
  const failed = reactive(new Map<string, string>())
  const localRevisions = reactive(new Map<string, number>())
  const key = (item: MessageImageItem) => `${item.ref ?? ''}\n${item.src}`
  const revision = (item: MessageImageItem) =>
    (attempt(item)?.revision ?? 0) + (localRevisions.get(key(item)) ?? 0)
  // A sibling loading the original can recover a failed thumbnail without
  // replacing the already loaded image (or restarting its lightbox prefetch).
  const failureVersion = (item: MessageImageItem) =>
    `${revision(item)}:${attempt(item)?.retryAfter ?? Infinity}`
  const unavailable = (item: MessageImageItem) =>
    deleted(item) || !item.src || failed.get(key(item)) === failureVersion(item)
  const refreshing = (item: MessageImageItem) =>
    !deleted(item) && !!(state(item)?.pending || state(item)?.loadingContent)
  const proxyFor = (item: MessageImageItem) => {
    const ref = canonicalAttachmentRef(item.ref)
    const proxy = ref && host?.preview(conversationId(), ref)?.proxy
    return proxy && proxy.url === item.src ? proxy : undefined
  }

  function onLoad(item: MessageImageItem) {
    const source = attempt(item)
    // Don't let a sibling that fails in the same burst cause a loop.
    if (source?.retryAfter === Infinity) source.retryAfter = Date.now() + 10_000
  }

  function onError(item: MessageImageItem) {
    if (deleted(item)) return
    const ref = reference(item)
    if (ref) void host?.renew(conversationId(), ref, item.src)
    failed.set(key(item), failureVersion(item))
  }

  async function retry(item: MessageImageItem) {
    if (deleted(item) || refreshing(item)) return
    const proxy = proxyFor(item)
    const ref = proxy ? canonicalAttachmentRef(item.ref) : reference(item)
    if (ref && branch.value) return host?.renew(conversationId(), ref, item.src, true)
    // Space and environment images are decoupled from conversation history.
    failed.delete(key(item))
    if (isNonAttachmentDeliverable(item.ref)) {
      const parsed = parseDeliverableUri(item.ref)
      if (parsed?.kind === 'space' && !item.src) {
        retrySpacePath(parsed.path)
        return
      }
      if (item.src) localRevisions.set(key(item), (localRevisions.get(key(item)) ?? 0) + 1)
      return
    }
    // Legacy links can still reload history. Local bytes only need a new img.
    if (!local(item.src))
      await host
        ?.refreshSessionImages(conversationId())
        .catch((error) => console.warn('[chat] refreshing legacy image failed', error))
  }

  watch(branch, () => {
    failed.clear()
    localRevisions.clear()
  })
  watch(
    items,
    (next) => {
      for (const item of next) if (!item.src && !deleted(item) && !state(item)) onError(item)
      for (const id of failed.keys()) if (!next.some((item) => key(item) === id)) failed.delete(id)
    },
    { immediate: true }
  )

  return {
    items,
    display,
    unavailable,
    deleted,
    refreshing,
    onLoad,
    onError,
    retry,
    revision,
    proxyFor,
  }
}
