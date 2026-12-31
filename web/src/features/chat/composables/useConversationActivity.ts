import { useAgentStore } from '@/features/agent/stores/agentStore'
import { onRuntimeApiOriginChange } from '@/shared/api/base'
import { notifyMachinesChanged } from '@/shared/lib/machineEvents'
import { notifyModelPrefChanged } from '@/shared/lib/modelAccessEvents'
import { notifySpaceChanged } from '@/shared/lib/spaceEvents'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { onMounted, onScopeDispose, readonly, ref, type Ref } from 'vue'
import { streamActivity, type ActivityUpdate } from '../api/activityApi'
import { useChatStore } from '../stores/chatStore'

/**
 * The feed's state as the list shows it: `live` once the current connection's
 * snapshot arrived, `syncing` until then, `offline` from a failed or silent
 * connection until one delivers its snapshot again.
 */
export type ActivityFeedState = 'live' | 'syncing' | 'offline'

// Allow ten 2s keepalive intervals for transient delays while still detecting
// a stalled feed after a network switch without an `online` event.
export const ACTIVITY_SILENCE_MS = 20_000
// The most a dropped connection waits before trying again: this feed and the run stream.
export const MAX_RECONNECT_DELAY_MS = 4000

const SILENCE_REASON = Symbol('activity-silence')

/** One account feed per mounted chat shell, independent of the displayed run stream. */
export function useConversationActivity() {
  const store = useChatStore()
  const preferences = usePreferenceStore()
  const agents = useAgentStore()
  const state: Ref<ActivityFeedState> = ref('syncing')
  // Counts arrived snapshots: one equal to what the store holds still arrived.
  const snapshots = ref(0)
  let disposed = false
  let controller: AbortController | undefined
  let reconnect: ReturnType<typeof setTimeout> | undefined
  let silence: ReturnType<typeof setTimeout> | undefined
  let delay = 1000
  let lastByteAt = 0
  let waiters: (() => void)[] = []
  const settle = () => {
    const pending = waiters
    waiters = []
    for (const resolve of pending) resolve()
  }
  const apply = (update: ActivityUpdate, base: Map<string, number>) => {
    if (disposed) return
    if (update.snapshot) {
      store.applyActivityPage(
        update.activities,
        {
          nextCursor: update.nextCursor,
          isHead: true,
        },
        base
      )
    } else {
      store.applyActivities(update.activities)
    }
  }
  const armSilence = (current: AbortController, ms = ACTIVITY_SILENCE_MS) => {
    if (silence) clearTimeout(silence)
    silence = setTimeout(
      () => {
        // Hidden, the page may just not be reading; becoming visible checks lastByteAt.
        if (controller !== current || disposed || document.visibilityState !== 'visible') return
        console.warn('Conversation activity silent; reconnecting')
        current.abort(SILENCE_REASON)
      },
      Math.max(0, ms)
    )
  }
  const connect = async () => {
    controller?.abort()
    if (reconnect) clearTimeout(reconnect)
    reconnect = undefined
    if (silence) clearTimeout(silence)
    silence = undefined
    const current = new AbortController()
    controller = current
    lastByteAt = Date.now()
    if (state.value === 'live') state.value = 'syncing'
    let failed = false
    armSilence(current, ACTIVITY_SILENCE_MS)
    // A tree loaded while the snapshot was in flight may be newer than it.
    const base = store.treeVersions()
    try {
      await streamActivity(
        current.signal,
        (update) => {
          if (controller !== current || current.signal.aborted) return
          lastByteAt = Date.now()
          armSilence(current, ACTIVITY_SILENCE_MS)
          apply(update, base)
          if (update.snapshot) {
            delay = 1000
            snapshots.value++
            state.value = 'live'
            settle()
          }
        },
        () => {
          if (controller !== current || current.signal.aborted) return
          lastByteAt = Date.now()
          armSilence(current, ACTIVITY_SILENCE_MS)
        },
        (topic, paths) => {
          if (disposed || controller !== current || current.signal.aborted) return
          if (topic === 'memory' || topic === 'model' || topic === '*') {
            void preferences.reloadPreferenceTopic(topic)
          }
          if (topic === 'model' || topic === '*') {
            notifyModelPrefChanged()
          }
          if (topic === 'agent.presets' || topic === '*') {
            void agents.refreshInBackground()
          }
          if (topic === 'machines') {
            notifyMachinesChanged({ resync: false })
          } else if (topic === 'space') {
            notifySpaceChanged(paths?.length ? { paths } : undefined)
          } else if (topic === '*') {
            notifyMachinesChanged({ resync: true })
            notifySpaceChanged()
          }
        },
        store.activityStreamParams()
      )
    } catch (error) {
      failed = !current.signal.aborted
      if (failed) console.warn('Conversation activity disconnected; retrying', error)
    }
    const timedOut = current.signal.aborted && current.signal.reason === SILENCE_REASON
    if (disposed || controller !== current || (current.signal.aborted && !timedOut)) return
    controller = undefined
    if (silence) clearTimeout(silence)
    const outage = failed || timedOut
    // A stream the server ended cleanly is no outage; failure or silence is.
    state.value = outage ? 'offline' : 'syncing'
    if (outage) settle()
    reconnect = setTimeout(() => void connect(), delay)
    // Capped like the run stream's reconnect: after an outage (a redeploy) the list's
    // run states, which gate Continue and send-or-queue, come back as soon as it does.
    delay = Math.min(delay * 2, MAX_RECONNECT_DELAY_MS)
  }
  const refresh = () => {
    if (document.visibilityState !== 'visible') return
    const elapsed = Date.now() - lastByteAt
    if (
      !controller ||
      controller.signal.aborted ||
      state.value === 'offline' ||
      elapsed >= ACTIVITY_SILENCE_MS
    ) {
      // A new SSE connection includes its initial snapshot; do not also issue GET.
      void connect()
      return
    }
    armSilence(controller, ACTIVITY_SILENCE_MS - elapsed)
  }
  const onPageShow = (event: PageTransitionEvent) => {
    if (event.persisted) refresh()
  }
  /** Reconnects now; resolves once the new connection delivers its snapshot or fails. */
  const sync = () => {
    const synced = new Promise<void>((resolve) => waiters.push(resolve))
    delay = 1000
    void connect()
    return synced
  }
  const removeOriginListener = onRuntimeApiOriginChange(() => {
    controller?.abort()
    controller = undefined
    if (reconnect) clearTimeout(reconnect)
    reconnect = undefined
    if (silence) clearTimeout(silence)
    silence = undefined
    store.forgetActivity()
    refresh()
  })
  onMounted(() => {
    void connect()
    document.addEventListener('visibilitychange', refresh)
    window.addEventListener('online', refresh)
    window.addEventListener('pageshow', onPageShow)
  })
  onScopeDispose(() => {
    disposed = true
    removeOriginListener()
    controller?.abort()
    if (reconnect) clearTimeout(reconnect)
    if (silence) clearTimeout(silence)
    settle()
    document.removeEventListener('visibilitychange', refresh)
    window.removeEventListener('online', refresh)
    window.removeEventListener('pageshow', onPageShow)
  })
  return { state: readonly(state), snapshots: readonly(snapshots), sync }
}
