import { watch } from 'vue'
import { isAuthEnabledRef, onRuntimeApiOriginChange } from '@/shared/api/base'
import { getTimeZone, setTimeZone } from '@/features/experience/api/timeZoneApi'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { browserTimeZone, canonicalTimeZone } from '@/shared/utils/timeZone'
import { useAuth } from '@/features/auth/composables/useAuth'

export const PREFERENCES_RETRY_MS = 2000
export const PREFERENCES_RETRY_MAX_MS = 30_000

/**
 * Stores the browser's time zone as the user's when the two differ as the browser reads
 * them (canonicalTimeZone): the server reads a cron monitor's rule
 * on the user's clock. A sync that is no longer `isCurrent` once the read answers writes
 * nothing, so a switched server or account is not written the old one's answer. Best
 * effort; the next reconnect tries again.
 */
export async function syncTimeZone(isCurrent: () => boolean = () => true) {
  const zone = browserTimeZone()
  if (!zone) return
  try {
    const stored = await getTimeZone()
    if (isCurrent() && canonicalTimeZone(stored) !== zone) await setTimeZone(zone)
  } catch (e) {
    console.warn('time zone: sync failed', e)
  }
}

/**
 * Server preferences lifecycle: loads initial values over HTTP on login, origin
 * switch, reconnect, and tab focus/visibility return, retrying with bounded
 * backoff while unconfirmed. Live cross-tab/server updates arrive on
 * `/api/activity/stream` (`pref-changed`) while ChatLayout is mounted and
 * reload the changed topic through `useConversationActivity`; focus/visibility
 * reloads keep non-ChatLayout routes (e.g. `/chat/experience`) synced across
 * tabs without opening a second SSE stream.
 *
 * Reconnects keep the last confirmed values until fresh values replace them;
 * only a real account switch resets them. Each one also syncs the time zone.
 */
export function startPreferencesSync() {
  const prefs = usePreferenceStore()
  const { user } = useAuth()
  let generation = 0
  let inFlight = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let delay = PREFERENCES_RETRY_MS

  const load = async (token: number) => {
    const isCurrent = () => token === generation
    if (!isCurrent()) return
    inFlight = true
    let confirmed = false
    try {
      confirmed = await prefs.loadServerPreferences(isCurrent)
    } finally {
      if (isCurrent()) inFlight = false
    }
    if (!isCurrent()) return
    if (confirmed) {
      delay = PREFERENCES_RETRY_MS
      return
    }
    timer = setTimeout(() => void load(token), delay)
    delay = Math.min(delay * 2, PREFERENCES_RETRY_MAX_MS)
  }

  const reconnect = () => {
    generation++
    inFlight = false
    delay = PREFERENCES_RETRY_MS
    clearTimeout(timer)
    if (!isAuthEnabledRef.value || user.value) {
      const token = generation
      void load(token)
      void syncTimeZone(() => token === generation)
    }
  }

  const refreshIfIdle = () => {
    if (inFlight) return
    reconnect()
  }

  const onVisibilityChange = () => {
    if (typeof document !== 'undefined' && !document.hidden) refreshIfIdle()
  }

  const stopWatch = watch(
    [() => user.value?.sub, isAuthEnabledRef],
    ([next], previous) => {
      const prevSub = previous?.[0]
      if (prevSub !== undefined && next !== prevSub) prefs.resetServerPreferences()
      reconnect()
    },
    { immediate: true }
  )
  const stopOrigin = onRuntimeApiOriginChange(reconnect)
  window.addEventListener('online', reconnect)
  window.addEventListener('focus', refreshIfIdle)
  document.addEventListener('visibilitychange', onVisibilityChange)

  return () => {
    generation++
    inFlight = false
    clearTimeout(timer)
    stopWatch()
    stopOrigin()
    window.removeEventListener('online', reconnect)
    window.removeEventListener('focus', refreshIfIdle)
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
}
