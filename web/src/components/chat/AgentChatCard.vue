<script setup lang="ts">
import { computed, nextTick, onMounted, ref, shallowRef, toRef, watch } from 'vue'
import { ImagePlus, Loader2, MapPinned, MessageSquare, Paperclip } from '@/shared/icons'
import { useMediaQuery } from '@/shared/composables/useMediaQuery'
import { t } from '@/shared/i18n'
import { sha256Hex } from '@/shared/lib/sha256'
import { lazyComponent } from '@/shared/lib/lazyComponent'
import SubagentParentLink from './SubagentParentLink.vue'
import ChatCard, { chatHeaderClear } from './ChatCard.vue'
import type ConversationMap from './ConversationMap.vue'
import { fetchSessionMessages } from '@/features/chat/api/chatApi'
import { mapSessionMessages } from '@/features/chat/mappers/sessionMappers'
import { useConversationMapSync } from '@/features/chat/composables/useConversationMapSync'
import type { ConversationTreeTarget } from '@/features/chat/utils/conversationTree'
import { conversationMapOwner } from '@/features/chat/utils/collapseConversationTools'
import {
  isLivePlaceholder,
  type ConversationMapNode,
} from '@/features/chat/utils/conversationMapLayout'
import type { ConversationMapAction } from '@/features/chat/utils/conversationMapActions'
import { conversationDisplayMessages } from '@/features/chat/utils/conversationDisplayMessages'
import { displaySources } from '@/features/chat/groupToolCallMessages'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import { summarizeUsage } from '@/features/chat/usage'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useCardAgentLifecycle } from './agent/useCardAgentLifecycle'
import { resolveCacheRebuildNotice } from './agent/cacheRebuildNotice'

import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import type { HeaderNotice } from './notice/ChatHeaderNotice.vue'
import ComposerResponder from './agent/ComposerResponder.vue'
import ThinkingControl from './agent/ThinkingControl.vue'
import ImageParamsControl from './image/ImageParamsControl.vue'
import ComposerSpacePopover from './image/ComposerSpacePopover.vue'
import ComposerMobileAttachSheet from './image/ComposerMobileAttachSheet.vue'
import { useAgentComposerImage } from './image/useAgentComposerImage'
import { provideComposerFileQuote } from './image/composerFileQuote'
import { buildPickedAttachment, type SpacePickedAttachment } from './image/useComposerAttachments'
import { primeComposerSpaceRoot } from './image/useComposerSpaceBrowser'
import { provideBranchAttachments } from './image/branchAttachments'
import { provideToolImageRepeats } from './image/turnToolImageDedup'
import {
  provideImageReference,
  useImageReference,
} from '@/features/chat/composables/useImageReference'
import type SaveAgentDialogType from './agent/SaveAgentDialog.vue'
import SessionCapsule from './sessionPanel/SessionCapsule.vue'
import SessionPanel from './sessionPanel/SessionPanel.vue'
import type { SaveTargetSnapshot, WorkMode } from '@/features/agent/sessionTypes'
import { useSessionResources } from './sessionPanel/useSessionResources'
import type { SessionResource } from './sessionPanel/sessionResources'
import { useSessionFiles, type SessionFileRow } from './sessionPanel/sessionFiles'
import { useAgentSession } from '@/features/agent/composables/useAgentSession'
import { agentConflictMessage } from '@/features/agent/api/agentApi'
import { useAgentStore } from '@/features/agent/stores/agentStore'
import { useModelManagement } from '@/features/chat'
import { useModelWorld } from '@/features/settings/models/useModelWorld'
import { firstUsableModel } from '@/features/settings/models/modelRules'
import { injectChatActions } from '@/features/chat/composables/chatActions'
import { isPureImageModel } from '@/shared/models/imageCapabilities'
import { settingsEntry } from '@/features/settings/settingsEntry'
import {
  useModelCatalogStore,
  useModelRoute,
  useModelThinking,
  useProviderStore,
} from '@/features/provider'
import { isApiClientError } from '@/shared/api/errors'
import type { Message, ImageAttachment, Conversation, ContinueOptions } from '@/features/chat/types'
import type { NativeAgentSelection } from '@/shared/types'
import type { SettingsSection } from '@/shared/composables/useDestinationNav'

defineOptions({ inheritAttrs: false })
const props = withDefaults(
  defineProps<{
    messages: Message[]
    loading?: boolean
    historyLoading?: boolean
    conversationTitle?: string
    isStreaming?: boolean
    isRunning?: boolean
    conversationId?: string | null
    /** A draft shown instead of a conversation. */
    draftKey?: string | null
    conversation?: Conversation
    fullBleed?: boolean
    hostedInPlate?: boolean
    immersive?: boolean
    configurationActive?: boolean
    /** Whether the server is reachable, as the account feed last saw it. */
    connected?: boolean
  }>(),
  { configurationActive: true, connected: true }
)
const emit = defineEmits<{
  'map-target': [target: ConversationTreeTarget]
  'switch-branch': [sessionId: string]
  stop: []
  back: []
  'open-settings': [section: SettingsSection, ...sub: string[]]
  'open-files': [path: string]
  send: [
    payload: {
      text: string
      attachments?: ImageAttachment[]
      selection: NativeAgentSelection
      envPolicy?: 'default' | 'isolated'
      lockEnv?: boolean
    },
  ]
  regenerate: [payload: { messageId: string; selection: NativeAgentSelection }]
  continue: [payload: ContinueOptions & { selection: NativeAgentSelection }]
  'edit-message': [
    payload: {
      messageId: string
      text: string
      attachments?: ImageAttachment[]
      selection: NativeAgentSelection
    },
  ]
}>()
const card = ref<InstanceType<typeof ChatCard>>()
const showTopNotice = (message: string, kind: 'error' | 'success' = 'success') => {
  card.value?.showNotice({ kind, message })
}
const clearTopNotice = () => {
  card.value?.clearNotice()
}
const surface = ref<HTMLElement>()
const map = ref<InstanceType<typeof ConversationMap>>()
// The map's code loads with its first tree, not with the app.
const mapView = lazyComponent(() => import('./ConversationMap.vue'))
const MapView = mapView.component
const preferences = usePreferenceStore()
const catalog = useModelCatalogStore()
const mapOpen = ref(false),
  mapTarget = ref(false),
  composerVisible = ref(true)
const mapLoading = ref(false)
const mapVersion = ref(0)
const { tree, mapError, clearMapError, setMapLoadFailed, loadMap } = useConversationMapSync(
  props,
  mapOpen
)
let pendingRetryTarget:
  | { id: string; target: ConversationTreeTarget; signal: AbortSignal }
  | undefined
// The newest message on screen; while its reply streams (including when merged
// into a persisted tool bubble) or before its node lands in the map, the branch's
// live placeholder stands in for it.
const mapActiveMessageId = computed(() => {
  const latest = conversationDisplayMessages(
    props.messages,
    preferences.mergeToolCalls,
    undefined,
    catalog.resolveModelKey
  ).at(-1)
  if (!latest) return ''
  const streaming = displaySources(latest).members.some((member) => member.status === 'streaming')
  if (!streaming && tree.value.targets[latest.id]) return latest.id
  const session = props.conversation?.sessionId || props.conversationId
  return (
    tree.value.nodes.find((node) => node.live?.sessionId === session && isLivePlaceholder(node.id))
      ?.id ?? latest.id
  )
})
const mapActiveId = computed(() => conversationMapOwner(tree.value.nodes, mapActiveMessageId.value))
const chatStore = useChatStore()
// Messages the map already has as nodes, by the id the stream gave them.
const mapPersistedMessages = computed(() => {
  const ids = new Set<string>()
  const visit = (node: ConversationMapNode) => {
    if (node.message.sourceMessageId) ids.add(node.message.sourceMessageId)
    for (const member of [...(node.stack ?? []), ...(node.work?.nodes ?? [])]) visit(member)
  }
  for (const node of tree.value.nodes) visit(node)
  return ids
})
/** A branch's reply as it streams, where this client runs or follows it: the
 * message still being written, once those before it have their own map nodes. */
function mapLiveText(sessionId: string) {
  const entry = chatStore.conversations.find(
    (conversation) => (conversation.sessionId || conversation.id) === sessionId
  )
  const list = entry && chatStore.messages[entry.id]
  if (!list) return undefined
  const turn = list.slice(list.findLastIndex((message) => message.role === 'user') + 1)
  if (!turn.some((message) => message.status === 'streaming')) return undefined
  const saved = mapPersistedMessages.value
  return turn
    .filter((message) => message.role === 'assistant' && message.content)
    .filter((message) => !message.sourceMessageId || !saved.has(message.sourceMessageId))
    .at(-1)?.content
}
watch(
  () => props.conversationId,
  () => {
    mapVersion.value++
    mapOpen.value = mapTarget.value = mapLoading.value = false
    composerVisible.value = true
    pendingRetryTarget = undefined
    quotePanelOpen.value = false
  }
)
async function toggleMap() {
  if (!surface.value) return
  if (mapOpen.value) {
    map.value?.toggle(surface.value)
    return
  }
  if (mapLoading.value || !props.conversationId) return
  const version = mapVersion.value
  mapLoading.value = true
  clearMapError()
  clearTopNotice()
  const [loaded, ready] = await Promise.all([mapView.load().then(Boolean, () => false), loadMap()])
  if (version !== mapVersion.value) return
  mapLoading.value = false
  if (!loaded || !ready) {
    setMapLoadFailed()
    showTopNotice(mapError.value, 'error')
    return
  }
  await nextTick()
  if (surface.value) await map.value?.open(surface.value)
}
function sliceHydratedBranch(
  rows: Awaited<ReturnType<typeof fetchSessionMessages>>['messages'],
  conversationId: string,
  target: ConversationTreeTarget
): ConversationTreeTarget | null {
  const anchor = target.anchor
  const prefixRows = anchor !== undefined ? rows.filter((row) => row.no <= anchor) : rows
  let messages = mapSessionMessages(prefixRows, conversationId)
  if (target.endMessageId) {
    const endIdx = messages.findIndex((m) => m.id === target.endMessageId)
    if (endIdx < 0) return null
    messages = messages.slice(0, endIdx + 1)
  } else if (target.endCount !== undefined && messages.length > target.endCount) {
    messages = messages.slice(0, target.endCount)
  }
  return {
    sessionId: target.sessionId,
    messages,
    anchor: target.anchor,
    branch: target.branch,
  }
}

async function prepareMap(
  id: string,
  action: ConversationMapAction | undefined,
  signal: AbortSignal
): Promise<boolean> {
  pendingRetryTarget = undefined
  const conversationId = props.conversationId
  if (!conversationId) return false
  const source = action && tree.value.targets[action.nodeId]
  const target = tree.value.targets[id]

  // A node at a branch's tail opens that branch's entry directly with zero extra fetch.
  if (target && !action && !target.branch) {
    emit('switch-branch', target.sessionId)
    return true
  }

  const cache = new Map<string, Awaited<ReturnType<typeof fetchSessionMessages>>['messages']>()
  const loadBranchRows = async (sessionId: string) => {
    let rows = cache.get(sessionId)
    if (!rows) {
      const res = await fetchSessionMessages(sessionId, { signal })
      signal.throwIfAborted()
      rows = res.messages
      cache.set(sessionId, rows)
    }
    return rows
  }
  const hydrate = async (t: ConversationTreeTarget): Promise<ConversationTreeTarget> => {
    if (!t.lazy) return t
    const rows = await loadBranchRows(t.sessionId)
    const sliced = sliceHydratedBranch(rows, conversationId, t)
    if (!sliced) throw new Error('target message not found in branch history')
    return sliced
  }

  try {
    if (action?.type === 'fork') {
      if (!source) {
        showTopNotice(t('chatUi.map.branchLoadFailed'), 'error')
        return false
      }
      const hydratedSource = await hydrate(source)
      if (signal.aborted || conversationId !== props.conversationId) return false
      const originalIdx = hydratedSource.messages.findIndex((m) => m.id === action.nodeId)
      const original = originalIdx >= 0 ? hydratedSource.messages[originalIdx] : undefined
      if (!original || original.role !== 'user') {
        showTopNotice(t('chatUi.map.branchLoadFailed'), 'error')
        return false
      }
      emit('map-target', {
        ...hydratedSource,
        messages: hydratedSource.messages.slice(0, originalIdx),
        anchor: original.parentDbId,
        branch: true,
      })
      card.value?.setComposerText(
        original.inputText ?? original.content,
        original.attachments ?? []
      )
      return true
    }

    if (action?.type === 'retry') {
      if (!source) {
        showTopNotice(t('chatUi.map.branchLoadFailed'), 'error')
        return false
      }
      // Fetch only the retried node's branch once; its ancestor path already
      // contains the parent target snapshot even when parent lives on an ancestor branch.
      const sourceRows = source.lazy || target?.lazy ? await loadBranchRows(source.sessionId) : []
      const hydratedSource = source.lazy
        ? sliceHydratedBranch(sourceRows, conversationId, source)
        : source
      if (!hydratedSource) throw new Error('target message not found in branch history')
      const hydratedTarget = target
        ? target.lazy
          ? sliceHydratedBranch(sourceRows, conversationId, target)
          : target
        : undefined
      if (target && !hydratedTarget) throw new Error('parent message not found in branch history')
      if (signal.aborted || conversationId !== props.conversationId) return false
      const entry = { id: action.nodeId, target: hydratedSource, signal }
      pendingRetryTarget = entry
      signal.addEventListener(
        'abort',
        () => {
          if (pendingRetryTarget === entry) pendingRetryTarget = undefined
        },
        { once: true }
      )
      if (hydratedTarget) {
        emit('map-target', hydratedTarget)
        card.value?.setComposerText('', [])
      }
      return true
    }

    if (target) {
      const hydrated = await hydrate(target)
      if (signal.aborted || conversationId !== props.conversationId) return false
      emit('map-target', hydrated)
      if (action) card.value?.setComposerText('', [])
      return true
    }
    showTopNotice(t('chatUi.map.branchLoadFailed'), 'error')
    return false
  } catch {
    if (signal.aborted || conversationId !== props.conversationId) return false
    showTopNotice(t('chatUi.map.branchLoadFailed'), 'error')
    return false
  }
}
function setMapTarget(open: boolean) {
  mapTarget.value = open
  if (open) pendingRetryTarget = undefined
}
function mapClosed() {
  const pending = pendingRetryTarget
  pendingRetryTarget = undefined
  if (pending && !pending.signal.aborted && canSend()) {
    const { id, target } = pending
    const { messages: targetMessages, ...sourceTarget } = target
    emit('map-target', { ...sourceTarget, messages: targetMessages })
    // A placeholder has no reply to replace: generate one after its persisted prefix.
    if (isLivePlaceholder(id)) return continueRun()
    // Restore the source bubble only for the existing retry handler; it removes it
    // synchronously and uses the same run settings as the conversation retry action.
    const messageId = targetMessages.find((m) => m.id === id)?.id ?? targetMessages.at(-1)?.id
    if (messageId) regenerate({ messageId })
  }
}
const { models } = useModelManagement()
const modelWorld = useModelWorld()
const agentStore = useAgentStore()
const {
  ready,
  loading: configurationLoading,
  loadError,
  mode,
  draft,
  activeId,
  activeSaved,
  effectiveInstruction,
  currentName,
  modified,
  instances,
  tools,
  skills,
  currentImageParams,
  setField,
  switchMode,
  select,
  captureSaveSnapshot,
  save,
  resetCurrent,
  newSession,
  resume,
  bindBranch,
  beginCommit: beginSessionCommit,
  settings,
  load,
} = useAgentSession(models, () => firstUsableModel(modelWorld.value))
const composerImage = useAgentComposerImage({
  models,
  activeModelId: () => draft.value.model,
  allowAnyFile: () => mode.value === 'agent',
})
const isMobile = useMediaQuery('(max-width: 767.98px)')
const quotePanelOpen = ref(false)
const composerSelectedFileIds = computed<ReadonlySet<string>>(
  () => card.value?.selectedFileIds ?? new Set<string>()
)
const canAddAnyComposerAttachment = computed(
  () => composerImage.allowAnyFile.value || composerImage.maxImages.value > 0
)
const canOpenQuotePanel = computed(
  () =>
    composerImage.allowAnyFile.value ||
    (capabilities.cloudSpace && composerImage.maxImages.value > 0)
)
const composerControlsDisabled = computed(
  () => !ready.value || responderState.value === 'loading' || props.isRunning || props.isStreaming
)
function handleQuoteButtonPrefetch() {
  if (capabilities.cloudSpace) primeComposerSpaceRoot()
}
function handleQuoteButtonClick(upload: () => void) {
  if (!capabilities.cloudSpace) {
    upload()
    return
  }
  quotePanelOpen.value = !quotePanelOpen.value
}
function handlePickSpaceAttachment(item: SpacePickedAttachment) {
  card.value?.addSpaceAttachments([item])
}
function handleOpenFileManagerFromPopover(path: string) {
  quotePanelOpen.value = false
  emit('open-files', path)
}
function quoteSpaceFile(item: SpacePickedAttachment) {
  const res = card.value?.addSpaceAttachments([item])
  if (res?.error) {
    showTopNotice(res.error, 'error')
    return
  }
  if (res?.added) {
    card.value?.focus()
    showTopNotice(t('deliverable.quotedToComposer', { name: item.name }), 'success')
  } else if (res?.duplicate) {
    card.value?.focus()
    showTopNotice(t('deliverable.alreadyInComposer', { name: item.name }), 'success')
  }
}
provideComposerFileQuote({
  canQuote: () => !composerControlsDisabled.value && canAddAnyComposerAttachment.value,
  quoteSpaceFile,
  notify: showTopNotice,
})
defineExpose({
  quoteSpaceFile: (file: {
    id?: string
    fileId?: string
    name: string
    path?: string
    size?: number
    contentType?: string
  }) => {
    quoteSpaceFile(
      buildPickedAttachment({
        fileId: file.fileId || file.id,
        name: file.name,
        contentType: file.contentType,
        size: file.size,
        spacePath: file.path,
      })
    )
  },
})
// One index of the branch's images serves the message views below and quoting.
const branchAttachments = provideBranchAttachments(() => props.messages)
// A tool shows a picture its turn already showed in an earlier tool as a one-line note.
provideToolImageRepeats(() => props.messages)
provideImageReference(
  useImageReference({
    target: () => card.value,
    maxImages: () => composerImage.maxImages.value,
    previewByRef: (ref) => branchAttachments.value.get(ref),
    onNotice: showTopNotice,
  })
)
function handleModeChange(nextMode: WorkMode) {
  const result = switchMode(nextMode)
  if (result.switchedModel) {
    showTopNotice(
      t('chatUi.card.switchedAgentModel', { name: result.switchedModel.name }),
      'success'
    )
  } else if (!result.ok) {
    showTopNotice(t('chatUi.card.noAgentModel'), 'error')
  }
}
function handleSelect(id: string) {
  const switched = select(id)
  if (switched) {
    showTopNotice(t('chatUi.card.switchedAgentModel', { name: switched.name }), 'success')
  }
}
// The save dialog loads on its first opening, not with the app.
const saveDialogLoader = lazyComponent(() => import('./agent/SaveAgentDialog.vue'))
const SaveAgentDialog = saveDialogLoader.component
const saveDialog = ref<InstanceType<typeof SaveAgentDialogType>>()
const saveSnapshot = shallowRef<SaveTargetSnapshot | null>(null)
const saveTargetDeleted = computed(() => {
  const targetId = saveSnapshot.value?.targetId
  return !!targetId && !agentStore.agents.some((a) => a.id === targetId)
})
const saving = ref(false)
const saveError = ref('')
// Where what is being written would go. The default channel is named only once the
// user has channels of their own (enabled, keyed and bound, as a request resolves them).
const composerKey = () => props.draftKey ?? props.conversationId
const composerDraft = ref({ key: composerKey(), present: false })
const hasDraft = computed(
  () => composerDraft.value.key === composerKey() && composerDraft.value.present
)
const handleDraft = (present: boolean) => {
  composerDraft.value = { key: composerKey(), present }
}
const providers = useProviderStore()
const {
  route,
  checking,
  refresh: refreshRoute,
} = useModelRoute(
  () => draft.value.model,
  () => hasDraft.value,
  () => providers.providers.some((p) => p.enabled && p.hasApiKey && p.bindings.length > 0),
  () => props.conversation?.sessionId || props.conversationId || undefined
)
watch(
  () => props.isRunning || props.isStreaming,
  (busy, wasBusy) => {
    if (wasBusy && !busy && hasDraft.value) void refreshRoute()
  }
)
const draftRoute = computed(() => (hasDraft.value ? route.value : null))
const supportedThinking = useModelThinking(() => draft.value.model)
const routeChecking = computed(() => hasDraft.value && checking.value)
// What the responder pill shows over itself. A cached model list stands in while the
// catalog refreshes or fails to, so only an empty one holds the pill.
const responderState = computed(() => {
  const noCatalog = !models.value.length
  if (configurationLoading.value || (noCatalog && catalog.syncing)) return 'loading'
  if (loadError.value || (noCatalog && catalog.loadFailed)) return 'failed'
  return undefined
})
// Sending waits for the configuration and for a model still in the catalog.
const blocked = computed(
  () => !ready.value || !models.value.some((m) => m.id === draft.value.model)
)
// Non-blocking notice when switching presets, modes, or editing draft instructions on a
// branch with history will diverge from the active epoch's instructions and rebuild cache.
// Hidden while a view (a map node, an edit or a retry) shows over the branch, because the
// next send will fork a new branch.
const activeContextState = computed(() => {
  const id = props.conversationId
  if (!id || chatStore.showsView(id)) return undefined
  return chatStore.contextStates[id]
})
const draftInstructionsHash = computed(() => sha256Hex(effectiveInstruction.value))
const cacheRebuildNotice = computed<HeaderNotice | null>(() =>
  resolveCacheRebuildNotice({
    ready: ready.value,
    messages: props.messages,
    activeInstructionsHash: activeContextState.value?.instructionsHash ?? '',
    draftInstructionsHash: draftInstructionsHash.value,
    activeEpochHasMemory: Boolean(activeContextState.value?.epochHasMemory),
    draftMode: mode.value,
  })
)
const capabilities = useCapabilitiesStore()
const machines = useMachineStore()
const draftEnvLocked = ref<boolean | null>(null)
const isNewConversation = computed(() => {
  const id = props.conversationId
  return !id || isEphemeralConversationId(id)
})
const presetLocked = computed(() => activeSaved.value?.envPolicy === 'isolated')
const effectiveEnvLocked = computed(() =>
  isNewConversation.value
    ? (draftEnvLocked.value ?? presetLocked.value)
    : machines.isEnvLocked(props.conversationId)
)
const lockUnavailableNotice = computed<HeaderNotice | null>(() =>
  presetLocked.value &&
  isNewConversation.value &&
  capabilities.loaded &&
  capabilities.sandboxes.length === 0
    ? { kind: 'warning', message: t('chatUi.card.lockedEnvNeedsSandbox') }
    : null
)
function handleToggleEnvLock(locked: boolean) {
  if (isNewConversation.value) draftEnvLocked.value = locked
}
const headerNotice = computed<HeaderNotice | null>(() =>
  mapOpen.value && mapError.value
    ? { kind: 'error', message: mapError.value }
    : (lockUnavailableNotice.value ?? cacheRebuildNotice.value)
)
function retryConfiguration() {
  if (loadError.value) load()
  if (!models.value.length && catalog.loadFailed) catalog.loadFromApi()
}
// What failed while the server was unreachable loads again once it is back.
watch(
  () => props.connected,
  (connected) => connected && retryConfiguration()
)
// The window and effective compaction threshold of the model the next request goes to.
const activeCatalogModel = computed(() => models.value.find((m) => m.id === draft.value.model))
const contextWindow = computed(() => activeCatalogModel.value?.contextWindow)
const compactionThreshold = computed(
  () => activeCatalogModel.value?.effectiveCompactionThreshold || undefined
)
onMounted(() => {
  void load()
  void capabilities.load()
})
// Reopening a conversation hydrates its server branch selection (falling back to the last run's
// model/agent for legacy branches), while draft-to-branch sends keep the active session.
const { beginCommit } = useCardAgentLifecycle({
  ready,
  configurationActive: () => props.configurationActive,
  conversation: () => props.conversation,
  conversationId: () => props.conversationId,
  draftKey: () => props.draftKey,
  messages: () => props.messages,
  newSession,
  resume,
  bindBranch,
  onBeginCommit: beginSessionCommit,
  onReset: () => {
    draftEnvLocked.value = null
    saveSnapshot.value = null
    saveDialog.value?.close()
  },
})
// Before the first reply there is no history to show; in Agent mode the title already names the
// form the conversation is about to take.
const pendingAvatars = computed(() =>
  mode.value === 'agent' ? [{ type: 'agent' as const, id: 'agent' }] : []
)
function canSend() {
  return !blocked.value
}
function run<T extends object>(payload: T) {
  beginCommit()
  return { ...payload, selection: settings() }
}
function send(payload: { text: string; attachments?: ImageAttachment[] }) {
  if (payload.text.trim() === '/compact' && !payload.attachments?.length) {
    void compactContext(false)
    return
  }
  if (canSend()) {
    const lockFields = isNewConversation.value
      ? effectiveEnvLocked.value
        ? { envPolicy: 'isolated' as const, lockEnv: true }
        : draftEnvLocked.value === false || presetLocked.value
          ? { lockEnv: false }
          : {}
      : {}
    emit('send', {
      ...run(payload),
      ...lockFields,
    })
  }
}
function regenerate(payload: { messageId: string }) {
  if (canSend()) emit('regenerate', run({ messageId: payload.messageId }))
}
function continueRun(options: ContinueOptions = {}) {
  if (canSend()) emit('continue', run(options))
}
const hasCompactableTurn = computed(() => {
  const msgs = props.messages
  const start = msgs.findIndex((m) => m.compactedAbove)
  // A partial page cannot rule out older turns before the first visible message.
  const id = props.conversationId
  if (start < 0 && id && chatStore.hasMoreMessages[id] && !chatStore.showsView(id)) return true
  const startSource = start >= 0 ? (msgs[start]?.sourceMessageId ?? msgs[start]?.id) : undefined
  const slice = start >= 0 ? msgs.slice(start + 1) : msgs
  return slice.some(
    (m) =>
      m.role === 'assistant' &&
      m.status !== 'streaming' &&
      m.status !== 'error' &&
      !m.hidden &&
      !m.superseded &&
      (!startSource || (m.sourceMessageId ?? m.id) !== startSource)
  )
})
const canCompact = computed(
  () =>
    !!props.conversationId &&
    !props.isRunning &&
    !props.isStreaming &&
    !isPureImageModel(activeCatalogModel.value) &&
    hasCompactableTurn.value
)
const compacting = computed(() => {
  const convId = props.conversationId
  if (!convId || !props.isRunning) return false
  return chatStore.runTiming(convId)?.phase === 'compacting'
})
const chatActions = injectChatActions()
async function compactContext(fromPanel = false) {
  if (!props.conversationId) {
    showTopNotice(t('chatUi.card.compactNewChat'), 'error')
    return
  }
  if (props.isRunning || props.isStreaming) {
    showTopNotice(t('chatUi.card.compactWhileStreaming'), 'error')
    return
  }
  if (isPureImageModel(activeCatalogModel.value)) {
    showTopNotice(t('chatUi.card.compactImageUnsupported'), 'error')
    return
  }
  if (!hasCompactableTurn.value) {
    showTopNotice(t('chatUi.card.compactNoHistory'), 'error')
    return
  }
  if (fromPanel) panelOpen.value = false
  if (!chatActions) return
  beginCommit()
  const res = await chatActions.compactRun(props.conversationId, settings())
  if (!res.ok && res.error) {
    showTopNotice(res.error, 'error')
  }
}
function edit(payload: { messageId: string; text: string; attachments?: ImageAttachment[] }) {
  if (canSend()) emit('edit-message', run(payload))
}
async function openSave() {
  saveError.value = ''
  const snapshot = captureSaveSnapshot()
  saveSnapshot.value = snapshot
  await saveDialogLoader.load()
  await nextTick()
  if (saveSnapshot.value === snapshot) saveDialog.value?.open(snapshot)
}
function formatSaveError(err: unknown): string {
  const conflict = agentConflictMessage(err)
  if (conflict) return conflict
  if (isApiClientError(err) && (err.status === 404 || err.code === 'preset_not_found')) {
    return t('chat.agent.deletedCannotUpdate')
  }
  return err instanceof Error ? err.message : t('chatUi.card.saveFailedRetry')
}
async function saveCurrent(name: string, update: boolean) {
  saving.value = true
  saveError.value = ''
  try {
    await save(name, update, saveSnapshot.value ?? undefined)
    saving.value = false
    saveSnapshot.value = null
    saveDialog.value?.close()
  } catch (e) {
    saveError.value = formatSaveError(e)
  } finally {
    saving.value = false
  }
}
const panelOpen = ref(false)
const thinkingOpen = ref(false)
const imageParamsOpen = ref(false)
watch(thinkingOpen, (open) => {
  if (open) {
    imageParamsOpen.value = false
    quotePanelOpen.value = false
  }
})
watch(imageParamsOpen, (open) => {
  if (open) {
    thinkingOpen.value = false
    quotePanelOpen.value = false
  }
})
watch(quotePanelOpen, (open) => {
  if (open) {
    thinkingOpen.value = false
    imageParamsOpen.value = false
  }
})
watch([mode, () => draft.value.model], () => {
  thinkingOpen.value = false
  imageParamsOpen.value = false
  quotePanelOpen.value = false
})
const usage = computed(() => {
  const id = props.conversationId
  const prefix = id && !chatStore.showsView(id) ? chatStore.usageBefore[id] : undefined
  return summarizeUsage(props.messages, contextWindow.value, compactionThreshold.value, prefix)
})
// The branch's background tasks and sub-agents; the tool cards below read the same list.
const resources = useSessionResources({
  conversationId: toRef(props, 'conversationId'),
  conversation: toRef(props, 'conversation'),
  messages: toRef(props, 'messages'),
  open: panelOpen,
})
const sessionFiles = useSessionFiles({
  conversationId: toRef(props, 'conversationId'),
  conversation: toRef(props, 'conversation'),
  messagesCount: computed(() => props.messages.length),
  open: panelOpen,
})
// ChatCard knows what it would share (hidden turns are not).
const canShare = computed(() => !!card.value?.canShare())
function shareFromPanel() {
  panelOpen.value = false
  card.value?.startShare()
}
function saveFromPanel() {
  panelOpen.value = false
  openSave()
}
function openFromPanel(item: SessionResource) {
  panelOpen.value = false
  resources.open(item)
}
function openFileFromPanel(file: SessionFileRow) {
  panelOpen.value = false
  sessionFiles.openFile(file)
}
// The menu's settings entry and the panel's 管理 open the page of what is in use.
const entry = computed(() =>
  settingsEntry({
    mode: mode.value,
    agent: activeSaved.value,
    model: draft.value.model,
    models: models.value,
  })
)
const openSettings = () => emit('open-settings', entry.value.section, ...entry.value.sub)
function manageFromPanel() {
  panelOpen.value = false
  openSettings()
}
</script>
<template>
  <div class="session-host" :style="{ '--header-clear': chatHeaderClear(props.fullBleed) }">
    <div
      ref="surface"
      class="conversation-map-host"
      :class="{ 'has-map': mapOpen, 'composer-hidden': !composerVisible }"
    >
      <ChatCard
        ref="card"
        :interaction-blocked="mapOpen"
        :session-id="props.conversation?.sessionId"
        v-bind="{
          ...props,
          conversation: undefined,
          configurationActive: undefined,
          connected: undefined,
          ...$attrs,
        }"
        :send-disabled="blocked"
        :conversation-title="conversationTitle || t('chat.untitled')"
        :pending-avatars="pendingAvatars"
        :usage="usage"
        :route="draftRoute"
        :route-checking="routeChecking"
        :composer-placeholder="composerImage.placeholder.value"
        :composer-limits="composerImage.limits.value"
        :active-model="draft.model"
        :active-mode="mode"
        :header-notice="headerNotice"
        @draft="handleDraft"
        @attachments-count="composerImage.attachmentCount.value = $event"
        @send="send"
        @regenerate="regenerate"
        @continue="continueRun"
        @open-settings="emit('open-settings', $event)"
        @edit-message="edit"
        @switch-branch="emit('switch-branch', $event)"
        @stop="emit('stop')"
        @back="emit('back')"
      >
        <template #header-actions>
          <SubagentParentLink :conversation="conversation" />
          <button
            v-if="conversationId && (messages.length || tree.nodes.length)"
            type="button"
            data-map-toggle
            class="workspace-island header-island-btn"
            :class="mapTarget ? 'header-island-btn-collapse' : 'header-island-btn-icon'"
            :disabled="mapLoading"
            :aria-expanded="mapTarget"
            :aria-label="mapTarget ? t('chatUi.map.backToChat') : t('chatUi.map.title')"
            :title="mapError || t('chatUi.map.title')"
            @click="toggleMap"
          >
            <Loader2 v-if="mapLoading" :size="18" class="animate-spin" /><MapPinned
              v-else
              :size="18"
            />
            <!-- Icon only, like the buttons beside it; words only for the way back. -->
            <span v-if="mapTarget">{{ t('chatUi.map.backToChat') }}</span>
          </button>
          <SessionCapsule
            :active="configurationActive"
            :conversation-id="conversationId"
            :draft-key="draftKey"
            :running="resources.running.value.length"
            :env-locked="effectiveEnvLocked"
            :open="panelOpen"
            @click.stop="panelOpen = !panelOpen"
          />
        </template>
        <template #overlay>
          <component
            :is="MapView"
            v-if="MapView"
            :key="mapVersion"
            ref="map"
            :nodes="tree.nodes"
            :retry-disabled="!canSend()"
            :active-id="mapActiveId"
            :active-message-id="mapActiveMessageId"
            :live-text="mapLiveText"
            :before-close="prepareMap"
            @visibility="mapOpen = $event"
            @target="setMapTarget"
            @composer="composerVisible = $event"
            @closed="mapClosed"
            @error="showTopNotice($event, 'error')"
          />
        </template>
        <template #empty-state>
          <p class="text-display text-ink">
            {{
              mode === 'agent' ? t('chatUi.card.emptyAgentTitle') : t('chatUi.card.emptyChatTitle')
            }}
          </p>
          <p class="mt-3 text-base text-ink-2">
            {{
              mode === 'agent'
                ? t('chatUi.card.emptyAgentSubtitle')
                : t('chatUi.card.emptyChatSubtitle')
            }}
          </p>
        </template>
        <template #empty-watermark>
          <component :is="mode === 'agent' ? AgentSymbol : MessageSquare" />
        </template>
        <template #composer-toolbar="{ upload, uploadPhotoOnly }">
          <div class="flex items-center min-w-0 gap-1">
            <!-- One gap across the row, as when the model pill sat inside the controls. -->
            <div class="flex items-center min-w-0 gap-1">
              <!-- Outside the disabled fieldset: the veil's retry must stay clickable. -->
              <ComposerResponder
                :model="draft.model"
                :active-id="activeId"
                :current-name="currentName"
                :mode="mode"
                :modified="modified"
                :models="models"
                :instances="instances"
                :state="responderState"
                :settings-label="entry.label"
                @update:model="setField('model', $event)"
                @mode-change="handleModeChange"
                @select="handleSelect"
                @save="openSave"
                @reset="resetCurrent"
                @open-settings="openSettings"
                @retry="retryConfiguration"
              />
              <fieldset class="contents" :disabled="!ready">
                <ThinkingControl
                  v-if="composerImage.showThinking.value"
                  v-model:open="thinkingOpen"
                  :model-value="draft.thinking"
                  :supported="supportedThinking"
                  :model-name="composerImage.activeModel.value?.name"
                  @update:model-value="setField('thinking', $event)"
                />
                <ImageParamsControl
                  v-if="
                    composerImage.showImageParams.value && composerImage.imageCapabilities.value
                  "
                  v-model="currentImageParams"
                  v-model:open="imageParamsOpen"
                  :capabilities="composerImage.imageCapabilities.value"
                  :model-name="composerImage.activeModel.value?.name"
                />
              </fieldset>
            </div>
            <!-- Unified across PC & Mobile: 1-tap local image upload + quote/other-files panel -->
            <button
              type="button"
              data-testid="composer-image-upload-btn"
              class="grid h-7 w-7 shrink-0 place-items-center rounded-full text-ink-2 transition-colors hover:bg-fill-1 hover:text-ink disabled:pointer-events-none disabled:opacity-40"
              :aria-label="t('chatUi.card.uploadImage')"
              :title="
                composerImage.maxImages.value === 0
                  ? t('chatUi.card.modelNoImageUpload')
                  : t('chatUi.card.uploadImage')
              "
              :disabled="composerControlsDisabled || composerImage.maxImages.value === 0"
              @click="uploadPhotoOnly"
            >
              <ImagePlus :size="16" />
            </button>
            <div v-if="canOpenQuotePanel" class="relative shrink-0">
              <button
                type="button"
                data-testid="composer-quote-space-btn"
                class="grid h-7 w-7 shrink-0 place-items-center rounded-full text-ink-2 transition-colors hover:bg-fill-1 hover:text-ink disabled:pointer-events-none disabled:opacity-40"
                :class="quotePanelOpen ? 'bg-fill-1 text-ink' : ''"
                :aria-label="
                  composerImage.allowAnyFile.value
                    ? t('spacePicker.triggerAriaAll')
                    : t('spacePicker.popoverAriaImages')
                "
                :title="
                  composerImage.allowAnyFile.value
                    ? t('spacePicker.popoverAriaAll')
                    : t('spacePicker.triggerTitleImages')
                "
                :aria-expanded="capabilities.cloudSpace ? quotePanelOpen : undefined"
                :disabled="composerControlsDisabled"
                @pointerenter="handleQuoteButtonPrefetch"
                @focus="handleQuoteButtonPrefetch"
                @click="handleQuoteButtonClick(upload)"
              >
                <Paperclip :size="16" />
              </button>
              <Transition name="agent-popover">
                <ComposerSpacePopover
                  v-if="!isMobile && capabilities.cloudSpace && quotePanelOpen"
                  :open="quotePanelOpen"
                  :allow-any-file="composerImage.allowAnyFile.value"
                  :max-images="composerImage.maxImages.value"
                  :selected-file-ids="composerSelectedFileIds"
                  @close="quotePanelOpen = false"
                  @local-file="upload"
                  @pick="handlePickSpaceAttachment"
                  @open-manager="handleOpenFileManagerFromPopover"
                />
              </Transition>
              <ComposerMobileAttachSheet
                v-if="isMobile && capabilities.cloudSpace"
                v-model:open="quotePanelOpen"
                :allow-any-file="composerImage.allowAnyFile.value"
                :max-images="composerImage.maxImages.value"
                :selected-file-ids="composerSelectedFileIds"
                @local-file="upload"
                @pick="handlePickSpaceAttachment"
              />
            </div>
          </div>
        </template>
      </ChatCard>
    </div>
    <SessionPanel
      :draft="draft"
      :usage="usage"
      :can-compact="canCompact"
      :compacting="compacting"
      :running="resources.running.value"
      :ended="resources.ended.value"
      :monitors="resources.monitors.value"
      :files="sessionFiles.files.value"
      :files-loading="sessionFiles.loading.value"
      :files-error="sessionFiles.error.value"
      :can-share="canShare"
      :open="panelOpen"
      :conversation-id="conversationId"
      :draft-key="draftKey"
      :mode="mode"
      :tools="tools"
      :skills="skills"
      :manage-label="entry.short"
      :env-locked="effectiveEnvLocked"
      :preset-locked="presetLocked"
      @close="panelOpen = false"
      @share="shareFromPanel"
      @save="saveFromPanel"
      @manage="manageFromPanel"
      @compact="compactContext(true)"
      @stop="resources.stop"
      @cancel-monitor="resources.cancelMonitor"
      @open="openFromPanel"
      @open-file="openFileFromPanel"
      @retry-files="sessionFiles.refresh"
      @update-tools="setField('tools', $event)"
      @update-skills="setField('skills', $event)"
      @toggle-lock="handleToggleEnvLock"
    />
  </div>
  <component
    :is="SaveAgentDialog"
    v-if="SaveAgentDialog"
    ref="saveDialog"
    :target-deleted="saveTargetDeleted"
    :models="models"
    :tools="tools"
    :saving="saving"
    :error="saveError"
    @save="saveCurrent"
    @close="saveSnapshot = null"
  />
</template>

<style scoped src="./conversationMapHost.css"></style>

<style scoped>
.session-host {
  position: relative;
  display: flex;
  width: 100%;
  height: 100%;
  min-height: 0;
}
.session-host > .conversation-map-host {
  flex: 1;
  min-width: 0;
}
</style>
