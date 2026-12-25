import type {
  ImageCapabilities,
  ImageParams,
  ModelModalities,
  WireRunStartedImageParams,
} from '@/shared/models/imageCapabilities'
import type { AguiEvent } from './agui'
export type { AguiEvent, AguiEventOf } from './agui'
// JSON 可序列化值（用于收敛 unknown 过宽字段）
export type JsonPrimitive = string | number | boolean | null
// 注意：这里刻意不做递归定义（Record<string, JsonValue>）以避免在 Vue/Pinia 的深层类型展开中触发 TS2589。
// 运行时如果需要校验 SSE payload，请使用 shared/api/sse/guards.ts 里的 parseAgUiEventPayload。
export type JsonObject = Record<string, unknown>
export type JsonArray = unknown[]
export type JsonValue = JsonPrimitive | JsonObject | JsonArray

// Theme 类型
export type ThemeMode = 'light' | 'dark' | 'system'

// Chat 相关类型
export type ChatMessageRole = 'user' | 'system' | 'assistant' | 'tool'

export interface AgUiRunStartedEvent {
  type: 'RUN_STARTED'
  threadId: string
  sessionId?: string
  runId?: string
  execId?: string
  agentId?: string
  mode?: 'agent' | 'chat'
  agentName?: string
  model?: string
  /** Server run kind, e.g. 'compact' for manual compaction runs. */
  runKind?: string
  imageParams?: WireRunStartedImageParams
  protocolVersion?: string
  /** Original run start time (RFC 3339), unchanged on resume. */
  startedAt?: string
  /** Native resume streams: opaque cursor ("gen.offset") the server actually resumes from. */
  resumeCursor?: string
  /** Native resume streams: opaque cursor ("gen.offset") at the stream head when resume began.
   * Present when the cursor was retained; its presence promises a CUSTOM replay_end marker. */
  liveCursor?: string
  /** Round resumes only: the message of the round the run ended last. History without
   * it was read before that round ended, so the streamed round does not follow it. */
  roundAfter?: string
}

export interface AgUiRunFinishedEvent {
  type: 'RUN_FINISHED'
  threadId?: string
  runId?: string
}

export interface AgUiRunErrorEvent {
  type: 'RUN_ERROR'
  message: string
  code?: string
}

export interface AgUiTextMessageStartEvent {
  type: 'TEXT_MESSAGE_START'
  messageId: string
  role: ChatMessageRole
  parentMessageId?: string
}

export interface AgUiTextMessageContentEvent {
  type: 'TEXT_MESSAGE_CONTENT'
  messageId: string
  delta: string
}

export interface AgUiTextMessageEndEvent {
  type: 'TEXT_MESSAGE_END'
  messageId: string
}

export interface AgUiReasoningStartEvent {
  type: 'REASONING_START'
  messageId: string
}

export interface AgUiReasoningMessageStartEvent {
  type: 'REASONING_MESSAGE_START'
  messageId: string
  role?: string
}

export interface AgUiReasoningMessageContentEvent {
  type: 'REASONING_MESSAGE_CONTENT'
  messageId: string
  delta: string
}

export interface AgUiReasoningMessageEndEvent {
  type: 'REASONING_MESSAGE_END'
  messageId: string
}

export interface AgUiReasoningEndEvent {
  type: 'REASONING_END'
  messageId: string
}

export interface AgUiToolCallStartEvent {
  type: 'TOOL_CALL_START'
  toolCallId: string
  toolCallName?: string
  parentMessageId?: string
}

export interface AgUiToolCallArgsEvent {
  type: 'TOOL_CALL_ARGS'
  toolCallId: string
  delta: string
}

export interface AgUiToolCallEndEvent {
  type: 'TOOL_CALL_END'
  toolCallId: string
}

export interface AgUiToolCallResultEvent {
  type: 'TOOL_CALL_RESULT'
  toolCallId: string
  content: string
}

export interface AgUiCustomEvent {
  type: 'CUSTOM'
  name: string
  value?: unknown
}

export interface AgUiStepEvent {
  type: 'STEP_STARTED' | 'STEP_FINISHED'
  stepName: string
}

export interface AgUiActivitySnapshotEvent {
  type: 'ACTIVITY_SNAPSHOT'
  messageId: string
  activityType: string
  content: unknown
  replace?: boolean
}

export type Profile2Event = { contentAt?: number; previousContentAt?: number } & (
  | AgUiRunStartedEvent
  | AgUiRunFinishedEvent
  | AgUiRunErrorEvent
  | AgUiTextMessageStartEvent
  | AgUiTextMessageContentEvent
  | AgUiTextMessageEndEvent
  | AgUiReasoningStartEvent
  | AgUiReasoningMessageStartEvent
  | AgUiReasoningMessageContentEvent
  | AgUiReasoningMessageEndEvent
  | AgUiReasoningEndEvent
  | AgUiToolCallStartEvent
  | AgUiToolCallArgsEvent
  | AgUiToolCallEndEvent
  | AgUiToolCallResultEvent
  | AgUiCustomEvent
  | AgUiStepEvent
  | AgUiActivitySnapshotEvent
)

/** An event of either profile, as a stream, a recording or a test delivers it. */
export type WireEvent = Profile2Event | AguiEvent

export interface InlineAgent {
  instructions: string
  tools: string[]
  skills: string[]
}

// Strongly-typed wire override map for preset selections. Keys match
// PatchAgentOverridesRequest (minus version/name) and WireAgentSelection.
export interface WirePresetOverrides {
  model?: string
  thinking?: string
  tools?: string[]
  skills?: string[]
  image_model?: string
}

export type WirePresetOverrideKey = keyof WirePresetOverrides

export interface Model {
  id: string
  catalogId?: string
  name: string
  description: string
  /** Context window in tokens, unset when unknown. */
  contextWindow?: number
  /** Effective proactive compaction threshold in tokens (0 = off / passive only). */
  effectiveCompactionThreshold?: number
  modalities?: ModelModalities | null
  supportsTools?: boolean
  officialImageCapabilities?: ImageCapabilities | null
}

// The agent selection as a turn sends it.
export interface WireAgentSelection {
  preset_id?: string
  use_draft?: string
  model?: string
  thinking?: string
  tools?: string[]
  skills?: string[]
  inline?: InlineAgent
  system_prompt?: string
  chat?: boolean
  image_params?: ImageParams
  image_model?: string
}

// Client-side discriminated union carried from the composer straight to the
// single wire encoder in chatApi. A preset selection cannot carry inline or
// systemPrompt at the type level.
export interface PresetAgentSelection {
  kind: 'preset'
  presetId: string
  chat: boolean
  overrides: WirePresetOverrides
  imageParams?: ImageParams
}

export interface TemporaryAgentSelection {
  kind: 'temporary'
  chat: boolean
  model?: string
  thinking?: string
  inline?: InlineAgent
  systemPrompt?: string
  imageModel?: string
  imageParams?: ImageParams
}

export type NativeAgentSelection = PresetAgentSelection | TemporaryAgentSelection

// 认证类型
export interface UserInfo {
  sub: string // OIDC 用户 ID
  email?: string
  name?: string
  preferred_username?: string
  is_admin?: boolean // 后端 /userinfo 注入；非 OIDC claim
  // OIDC claims/扩展字段可能非常自由；这里保持 unknown，避免与 Vue 的深层类型展开产生冲突。
  [key: string]: unknown
}

export interface AuthState {
  isAuthenticated: boolean
  isLoading: boolean
  user: UserInfo | null
  error: string | null
}
