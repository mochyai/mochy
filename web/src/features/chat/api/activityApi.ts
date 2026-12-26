import type {
  ActivityRun,
  BranchActivity,
  Responder,
  RunStop,
  SessionOrigin,
  TreeActivity,
} from '@/features/chat/wire'
import type { PreferenceTopic } from '@/shared/api/preferencesApi'
import {
  chatApiClient,
  getRuntimeApiUrl,
  isAuthEnabled,
  notifyUnauthorized,
} from '@/shared/api/base'
import { requestWithPolicy } from '@/shared/api/request'
import { streamSse } from '@/shared/api/sse'
import { ACTIVITY_PAGE_LIMIT } from '@/features/chat/stores/activityWindow'

export type ActivitySnapshot = Record<string, TreeActivity>
export interface ActivityPage {
  activities: ActivitySnapshot
  nextCursor?: string
}
export interface ActivityUpdate {
  activities: ActivitySnapshot
  snapshot?: boolean
  nextCursor?: string
}
export interface ActivityStreamParams {
  limit?: number
  known?: Record<string, number>
}

interface NativeResponderJSON {
  mode?: string
  model?: string
  upstream?: string
  agent_id?: string
}

interface NativeRunJSON {
  run_id: string
  status: ActivityRun['status']
  final_message_id: number
  stop?: RunStop
}

interface NativeOriginJSON {
  kind: string
  parent_tree_id?: string
  parent_branch_id?: string
  root_tree_id?: string
  depth?: number
  spawned_by_tool_call_id?: string
  spawned_by_agent_id?: string
  spawned_by_agent_name?: string
  task?: string
}

interface NativeItemJSON {
  branch_id: string
  tree_id: string
  title: string
  previous_titles?: string[]
  last_message: string
  pinned: boolean
  created_at?: string
  updated_at: string
  responders?: NativeResponderJSON[]
  origin?: NativeOriginJSON
  group?: string
  primary?: boolean
  path_end?: number
  marked_unread?: boolean
  running: boolean
  has_unread: boolean
  read_up_to?: number
  active_run?: NativeRunJSON
  latest_run?: NativeRunJSON
  unread_runs?: NativeRunJSON[]
}

interface NativeTreeJSON {
  deleted?: boolean
  unchanged?: boolean
  version: number
  branches?: NativeItemJSON[]
}

interface NativeTreesJSON {
  trees?: Record<string, NativeTreeJSON>
  next_cursor?: string
}

interface NativeSearchJSON {
  branches?: NativeItemJSON[]
}

const BUILTIN_AGENT_PREFIX = 'builtin:'
const BRANCH_SELECTION_TOPIC_PREFIX = 'agent.branch_selection:'

const isPreferenceTopic = (value: unknown): value is PreferenceTopic =>
  value === 'memory' || value === 'capture' || value === 'model' || value === '*'

const mapResponder = (responder: NativeResponderJSON): Responder => {
  const agentId =
    responder.agent_id && !responder.agent_id.startsWith(BUILTIN_AGENT_PREFIX)
      ? responder.agent_id
      : undefined
  const model = responder.upstream || responder.model
  return {
    ...(responder.mode ? { mode: responder.mode } : {}),
    ...(model ? { model } : {}),
    ...(responder.upstream ? { upstream: responder.upstream } : {}),
    ...(agentId ? { agent_id: agentId } : {}),
  }
}

const mapRun = (run: NativeRunJSON | undefined, branchId: string): ActivityRun | undefined => {
  if (!run) return undefined
  return {
    run_id: run.run_id,
    session_id: branchId,
    status: run.status,
    final_message_id: run.final_message_id,
    ...(run.stop ? { stop: run.stop } : {}),
  }
}

const mapOrigin = (origin: NativeOriginJSON | undefined): SessionOrigin | undefined => {
  if (!origin) return undefined
  return {
    kind: origin.kind === 'delegation' ? 'agent' : origin.kind,
    ...(origin.parent_tree_id ? { parent_tree_id: origin.parent_tree_id } : {}),
    ...(origin.parent_branch_id ? { parent_session_id: origin.parent_branch_id } : {}),
    ...(origin.root_tree_id ? { root_tree_id: origin.root_tree_id } : {}),
    ...(origin.depth !== undefined ? { depth: origin.depth } : {}),
    ...(origin.spawned_by_tool_call_id
      ? { spawned_by_tool_call_id: origin.spawned_by_tool_call_id }
      : {}),
    ...(origin.spawned_by_agent_id ? { spawned_by_agent_id: origin.spawned_by_agent_id } : {}),
    ...(origin.spawned_by_agent_name
      ? { spawned_by_agent_name: origin.spawned_by_agent_name }
      : {}),
    ...(origin.task ? { task: origin.task } : {}),
  }
}

const mapBranch = (item: NativeItemJSON): BranchActivity => {
  const sessionId = item.branch_id
  return {
    session_id: sessionId,
    tree_id: item.tree_id,
    title: item.title,
    ...(item.previous_titles?.length ? { previous_titles: item.previous_titles } : {}),
    last_message: item.last_message,
    pinned: item.pinned,
    ...(item.created_at ? { created_at: item.created_at } : {}),
    updated_at: item.updated_at,
    ...(item.responders ? { responders: item.responders.map(mapResponder) } : {}),
    ...(item.origin ? { origin: mapOrigin(item.origin) } : {}),
    ...(item.group ? { group: item.group } : {}),
    ...(item.primary !== undefined ? { primary: item.primary } : {}),
    ...(item.path_end !== undefined ? { path_end: item.path_end } : {}),
    ...(item.marked_unread !== undefined ? { marked_unread: item.marked_unread } : {}),
    ...(item.read_up_to !== undefined ? { read_up_to: item.read_up_to } : {}),
    running: item.running,
    has_unread: item.has_unread,
    active_run: mapRun(item.active_run, sessionId),
    latest_run: mapRun(item.latest_run, sessionId),
    unread_runs: (item.unread_runs ?? [])
      .map((run) => mapRun(run, sessionId))
      .filter((run): run is ActivityRun => run !== undefined),
  }
}

export const mapNativeTrees = (
  trees: Record<string, NativeTreeJSON> | undefined
): ActivitySnapshot => {
  const out: ActivitySnapshot = {}
  if (!trees) return out
  for (const [treeId, tree] of Object.entries(trees)) {
    out[treeId] = {
      ...(tree.deleted ? { deleted: true } : {}),
      ...(tree.unchanged ? { unchanged: true } : {}),
      version: tree.version,
      branches: (tree.branches ?? []).map(mapBranch),
    }
  }
  return out
}

export async function fetchActivityPage(
  params: { limit?: number; after?: string } = {}
): Promise<ActivityPage> {
  const query: Record<string, string | number> = {
    limit: params.limit ?? ACTIVITY_PAGE_LIMIT,
  }
  if (params.after) query.after = params.after
  return requestWithPolicy(
    async (signal) => {
      const { data } = await chatApiClient.get<NativeTreesJSON>('/api/activity/list', {
        signal,
        params: query,
      })
      return {
        activities: mapNativeTrees(data?.trees),
        ...(data?.next_cursor ? { nextCursor: data.next_cursor } : {}),
      }
    },
    { retryCount: 1, timeoutMs: 10000 }
  )
}

export async function fetchActivityTree(
  treeId: string,
  signal?: AbortSignal
): Promise<ActivitySnapshot> {
  return requestWithPolicy(
    async (signal) => {
      const { data } = await chatApiClient.get<NativeTreesJSON>('/api/activity/list', {
        signal,
        params: { tree: treeId },
      })
      return mapNativeTrees(data?.trees)
    },
    { retryCount: 1, timeoutMs: 10000 },
    signal
  )
}

export async function searchActivity(
  query: string,
  limit?: number,
  signal?: AbortSignal
): Promise<BranchActivity[]> {
  const trimmed = query.trim()
  if (!trimmed) return []
  const params: Record<string, string | number> = { q: trimmed }
  if (limit !== undefined) params.limit = limit
  return requestWithPolicy(
    async (requestSignal) => {
      const { data } = await chatApiClient.get<NativeSearchJSON>('/api/activity/search', {
        signal: requestSignal,
        params,
      })
      return (data?.branches ?? []).map(mapBranch)
    },
    { retryCount: 0, timeoutMs: 10000 },
    signal
  )
}

export async function markRunsRead(treeId: string, runIds: string[]): Promise<void> {
  if (!runIds.length) return
  await chatApiClient.post(`/api/activity/trees/${encodeURIComponent(treeId)}/ack`, {
    runs: runIds,
  })
}

export async function setConversationRead(
  branchId: string,
  read: boolean,
  readUpTo = 0
): Promise<void> {
  if (read) {
    await chatApiClient.post(`/api/activity/branches/${encodeURIComponent(branchId)}/read`, {
      up_to: Math.max(0, readUpTo),
    })
  } else {
    await chatApiClient.post(`/api/activity/branches/${encodeURIComponent(branchId)}/unread`)
  }
}

/** `alive` runs on every byte received, keepalive comments included. */
export async function streamActivity(
  signal: AbortSignal,
  apply: (update: ActivityUpdate) => void,
  alive?: () => void,
  onPrefChanged?: (topic: PreferenceTopic) => void,
  onPresetsChanged?: () => void,
  params?: ActivityStreamParams,
  onBranchSelectionChanged?: (branchId: string) => void
) {
  const body: { limit: number; known?: Record<string, number> } = {
    limit: params?.limit ?? ACTIVITY_PAGE_LIMIT,
  }
  if (params?.known && Object.keys(params.known).length > 0) {
    body.known = params.known
  }
  await streamSse(
    getRuntimeApiUrl('/api/activity/stream'),
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      ...(isAuthEnabled && { credentials: 'include' }),
    },
    {
      signal,
      retryCount: 0,
      timeoutMs: 0,
      // Activity feed runs its own visibility-aware silence timer (useConversationActivity).
      idleTimeoutMs: 0,
      onUnauthorized: notifyUnauthorized,
      onChunk: alive,
      onMessage: (message) => {
        if (message.event === 'snapshot') {
          const payload = JSON.parse(message.data) as NativeTreesJSON
          apply({
            activities: mapNativeTrees(payload.trees),
            snapshot: true,
            ...(payload.next_cursor ? { nextCursor: payload.next_cursor } : {}),
          })
        } else if (message.event === 'trees') {
          const payload = JSON.parse(message.data) as NativeTreesJSON
          apply({ activities: mapNativeTrees(payload.trees) })
        } else if (message.event === 'pref-changed') {
          const payload = JSON.parse(message.data) as { topic?: unknown }
          if (payload.topic === 'agent.presets') {
            onPresetsChanged?.()
          } else if (
            typeof payload.topic === 'string' &&
            payload.topic.startsWith(BRANCH_SELECTION_TOPIC_PREFIX)
          ) {
            const branchId = payload.topic.slice(BRANCH_SELECTION_TOPIC_PREFIX.length)
            if (branchId) onBranchSelectionChanged?.(branchId)
          } else if (isPreferenceTopic(payload.topic)) {
            onPrefChanged?.(payload.topic)
            if (payload.topic === '*') {
              onPresetsChanged?.()
              onBranchSelectionChanged?.('*')
            }
          }
        }
      },
    }
  )
}
