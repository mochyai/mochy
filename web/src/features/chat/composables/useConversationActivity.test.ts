import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { ACTIVITY_SILENCE_MS, useConversationActivity } from './useConversationActivity'
import { useChatStore } from '../stores/chatStore'
import {
  streamActivity,
  type ActivityStreamParams,
  type ActivityTopic,
  type ActivityUpdate,
} from '../api/activityApi'
import { onMachinesChanged } from '@/shared/lib/machineEvents'
import { onSpaceChanged } from '@/shared/lib/spaceEvents'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useAgentStore } from '@/features/agent'
vi.mock('../api/activityApi', () => ({ streamActivity: vi.fn() }))
vi.mock('@/shared/api/base', () => ({ onRuntimeApiOriginChange: vi.fn(() => () => {}) }))
beforeEach(() => {
  vi.useFakeTimers()
  setActivePinia(createPinia())
  Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
})
afterEach(() => vi.useRealTimers())
describe('incremental account feed', () => {
  it('updates account state without taking ownership of message streams', async () => {
    const connections: {
      signal: AbortSignal
      apply: (value: ActivityUpdate) => void
      finish: () => void
    }[] = []
    vi.mocked(streamActivity).mockImplementation(
      (signal, apply) =>
        new Promise<void>((finish) => {
          connections.push({ signal, apply, finish })
          signal.addEventListener('abort', () => finish())
        })
    )
    const store = useChatStore()
    store.activeConversationId = 'open'
    const wrapper = mount(
      defineComponent({
        setup() {
          useConversationActivity()
          return () => null
        },
      })
    )
    const { controller } = store.beginStreamingRequest('open')
    store.messages.open = [
      { id: 'live', conversationId: 'open', role: 'assistant', content: 'partial', timestamp: 1 },
    ]
    const state = { version: 2, branches: [] }
    connections[0]!.apply({ activities: { other: state } })
    await flushPromises()
    expect(store.treeActivities.other?.version).toBe(2)
    connections[0]!.apply({ activities: { open: state } })
    await flushPromises()
    expect(store.treeActivities.open?.version).toBe(2)
    connections[0]!.apply({ activities: { open: { ...state, version: 1 } } })
    await flushPromises()
    expect(store.treeActivities.open?.version).toBe(2)
    expect(store.streamSignal('open')).toBe(controller.signal)
    expect(store.messages.open[0]?.content).toBe('partial')
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    await vi.advanceTimersByTimeAsync(ACTIVITY_SILENCE_MS)
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(connections).toHaveLength(2)
    expect(connections[0]!.signal.aborted).toBe(true)
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    await vi.advanceTimersByTimeAsync(ACTIVITY_SILENCE_MS)
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
    const persistedPageShow = new Event('pageshow')
    Object.defineProperty(persistedPageShow, 'persisted', { value: true })
    window.dispatchEvent(persistedPageShow)
    await flushPromises()
    expect(connections).toHaveLength(3)
    expect(connections[1]!.signal.aborted).toBe(true)
    connections[0]!.apply({ activities: { open: { ...state, version: 50 } } })
    expect(store.treeActivities.open?.version).toBe(2)
    connections[2]!.finish()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(4)
    wrapper.unmount()
    expect(connections[3]!.signal.aborted).toBe(true)
  })
})

describe('feed state, silence and manual sync', () => {
  type Connection = {
    signal: AbortSignal
    apply: (value: ActivityUpdate) => void
    alive: () => void
    topicChanged: (topic: ActivityTopic, paths?: string[]) => void
    params?: ActivityStreamParams
    finish: () => void
    fail: (error: Error) => void
  }
  let connections: Connection[]
  let feed: ReturnType<typeof useConversationActivity>
  const mountFeed = () => {
    connections = []
    vi.mocked(streamActivity).mockImplementation(
      (signal, apply, alive, onTopicChanged, params) =>
        new Promise<void>((finish, fail) => {
          connections.push({
            signal,
            apply,
            alive: alive ?? (() => {}),
            topicChanged: onTopicChanged ?? (() => {}),
            params,
            finish,
            fail,
          })
          signal.addEventListener('abort', () => finish())
        })
    )
    return mount(
      defineComponent({
        setup() {
          feed = useConversationActivity()
          return () => null
        },
      })
    )
  }
  const snapshot: ActivityUpdate = { activities: {}, snapshot: true }

  it('is syncing until the snapshot, then live', async () => {
    const wrapper = mountFeed()
    expect(feed.state.value).toBe('syncing')
    connections[0]!.apply({ activities: {} })
    expect(feed.state.value).toBe('syncing')
    connections[0]!.apply(snapshot)
    expect(feed.state.value).toBe('live')
    wrapper.unmount()
  })

  it('counts every snapshot, a reconnect equal to the last too, and no delta', async () => {
    const wrapper = mountFeed()
    connections[0]!.apply({ activities: {} })
    expect(feed.snapshots.value).toBe(0)
    connections[0]!.apply(snapshot)
    expect(feed.snapshots.value).toBe(1)
    void feed.sync()
    await flushPromises()
    connections[1]!.apply(snapshot)
    expect(feed.snapshots.value).toBe(2)
    wrapper.unmount()
  })

  it('allows 20s of silence after each activity update or keepalive', async () => {
    const wrapper = mountFeed()
    const first = connections[0]!
    first.apply(snapshot)
    await vi.advanceTimersByTimeAsync(6000)
    expect(first.signal.aborted).toBe(false)
    first.apply({ activities: {} })
    await vi.advanceTimersByTimeAsync(19_999)
    expect(first.signal.aborted).toBe(false)
    first.alive()
    await vi.advanceTimersByTimeAsync(19_999)
    expect(feed.state.value).toBe('live')
    expect(connections).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(first.signal.aborted).toBe(true)
    expect(feed.state.value).toBe('offline')
    wrapper.unmount()
  })

  it('reconnects a connection silent past the limit with backoff, not one kept alive', async () => {
    const wrapper = mountFeed()
    connections[0]!.apply(snapshot)
    for (let i = 0; i < 5; i++) {
      await vi.advanceTimersByTimeAsync(ACTIVITY_SILENCE_MS - 1)
      connections[0]!.alive()
    }
    expect(connections).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(ACTIVITY_SILENCE_MS)
    expect(connections[0]!.signal.aborted).toBe(true)
    expect(feed.state.value).toBe('offline')
    expect(connections).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(999)
    expect(connections).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(connections).toHaveLength(2)
    connections[1]!.apply(snapshot)
    expect(feed.state.value).toBe('live')
    wrapper.unmount()
  })

  it('backs off exponentially on repeated silence timeouts without a 0ms reconnect loop', async () => {
    const wrapper = mountFeed()
    for (const wait of [1000, 2000, 4000, 4000]) {
      const count = connections.length
      await vi.advanceTimersByTimeAsync(ACTIVITY_SILENCE_MS)
      expect(connections.at(-1)!.signal.aborted).toBe(true)
      expect(feed.state.value).toBe('offline')
      expect(connections).toHaveLength(count)
      await vi.advanceTimersByTimeAsync(wait - 1)
      expect(connections).toHaveLength(count)
      await vi.advanceTimersByTimeAsync(1)
      expect(connections).toHaveLength(count + 1)
    }
    wrapper.unmount()
  })

  it('resets reconnect backoff only on snapshot, not on delta frames', async () => {
    const wrapper = mountFeed()
    connections[0]!.fail(new Error('network'))
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(2)

    // Non-snapshot delta must not reset the 2s backoff delay.
    connections[1]!.apply({ activities: {} })
    connections[1]!.fail(new Error('network'))
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(3)

    // Snapshot resets backoff back to 1s.
    connections[2]!.apply(snapshot)
    connections[2]!.fail(new Error('network'))
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(4)
    wrapper.unmount()
  })

  it('keeps a healthy live stream on visibilitychange and re-arms silence for remaining time', async () => {
    const wrapper = mountFeed()
    connections[0]!.apply(snapshot)
    await vi.advanceTimersByTimeAsync(2000)
    connections[0]!.alive()

    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    await vi.advanceTimersByTimeAsync(3500)
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()

    expect(connections).toHaveLength(1)
    expect(connections[0]!.signal.aborted).toBe(false)

    await vi.advanceTimersByTimeAsync(20_000 - 3500 - 1)
    expect(connections[0]!.signal.aborted).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    expect(connections[0]!.signal.aborted).toBe(true)
    expect(feed.state.value).toBe('offline')
    wrapper.unmount()
  })

  it('keeps a pending connection on return within 20s and re-arms the remaining time', async () => {
    const wrapper = mountFeed()
    expect(feed.state.value).toBe('syncing')

    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    await vi.advanceTimersByTimeAsync(12_000)
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()

    expect(connections).toHaveLength(1)
    expect(connections[0]!.signal.aborted).toBe(false)
    expect(feed.state.value).toBe('syncing')

    await vi.advanceTimersByTimeAsync(20_000 - 12_000 - 1)
    expect(connections[0]!.signal.aborted).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    expect(connections[0]!.signal.aborted).toBe(true)
    expect(feed.state.value).toBe('offline')
    expect(connections).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(2)
    wrapper.unmount()
  })

  it('reconnects immediately on visibilitychange when offline or waiting after clean EOF', async () => {
    const wrapper = mountFeed()
    connections[0]!.fail(new Error('network'))
    await flushPromises()
    expect(feed.state.value).toBe('offline')

    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(connections).toHaveLength(2)

    connections[1]!.apply(snapshot)
    connections[1]!.finish()
    await flushPromises()
    expect(feed.state.value).toBe('syncing')

    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(connections).toHaveLength(3)
    wrapper.unmount()
  })

  it('reconnects immediately on return after 20s of silence while hidden', async () => {
    const wrapper = mountFeed()
    connections[0]!.apply(snapshot)
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    await vi.advanceTimersByTimeAsync(20_000)
    expect(connections).toHaveLength(1)
    expect(connections[0]!.signal.aborted).toBe(false)

    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()

    expect(connections).toHaveLength(2)
    expect(connections[0]!.signal.aborted).toBe(true)
    wrapper.unmount()
  })

  it('passes store.activityStreamParams and forwards the snapshot page to store.applyActivityPage', async () => {
    const store = useChatStore()
    vi.spyOn(store, 'activityStreamParams').mockReturnValue({
      limit: 80,
      known: { t1: 4 },
    })
    const applyPage = vi.spyOn(store, 'applyActivityPage')

    const wrapper = mountFeed()
    expect(connections[0]!.params).toEqual({ limit: 80, known: { t1: 4 } })

    const update: ActivityUpdate = {
      activities: { t1: { version: 4, unchanged: true, branches: [] } },
      snapshot: true,
      nextCursor: 'cur-1',
    }
    connections[0]!.apply(update)
    expect(applyPage).toHaveBeenCalledWith(
      update.activities,
      { nextCursor: 'cur-1', isHead: true },
      new Map()
    )
    wrapper.unmount()
  })

  it('keeps a tree loaded while the snapshot was on its way', async () => {
    const store = useChatStore()
    const wrapper = mountFeed()
    const branch = {
      session_id: 'b_new',
      tree_id: 't_new',
      title: 'New',
      last_message: 'hi',
      pinned: false,
      updated_at: '2026-10-12T00:00:00Z',
      running: false,
      has_unread: false,
      unread_runs: [],
    }
    // Loaded on its own after the connection asked, the tree is newer than the snapshot.
    store.applyActivities({ t_new: { version: 1, branches: [branch] } })
    connections[0]!.apply(snapshot)
    expect(store.treeActivities.t_new?.deleted).toBeFalsy()
    expect(store.conversations.some((c) => c.id === 'b_new')).toBe(true)
    wrapper.unmount()
  })

  it('a connection that never answers ends a pending sync as failed', async () => {
    const wrapper = mountFeed()
    const synced = feed.sync()
    await vi.advanceTimersByTimeAsync(ACTIVITY_SILENCE_MS)
    await expect(synced).resolves.toBeUndefined()
    expect(feed.state.value).toBe('offline')
    wrapper.unmount()
  })

  it('does not reconnect a silent connection while the page is hidden', async () => {
    const wrapper = mountFeed()
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    await vi.advanceTimersByTimeAsync(ACTIVITY_SILENCE_MS * 3)
    expect(connections).toHaveLength(1)
    wrapper.unmount()
  })

  it('is offline after a failed connection until a later one delivers its snapshot', async () => {
    const wrapper = mountFeed()
    connections[0]!.apply(snapshot)
    connections[0]!.fail(new Error('network'))
    await flushPromises()
    expect(feed.state.value).toBe('offline')
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(2)
    expect(feed.state.value).toBe('offline')
    connections[1]!.apply(snapshot)
    expect(feed.state.value).toBe('live')
    wrapper.unmount()
  })

  it('treats a stream the server ended cleanly as a reconnect, not an outage', async () => {
    const wrapper = mountFeed()
    connections[0]!.apply(snapshot)
    connections[0]!.finish()
    await flushPromises()
    expect(feed.state.value).toBe('syncing')
    wrapper.unmount()
  })

  it('sync reconnects at once and resolves true on the new snapshot', async () => {
    const wrapper = mountFeed()
    connections[0]!.apply(snapshot)
    const synced = feed.sync()
    expect(connections).toHaveLength(2)
    expect(connections[0]!.signal.aborted).toBe(true)
    connections[1]!.apply(snapshot)
    await synced
    wrapper.unmount()
  })

  it('sync resolves false when the connection fails, and on unmount', async () => {
    const wrapper = mountFeed()
    const failed = feed.sync()
    connections[1]!.fail(new Error('network'))
    await expect(failed).resolves.toBeUndefined()
    const pending = feed.sync()
    wrapper.unmount()
    await expect(pending).resolves.toBeUndefined()
  })

  it('retries an outage at most every 4s, so run states return soon after the server', async () => {
    const wrapper = mountFeed()
    for (const wait of [1000, 2000, 4000, 4000]) {
      const count = connections.length
      connections.at(-1)!.fail(new Error('network'))
      await flushPromises()
      await vi.advanceTimersByTimeAsync(wait - 1)
      expect(connections).toHaveLength(count)
      await vi.advanceTimersByTimeAsync(1)
      expect(connections).toHaveLength(count + 1)
    }
    wrapper.unmount()
  })

  it('sync during an offline backoff skips the wait', async () => {
    const wrapper = mountFeed()
    connections[0]!.fail(new Error('network'))
    await flushPromises()
    void feed.sync()
    expect(connections).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(1000)
    expect(connections).toHaveLength(2)
    wrapper.unmount()
  })

  it('reloads preference topics only from the active connection and drops stale/unmounted ones', async () => {
    const prefs = usePreferenceStore()
    const reload = vi.spyOn(prefs, 'reloadPreferenceTopic').mockResolvedValue(true)
    const wrapper = mountFeed()

    connections[0]!.topicChanged('memory')
    connections[0]!.topicChanged('machines')
    connections[0]!.topicChanged('space')
    connections[0]!.topicChanged('agent.presets')
    expect(reload).toHaveBeenCalledExactlyOnceWith('memory')

    // Reconnecting supersedes connection 0: late events from the old stream are dropped.
    void feed.sync()
    connections[0]!.topicChanged('model')
    expect(reload).toHaveBeenCalledTimes(1)

    // Active connection 1 dispatches, then unmounting blocks subsequent events.
    connections[1]!.topicChanged('model')
    expect(reload).toHaveBeenCalledTimes(2)
    expect(reload).toHaveBeenLastCalledWith('model')
    wrapper.unmount()
    connections[1]!.topicChanged('memory')
    expect(reload).toHaveBeenCalledTimes(2)
  })

  it('refreshes agent presets silently only from the active connection and drops stale/unmounted ones', () => {
    const agents = useAgentStore()
    const refresh = vi.spyOn(agents, 'refreshInBackground').mockResolvedValue(true)
    const wrapper = mountFeed()

    connections[0]!.topicChanged('agent.presets')
    expect(refresh).toHaveBeenCalledTimes(1)

    void feed.sync()
    connections[0]!.topicChanged('agent.presets')
    expect(refresh).toHaveBeenCalledTimes(1)

    connections[1]!.topicChanged('*')
    expect(refresh).toHaveBeenCalledTimes(2)
    wrapper.unmount()
    connections[1]!.topicChanged('agent.presets')
    expect(refresh).toHaveBeenCalledTimes(2)
  })

  it('dispatches machine and space events only from the active connection', () => {
    const machineEvents: Array<{ resync: boolean }> = []
    const spaceEvents: Array<{ paths?: readonly string[] }> = []
    const offMachines = onMachinesChanged((event) => machineEvents.push(event))
    const offSpace = onSpaceChanged((event) => {
      spaceEvents.push(event)
    })
    const wrapper = mountFeed()

    connections[0]!.topicChanged('machines')
    connections[0]!.topicChanged('space', ['docs', '.agents/memories'])
    connections[0]!.topicChanged('*')
    expect(machineEvents).toEqual([{ resync: false }, { resync: true }])
    expect(spaceEvents).toEqual([{ paths: ['docs', '.agents/memories'] }, {}])

    // Superseded connection events are dropped.
    void feed.sync()
    connections[0]!.topicChanged('machines')
    connections[0]!.topicChanged('space', ['docs'])
    expect(machineEvents).toHaveLength(2)
    expect(spaceEvents).toHaveLength(2)

    connections[1]!.topicChanged('machines')
    connections[1]!.topicChanged('space')
    expect(machineEvents).toEqual([{ resync: false }, { resync: true }, { resync: false }])
    expect(spaceEvents).toEqual([{ paths: ['docs', '.agents/memories'] }, {}, {}])

    wrapper.unmount()
    connections[1]!.topicChanged('*')
    expect(machineEvents).toHaveLength(3)
    expect(spaceEvents).toHaveLength(3)
    offMachines()
    offSpace()
  })
})
