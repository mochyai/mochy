import type { TokenUsage } from './usage'
import type { ImageGenMeta, ImageParams, MessageImageItem } from '@/shared/models/imageCapabilities'
import type { JsonValue, NativeAgentSelection } from '@/shared/types'
import type {
  ContextStart,
  InboxDelivery,
  ResolvedAttachment,
  InboxDeliveryRequest,
  RunStopKind,
  SessionOrigin,
  TurnInputContentPart,
} from '@/features/chat/wire'

export interface User {
  id: string
  name: string
  avatar: string
}

export interface ImageAttachment {
  kind?: 'image' | 'file'
  mimeType: string
  data: string
  url?: string
  name?: string
  /** Optional display label when Markdown link text differs from the actual filename in `name`. */
  displayName?: string
  size?: number
  fileId?: string
  objectId?: string
  s3Key?: string
  ref?: string
  spacePath?: string
  /** Path-encoded File Space entry ID (`CloudFile.id`) for path-addressed `space:/` reads/downloads. */
  spaceEntryId?: string
  /** True when a `space:/` path could not be found (or File Space is disabled). */
  missing?: boolean
  /** Execution-environment / focus-machine deliverable metadata (never auto-probed on render). */
  envId?: string
  envPath?: string
  envName?: string
  envStatus?: 'online' | 'loading' | 'sleeping' | 'offline' | 'unavailable'
  // An explicit quote of an image already in the conversation: the attachment it quotes,
  // as its canonical attachment:/ reference (quoteOf). It is sent by that reference
  // instead of by key or bytes; an image with it is a quote, one without is not.
  quotedRef?: string
  deleted?: boolean
}

/** A send from the composer: its text and images, and the typed agent selection it goes with. */
export interface ChatSend {
  text: string
  attachments?: ImageAttachment[]
  selection?: NativeAgentSelection
  envPolicy?: 'default' | 'isolated'
  lockEnv?: boolean
}

/** What the composer, and one open on a message being edited, admit under the chosen model. */
export interface ComposerLimits {
  /** A pure-image model draws from the text: images alone cannot be sent. */
  requireText: boolean
  maxImages: number | undefined
  /** Whether the composer accepts arbitrary non-image file formats (Agent mode). */
  allowAnyFile?: boolean
}

/** Local composer state; original Files stay in memory, outside persisted message payloads. */
export interface ComposerImageAttachment extends ImageAttachment {
  id: string
  size: number
  previewUrl?: string
  uploading?: boolean
  uploadProgress?: number | null
  uploadError?: string
  file?: File
}

// 展示用网页元数据（favicon/标题），后端经 CUSTOM 事件(实时)或 message.extra(刷新)送达；
// 不参与 LLM 上下文。字段全可选 —— 缺失时前端回退到正文解析 / DDG / Globe。
export interface WebFetchMeta {
  title?: string
  url?: string
  host?: string
  favicon?: string
}

export interface ToolOutputMeta {
  path?: string
  environment_id?: string
  original_bytes: number
  saved_bytes: number
  complete: boolean
  preview: string
  error?: string
}

export type BackgroundTaskStatus =
  | 'running'
  | 'completed'
  | 'failed'
  | 'cancelled'
  | 'timed_out'
  | 'interrupted'

export interface BackgroundTaskMeta {
  task_id: string
  status: 'running'
}

// Display projection of an automated inbox message. New reminder kinds can extend this union.
export type SystemReminder =
  | {
      type: 'background_task'
      task_id: string
      status: Exclude<BackgroundTaskStatus, 'running'>
      output: string
      output_ref?: ToolOutputMeta
    }
  | {
      // A running background command went quiet on what looks like a prompt.
      type: 'background_task_input'
      task_id: string
      tail: string
    }
  | {
      // Compact boolean marker written before typed task reminders carried a task_id:
      // status (and optional source) sit alongside `system_reminder: true` in display.
      type: 'task_notification'
      status: string
      source?: string
    }
  | {
      // A monitor fired, or ended on its own (its checks kept failing, its environment went,
      // its stream's command exited).
      type: 'monitor'
      monitor_id: string
      description: string
      status: 'fired' | 'check_failing' | 'environment_gone' | 'exited'
      // The check's output tail (a stream's lines) when it fired; a stream's last lines when
      // its command exited; the last error when it ended otherwise.
      output: string
      // Absent without a check command, and on an exited stream whose process was lost.
      exit?: number
    }
  | {
      // Mid-conversation ContextDelta announcing added, updated, or removed skills.
      type: 'skill_update'
      added?: string[]
      updated?: string[]
      removed?: string[]
    }

// How an Agent tool call's sub-agent ended, via the persisted
// tool_result_metadata. Its live round rides tool_progress; the card finds the
// branch it ran on through that branch's origin.
export interface SubagentMeta {
  run_id?: string
  background_work_pending?: boolean
  status?: 'completed' | 'max_iterations' | 'cancelled' | 'error' | (string & {})
  agent_name?: string
}

export type TodoActionKind = 'init' | 'replace' | 'advance' | 'update' | 'complete' | 'clear'

export interface TodoStepRef {
  step: number
  content: string
}

export interface TodoMetaItem {
  content: string
  status: 'pending' | 'in_progress' | 'completed'
}

// Resolved update_plan display snapshot persisted on a successful tool result under display.todo.
export interface TodoMeta {
  action: TodoActionKind
  todos: TodoMetaItem[]
  active?: TodoStepRef
  started?: TodoStepRef
  completed?: TodoStepRef[]
}

export interface CommandToolDisplayMeta {
  kind: 'command'
  action?: 'write' | 'poll' | 'stop'
  session_id?: string
  exited: boolean
  exit_code?: number
  saved_path?: string
  header_lines?: number
  notes?: string[]
  aborted?: boolean
  lost?: boolean
}

export interface GrepCountDisplayItem {
  file: string
  count: number
}

export interface GrepLineDisplayItem {
  file: string
  line: number
  text: string
  is_match?: boolean
}

export interface GrepToolDisplayMeta {
  kind: 'grep'
  mode: 'files_with_matches' | 'count' | 'content'
  filenames?: string[]
  counts?: GrepCountDisplayItem[]
  matches?: GrepLineDisplayItem[]
  num_files: number
  num_matches: number
  truncated?: boolean
  display_limited?: boolean
  no_matches?: boolean
}

export interface GlobToolDisplayMeta {
  kind: 'glob'
  files?: string[]
  total: number
  truncated?: boolean
  display_limited?: boolean
  no_matches?: boolean
}

export interface TreeDisplayEntry {
  name: string
  path: string
  is_dir?: boolean
  depth?: number
  size?: string
}

export interface TreeToolDisplayMeta {
  kind: 'tree'
  target?: string
  entries?: TreeDisplayEntry[]
  total: number
  truncated?: boolean
  display_limited?: boolean
}

export interface DeleteToolDisplayMeta {
  kind: 'delete'
  target: string
  is_dir?: boolean
  deleted_count?: number
}

export interface ReadToolDisplayMeta {
  kind: 'read'
  target: string
  start_line?: number
  num_lines?: number
  total_lines?: number
  truncated?: boolean
  unchanged?: boolean
}

export interface WebSearchDisplayHit {
  title: string
  url: string
  snippet?: string
  site?: string
}

export interface WebSearchToolDisplayMeta {
  kind: 'web_search'
  query: string
  results?: WebSearchDisplayHit[]
  result_count: number
  truncated?: boolean
  display_limited?: boolean
}

export interface SkillToolDisplayMeta {
  kind: 'skill'
  target: string
  directory?: string
  has_bundle?: boolean
  resources?: string[]
  truncated?: boolean
}

// Internal union constructed from flat top-level structured display keys
// (command, grep, glob, tree, delete, read, web_search, skill).
export type ToolDisplayMeta =
  | CommandToolDisplayMeta
  | GrepToolDisplayMeta
  | GlobToolDisplayMeta
  | TreeToolDisplayMeta
  | DeleteToolDisplayMeta
  | ReadToolDisplayMeta
  | WebSearchToolDisplayMeta
  | SkillToolDisplayMeta

// Live-only tool progress: a transfer (cloud_pull / cloud_push), or a sub-agent's
// round (Agent); never persisted.
export interface ToolProgressMeta {
  done: number
  total: number
  bytes: number
  total_bytes: number
  // A running sub-agent's model round (Agent tool).
  round?: number
}

// AskUserQuestion lifecycle: pending while the tool waits; the others are terminal.
// superseded: the user sent a new message instead of answering.
export const ASK_USER_STATUSES = [
  'pending',
  'answered',
  'timed_out',
  'cancelled',
  'superseded',
] as const
export type AskUserStatus = (typeof ASK_USER_STATUSES)[number]
export type AskUserClosedStatus = Exclude<AskUserStatus, 'pending' | 'answered'>

export const isAskUserStatus = (value: unknown): value is AskUserStatus =>
  (ASK_USER_STATUSES as readonly unknown[]).includes(value)

export interface AskUserAnswer {
  selected: string[]
  other?: string
}

export interface AskUserPromptOption {
  label: string
  description: string
}

// A question written by the server, never by the model (e.g. "may this
// conversation use your computer?"). It is rendered under the tool call, never
// from its arguments, takes options only, and a timeout settles on `default`.
// `detail` says what each answer leads to.
export interface AskUserPrompt {
  kind: string
  question: string
  detail: string
  header: string
  options: AskUserPromptOption[]
  default: string
}

export type AskUserKind = 'question' | 'approval'

interface AskUserMetaBase {
  kind?: AskUserKind
  // Set for server-written prompts; carried by every live event and the settled meta.
  prompt?: AskUserPrompt
}

export interface AskUserPendingMeta extends AskUserMetaBase {
  status: 'pending'
  // Native server question id (from ask_user_question.question_id or GET /questions[].id).
  questionId?: string
  // Local wall-clock deadline (receipt time + server's remaining ms). Live only,
  // and only while nobody is watching the question and the user has not started.
  expiresAt?: number
  timeoutMs?: number
  // The user has started answering: the long away window applies, no countdown.
  engaged?: boolean
}

export interface AskUserAnsweredMeta extends AskUserMetaBase {
  status: 'answered'
  // The submission; absent until tool_result_metadata (or history) delivers it.
  answers?: AskUserAnswer[]
}

export interface AskUserClosedMeta extends AskUserMetaBase {
  status: AskUserClosedStatus
}

export type AskUserMeta = AskUserPendingMeta | AskUserAnsweredMeta | AskUserClosedMeta

export interface AskUserQuestionOption {
  label: string
  description: string
  preview?: string
}

export interface AskUserQuestionSpec {
  question: string
  header: string
  multiSelect: boolean
  options: AskUserQuestionOption[]
}

export interface LocalRunTiming {
  /** Identifies this run's indicator for its whole life. */
  runId: number
  actorName?: string
  /** The streaming request it times; 0 while a page-load probe owns none yet. */
  requestId: number
  conversationId: string | null
  startedAt: number
  finishedAt?: number
  /** A non-generating phase inside the run (STEP_STARTED .. STEP_FINISHED). */
  phase?: 'compacting'
  /** Anticipated boundary for a compaction in progress; cleared on STEP_FINISHED or run end. */
  compactingTarget?: ContextStart
  /** Distinct verb in the activity row when the run generates images directly. */
  activityKind?: 'image'
  /** A stop was sent; the run shows as stopping until its end (or the stop's receipt). */
  stopping?: boolean
  /** The server's id of the run it times, once its stream says (RUN_STARTED). */
  serverRunId?: string
  /** Its link to the server (the stream, or a stop's receipt) dropped and is being
   * retried (the run itself goes on). */
  reconnecting?: boolean
}

/** A run sent and not started yet: a stop cancels it by its key. */
export interface RunAdmission {
  runId: string
  controller: AbortController
  cancellation?: Promise<{ error?: unknown }>
}

/**
 * A send the server has not admitted yet, held by what it was sent from (a new
 * conversation's draft, or the view over an entry) until the 202 names the branch it
 * opens. No entry holds it until then.
 */
export interface HeldSend {
  /** The exchange not admitted yet: the user's bubble (a retry has none), and the
   * outcome of a failed or stopped send. */
  messages: Message[]
  /** The request while it is out; the admission once it is sent (a machine read may
   * hold it back). */
  pending?: { controller: AbortController; admission?: RunAdmission }
  /** The working bar of the send in flight, or of the last one once it ended. The
   * branch's run carries it on from the 202. */
  timing?: LocalRunTiming
  /** The branch its 202 named. What showed it goes on showing that branch as the same
   * screen: the same card and session. A draft's composer goes on as the branch's; a view's
   * is its entry's, and stays there. */
  branch?: string
}

/**
 * The one view over the open entry, shown in place of its messages: a path on some branch
 * of its tree (a map node's, or the entry's own up to an edit or a retry), where a run
 * from it branches, and, once something is sent from it, its own exchange until the 202.
 * The entry stays the open one, at its own address, with its own header and composer.
 */
export interface EntryView extends HeldSend {
  /** The entry it shows over. */
  sourceId: string
  /** The branch of its entry's tree it continues; without one its send opens a new tree
   * (the demo's path is shown, never sent). */
  session?: string
  /** The stored message it branches after; null branches from the root. */
  anchor?: number | null
  /** The messages it continues, shown above its own exchange. */
  path: Message[]
}

export interface ToolCallState {
  contentAt?: number
  previousContentAt?: number
  id: string
  name: string
  args?: JsonValue
  status: 'running' | 'done' | 'error'
  // The model attempt was replaced before its tools could execute.
  notExecuted?: boolean
  // END seals argument streaming; execution remains active until RESULT. Local only.
  awaitingResult?: boolean
  error?: string
  result?: string
  // Images the result shows the model (a Read of an image), as img srcs.
  images?: string[]
  // Structured image items with durable s3Key, ref, and sourceRef metadata.
  imageItems?: MessageImageItem[]
  meta?: {
    sandboxLocked?: boolean
    webFetch?: WebFetchMeta
    toolOutput?: ToolOutputMeta
    progress?: ToolProgressMeta
    backgroundTask?: BackgroundTaskMeta
    askUser?: AskUserMeta
    subagent?: SubagentMeta
    imageGen?: ImageGenMeta
    todo?: TodoMeta
    toolDisplay?: ToolDisplayMeta
  }
}

// A turn typed while the conversation runs, waiting in the session inbox.
export interface QueuedInput {
  localId: string
  itemId?: string
  inboxId?: number
  submissionId?: string
  text: string
  attachments?: ImageAttachment[]
  // delivered: the inbox says so, but its turn has not reached the conversation yet;
  // shown as it was until that turn takes over.
  status: 'sending' | 'queued' | 'withdrawing' | 'uncertain' | 'delivered'
  error?: string
  content?: TurnInputContentPart[]
  deliver: InboxDelivery
  // A delivery change in flight.
  changing?: InboxDeliveryRequest
  // Frozen run settings for queued turns.
  model?: string
  imageParams?: ImageParams
  agent?: NativeAgentSelection
  // The server runs this turn alone after the current run; its delivery never changes.
  isolated?: boolean
}

export interface RetryInfo {
  reason?: string
  attempt?: number
  max_retries?: number
  switchable?: boolean
  phase?: string
  /** The call's channel and its provider id (request_failed, machine_disconnected, slow_ttft);
   *  request_failed: the failed call's error and the wait before the retry;
   *  slow_ttft: delay_ms carries the configured slow-TTFT threshold in milliseconds. */
  channel?: string
  provider_id?: string
  error?: string
  delay_ms?: number
}

export interface Message {
  id: string
  sourceMessageId?: string
  dbId?: number
  parentDbId?: number
  sessionId?: string
  conversationId: string
  role: 'user' | 'assistant' | 'system'
  content: string
  // Original user text; content may contain an image-only display placeholder.
  inputText?: string
  timestamp: number
  contentEnd?: number
  previousContentAt?: number
  replyRun?: string
  speakerModel?: string
  status?: 'sending' | 'sent' | 'error' | 'streaming'
  // Local transport/channel lifecycle; independent of the message/run status.
  streamConnected?: boolean
  contentStreamEnded?: boolean
  model?: string
  mode?: 'agent' | 'chat'
  agent?: string // saved preset source ID
  agent_name?: string // agent 显示名（后端持久化）
  reasoning_content?: string
  reasoningStatus?: 'thinking' | 'done'
  /** How long the round thought, in ms (extra._reasoning_ms, or live reasoning_duration). */
  reasoningMs?: number
  images?: string[]
  imageItems?: MessageImageItem[]
  /** The attachment:/ references this reply's text shows, as history resolved them. */
  resolvedAttachments?: Record<string, ResolvedAttachment>
  imageGen?: ImageGenMeta
  /** Image generation parameters reported by RUN_STARTED while streaming. */
  runImageParams?: ImageParams
  attachments?: ImageAttachment[]
  tool_calls?: ToolCallState[]
  hidden?: boolean
  // A hidden turn that is a background task / agent notification.
  notice?: boolean
  // This notice joins the reply already produced by the same run (also persisted).
  continuesRun?: boolean
  fromSessionId?: string
  systemReminder?: SystemReminder
  // The session inbox item this turn was delivered from. Local only.
  inboxId?: number
  // A live run error is never persisted. This records the branch it belongs to, and
  // whether the run itself reported it (settled) or only the transport failed (the
  // DB may hold a newer answer). Local only.
  runError?: { sessionId: string; settled: boolean }
  // Why the turn failed. Kept apart from content so a partial answer survives. Local only.
  errorText?: string
  // The stored entry did not finish (stopped, cut off): history's extra._incomplete.
  incomplete?: boolean
  // Stored output from an attempt replaced by a retry or takeover.
  superseded?: boolean
  /** Structured retry metadata; UI derives localized retry text reactively via formatRetryHint. */
  retryInfo?: RetryInfo
  // What went wrong on this reply's request path: retries, a switch, a stop.
  trouble?: RunTrouble
  startsBranch?: boolean
  branch?: MessageBranchInfo
  /** The model sees the context before this message only as a summary (divider above it). */
  compactedAbove?: boolean
  /** Replacement context summary committed at this compaction boundary, when available. */
  compactionSummary?: string
  /** Tokens of the model round that produced this entry (history's response_meta.usage,
   * live message_usage). Only on the first entry of a round. */
  usage?: TokenUsage
}

export interface MessageBranchOption {
  messageId: number
  sessionId: string
}

export interface MessageBranchInfo {
  current: number
  total: number
  options: MessageBranchOption[]
}

export interface AvatarItem {
  type: 'model' | 'agent'
  id: string
  modelId?: string
}

/** A list entry: one branch (session) of a conversation tree. `id` is the
 * branch's session id; `sessionId` is the branch the view shows, which differs
 * only while a historical node is selected on the map. */
export interface Conversation {
  origin?: SessionOrigin
  pinned?: boolean
  id: string
  treeId?: string
  sessionId?: string
  title: string
  previousTitles?: string[]
  updatedAt: number
  unreadCount: number
  lastMessage?: Message
  avatars?: AvatarItem[]
  /** The line it lists under within its tree, and whether it is the line's row
   * (the server's grouping). Without a group it is a line of its own. */
  group?: string
  primary?: boolean
  /** The row of an unsent draft (drafts are not entries); `id` is the draft's key. */
  draft?: boolean
}

/**
 * How a continue goes on: on the channel the branch's last run called (none
 * set), on the next one (switchChannel), or on the one picked (channel, a
 * provider id; with switchChannel).
 */
export interface ContinueOptions {
  switchChannel?: boolean
  channel?: string
}

/** One failed model call of a reply. */
export interface RunTroubleAttempt {
  at: number
  channel: string
  error: string
}

/**
 * The reply's request path in trouble, one state at a time: retrying on a
 * channel, on to the next channel, recovered, stopped.
 */
export interface RunTrouble {
  failureKind?: string
  state: 'retrying' | 'switched' | 'recovered' | 'stopped'
  channel: string
  /** The channel's provider id when the run named it (names are not unique). */
  channelId?: string
  /** retrying: the retry under way, and the channel's retries. */
  retry?: number
  maxRetries?: number
  /** retrying: when the next retry starts; absent while a call runs. */
  nextAt?: number
  /** switched: the channel left. */
  from?: string
  /** active wait (retrying or slow TTFT): another channel can take over now. */
  switchable?: boolean
  /** The run waited for the user's computer, not on a failed call: waiting for it
   *  to come back, or back and the request sent again. Kept once it recovered. */
  machine?: 'waiting' | 'reconnected'
  /** Waiting longer than this many seconds for the first meaningful output. May
   *  overlay a prior switched/recovered line so folded errors stay folded and
   *  the prior switch/recovery restores once output arrives. */
  slowTtftSec?: number
  /** switched: why the run moved off the previous channel when distinct from normal retry exhaustion. */
  switchReason?: 'slow_ttft' | 'first_frame_timeout'
  /** stopped: how the run stopped on its channels, as the server said (none for any other failure). */
  stop?: RunStopKind
  /** It came before anything its row shows: it heads the row, and what follows comes below it. */
  above?: boolean
  attempts: RunTroubleAttempt[]
}
