import { locale, t } from '@/shared/i18n'
import type { Conversation, Message, ToolCallState } from '@/features/chat'
import type { ConversationActivity } from '@/features/chat/wire'
import {
  backgroundTaskId,
  backgroundTaskLabels,
  type BackgroundTask,
  type TaskAgent,
} from '@/features/chat/composables/backgroundTasks'
import { liveStatusLabel } from '@/features/chat/utils/conversationMapLayout'
import {
  buildFriendlyToolView,
  type FriendlyAgentView,
  type FriendlyToolView,
} from '../toolCall/toolCallFriendly'
import { parseToolCallPayload } from '../toolCall/toolCallFormat'
import { subagentBranchId } from '../conversationListDisplay'

/** Something the conversation started that runs on its own: a backgrounded tool
 * call, or a sub-agent. */
export interface SessionResource {
  key: string
  kind: 'task' | 'agent'
  title: string
  detail: string
  running: boolean
  /** A stop was asked for and the server has not reported the end yet. */
  stopping: boolean
  /** The background task behind it, to stop. */
  taskId?: string
  activeId?: string
  /** A sub-agent's own conversation, to open (and stop when it runs there). */
  sessionId?: string
}

const clock = (iso: string | undefined) =>
  iso
    ? new Date(iso).toLocaleTimeString(locale.value, {
        hour: '2-digit',
        minute: '2-digit',
        hourCycle: 'h23',
      })
    : ''

function taskResource(
  call: Pick<ToolCallState, 'name'>,
  view: FriendlyToolView | null,
  id: string,
  task?: BackgroundTask
): Omit<SessionResource, 'stopping'> {
  const title =
    (view?.kind === 'command' && (view.description || view.command)) ||
    view?.displayName ||
    call.name
  // Until the list arrives the receipt says it runs.
  const status = task?.status ?? 'running'
  const running = status === 'running'
  const started = clock(task?.started_at)
  return {
    key: `task:${id}`,
    kind: 'task',
    title,
    detail: running
      ? [t('session.panel.bgTask'), started && t('session.panel.startedAt', { time: started })]
          .filter(Boolean)
          .join(' · ')
      : t('session.panel.bgTaskStatus', { status: backgroundTaskLabels[status] }),
    running,
    taskId: id,
  }
}

function agentResource(
  call: Pick<ToolCallState, 'id' | 'status'>,
  view: Pick<FriendlyAgentView, 'description' | 'continuedSessionId'>,
  input: ResourceInput,
  task: BackgroundTask | undefined,
  message?: Message
): Omit<SessionResource, 'stopping'> {
  const sessionId =
    view.continuedSessionId ||
    task?.session_id ||
    input.agents?.find(
      (a) =>
        a.call_id === call.id &&
        (!message?.sessionId || a.parent_session_id === message.sessionId) &&
        (!message?.replyRun || a.parent_run_id === message.replyRun)
    )?.session_id ||
    subagentBranchId(
      { id: call.id, treeId: input.treeId, continuedSessionId: view.continuedSessionId },
      input.conversations
    ) ||
    undefined
  const agent = sessionId ? input.agentsById.get(sessionId) : undefined
  const child = sessionId ? input.children.get(sessionId) : undefined
  const activity = sessionId ? input.activities[sessionId] : undefined
  // Its own run says best; before its branch is listed, the call (or its task) does.
  const running = agent
    ? !!agent.active_id
    : activity
      ? activity.running
      : task
        ? task.status === 'running'
        : call.status === 'running'
  // A foreground continuation stops by branch. A previous background run
  // on this branch may still be in the list, even with a pending cancel.
  const active = agent?.active_id
  const current = active
    ? input.tasksById.get(active)
    : task?.status === 'running' && !activity?.active_run
      ? task
      : undefined
  const ending = activity?.latest_run
    ? liveStatusLabel[activity.latest_run.status]
    : t('session.panel.ended')
  return {
    key: sessionId ? `agent:${sessionId}` : `call:${call.id}`,
    kind: 'agent',
    title: child?.title?.trim() || view.description || t('session.panel.subagent'),
    detail: running
      ? t('session.panel.subagentRunning')
      : t('session.panel.subagentEnded', { status: ending }),
    running,
    activeId: active,
    taskId: running ? current?.id : task?.id,
    sessionId,
  }
}

type ResourceInput = Parameters<typeof sessionResources>[0] & {
  tasksById: Map<string, BackgroundTask>
  agentsById: Map<string, TaskAgent>
  children: Map<string, Conversation>
}

// A call is a sub-agent by its view, else a resource only as a background task.
function callResource(call: ToolCallState, input: ResourceInput, message?: Message) {
  const taskId = backgroundTaskId(call)
  const task = taskId ? input.tasksById.get(taskId) : undefined
  const view = buildFriendlyToolView(call.name, parseToolCallPayload(call, 'args'), undefined)
  return view?.kind === 'agent'
    ? agentResource(call, view, input, task, message)
    : taskId
      ? taskResource(call, view, taskId, task)
      : undefined
}

/** What the branch started in history not loaded yet, oldest first: its tasks and its
 * sub-agents as the server lists them, for calls the loaded messages do not hold. */
function olderResources(input: ResourceInput) {
  const branch = input.branchId
  if (!branch) return []
  const agents = new Map<string, BackgroundTask>()
  const entries: {
    at: number
    resource: Omit<SessionResource, 'stopping'>
  }[] = []
  // The task list is oldest first. A delegated run belongs to its child's
  // session, including a follow-up that did not spawn a new child.
  for (const task of input.tasks) {
    const view = buildFriendlyToolView(task.tool, {}, undefined)
    if (view?.kind === 'agent' && task.session_id) {
      agents.set(task.session_id, task)
    } else if (task.session_id === branch) {
      entries.push({
        at: Date.parse(task.started_at),
        resource: taskResource({ name: task.tool }, view, task.id, task),
      })
    }
  }
  const addChild = (id: string, started: number, description: string) => {
    const task = agents.get(id)
    entries.push({
      at: task ? Date.parse(task.started_at) : started,
      resource: agentResource(
        { id: '', status: 'done' },
        { description, continuedSessionId: id },
        input,
        task
      ),
    })
  }
  for (const agent of input.agentsById.values()) {
    if (agent.parent_session_id === branch) {
      addChild(
        agent.session_id,
        Date.parse(agent.started_at),
        input.children.get(agent.session_id)?.origin?.task ?? ''
      )
    }
  }
  for (const child of input.conversations) {
    const origin = child.origin
    if (
      origin?.kind === 'agent' &&
      origin.parent_session_id === branch &&
      !input.agentsById.has(child.id)
    )
      addChild(child.id, child.updatedAt, origin.task ?? '')
  }
  return entries.sort((a, b) => a.at - b.at).map((e) => e.resource)
}

/** What the open branch started and still holds, newest first: its backgrounded
 * calls and its sub-agents, each once. Read off the branch's own tool calls, so
 * another branch's tasks stay with that branch; the loaded messages may be only the
 * latest page, so what `branchId` started above it comes from the server's lists.
 * `pending` and `failed` are the keys of stops asked for here, and of those that did
 * not go through. */
export function sessionResources(input: {
  messages: readonly Message[]
  tasks: readonly BackgroundTask[]
  agents?: readonly TaskAgent[]
  treeId?: string
  branchId?: string
  conversations: readonly Conversation[]
  activities: Readonly<Record<string, ConversationActivity>>
  pending?: ReadonlySet<string>
  failed?: ReadonlySet<string>
}): SessionResource[] {
  const tasks = new Map(input.tasks.map((task) => [task.id, task]))
  const indexed = {
    ...input,
    tasksById: tasks,
    agentsById: new Map(input.agents?.map((a) => [a.session_id, a])),
    children: new Map(input.conversations.map((c) => [c.id, c])),
  }
  const loaded = input.messages.flatMap(
    (message) => message.tool_calls?.map((call) => callResource(call, indexed, message)) ?? []
  )
  const seen = new Set<string>()
  const out: SessionResource[] = []
  for (const resource of [...olderResources(indexed), ...loaded].reverse()) {
    if (!resource) continue
    const target = resource.activeId ?? resource.key
    // A follow-up call to the same sub-agent is the same resource.
    if (seen.has(resource.key)) continue
    seen.add(resource.key)
    const failed = resource.running && !!input.failed?.has(target)
    out.push({
      ...resource,
      detail: failed ? t('session.panel.stopFailed') : resource.detail,
      stopping:
        resource.running &&
        ((!!resource.taskId && !!tasks.get(resource.taskId)?.cancel_requested_at) ||
          !!input.pending?.has(target)),
    })
  }
  return out
}
