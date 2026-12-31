import {
  computed,
  onScopeDispose,
  ref,
  shallowRef,
  toValue,
  watch,
  type MaybeRefOrGetter,
} from 'vue'
import { fetchModelRoute } from '@/features/provider/api/modelApi'
import { routeHopReasonLabel, type RouteHop } from '@/features/provider/types'
import { t } from '@/shared/i18n'

/** Where the next request goes: the channel it will use, and the ones it will skip first. */
export interface NextRoute {
  /** Undefined when no channel can carry it now. */
  via?: RouteHop
  skipped: RouteHop[]
}

/** The server's own channel, used when a model has none the user configured. */
const defaultChannel: RouteHop = {
  providerId: '',
  get providerName() {
    return t('settings.provider.defaultChannel')
  },
  executionMode: 'server',
  available: true,
}

/**
 * The first reachable channel carries the request; those before it are skipped. A model
 * with no channels goes to the default channel, which is only worth naming once the user
 * has channels of their own to tell it apart from.
 */
export function deriveRoute(hops: RouteHop[], ownChannels: boolean): NextRoute | null {
  if (!hops.length) return ownChannels ? { via: defaultChannel, skipped: [] } : null
  const index = hops.findIndex((hop) => hop.available)
  return index < 0 ? { skipped: hops } : { via: hops[index], skipped: hops.slice(0, index) }
}

/** "work · Claude 电脑离线或客户端过旧，Tokencheap 当前浏览器未连接" */
export const describeSkipped = (hops: RouteHop[]): string =>
  hops
    .map(
      (h) =>
        `${h.providerName} ${h.reason ? routeHopReasonLabel[h.reason] : t('settings.provider.unavailable')}`
    )
    .join(t('common.commaSep'))

// Small buffer past server expiry so the follow-up preview observes the expired stickiness.
const STICKY_REFRESH_BUFFER_MS = 250

/**
 * The route of the latest check for the chosen model. Checked when a draft starts, when
 * the model changes under a draft, when sticky cache TTL expires on an open draft, and
 * when the page comes back to the front (a computer may have come online meanwhile).
 */
export function useModelRoute(
  model: () => string,
  hasDraft: () => boolean,
  ownChannels: () => boolean,
  sessionId?: MaybeRefOrGetter<string | undefined | null>
) {
  const hops = shallowRef<RouteHop[] | null>(null)
  const route = computed(() => (hops.value ? deriveRoute(hops.value, ownChannels()) : null))
  /** A check for the current model is on its way. */
  const checking = ref(false)
  let seq = 0
  let disposed = false
  let expiryTimer: ReturnType<typeof setTimeout> | undefined

  const getSessionId = () => toValue(sessionId) || undefined

  const clearExpiryTimer = () => {
    if (expiryTimer !== undefined) {
      clearTimeout(expiryTimer)
      expiryTimer = undefined
    }
  }

  const syncExpiryTimer = () => {
    clearExpiryTimer()
    if (disposed || !hasDraft()) return
    const via = route.value?.via
    const expiresIn = via?.sticky ? via.stickyExpiresInMs : undefined
    if (typeof expiresIn === 'number' && Number.isFinite(expiresIn) && expiresIn > 0) {
      expiryTimer = setTimeout(() => {
        expiryTimer = undefined
        if (disposed || !hasDraft()) return
        void refresh()
      }, expiresIn + STICKY_REFRESH_BUFFER_MS)
    }
  }

  const refresh = async () => {
    const id = model()
    if (disposed || !id || !hasDraft()) return
    clearExpiryTimer()
    const current = ++seq
    checking.value = true
    try {
      const sid = getSessionId()
      const result = sid ? await fetchModelRoute(id, sid) : await fetchModelRoute(id)
      if (current === seq && !disposed) {
        hops.value = result
        syncExpiryTimer()
      }
    } catch {
      if (current === seq && !disposed) {
        hops.value = null
        clearExpiryTimer()
      }
    } finally {
      if (current === seq) checking.value = false
    }
  }

  watch(
    [model, hasDraft, getSessionId],
    ([id, drafting, sid], [prevId, wasDrafting, prevSid]) => {
      // Another model's or branch's channel must never show under this one.
      if (id !== prevId || sid !== prevSid) {
        seq++
        hops.value = null
        checking.value = false
        clearExpiryTimer()
      }
      if (!drafting) {
        clearExpiryTimer()
        return
      }
      if (!wasDrafting || id !== prevId || sid !== prevSid) void refresh()
    },
    { immediate: true }
  )

  const onVisible = () => {
    if (document.visibilityState === 'visible') void refresh()
  }
  window.addEventListener('focus', onVisible)
  document.addEventListener('visibilitychange', onVisible)
  onScopeDispose(() => {
    disposed = true
    seq++
    clearExpiryTimer()
    window.removeEventListener('focus', onVisible)
    document.removeEventListener('visibilitychange', onVisible)
  })

  return { route, checking, refresh }
}
