// Wire shapes the chat feature reads and sends: turn input, run and activity state, the
// message tree and the inbox. Shapes other features share stay in @/shared/types.
import type { ImageParams } from '@/shared/models/imageCapabilities'
import type { ChatMessageRole, JsonValue, NativeAgentSelection } from '@/shared/types'

export interface TurnInputContentPart {
  // image_quote: an image already in the conversation, named by its attachment:/
  // reference; the server resolves its stored key and type.
  type: 'text' | 'binary' | 's3_key' | 'file_id' | 'image_quote' | 'file'
  text?: string
  data?: string
  mimeType?: string
  s3Key?: string
  objectId?: string
  fileId?: string
  name?: string
  size?: number
  quotedRef?: string
}

export interface TurnInputMessage {
  id?: string
  role: ChatMessageRole
  content: string | TurnInputContentPart[]
  name?: string
  toolCallId?: string
}

import type { InitialTreeEnvironment } from '@/shared/types/environment'
export type { InitialTreeEnvironment }

// What the client sends to start a turn; chatApi turns it into the native admission.
export interface TurnInput {
  threadId?: string
  sessionId?: string
  runId?: string
  clientExecutorId?: string
  clientInstanceId?: string
  // User-machine mount: omitted = keep current, "" = unmount, "m-…" = mount.
  machineId?: string
  // Initial multi-mount + single-focus configuration for new trees (POST /api/trees).
  initialEnvironment?: InitialTreeEnvironment
  // Execution environment boundary for new trees: 'isolated' pins an untrusted isolated world.
  envPolicy?: 'default' | 'isolated'
  // Explicit per-conversation lock override on tree creation (overrides preset default_lock_env).
  lockEnv?: boolean
  state?: Record<string, JsonValue>
  messages: TurnInputMessage[]
  tools?: JsonValue[]
  context?: JsonValue[]
  agent?: NativeAgentSelection
  branchParentMessageId?: number
  branchFromRoot?: boolean
  // 重新生成：后端不再追加用户消息，截断到最后一条用户消息后重跑 LLM。
  regenerate?: boolean
  // 继续：不追加用户轮，从当前分支历史直接发起下一次模型调用。
  continue?: boolean
  // 与 continue 同用：换一个渠道继续，不再调用上一次运行的渠道。
  switchChannel?: boolean
  // 与 switchChannel 同用：换到用户指定的渠道（provider id），不填为下一个。
  channel?: string
  // 手动压缩上下文：复用分支围栏与压缩链路，不追加用户消息也不产生回复。
  compact?: boolean
}

export interface ProviderFallbackInfo {
  from_provider_id?: string
  from_provider_name?: string
  from_model?: string
  to_provider_id?: string
  to_provider_name?: string
  to_model?: string
  reason?: string
  attempt?: number
  /** The error that made the run leave the from channel. */
  error?: string
}

/** The first message the model still sees raw; earlier ones reach it only as a summary. */
export interface ContextStart {
  no: number
  uid?: string
  /** Raw replacement summary written by compaction; absent on older records or start events. */
  summary?: string
}

export interface NativeSkillChanges {
  added?: string[]
  updated?: string[]
  removed?: string[]
}

export interface NativeContextNotice {
  id: string
  kind: 'skill_update'
  after_no?: number
  created_at?: string
  skills?: NativeSkillChanges
  text: string
}

/**
 * How a run stopped on its model's channels. channel_failed: switching is manual,
 * the run's channel is spent and another is left (the run waits for the user).
 * all_channels_failed: no channel is left. Any other failure has none.
 */
export type RunStopKind = 'channel_failed' | 'all_channels_failed'
/** The run_stopped event's value, and a failed run's stop in the activity feed. */
export interface RunStop {
  kind: RunStopKind
  failure_kind?: string
  /** The channel the run stopped on: its display name and provider id. */
  channel: string
  provider_id: string
  /** The stopping error's text, as the run's RUN_ERROR carries it. */
  error: string
  /** RFC3339: when the run stopped. */
  at: string
}

// 会话活动：按树带出条目与 run 状态
export interface ActivityRun {
  run_id: string
  session_id: string
  status: 'running' | 'succeeded' | 'failed' | 'cancelled' | 'interrupted'
  final_message_id: number
  /** A failed run that stopped on its channels. */
  stop?: RunStop
}
/** A branch's run state. */
export interface RunState {
  marked_unread?: boolean
  read_up_to?: number
  running: boolean
  has_unread: boolean
  active_run?: ActivityRun
  latest_run?: ActivityRun
  unread_runs: ActivityRun[]
}
/** Who wrote a reply: a model, or in agent mode an agent (agent_id, absent for an
 * unsaved one) running a model. */
export interface Responder {
  mode?: string
  model?: string
  upstream?: string
  agent_id?: string
}

// Who started a branch. An agent-started one (a sub-agent) names the branch whose
// run started it: the first branch of a new tree, or a fork in the parent's tree.
export interface SessionOrigin {
  kind: 'user' | 'agent' | (string & {})
  parent_tree_id?: string
  parent_session_id?: string
  root_tree_id?: string
  depth?: number
  spawned_by_tool_call_id?: string
  spawned_by_agent_id?: string
  spawned_by_agent_name?: string
  task?: string
}

/** One list entry: a leaf branch, or a branch a run is still writing. */
export interface BranchActivity extends RunState {
  session_id: string
  tree_id: string
  title: string
  /** Replaced titles kept as sidebar search aliases, newest first. */
  previous_titles?: string[]
  last_message: string
  pinned: boolean
  created_at?: string
  updated_at: string
  /** The latest distinct responders on the branch's path, oldest first. */
  responders?: Responder[]
  origin?: SessionOrigin
  /** The line the entry lists under within its tree; absent: a line of its own. */
  group?: string
  /** The line's own row. */
  primary?: boolean
  /** The last message on the branch's path: its own tail, or, before it has a
   * message of its own (a retry), the one it grows from. Absent: none yet. */
  path_end?: number
}
/** A tree's activity: the version ordering its updates, and its entries,
 * which replace the client's entries for the tree wholesale. */
export interface TreeActivity {
  deleted?: boolean
  /** True when the server confirmed the client's known version is current; branches omitted on wire. */
  unchanged?: boolean
  version: number
  branches: BranchActivity[]
}
/** An entry's run state, at the version of its tree. */
export interface ConversationActivity extends RunState {
  version: number
}

export interface SessionToolCall {
  id: string
  type?: string
  function: { name: string; arguments: string }
}

export interface SessionMessage {
  id?: number
  role: 'user' | 'assistant' | 'system' | 'tool'
  content: string
  parent_id?: number
  reasoning_content?: string
  model?: string // 仅助手消息有值
  mode?: 'agent' | 'chat'
  agent_id?: string // 生成此消息的 agent ID
  agent_name?: string // agent 名称（LEFT JOIN 解析）
  session?: string
  starts_branch?: boolean
  branch?: SessionMessageBranchInfo
  tool_calls?: SessionToolCall[]
  tool_call_id?: string
  user_input_multi_content?: SessionMessageInputPart[]
  assistant_output_multi_content?: SessionMessageOutputPart[]
  created_at?: string // 消息创建时间
  extra?: Record<string, unknown>
  response_meta?: { finish_reason?: string; usage?: unknown }
}

export interface SessionMessageImagePart {
  base64data?: string
  url?: string
  mime_type?: string
  extra?: { s3_key?: string; ref?: string; quoted_ref?: string; file_id?: string; size?: number }
}

export interface SessionMessageFilePart {
  url?: string
  mime_type?: string
  name?: string
  size?: number
  extra?: { s3_key?: string; file_id?: string }
}

export interface SessionMessageInputPart {
  type: string
  text?: string
  image?: SessionMessageImagePart
  file?: SessionMessageFilePart
}

export interface SessionMessageOutputPart {
  text?: string
  type: string
  image?: SessionMessageImagePart
}

export interface SessionMessageBranchOption {
  message_id: number
  session_id: string
}

export interface SessionMessageBranchInfo {
  current: number
  total: number
  options: SessionMessageBranchOption[]
}

export interface NativeMessagePart {
  t: 'text' | 'reasoning' | 'image' | 'file' | 'tool_call' | 'tool_result' | (string & {})
  text?: string
  key?: string
  url?: string
  // An image's own attachment reference; absent for an image without a stored key.
  ref?: string
  // A Read of an attachment: the original it was scaled from.
  source_ref?: string
  // A user's explicit quote: the attachment it quotes.
  quoted_ref?: string
  // The one key every copy of the same picture shares.
  origin_key?: string
  name?: string
  mime?: string
  size?: number
  file_id?: string
  object_id?: string
  deleted?: boolean
  data?: string
  call?: string
  args?: string
  idx?: number
  status?: string
}

export interface NativeMessageOrigin {
  run?: string
  mode?: 'agent' | 'chat' | (string & {})
  agent?: string
  agent_id?: string
  agent_name?: string
  model?: string
  upstream?: string
  provider_id?: string
  channel?: string
}

export interface NativeMessageTiming {
  body?: { start?: number; end?: number; previous?: number }
  tools?: Record<string, { start?: number; end?: number; previous?: number }>
}

export interface NativeTokenUsage {
  input?: number
  cache_read?: number
  cache_write?: number
  output?: number
  reasoning?: number
  total?: number
  generated_images?: number
}

// What a history row means, decided by the server. A notice is not shown as a message.
export interface NativeMessageView {
  uid?: string
  notice?: boolean
  inbox_seq?: number
  // The attachment:/ references an assistant's text shows, resolved on this branch.
  resolved_attachments?: Record<string, ResolvedAttachment>
}

// An attachment:/ reference resolved by the server: in history's view and from
// POST /api/branches/{id}/attachments/resolve.
export interface ResolvedAttachment {
  kind?: 'image' | 'file'
  key: string
  mime: string
  file_id?: string
  name?: string
  size?: number
  space_path?: string
  deleted?: boolean
  url?: string
  // Inline bytes (base64) where the server sends no link, as on the desktop.
  data?: string
  source_ref?: string
  origin_key: string
  expires_in?: number
}

export interface NativeMessageNode {
  id?: string
  role: 'user' | 'assistant' | 'system' | 'tool' | 'injection'
  parts?: NativeMessagePart[]
  origin?: NativeMessageOrigin
  incomplete?: boolean
  superseded?: boolean
  client_id?: string
  continues_run?: boolean
  usage?: NativeTokenUsage
  finish_reason?: string
  reasoning_ms?: number
  timing?: NativeMessageTiming
  display?: Record<string, unknown>
  view?: NativeMessageView
}

export interface NativeSiblingOption {
  no: number
  branch_id: string
}

export interface NativeSiblings {
  current: number
  total: number
  options: NativeSiblingOption[]
}

export interface NativeMessageRow {
  no: number
  parent_no: number
  branch_id: string
  created_at: string
  starts_branch: boolean
  siblings?: NativeSiblings
  node: NativeMessageNode
}

export interface NativeTreeBranchMessages {
  branch_id: string
  messages: NativeMessageRow[]
}

export interface NativeTreeMessagesResponse {
  tree_id: string
  branches: NativeTreeBranchMessages[]
}

export interface NativeTreeMapTool {
  id: string
  name: string
  status?: string
  has_images?: boolean
}

export interface NativeTreeMapNode {
  no: number
  parent_no: number
  anchor_no?: number
  branch_id: string
  created_at: string
  starts_branch?: boolean
  has_siblings?: boolean
  uid?: string
  notice?: boolean
  role: 'user' | 'assistant' | 'system'
  preview?: string
  truncated?: boolean
  has_text?: boolean
  has_images?: boolean
  has_reasoning?: boolean
  origin?: NativeMessageOrigin
  incomplete?: boolean
  superseded?: boolean
  continues_run?: boolean
  timing?: NativeMessageTiming
  tools?: NativeTreeMapTool[]
}

export interface NativeTreeMapBranch {
  id: string
  parent?: string
  fork_at?: { branch: string; seq: number }
  kind: string
  head: number
  leaf?: string
  deleted?: boolean
  created_at: string
}

export interface NativeTreeMapResponse {
  tree: string
  root: string
  branches: NativeTreeMapBranch[]
  leaves: string[]
  nodes?: NativeTreeMapNode[]
}

export interface UsageBefore {
  before_no: number
  rounds: number
  input: number
  output: number
  cache_read: number
  generated_images?: number
}

export interface SessionMessagesResponse {
  /** Usage before the first row of the tail window, refreshed with that window only. */
  usage_before?: UsageBefore
  branch_id?: string
  tree_id?: string
  messages: NativeMessageRow[]
  /** True when older messages exist before the returned window. */
  more?: boolean
  /** Absent until the conversation was compacted. */
  context_start?: ContextStart | null
  /** Mid-conversation context notices (e.g. skill updates) anchored by message number. */
  context_notices?: NativeContextNotice[]
  /** Active epoch/delta instructions SHA-256 hex digest; absent until an epoch is written. */
  instructions_hash?: string
  /** True when the active epoch holds non-empty memory fragments. */
  epoch_has_memory?: boolean
}

// Session inbox: a turn queued while the conversation runs, delivered at the
// next model-call boundary (POST /api/branches/{id}/messages { queue: true },
// GET /api/branches/{id}/inbox, DELETE /api/inbox/{item}, PATCH /api/inbox/{item}/delivery).
export interface QueuedMessageResponse {
  id: number
  item?: string
  message: SessionMessage
  deliver?: InboxDelivery
  submission_id?: string
  status?: 'pending' | 'queued' | 'delivered' | 'withdrawn'
  message_id?: string
  model?: string
  image_params?: ImageParams
  isolated?: boolean
}

export interface InboxSnapshotResponse {
  items: QueuedMessageResponse[]
}

// When a queued turn is delivered: at the next model call (default) or after
// the run ends. "now" is a request only: next call, with the running tool
// calls moved to the background so that call happens at once.
export type InboxDelivery = 'next_call' | 'run_end'
export type InboxDeliveryRequest = InboxDelivery | 'now'

export interface InboxEntryAttachment {
  key?: string
  file_id?: string
  name?: string
  mime_type?: string
  size?: number
}

// Live view of a delivered or withdrawn inbox item (CUSTOM inbox_delivered / inbox_withdrawn).
export interface InboxEntry {
  content_at?: number
  item?: string
  seq: number
  key?: string
  kind: 'user_message' | 'task_notification'
  message_id?: string
  message?: SessionMessage
  files?: string[]
  // Aligned with files: the attachment a file quotes, '' for an upload.
  quoted_refs?: string[]
  attachments?: InboxEntryAttachment[]
  part_order?: Array<'image' | 'file'>
}

export interface QueuedTurnResponse extends QueuedMessageResponse {
  threadId: string
  sessionId: string
}
