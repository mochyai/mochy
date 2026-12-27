import { computed, onBeforeUnmount, ref, shallowRef, watch, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import { useEventListener } from '@/shared/composables/useEventListener'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { fetchActivityTree } from '../api/activityApi'
import { fetchConversationMap } from '../api/chatApi'
import { useChatStore } from '../stores/chatStore'
import type { Conversation } from '../types'
import {
  addLiveRunPlaceholders,
  buildConversationTree,
  buildConversationTreeFromMap,
  liveRun,
  type ConversationTree,
} from '../utils/conversationTree'

interface MapSource {
  conversationId?: string | null
  conversation?: Conversation
  isRunning?: boolean
  isStreaming?: boolean
  connected: boolean
}

export function useConversationMapSync(props: MapSource, mapOpen: Ref<boolean>) {
  const chatStore = useChatStore()
  const preferences = usePreferenceStore()
  const tree = shallowRef<ConversationTree>({ nodes: [], targets: {} })
  const mapSyncFailed = ref(false)
  const mapLoadFailed = ref(false)
  const mapErrorOverride = ref<string | null>(null)
  const mapError = computed({
    get: () =>
      mapErrorOverride.value ??
      (mapLoadFailed.value
        ? t('chatUi.map.loadFailed')
        : mapSyncFailed.value
          ? t('chat.error.mapSyncFailed')
          : ''),
    set: (value: string) => {
      mapErrorOverride.value = value || null
      if (!value) {
        mapSyncFailed.value = false
        mapLoadFailed.value = false
      }
    },
  })
  const setMapLoadFailed = (failed: boolean) => {
    mapErrorOverride.value = null
    mapLoadFailed.value = failed
  }
  let persistedTree: ConversationTree | undefined
  let mapHoldTimer: ReturnType<typeof setTimeout> | undefined
  const mapTreeId = computed(
    () =>
      props.conversation?.treeId ||
      chatStore.treeIdOf(props.conversationId) ||
      props.conversationId ||
      ''
  )
  const mapBranches = computed(() => chatStore.treeActivities[mapTreeId.value]?.branches ?? [])
  // A finished run keeps its state on the map briefly, but only a run this map saw
  // running: every branch reports its last run, however long ago it ended.
  const LIVE_END_HOLD_MS = 3000
  const seenRunning = new Set<string>()
  const runEndedAt = new Map<string, number>()
  function projectMapTree() {
    clearTimeout(mapHoldTimer)
    if (!persistedTree) return
    const now = Date.now()
    let held = Infinity
    const shown = mapBranches.value.filter((branch) => {
      const run = liveRun(branch)
      if (!run) return false
      if (run.status === 'running') {
        seenRunning.add(run.run_id)
        return true
      }
      if (!seenRunning.has(run.run_id)) return false
      const ended = runEndedAt.get(run.run_id) ?? now
      runEndedAt.set(run.run_id, ended)
      const left = ended + LIVE_END_HOLD_MS - now
      if (left > 0) held = Math.min(held, left)
      return left > 0
    })
    tree.value = addLiveRunPlaceholders(persistedTree, shown, props.conversationId || '')
    // A held end state lets go on its own clock, with no request.
    if (held < Infinity) mapHoldTimer = setTimeout(projectMapTree, held)
  }

  // Only a completed message read covers a revision. A change during that
  // read (including the first open) therefore stays due even if it fails.
  const revision = computed(
    () => `${mapTreeId.value}:${chatStore.treeActivities[mapTreeId.value]?.version}`
  )
  const localRun = () => props.isRunning || props.isStreaming
  const needsPoll = () => !props.connected || localRun() || mapBranches.value.some((b) => b.running)
  let loadedRevision = ''
  let request: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let scheduledDelay = Infinity
  let retryDelay = 0
  let checkPending = false

  function schedule(delay: number) {
    // A later push cannot postpone an earlier refresh indefinitely.
    if (
      !mapOpen.value ||
      request ||
      document.visibilityState === 'hidden' ||
      delay >= scheduledDelay
    )
      return
    clearTimeout(timer)
    scheduledDelay = delay
    timer = setTimeout(() => {
      scheduledDelay = Infinity
      void loadMap()
    }, delay)
  }

  function planNext() {
    if (retryDelay) schedule(retryDelay)
    else if (checkPending || revision.value !== loadedRevision) schedule(80)
    else if (needsPoll()) schedule(5000)
  }

  async function readMessages(id: string, signal: AbortSignal) {
    const before = revision.value
    const fetched = await fetchConversationMap(mapTreeId.value || id, signal)
    signal.throwIfAborted()
    const sessionId = props.conversation?.sessionId || id
    const options = { mergeTools: preferences.mergeToolCalls }
    const loaded =
      fetched.kind === 'map'
        ? buildConversationTreeFromMap(id, sessionId, fetched.nodes, options)
        : buildConversationTree(id, sessionId, fetched.messages, options)
    loadedRevision = before
    persistedTree = loaded
    projectMapTree()
  }

  async function loadMap() {
    const conversationId = props.conversationId
    if (!conversationId) return false
    const opening = !mapOpen.value
    let checking = !opening && (checkPending || loadedRevision === revision.value)
    request = new AbortController()
    const { signal } = request
    try {
      // Reconcile missed pushes using just this tree's activity. A branch's
      // own run state says nothing about its siblings.
      if (checking) {
        checkPending = false
        const id = mapTreeId.value
        const snapshot = await fetchActivityTree(id, signal)
        signal.throwIfAborted()
        chatStore.applyActivities(snapshot)
        checking = false
        if (!snapshot[id]) loadedRevision = ''
      }
      if (opening || loadedRevision !== revision.value) await readMessages(conversationId, signal)
      mapErrorOverride.value = null
      mapSyncFailed.value = false
      mapLoadFailed.value = false
      retryDelay = 0
      return true
    } catch {
      if (opening || signal.aborted) return false
      // A pending message read cannot stand in for a missed run transition.
      if (checking) checkPending = true
      mapErrorOverride.value = null
      mapSyncFailed.value = true
      retryDelay = Math.min(30000, retryDelay ? retryDelay * 2 : 1000)
      return false
    } finally {
      if (!signal.aborted) {
        request = undefined
        planNext()
      }
    }
  }

  function stop() {
    clearTimeout(timer)
    scheduledDelay = Infinity
    clearTimeout(mapHoldTimer)
    request?.abort()
    request = undefined
    checkPending = false
    retryDelay = 0
    mapErrorOverride.value = null
    mapSyncFailed.value = false
    mapLoadFailed.value = false
  }

  function reconcile() {
    if (!mapOpen.value) return
    clearTimeout(timer)
    scheduledDelay = Infinity
    checkPending = true
    schedule(0)
  }
  useEventListener(document, 'visibilitychange', reconcile)
  useEventListener(window, 'online', reconcile)
  useEventListener<PageTransitionEvent>(window, 'pageshow', (event) => {
    if (event.persisted) reconcile()
  })
  watch(
    () => props.connected,
    (connected) => {
      if (!mapOpen.value) return
      if (connected) reconcile()
      else if (!retryDelay) planNext()
    }
  )
  watch([revision, localRun], ([current, running], [previous, wasRunning]) => {
    if (!mapOpen.value) return
    if (current !== previous) projectMapTree()
    if (request && running !== wasRunning && current === previous) checkPending = true
    if (!retryDelay) schedule(80)
  })
  watch(mapOpen, (open) => {
    if (!open) return stop()
    projectMapTree()
    planNext()
  })
  watch(
    () => props.conversationId,
    () => {
      stop()
      tree.value = { nodes: [], targets: {} }
      persistedTree = undefined
      seenRunning.clear()
      runEndedAt.clear()
    }
  )
  onBeforeUnmount(stop)
  return { tree, mapError, setMapLoadFailed, loadMap }
}
