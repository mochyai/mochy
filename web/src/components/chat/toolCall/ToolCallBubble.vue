<script setup lang="ts">
import SandboxAccessNotice from '@/components/environments/SandboxAccessNotice.vue'
import {
  toolCallDisplayStatus,
  toolCallIndicatorStatus,
  type ToolCallIndicatorStatus,
} from '@/features/chat/utils/toolCallDisplayStatus'
import { computed, ref, shallowRef, watch, useId } from 'vue'
import { useRouter } from 'vue-router'
import ToolCallDetailsTransition from './ToolCallDetailsTransition.vue'
import { useBubbleResizeMotion } from '../useBubbleResizeMotion'
import { useToolGateReveal } from './useToolGateReveal'
import { useAskUserCard } from '@/features/chat/composables/useAskUserCard'
import { storeToRefs } from 'pinia'
import ToolCallHeader from './ToolCallHeader.vue'
import AgentSymbol from '../AgentSymbol.vue'
import {
  ArrowRight,
  ArrowUpRight,
  BookOpenText,
  LayoutList,
  CloudDownload,
  CloudUpload,
  Copy,
  Eye,
  FilePlus2,
  FileText,
  FolderSearch,
  FolderTree,
  Globe,
  Cloud,
  Image,
  Keyboard,
  Laptop,
  Layers,
  Link,
  ListChecks,
  MessageQuestion,
  MessageSquare,
  PencilLine,
  Search,
  Server,
  Square,
  Terminal,
  Trash2,
  Zap,
} from '@/shared/icons'
import type { ToolCallState } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { subagentBranchId } from '../conversationListDisplay'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { parseToolResult } from './toolCallFormat'
import { useDisplaySequence } from '../messageBubble/useDisplaySequence'
import { useRawToolStream } from '../toolStream/useRawToolStream'
import ToolStreamText from '../toolStream/ToolStreamText.vue'
import ToolCallTodoView from './ToolCallTodoView.vue'
import ToolCallCommandView from './ToolCallCommandView.vue'
import ToolCallStdinView from './ToolCallStdinView.vue'
import ToolCallReadView from './ToolCallReadView.vue'
import ToolCallImages from './ToolCallImages.vue'
import ToolCallWriteView from './ToolCallWriteView.vue'
import ToolCallEditView from './ToolCallEditView.vue'
import ToolCallGrepView from './ToolCallGrepView.vue'
import ToolCallGlobView from './ToolCallGlobView.vue'
import ToolCallListView from './ToolCallListView.vue'
import ToolCallWebFetchView from './ToolCallWebFetchView.vue'
import ToolCallWebSearchView from './ToolCallWebSearchView.vue'
import ToolCallCloudSyncView from './ToolCallCloudSyncView.vue'
import ToolCallFileMoveView from './fileTransfer/ToolCallFileMoveView.vue'
import ToolCallEnvironmentView from './ToolCallEnvironmentView.vue'
import ToolCallEnvironmentListView from './ToolCallEnvironmentListView.vue'
import ToolCallPreviewView from './environmentTools/ToolCallPreviewView.vue'
import ToolCallSkillView from './ToolCallSkillView.vue'
import ToolCallCloudObjectView from './ToolCallCloudObjectView.vue'
import ToolCallAskUserView from './ToolCallAskUserView.vue'
import ToolCallGateView from './ToolCallGateView.vue'
import ToolCallAgentView from './ToolCallAgentView.vue'
import ToolCallRawView from './ToolCallRawView.vue'
import ToolCallFileDetails from './ToolCallFileDetails.vue'
import ToolCallSessionDetails from './sessionTools/ToolCallSessionDetails.vue'
import ToolCallMonitorDetails from './monitorTools/ToolCallMonitorDetails.vue'
import ChatImages from '../image/ChatImages.vue'
import ToolCallImageGenView from '../image/ToolCallImageGenView.vue'
import { injectToolImageRepeats, shownToolImages } from '../image/turnToolImageDedup'
import { resolveImageItems } from '@/features/chat/mappers/displayMetadata'
import {
  provideToolInnerFoldExpand,
  useToolAutoDisclosure,
  type ToolAutoDetails,
} from './useToolAutoDisclosure'
import { provideRetainedScope } from '../retainedState'
import ToolOutputNotice from './ToolOutputNotice.vue'
import BackgroundToolStatus from './BackgroundToolStatus.vue'
import {
  backgroundTaskId,
  backgroundTaskLabels,
  useBackgroundTask,
} from '@/features/chat/composables/backgroundTasks'
import { monitorEndLabels } from '@/features/chat/composables/monitors'
import { buildFriendlyToolView, cloudSyncPercent, getToolCallFailure } from './toolCallFriendly'
import { useToolAborted, useUnexecutedLabel } from './useToolAborted'
import ToolCallFailureBar from './toolFailure/ToolCallFailureBar.vue'

const props = defineProps<{
  toolCall: ToolCallState
  expandDetails?: boolean
  autoDetails?: ToolAutoDetails
  // When this tool call shares a bubble with others (merged view), wrap the
  // compact block in its own terminal frame (box-in-box). A lone tool call
  // leaves this false and uses the bubble surface directly.
  framed?: boolean
  animateInitialFileList?: boolean
}>()

provideRetainedScope(`tc:${props.toolCall.id}`)
provideToolInnerFoldExpand(() => !!props.expandDetails)
const { toolCallCompact } = storeToRefs(usePreferenceStore())

const displayStatus = computed(() => toolCallDisplayStatus(props.toolCall))
const aborted = useToolAborted(() => [props.toolCall])
const unexecutedLabel = useUnexecutedLabel(() => [props.toolCall])

const sequence = useDisplaySequence()
const fastForward = () => sequence?.tool(props.toolCall.id).fastForward === true
const {
  parsedArgs,
  parsedResult,
  hasArgs,
  hasResult,
  blockArgs,
  argsStreaming,
  displayInlineArgs,
  displayOutput,
  argsComplete,
} = useRawToolStream(() => props.toolCall, { fastForward })
const taskId = computed(() => backgroundTaskId(props.toolCall))
// A backgrounded call keeps its own view; its state is the task's, not the receipt's.
const backgroundTask = useBackgroundTask(() => taskId.value)
// A server-written prompt (e.g. mount approval on use_environment) gates the
// call: the gate opens under the call's own view (useToolGateReveal), and its
// text comes only from the server event, never from the model's arguments.
const gatePrompt = computed(() => props.toolCall.meta?.askUser?.prompt)
// One prompt protocol (presence, countdown, answer) per call, owned here so it
// starts when the prompt arrives and survives a handoff. The views only render it.
const askUserCard = useAskUserCard({
  toolCallId: computed(() => props.toolCall.id),
  askUser: computed(() => props.toolCall.meta?.askUser),
})
// A decided gate ends the call's open phase: it folds together with the gate,
// instead of the result reopening it until a successor arrives.
const detailsMode = computed(() =>
  props.autoDetails === 'expanded' && gatePrompt.value && !askUserCard.pending.value
    ? 'collapsed'
    : props.autoDetails
)
const {
  expanded: detailsExpanded,
  visible: autoDetailsVisible,
  toggle: toggleAutoDetails,
  managed: autoDetailsManaged,
  liveContent,
  afterLeave: afterDetailsLeave,
} = useToolAutoDisclosure(() => detailsMode.value)
const toolRoot = ref<HTMLElement | null>(null)
const { showGate } = useToolGateReveal(
  () => !!gatePrompt.value,
  () => props.toolCall.meta?.askUser?.status === 'pending',
  argsComplete
)
// Merged calls frame each call; a gated one's frame holds the call and its gate.
const gateFramed = computed(() => !!props.framed && !!gatePrompt.value)
const viewFramed = computed(() => !!props.framed && !gatePrompt.value)
const resolvedFriendlyView = computed(() =>
  taskId.value
    ? // The result is only the receipt and progress stopped at the handoff; the real
      // output reaches the model in a task notification. Show the input alone.
      buildFriendlyToolView(props.toolCall.name, parsedArgs.value, undefined)
    : buildFriendlyToolView(
        props.toolCall.name,
        parsedArgs.value,
        props.toolCall.meta?.toolOutput
          ? parseToolResult(props.toolCall.meta.toolOutput.preview)
          : parsedResult.value,
        {
          status: displayStatus.value,
          resultAvailable: props.toolCall.result !== undefined,
          errorAvailable: !!props.toolCall.error,
          webFetchMeta: props.toolCall.meta?.webFetch,
          progress: props.toolCall.meta?.progress,
          subagentMeta: props.toolCall.meta?.subagent,
          gated: !!gatePrompt.value,
          imageGenMeta: props.toolCall.meta?.imageGen,
          todoMeta: props.toolCall.meta?.todo,
        }
      )
)
// A malformed final result must not unmount the outgoing friendly content mid-fold.
const lastFriendlyView = shallowRef(resolvedFriendlyView.value)
watch(resolvedFriendlyView, (view) => {
  if (view) lastFriendlyView.value = view
})
const friendlyView = computed(
  () => resolvedFriendlyView.value ?? (liveContent.value ? lastFriendlyView.value : null)
)
const todoView = computed(() =>
  friendlyView.value?.kind === 'todo-write' ? friendlyView.value : null
)
const commandView = computed(() =>
  friendlyView.value?.kind === 'command' ? friendlyView.value : null
)
const stdinView = computed(() => (friendlyView.value?.kind === 'stdin' ? friendlyView.value : null))
const readView = computed(() => (friendlyView.value?.kind === 'read' ? friendlyView.value : null))
const writeView = computed(() => (friendlyView.value?.kind === 'write' ? friendlyView.value : null))
const editView = computed(() => (friendlyView.value?.kind === 'edit' ? friendlyView.value : null))
const grepView = computed(() => (friendlyView.value?.kind === 'grep' ? friendlyView.value : null))
const globView = computed(() => (friendlyView.value?.kind === 'glob' ? friendlyView.value : null))
const listView = computed(() => (friendlyView.value?.kind === 'list' ? friendlyView.value : null))
const webFetchView = computed(() =>
  friendlyView.value?.kind === 'web-fetch' ? friendlyView.value : null
)
const webSearchView = computed(() =>
  friendlyView.value?.kind === 'web-search' ? friendlyView.value : null
)
const cloudSyncView = computed(() =>
  friendlyView.value?.kind === 'cloud-sync' ? friendlyView.value : null
)
const fileMoveView = computed(() =>
  friendlyView.value?.kind === 'file-move' ? friendlyView.value : null
)
const fileDeleteView = computed(() =>
  friendlyView.value?.kind === 'file-delete' ? friendlyView.value : null
)
const environmentView = computed(() =>
  friendlyView.value?.kind === 'environment' ? friendlyView.value : null
)
const machineStore = useMachineStore()
// Before the result names it, a machine target is named from the paired machine list.
const environmentLabel = computed(() => {
  const env = environmentView.value
  if (!env) return ''
  const paired = env.isMachine
    ? machineStore.machines.find((m) => m.id === env.environmentId)?.name
    : ''
  return env.info?.name || paired || env.environmentId
})
const environmentListView = computed(() =>
  friendlyView.value?.kind === 'environment-list' ? friendlyView.value : null
)
const previewView = computed(() =>
  friendlyView.value?.kind === 'preview' ? friendlyView.value : null
)
const skillView = computed(() => (friendlyView.value?.kind === 'skill' ? friendlyView.value : null))
const cloudObjectView = computed(() =>
  friendlyView.value?.kind === 'cloud-object' ? friendlyView.value : null
)
const taskStopView = computed(() =>
  friendlyView.value?.kind === 'task-stop' ? friendlyView.value : null
)
// The stopped task by its tool and outcome; only its id is known before the result. A
// monitor that is not 已取消 had already ended, and says so, lest its reason (失败) read
// as the stop's. A background task's unknown status shows as it came.
const taskStopLabel = computed(() => {
  const stop = taskStopView.value
  if (!stop) return ''
  if (!stop.status) return stop.shortId
  return [stop.tool, taskStopStatus(stop)].filter(Boolean).join(' · ')
})
function taskStopStatus(stop: { tool: string; status: string; cancelRequested: boolean }) {
  if (stop.tool === 'Monitor') {
    const reason = (monitorEndLabels as Record<string, string>)[stop.status] ?? stop.status
    return stop.status === 'cancelled' ? reason : `已结束（${reason}）`
  }
  if (stop.status === 'running' && stop.cancelRequested) return '正在停止'
  return (backgroundTaskLabels as Record<string, string>)[stop.status] ?? stop.status
}
// Never for a server prompt: its wording renders only in the gate.
const askUserView = computed(() =>
  friendlyView.value?.kind === 'ask-user' && !gatePrompt.value ? friendlyView.value : null
)
// A pending question must stay visible: it is waiting on the user.
const askUserPending = computed(
  () => !!askUserView.value && props.toolCall.meta?.askUser?.status === 'pending'
)
const agentView = computed(() => (friendlyView.value?.kind === 'agent' ? friendlyView.value : null))
const sessionView = computed(() =>
  friendlyView.value?.kind === 'session' ? friendlyView.value : null
)
const monitorView = computed(() =>
  friendlyView.value?.kind === 'monitor' ? friendlyView.value : null
)
// Session and Monitor views share one shape: a header context and outcome over rows.
const listingView = computed(() => sessionView.value ?? monitorView.value)
const imageGenView = computed(() =>
  friendlyView.value?.kind === 'image-gen' ? friendlyView.value : null
)
const toolImageItems = computed(() =>
  resolveImageItems(props.toolCall.images, props.toolCall.imageItems)
)
// Pictures an earlier tool of the turn shows stay out of the inline thumbnails; the
// details and the count still hold every one.
const imageRepeats = injectToolImageRepeats()
const shownToolImageItems = computed(() =>
  shownToolImages(toolImageItems.value, imageRepeats.value.get(props.toolCall.id))
)
const repeatedImageCount = computed(
  () => toolImageItems.value.length - shownToolImageItems.value.length
)
// A background failure belongs to this task; its original result is only a receipt.
const backgroundError = computed(() => backgroundTask.task.value?.failure_reason || '')
const failureText = computed(
  () => backgroundError.value || getToolCallFailure(props.toolCall, parsedResult.value)
)
const headerStatus = computed<ToolCallIndicatorStatus>(() => {
  if (taskId.value) {
    if (backgroundTask.running.value) return 'running'
    return backgroundTask.task.value?.status === 'completed' ? 'done' : 'error'
  }
  return toolCallIndicatorStatus(props.toolCall, failureText.value)
})
const toolOutputBadge = computed(() => {
  const output = props.toolCall.meta?.toolOutput
  if (!output) return null
  if (output.path && output.environment_id && !output.error) {
    return { label: '已转存', warn: false }
  }
  return { label: '转存失败', warn: true }
})
const detailsId = useId()
// A backgrounded search has only its query, already in the header, unless it limits domains.
const webSearchHasDetails = computed(() => {
  const search = webSearchView.value
  if (!search) return false
  return !taskId.value || search.allowedDomains.length + search.blockedDomains.length > 0
})
const hasBodyDetails = computed(
  () =>
    !!(
      props.toolCall.meta?.toolOutput ||
      (props.autoDetails !== undefined && (readView.value || writeView.value || editView.value)) ||
      (readView.value && repeatedImageCount.value > 0) ||
      listingView.value?.rows.length ||
      todoView.value ||
      commandView.value ||
      stdinView.value ||
      grepView.value ||
      globView.value ||
      listView.value ||
      webFetchView.value ||
      webSearchHasDetails.value ||
      cloudSyncView.value ||
      fileMoveView.value ||
      environmentView.value?.info ||
      environmentListView.value?.hasResult ||
      skillView.value?.hasBundle ||
      (cloudObjectView.value?.hasResult && cloudObjectView.value.action !== 'delete') ||
      askUserView.value ||
      agentView.value ||
      (imageGenView.value &&
        (imageGenView.value.prompt ||
          imageGenView.value.revisedPrompt ||
          imageGenView.value.params ||
          imageGenView.value.referenceImages.length > 0))
    )
)
const hasDetails = computed(() => !!(failureText.value || hasBodyDetails.value))
const canToggleDetails = computed(
  () =>
    hasDetails.value &&
    !props.expandDetails &&
    detailsMode.value !== 'expanded' &&
    !askUserPending.value
)
const detailsVisible = computed(
  () => props.expandDetails || autoDetailsVisible.value || askUserPending.value
)
// Without a mounted details transition, collapsing finishes immediately so liveContent clears.
watch(
  [detailsVisible, hasBodyDetails],
  ([visible, hasBody]) => {
    if (!visible && !hasBody) afterDetailsLeave()
  },
  { immediate: true, flush: 'sync' }
)
// The file's content is open in place (tap to expand if folded): no hover preview.
const fileDetailsOpen = computed(() => detailsVisible.value && autoDetailsManaged.value)
const isSingleLine = computed(
  () =>
    (!hasDetails.value || !detailsVisible.value) &&
    !failureText.value &&
    !previewView.value?.previewId &&
    !previewView.value?.previews?.length &&
    !(imageGenView.value && (toolImageItems.value.length > 0 || displayStatus.value === 'running'))
)
const detailsInFlow = computed(() => autoDetailsManaged.value || !!imageGenView.value)
useBubbleResizeMotion(toolRoot, [
  () => showGate.value,
  // The gate collapses to one line once answered.
  () => showGate.value && askUserCard.pending.value,
  () => (!detailsInFlow.value ? detailsVisible.value : undefined),
])
const toggleDetails = () => {
  if (canToggleDetails.value) toggleAutoDetails()
}
watch(
  () => props.toolCall.id,
  () => {
    detailsExpanded.value = false
  }
)
// Leave the answered card open so the settled choices stay in view.
watch(
  askUserPending,
  (pending) => {
    if (pending) detailsExpanded.value = true
  },
  { immediate: true }
)
const headerInlineQuery = computed(
  () =>
    listingView.value?.context ||
    commandView.value?.description ||
    commandView.value?.command ||
    stdinView.value?.shortId ||
    webSearchView.value?.query.trim() ||
    grepView.value?.pattern ||
    globView.value?.pattern ||
    listView.value?.path ||
    webFetchView.value?.url ||
    (cloudSyncView.value?.direction === 'copy'
      ? [cloudSyncView.value.source, cloudSyncView.value.target].filter(Boolean).join(' → ')
      : cloudSyncView.value?.source) ||
    (fileMoveView.value
      ? [fileMoveView.value.source, fileMoveView.value.target].filter(Boolean).join(' → ')
      : '') ||
    fileDeleteView.value?.displayPath ||
    environmentLabel.value ||
    environmentListView.value?.environmentId ||
    (environmentListView.value?.allSessions ? '全部会话' : '') ||
    (previewView.value
      ? previewView.value.title || (previewView.value.port ? `:${previewView.value.port}` : '')
      : '') ||
    skillView.value?.name ||
    cloudObjectView.value?.path ||
    taskStopLabel.value ||
    (askUserView.value?.questions.length === 1 ? askUserView.value.questions[0]?.question : '') ||
    agentView.value?.description ||
    imageGenView.value?.modelName ||
    imageGenView.value?.prompt ||
    ''
)
const headerScopeBadge = computed(
  () =>
    cloudSyncView.value?.scopeBadge ||
    fileMoveView.value?.scopeBadge ||
    fileDeleteView.value?.scopeBadge ||
    cloudObjectView.value?.scopeBadge ||
    ''
)
const headerDeleteCount = computed(() => {
  const del = fileDeleteView.value
  if (!del || !del.hasResult || (!del.isDir && del.deletedCount <= 1)) return ''
  return del.deletedCount > 0 ? `${del.deletedCount} 个文件` : ''
})
const headerProgress = computed(() => {
  if (displayStatus.value !== 'running') return null
  return cloudSyncPercent(cloudSyncView.value?.progress)
})
const AGENT_ENDINGS: Record<string, string> = {
  max_iterations: '达到步数上限',
  cancelled: '已取消',
  error: '出错',
}
// While running: the step in progress, one past the rounds ended. In the background
// they come from its task, the call's own progress having stopped at the handoff.
// Once ended: the tool call succeeds even when its sub-agent did not, so the header says so.
const headerAgentRound = computed(() => {
  const agent = agentView.value
  if (!agent) return ''
  if (taskId.value)
    return backgroundTask.running.value
      ? `第 ${(backgroundTask.task.value?.rounds ?? 0) + 1} 步`
      : ''
  if (displayStatus.value === 'running') return `第 ${agent.round + 1} 步`
  return AGENT_ENDINGS[agent.status] ?? ''
})
const headerAgentWarn = computed(() => !!agentView.value && agentView.value.status in AGENT_ENDINGS)
const router = useRouter()
const { conversations, activeConversationId, activities } = storeToRefs(useChatStore())
const agentChild = computed(() => {
  if (!agentView.value) return ''
  const treeId = conversations.value.find((c) => c.id === activeConversationId.value)?.treeId
  return subagentBranchId(
    { id: props.toolCall.id, treeId, continuedSessionId: agentView.value.continuedSessionId },
    conversations.value
  )
})
// The old call's result stays fixed; the session and current task describe later work.
const agentContinuation = computed(() => {
  const child = agentChild.value
  if (props.toolCall.status === 'running') return ''
  const current = backgroundTask.context?.tasks.value.find(
    (task) => task.session_id === child && task.tool === 'Agent' && task.status === 'running'
  )
  if (current && current.id !== taskId.value) return '子代理继续运行中'
  const activity = activities.value[child]
  if (activity?.running && !backgroundTask.running.value) return '子代理继续运行中'
  return agentView.value?.backgroundWorkPending ? '本轮结束时仍有后台工作' : ''
})
const openAgentChild = () => {
  if (agentChild.value) void router.push({ name: 'conversation', params: { id: agentChild.value } })
}
</script>

<template>
  <div ref="toolRoot" :class="{ 'tool-term': gateFramed }">
    <template v-if="friendlyView">
      <div
        class="tool-friendly"
        :class="{ 'tool-term': viewFramed, 'tool-friendly--single-line': isSingleLine }"
      >
        <ToolCallHeader
          :status="headerStatus"
          :background="!!taskId"
          :aborted="aborted"
          :unexecuted-label="unexecutedLabel"
          :can-toggle-details="canToggleDetails"
          :expanded="detailsVisible"
          :details-id="detailsId"
          @toggle-details="toggleDetails"
        >
          <ListChecks
            v-if="friendlyView.kind === 'todo-write'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <Terminal
            v-else-if="friendlyView.kind === 'command'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <Square v-else-if="stdinView?.action === 'stop'" class="h-3 w-3 shrink-0 text-primary" />
          <Keyboard
            v-else-if="friendlyView.kind === 'stdin'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <FileText
            v-else-if="friendlyView.kind === 'read'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <FilePlus2
            v-else-if="friendlyView.kind === 'write'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <PencilLine
            v-else-if="friendlyView.kind === 'edit'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <FolderSearch
            v-else-if="friendlyView.kind === 'glob'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <FolderTree
            v-else-if="friendlyView.kind === 'list'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <Globe
            v-else-if="friendlyView.kind === 'web-fetch'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <Copy
            v-else-if="cloudSyncView?.direction === 'copy'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <CloudDownload
            v-else-if="cloudSyncView?.direction === 'pull'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <CloudUpload v-else-if="cloudSyncView" class="h-3 w-3 shrink-0 text-primary" />
          <ArrowRight v-else-if="fileMoveView" class="h-3 w-3 shrink-0 text-primary" />
          <Trash2 v-else-if="fileDeleteView" class="h-3 w-3 shrink-0 text-primary" />
          <Laptop v-else-if="environmentView?.isMachine" class="h-3 w-3 shrink-0 text-primary" />
          <Server v-else-if="environmentView" class="h-3 w-3 shrink-0 text-primary" />
          <Layers v-else-if="environmentListView" class="h-3 w-3 shrink-0 text-primary" />
          <Globe v-else-if="previewView" class="h-3 w-3 shrink-0 text-primary" />
          <Zap v-else-if="skillView" class="h-3 w-3 shrink-0 text-primary" />
          <Link
            v-else-if="cloudObjectView?.action === 'link'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <Trash2
            v-else-if="cloudObjectView?.action === 'delete'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <Cloud v-else-if="cloudObjectView" class="h-3 w-3 shrink-0 text-primary" />
          <Square v-else-if="taskStopView" class="h-3 w-3 shrink-0 text-primary" />
          <MessageQuestion v-else-if="askUserView" class="h-3 w-3 shrink-0 text-primary" />
          <AgentSymbol v-else-if="agentView" :size="12" class="shrink-0 text-primary" />
          <LayoutList
            v-else-if="sessionView?.tool === 'ListSessions'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <BookOpenText
            v-else-if="sessionView?.tool === 'ReadSession'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <MessageSquare
            v-else-if="sessionView?.tool === 'SendMessage'"
            class="h-3 w-3 shrink-0 text-primary"
          />
          <Eye v-else-if="monitorView" class="h-3 w-3 shrink-0 text-primary" />
          <Image v-else-if="imageGenView" class="h-3 w-3 shrink-0 text-primary" />
          <Search v-else class="h-3 w-3 shrink-0 text-primary" />
          <span class="shrink-0 text-xs font-medium leading-tight text-ink">
            {{ friendlyView.displayName }}
          </span>
          <span
            v-if="headerInlineQuery"
            :title="listingView?.context"
            class="min-w-0 flex-1 truncate text-xs leading-tight text-ink-2"
          >
            <ToolStreamText :text="headerInlineQuery" :streaming="argsStreaming" />
          </span>
          <span
            v-if="headerScopeBadge"
            data-testid="tool-scope-badge"
            class="shrink-0 rounded-sm bg-fill-1 px-1.5 py-0.5 text-meta font-medium leading-none text-ink-3"
          >
            {{ headerScopeBadge }}
          </span>
          <span v-if="headerDeleteCount" class="shrink-0 text-meta tabular-nums text-ink-3">
            {{ headerDeleteCount }}
          </span>
          <span v-if="listingView?.outcome" class="shrink-0 text-meta tabular-nums text-ink-3">
            {{ listingView.outcome }}
          </span>
          <span
            v-if="headerProgress !== null"
            class="shrink-0 rounded-sm bg-fill-1 px-1.5 py-0.5 text-meta font-medium tabular-nums leading-none text-ink-2"
          >
            {{ headerProgress }}%
          </span>
          <span
            v-if="headerAgentRound"
            class="shrink-0 rounded-sm px-1.5 py-0.5 text-meta font-medium tabular-nums leading-none"
            :class="
              headerAgentWarn && displayStatus !== 'running'
                ? agentView?.status === 'error'
                  ? 'bg-danger-soft text-danger-ink'
                  : 'bg-warn-soft text-warn-ink'
                : 'bg-fill-1 text-ink-3'
            "
          >
            {{ headerAgentRound }}
          </span>
          <span v-if="agentContinuation" class="text-meta leading-tight text-ink-3">
            {{ agentContinuation }}
          </span>
          <BackgroundToolStatus v-if="taskId" :task-id="taskId" />
          <button
            v-if="agentChild"
            type="button"
            data-open-subagent
            class="tool-header-action shrink-0"
            data-share-ui="true"
            aria-label="打开子会话"
            title="打开子会话"
            @click.stop="openAgentChild"
          >
            <ArrowUpRight class="h-3 w-3" />
          </button>
          <ToolCallReadView
            v-if="readView"
            :read="readView"
            :is-running="displayStatus === 'running'"
            :args-streaming="argsStreaming"
            :images="toolCall.images"
            :has-images="toolImageItems.length > 0"
            :preview-disabled="fileDetailsOpen"
          />
          <ToolCallWriteView
            v-if="writeView"
            :write="writeView"
            :is-running="displayStatus === 'running'"
            :args-streaming="argsStreaming"
            :preview-disabled="fileDetailsOpen"
          />
          <ToolCallEditView
            v-if="editView"
            :edit="editView"
            :is-running="displayStatus === 'running'"
            :args-streaming="argsStreaming"
            variant="inline"
            :preview-disabled="fileDetailsOpen"
          />
          <span
            v-if="toolOutputBadge && !detailsVisible"
            class="shrink-0 rounded-sm px-1.5 py-0.5 text-meta font-medium leading-none"
            :class="toolOutputBadge.warn ? 'bg-warn-soft text-warn-ink' : 'bg-fill-1 text-ink-3'"
          >
            {{ toolOutputBadge.label }}
          </span>
        </ToolCallHeader>
        <ToolCallPreviewView v-if="previewView?.hasResult" :preview="previewView" />
        <ToolCallImages
          v-if="readView && toolImageItems.length"
          :images="shownToolImageItems.map((item) => item.src)"
          :image-items="shownToolImageItems"
          :repeated="repeatedImageCount"
          :label="readView.filePath"
          :conversation-id="activeConversationId"
        />
        <ToolCallFailureBar
          v-if="failureText"
          :id="hasBodyDetails ? undefined : detailsId"
          :text="failureText"
          :expanded="detailsVisible"
          :class="detailsVisible ? 'mt-2' : 'mt-1.5'"
        />
        <ToolCallDetailsTransition
          v-if="hasBodyDetails"
          :flow="detailsInFlow"
          @after-leave="afterDetailsLeave"
        >
          <div v-show="detailsVisible" :id="detailsId" class="tool-details" data-tool-details>
            <ToolCallImages
              v-if="readView && repeatedImageCount > 0"
              data-testid="tool-images-full"
              :images="toolImageItems.map((item) => item.src)"
              :image-items="toolImageItems"
              :label="readView.filePath"
              :conversation-id="activeConversationId"
            />
            <ToolCallFileDetails
              v-if="autoDetailsManaged && (readView || writeView || editView)"
              :view="(readView || writeView || editView)!"
              :args="parsedArgs"
              :args-streaming="argsStreaming"
            />
            <ToolCallSessionDetails
              v-else-if="sessionView"
              :view="sessionView"
              :args-streaming="argsStreaming"
            />
            <ToolCallMonitorDetails
              v-else-if="monitorView"
              :view="monitorView"
              :args-streaming="argsStreaming"
            />
            <ToolCallTodoView
              v-else-if="todoView"
              :todos="todoView.todos"
              :is-streaming="toolCall.status === 'running'"
            />
            <ToolCallCommandView
              v-else-if="commandView"
              :command="commandView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
              :flush-mode="framed ? 'term' : 'bubble'"
            />
            <ToolCallStdinView
              v-else-if="stdinView"
              :stdin="stdinView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
              :flush-mode="framed ? 'term' : 'bubble'"
            />
            <ToolCallGrepView
              v-else-if="grepView"
              :grep="grepView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
              :animate-initial-file-list="animateInitialFileList"
            />
            <ToolCallGlobView
              v-else-if="globView"
              :glob="globView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
              :animate-initial-file-list="animateInitialFileList"
            />
            <ToolCallListView
              v-else-if="listView"
              :list="listView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
              :animate-initial-file-list="animateInitialFileList"
            />
            <ToolCallWebFetchView
              v-else-if="webFetchView"
              :web-fetch="webFetchView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
            />
            <ToolCallWebSearchView
              v-else-if="webSearchView && webSearchHasDetails"
              :web-search="webSearchView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
              :animate-initial-file-list="animateInitialFileList"
            />
            <ToolCallCloudSyncView
              v-else-if="cloudSyncView"
              :sync="cloudSyncView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
            />
            <ToolCallFileMoveView
              v-else-if="fileMoveView"
              :move="fileMoveView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
            />
            <ToolCallEnvironmentView
              v-else-if="environmentView?.info"
              :info="environmentView.info"
            />
            <ToolCallEnvironmentListView
              v-else-if="environmentListView?.hasResult"
              :list="environmentListView"
            />
            <ToolCallSkillView v-else-if="skillView?.hasBundle" :skill="skillView" />
            <ToolCallCloudObjectView
              v-else-if="cloudObjectView?.hasResult && cloudObjectView.action !== 'delete'"
              :object="cloudObjectView"
            />
            <ToolCallAskUserView
              v-else-if="askUserView"
              :view="askUserView"
              :card="askUserCard"
              :args-streaming="argsStreaming"
            />
            <ToolCallAgentView
              v-else-if="agentView"
              :agent="agentView"
              :is-running="displayStatus === 'running'"
              :args-streaming="argsStreaming"
            />
            <ToolCallImageGenView
              v-else-if="imageGenView"
              :view="imageGenView"
              :args-streaming="argsStreaming"
            />
            <ToolOutputNotice v-if="toolCall.meta?.toolOutput" :output="toolCall.meta.toolOutput" />
          </div>
        </ToolCallDetailsTransition>
        <div
          v-if="imageGenView && (toolImageItems.length > 0 || displayStatus === 'running')"
          class="tool-image-gen-images pt-2"
          data-testid="tool-image-gen-images"
        >
          <ChatImages
            :items="shownToolImageItems"
            :generated-count="toolImageItems.length"
            source="tool_gen"
            :is-streaming="displayStatus === 'running'"
            :expect-generating="displayStatus === 'running'"
            :generating-params="imageGenView.params"
            :image-gen="toolCall.meta?.imageGen"
            :conversation-id="activeConversationId"
            :label="imageGenView.modelName || '生成图片'"
          />
        </div>
      </div>
    </template>

    <template v-else>
      <ToolCallHeader
        v-if="autoDetails !== undefined"
        :status="headerStatus"
        :background="!!taskId"
        :aborted="aborted"
        :unexecuted-label="unexecutedLabel"
        :can-toggle-details="detailsMode !== 'expanded' && !expandDetails"
        :expanded="detailsVisible"
        :details-id="detailsId"
        @toggle-details="toggleAutoDetails"
      >
        <Terminal class="h-3 w-3 shrink-0 text-primary" />
        <span class="min-w-0 flex-1 truncate text-xs font-medium">{{ toolCall.name }}</span>
        <span
          v-if="toolOutputBadge && !detailsVisible"
          class="shrink-0 rounded-sm px-1.5 py-0.5 text-meta font-medium leading-none"
          :class="toolOutputBadge.warn ? 'bg-warn-soft text-warn-ink' : 'bg-fill-1 text-ink-3'"
        >
          {{ toolOutputBadge.label }}
        </span>
      </ToolCallHeader>
      <ToolCallFailureBar
        v-if="autoDetails !== undefined && failureText"
        :text="failureText"
        :expanded="detailsVisible"
        :class="detailsVisible ? 'mt-2' : 'mt-1.5'"
      />
      <ToolCallDetailsTransition :flow="autoDetailsManaged" @after-leave="afterDetailsLeave">
        <div
          v-show="autoDetails === undefined || detailsVisible"
          :id="detailsId"
          class="tool-details"
          data-tool-details
        >
          <ToolCallRawView
            :tool-call="toolCall"
            :framed="viewFramed"
            :tool-call-compact="toolCallCompact"
            :status="headerStatus"
            :parsed-args="parsedArgs"
            :parsed-result="parsedResult"
            :has-args="hasArgs"
            :has-result="hasResult"
            :block-args="blockArgs"
            :display-inline-args="displayInlineArgs"
            :display-output="displayOutput"
            :args-complete="argsComplete"
            :args-streaming="argsStreaming"
          />
          <ToolCallFailureBar
            v-if="autoDetails === undefined && failureText"
            :text="failureText"
            expanded
            class="mt-2"
          />
          <ToolOutputNotice v-if="toolCall.meta?.toolOutput" :output="toolCall.meta.toolOutput" />
        </div>
      </ToolCallDetailsTransition>
    </template>
    <Transition name="tool-gate">
      <ToolCallGateView v-if="gatePrompt && showGate" :prompt="gatePrompt" :card="askUserCard" />
    </Transition>
    <SandboxAccessNotice v-if="toolCall.meta?.sandboxLocked" />
  </div>
</template>

<style>
/* Inner frame for merged tool calls; status is carried by the shared header. */
.tool-term {
  border-radius: 8px;
  border: 1px solid var(--edge);
  background: hsl(var(--background));
  padding: 9px 12px;
}

/* Tool-bubble image previews stay compact; clicking opens the full lightbox. */
.tool-image-gen-images {
  --chat-image-box: min(148px, 60cqw);
}

/* The gate opening under its call; the bubble's resize motion grows the height. */
.tool-gate-enter-active {
  transition:
    opacity var(--motion-fade-duration) var(--motion-fade),
    transform var(--motion-layout-duration) var(--motion-layout);
}
.tool-gate-enter-from {
  opacity: 0;
  transform: translateY(4px);
}
@media (prefers-reduced-motion: reduce) {
  .tool-gate-enter-active {
    transition: none;
  }
}
/* divider between the tool's args/result, inside the shared AI bubble */
.tool-term-divider {
  border-top: 1px solid var(--line);
}

/* Blinking caret trailing the args typewriter, shown only while the input is
 * still typing (argsComplete false). The args subtitle is a plain text span (not
 * markdown), so it can't reuse MessageBubble's MdPreview ::after caret — this is
 * a real inline element appended after the last char. Self-contained keyframe so
 * it doesn't couple to the scoped cursor-blink in animations.css. */
.tool-args-cursor {
  display: inline-block;
  width: 2px;
  height: 0.9em;
  margin-left: 1px;
  vertical-align: text-bottom;
  background-color: hsl(var(--muted-foreground) / 0.6);
  animation: tool-args-cursor-blink 1s step-end infinite;
}

@keyframes tool-args-cursor-blink {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0;
  }
}
</style>
