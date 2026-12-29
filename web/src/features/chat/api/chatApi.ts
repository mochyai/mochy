import type { AguiEvent, NativeAgentSelection, WireAgentSelection } from '@/shared/types'
import type {
  InboxDelivery,
  InboxDeliveryRequest,
  InboxSnapshotResponse,
  NativeMessagePart,
  NativeMessageRow,
  NativeTreeMapNode,
  NativeTreeMapResponse,
  NativeTreeMessagesResponse,
  QueuedMessageResponse,
  QueuedTurnResponse,
  ResolvedAttachment,
  TurnInput,
  TurnInputContentPart,
  TurnInputMessage,
  SessionMessage,
  SessionMessageInputPart,
  SessionMessagesResponse,
} from '@/features/chat/wire'
import { interleaveInboxParts } from '@/features/chat/mappers/inboxEntry'
import {
  chatApiClient,
  getRuntimeApiUrl,
  isAuthEnabled,
  notifyUnauthorized,
} from '@/shared/api/base'
import { isApiClientError, normalizeApiError, type ApiClientError } from '@/shared/api/errors'
import { requestWithPolicy } from '@/shared/api/request'
import {
  CHAT_STREAM_INCOMPLETE_CODE,
  CHAT_STREAM_INTERRUPTED_MESSAGE,
  CHAT_STREAM_RESET_CODE,
  createAgUiStreamAdapter,
  streamSse,
} from '@/shared/api/sse'
import { PROFILE } from '@/shared/api/sse/mochyProfile'
import { onAccountReset } from '@/shared/lib/accountReset'
import { encodeAgentSelection } from '@/shared/lib/agentSelection'
import { normalizeRunStartedImageParams, type ImageParams } from '@/shared/models/imageCapabilities'
import { randomUUID } from '@/shared/utils/randomUUID'
import { parseAttachmentUri, type AttachmentRef } from '@/shared/uri/resourceUri'

// Aborted on logout / account switch so unbounded retry loops never outlive the session.
let accountRetryAbort = new AbortController()
onAccountReset(() => {
  accountRetryAbort.abort(new DOMException('Account reset', 'AbortError'))
  accountRetryAbort = new AbortController()
})

const linkAccountSignal = (
  external?: AbortSignal
): { signal: AbortSignal; cleanup: () => void } => {
  const accountSignal = accountRetryAbort.signal
  if (!external) return { signal: accountSignal, cleanup: () => {} }
  const linked = new AbortController()
  const onAccountAbort = () => linked.abort(accountSignal.reason)
  const onExternalAbort = () => linked.abort(external.reason)
  if (accountSignal.aborted) {
    linked.abort(accountSignal.reason)
  } else if (external.aborted) {
    linked.abort(external.reason)
  } else {
    accountSignal.addEventListener('abort', onAccountAbort, { once: true })
    external.addEventListener('abort', onExternalAbort, { once: true })
  }
  return {
    signal: linked.signal,
    cleanup: () => {
      accountSignal.removeEventListener('abort', onAccountAbort)
      external.removeEventListener('abort', onExternalAbort)
    },
  }
}

// The service is restarting or out of reach; a request it never took can be sent again.
const isServiceRecovering = (error: ApiClientError): boolean =>
  error.kind === 'network' ||
  error.kind === 'timeout' ||
  error.status === 502 ||
  error.status === 503 ||
  error.status === 504

const errorCodeOf = (error: ApiClientError): string | undefined => {
  if (typeof error.code === 'string' && error.code) return error.code
  if (error.cause && typeof error.cause === 'object') {
    const code = (error.cause as { code?: unknown }).code
    if (typeof code === 'string' && code) return code
  }
  return undefined
}

// quoted: an image already in the conversation, named by its attachment; the server
// resolves its key and type.
type NativeInputPart = Pick<
  NativeMessagePart,
  't' | 'text' | 'key' | 'data' | 'mime' | 'name' | 'size' | 'file_id' | 'object_id'
> & {
  quoted?: AttachmentRef
}

// The server takes user text as content, or text and images as parts in the
// shape history returns (an image names its stored key, carries inline data or
// quotes an attachment), never both.
interface NativeUserMessage {
  content?: string
  parts?: NativeInputPart[]
}

// The attachment a quote part names, as the native {node, idx}.
const quotedOf = (part: TurnInputContentPart): AttachmentRef | undefined =>
  part.type === 'image_quote' ? parseAttachmentUri(part.quotedRef) : undefined

const toNativeMessage = (msg: TurnInputMessage): NativeUserMessage => {
  if (typeof msg.content === 'string') return { content: msg.content }
  const hasAttachments = msg.content.some(
    (part) =>
      (part.type === 's3_key' && !!part.s3Key) ||
      (part.type === 'file_id' && !!part.fileId) ||
      (part.type === 'binary' && !!part.data) ||
      (part.type === 'file' && !!(part.s3Key || part.objectId || part.fileId || part.data)) ||
      !!quotedOf(part)
  )
  if (!hasAttachments) {
    const text = msg.content
      .filter((part) => part.type === 'text')
      .map((part) => part.text ?? '')
      .join('')
    return { content: text }
  }
  const parts: NativeInputPart[] = []
  for (const part of msg.content) {
    const mime = part.mimeType ? { mime: part.mimeType } : {}
    const meta = {
      ...(part.name ? { name: part.name } : {}),
      ...(part.size !== undefined && part.size > 0 ? { size: part.size } : {}),
      ...(part.fileId ? { file_id: part.fileId } : {}),
      ...(part.objectId ? { object_id: part.objectId } : {}),
    }
    const quoted = quotedOf(part)
    if (part.type === 'text' && part.text) {
      parts.push({ t: 'text', text: part.text })
    } else if (part.type === 'file' && (part.s3Key || part.objectId || part.fileId || part.data)) {
      parts.push({
        t: 'file',
        ...(part.s3Key ? { key: part.s3Key } : {}),
        ...(part.data ? { data: part.data } : {}),
        ...mime,
        ...meta,
      })
    } else if (part.type === 's3_key' && part.s3Key) {
      parts.push({ t: 'image', key: part.s3Key, ...mime, ...meta })
    } else if (part.type === 'file_id' && part.fileId) {
      parts.push({ t: 'image', ...mime, ...meta })
    } else if (part.type === 'binary' && part.data) {
      parts.push({ t: 'image', data: part.data, ...mime, ...meta })
    } else if (quoted) {
      parts.push({ t: 'image', quoted })
    }
  }
  return { parts }
}

// How the stream would have ended the turn a 409 refuses: an error the client shows,
// or, for a run the user stopped, the stop.
const ADMISSION_CONFLICTS: Record<string, (threadId: string) => AguiEvent> = {
  RUN_ACTIVE: () => ({
    type: 'RUN_ERROR',
    code: 'RUN_ACTIVE',
    message: '该会话正在运行，请等待完成或停止后再发送',
  }),
  not_continuable: () => ({
    type: 'RUN_ERROR',
    code: 'nothing_to_continue',
    message: '没有可继续的内容',
  }),
  run_cancelled: (threadId) => ({
    type: 'RUN_FINISHED',
    threadId,
    runId: '',
    outcome: { type: 'cancelled' },
  }),
}

interface NativeInboxImage {
  key?: string
  url?: string
  data?: string
  mime_type?: string
  // A quote: the attachment it quotes; key is then the original's.
  quoted_ref?: string
  file_id?: string
  size?: number
}

interface NativeInboxFile {
  key?: string
  file_id?: string
  name?: string
  mime_type?: string
  size?: number
}

interface NativeInboxMessage {
  text: string
  images?: NativeInboxImage[]
  files?: NativeInboxFile[]
  part_order?: Array<'image' | 'file'>
}

interface NativeInboxItemResponse {
  item: string
  branch?: string
  seq: number
  deliver: InboxDelivery
  status: 'queued' | 'delivered' | 'withdrawn'
  key?: string
  message_id?: string
  message?: NativeInboxMessage
  queued_at?: string
  model?: string
  image_params?: ImageParams
  isolated?: boolean
  agent?: WireAgentSelection
}

interface NativeAdmitResponse extends Partial<NativeInboxItemResponse> {
  tree?: string
  run?: string
  exec?: string
  queued?: boolean
  replayed?: boolean
}

const normalizeInboxStatus = (
  status?: string
): 'pending' | 'delivered' | 'withdrawn' | undefined => {
  if (status === 'queued') return 'pending'
  if (status === 'delivered' || status === 'withdrawn') return status
  return undefined
}

const normalizeInboxDelivery = (deliver?: string): InboxDelivery | undefined =>
  deliver === 'next_call' || deliver === 'run_end' ? deliver : undefined

const buildInboxSessionMessage = (message?: NativeInboxMessage): SessionMessage => {
  const text = message?.text ?? ''
  const images = message?.images ?? []
  const files = message?.files ?? []
  if (images.length === 0 && files.length === 0) {
    return { role: 'user', content: text }
  }
  const imageParts: SessionMessageInputPart[] = images.map((img) => {
    const hasSize = typeof img.size === 'number' && Number.isFinite(img.size)
    const hasExtra = Boolean(img.key || img.quoted_ref || img.file_id || hasSize)
    return {
      type: 'image_url',
      image: {
        ...(img.url ? { url: img.url } : {}),
        ...(img.data ? { base64data: img.data } : {}),
        ...(img.mime_type ? { mime_type: img.mime_type } : {}),
        ...(hasExtra
          ? {
              extra: {
                ...(img.key ? { s3_key: img.key } : {}),
                ...(img.quoted_ref ? { quoted_ref: img.quoted_ref } : {}),
                ...(img.file_id ? { file_id: img.file_id } : {}),
                ...(hasSize ? { size: img.size } : {}),
              },
            }
          : {}),
      },
    }
  })
  const fileParts: SessionMessageInputPart[] = []
  for (const f of files) {
    if (!f.key && !f.file_id) continue
    fileParts.push({
      type: 'file_url',
      file: {
        ...(f.name ? { name: f.name } : {}),
        ...(f.mime_type ? { mime_type: f.mime_type } : {}),
        ...(typeof f.size === 'number' && Number.isFinite(f.size) ? { size: f.size } : {}),
        extra: {
          ...(f.key ? { s3_key: f.key } : {}),
          ...(f.file_id ? { file_id: f.file_id } : {}),
        },
      },
    })
  }
  const ordered = interleaveInboxParts(imageParts, fileParts, message?.part_order)
  if (ordered.length === 0) {
    return { role: 'user', content: text }
  }
  const parts: SessionMessageInputPart[] = []
  if (text) parts.push({ type: 'text', text })
  parts.push(...ordered)
  return { role: 'user', content: '', user_input_multi_content: parts }
}

const normalizeInboxItem = (raw: Partial<NativeInboxItemResponse>): QueuedMessageResponse => {
  const status = normalizeInboxStatus(raw.status)
  const deliver = normalizeInboxDelivery(raw.deliver)
  const model = raw.model || raw.agent?.model
  const imageParams = normalizeRunStartedImageParams(raw.image_params ?? raw.agent?.image_params)
  return {
    id: typeof raw.seq === 'number' ? raw.seq : 0,
    ...(raw.item ? { item: raw.item } : {}),
    message: buildInboxSessionMessage(raw.message),
    ...(deliver ? { deliver } : {}),
    ...(raw.key ? { submission_id: raw.key } : {}),
    ...(status ? { status } : {}),
    ...(raw.message_id ? { message_id: raw.message_id } : {}),
    ...(model ? { model } : {}),
    ...(imageParams ? { image_params: imageParams } : {}),
    ...(raw.isolated ? { isolated: true } : {}),
  }
}

const buildAdmitRequest = (
  request: TurnInput
): { url: string; key: string; body: Record<string, unknown> } => {
  const key = request.runId || `run_${randomUUID()}`
  const isolated =
    request.lockEnv === true || (request.lockEnv !== false && request.envPolicy === 'isolated')
  // Isolated conversations must never attach a physical computer mount.
  const mount = !isolated && request.machineId !== undefined ? { mount: request.machineId } : {}
  const lastMsg = request.messages.at(-1)
  const clientId = lastMsg?.id ? { client_id: lastMsg.id } : {}

  if (request.regenerate) {
    const branchId = request.sessionId || request.threadId || ''
    const agent = encodeAgentSelection(request.agent, false)
    return {
      url: `/api/branches/${encodeURIComponent(branchId)}/regenerate`,
      key,
      body: {
        key,
        ...(request.threadId ? { tree: request.threadId } : {}),
        ...(request.branchParentMessageId ? { at_no: request.branchParentMessageId } : {}),
        ...(agent ? { agent } : {}),
        ...mount,
      },
    }
  }

  if (request.compact) {
    const branchId = request.sessionId || request.threadId || ''
    const agent = encodeAgentSelection(request.agent, true)
    return {
      url: `/api/branches/${encodeURIComponent(branchId)}/compact`,
      key,
      body: {
        key,
        ...(agent ? { agent } : {}),
      },
    }
  }

  if (request.continue) {
    const branchId = request.sessionId || request.threadId || ''
    const agent = encodeAgentSelection(request.agent, true)
    return {
      url: `/api/branches/${encodeURIComponent(branchId)}/continue`,
      key,
      body: {
        key,
        ...(agent ? { agent } : {}),
        ...mount,
        ...(request.switchChannel ? { switch_channel: true } : {}),
        ...(request.switchChannel && request.channel ? { channel: request.channel } : {}),
      },
    }
  }

  const message = toNativeMessage(lastMsg ?? { role: 'user', content: '' })
  const agent = encodeAgentSelection(request.agent, false)

  if (request.branchFromRoot || request.branchParentMessageId !== undefined) {
    const treeId = request.threadId || request.sessionId || ''
    return {
      url: `/api/trees/${encodeURIComponent(treeId)}/fork`,
      key,
      body: {
        key,
        message,
        ...clientId,
        ...(agent ? { agent } : {}),
        ...mount,
        ...(request.branchFromRoot
          ? { from_root: true }
          : { from_no: request.branchParentMessageId }),
      },
    }
  }

  if (request.sessionId || request.threadId) {
    const branchId = request.sessionId || request.threadId || ''
    return {
      url: `/api/branches/${encodeURIComponent(branchId)}/messages`,
      key,
      body: {
        key,
        message,
        ...clientId,
        ...(agent ? { agent } : {}),
        ...mount,
        reject_busy: true,
      },
    }
  }

  return {
    url: '/api/trees',
    key,
    body: {
      key,
      message,
      ...clientId,
      ...(agent ? { agent } : {}),
      ...(request.lockEnv !== undefined ? { lock_env: request.lockEnv } : {}),
      ...(isolated ? { env_policy: 'isolated' } : {}),
      ...(request.initialEnvironment ? { environment: request.initialEnvironment } : mount),
    },
  }
}

// Chat API - 2-step native run admission + SSE stream
export interface StreamChatCallbacks {
  onEvent?: (event: AguiEvent, id?: string) => void // 接收到 AG-UI 1.0 事件；id 为 SSE 事件 id（游标）
  onDone?: () => void // 收到 RUN_FINISHED / RUN_ERROR
  onError?: (error: string) => void // 发生错误
  onOpen?: () => void // SSE 连接建立成功（HTTP 200 响应头已收到）
  onQueued?: (turn: QueuedTurnResponse) => void
  onRetry?: () => void // 请求尚未确认受理，正在等待服务恢复
  // The server took the turn (202): the tree and branch it writes. Once, before onQueued
  // or any event of the run.
  onAccepted?: (accepted: AdmittedTurn) => void
}

export interface AdmittedTurn {
  tree: string
  branch: string
  queued: boolean
  run?: string
}

export const streamChatMessage = async (
  request: TurnInput,
  callbacks: StreamChatCallbacks,
  abortSignal?: AbortSignal
): Promise<void> => {
  // Freeze the native admission payload before the first attempt so retries resend the exact body.
  const admit = buildAdmitRequest(request)
  const frozenBody = JSON.parse(JSON.stringify(admit.body)) as Record<string, unknown>
  const retryAdmission = !!request.runId
  const { signal: streamSignal, cleanup: cleanupSignal } = linkAccountSignal(abortSignal)

  try {
    let accepted: NativeAdmitResponse
    try {
      accepted = await requestWithPolicy(
        async (signal) => {
          const response = await chatApiClient.post<NativeAdmitResponse>(admit.url, frozenBody, {
            signal,
          })
          return response.data
        },
        {
          retryCount: retryAdmission ? Infinity : 0,
          retryDelayMs: 1000,
          retryMaxDelayMs: 5000,
          timeoutMs: 0,
          shouldRetry: isServiceRecovering,
          onRetry: callbacks.onRetry,
        },
        streamSignal
      )
    } catch (error) {
      const apiError = normalizeApiError(error, CHAT_STREAM_INTERRUPTED_MESSAGE)
      const conflict =
        apiError.status === 409 ? ADMISSION_CONFLICTS[errorCodeOf(apiError) ?? ''] : undefined
      if (conflict) {
        callbacks.onEvent?.(conflict(request.threadId ?? ''))
        callbacks.onDone?.()
        return
      }
      throw apiError
    }

    // What the server named, else what the request named.
    const tree = accepted?.tree || request.threadId || ''
    const branch = accepted?.branch || request.sessionId || request.threadId || ''
    callbacks.onAccepted?.({
      tree,
      branch,
      queued: !!accepted?.queued,
      ...(accepted?.run ? { run: accepted.run } : {}),
    })

    if (accepted?.queued) {
      callbacks.onQueued?.({ ...normalizeInboxItem(accepted), threadId: tree, sessionId: branch })
      return
    }

    const query = new URLSearchParams({ profile: PROFILE, remnant: '1' })
    if (accepted?.run) query.set('run', accepted.run)
    const eventsUrl = getRuntimeApiUrl(
      `/api/branches/${encodeURIComponent(branch)}/events?${query}`
    )
    let started = false
    let cleanEofs = 0

    await requestWithPolicy(
      async (signal) => {
        const adapter = createAgUiStreamAdapter({
          onEvent: (event, id) => {
            if (event.type === 'RUN_STARTED') started = true
            callbacks.onEvent?.(event, id)
          },
          onDone: () => {
            started = true
            callbacks.onDone?.()
          },
        })
        await streamSse(
          eventsUrl,
          {
            method: 'GET',
            ...(isAuthEnabled && { credentials: 'include' }),
          },
          {
            signal,
            retryCount: 0,
            timeoutMs: 0,
            onUnauthorized: notifyUnauthorized,
            onMessage: adapter.handleMessage,
            onOpen: callbacks.onOpen,
          }
        )
        adapter.ensureCompleted()
      },
      {
        retryCount: retryAdmission ? Infinity : 0,
        retryDelayMs: 1000,
        retryMaxDelayMs: 5000,
        timeoutMs: 0,
        // After RUN_STARTED the caller resumes the durable event stream; never re-POST Step 1.
        // Bound repeated clean EOFs before RUN_STARTED so an empty HTTP 200 loop cannot spin forever.
        shouldRetry: (error) => {
          if (started || !isServiceRecovering(error)) return false
          if (
            isApiClientError(error) &&
            (error.code === CHAT_STREAM_INCOMPLETE_CODE || error.code === CHAT_STREAM_RESET_CODE)
          ) {
            return ++cleanEofs <= 2
          }
          return true
        },
        onRetry: callbacks.onRetry,
      },
      streamSignal
    )
  } catch (error) {
    const apiError = normalizeApiError(error, CHAT_STREAM_INTERRUPTED_MESSAGE)
    console.error('Error streaming chat message:', apiError)
    callbacks.onError?.(apiError.message)
    throw apiError
  } finally {
    cleanupSignal()
  }
}

// SSE 重连端点 - 基于 branchId 续接原生事件流（Last-Event-ID 游标或 ?from=round）
export const streamSessionEvents = async (
  branchId: string,
  callbacks: StreamChatCallbacks,
  abortSignal?: AbortSignal,
  // string: opaque server cursor ("gen.offset") via Last-Event-ID (exclusive);
  // 'round': from the start of the in-progress round (?from=round);
  // undefined / '': start from the beginning of the active run.
  cursor?: string | 'round',
  // Server kernel.RunID (from 202 accepted.run; not AdmitKey) to pin reconnects to one run.
  runId?: string
): Promise<void> => {
  const isRound = cursor === 'round'
  const lastEventId = !isRound && cursor ? cursor : undefined
  const query = new URLSearchParams({ profile: PROFILE, remnant: '1' })
  if (isRound) query.set('from', 'round')
  if (runId) query.set('run', runId)
  const path = `/api/branches/${encodeURIComponent(branchId)}/events?${query}`
  const headers: Record<string, string> = {}
  if (lastEventId) headers['Last-Event-ID'] = lastEventId

  const adapter = createAgUiStreamAdapter({
    onEvent: callbacks.onEvent,
    onDone: callbacks.onDone,
  })

  try {
    await streamSse(
      getRuntimeApiUrl(path),
      {
        method: 'GET',
        ...(lastEventId ? { headers } : {}),
        ...(isAuthEnabled && { credentials: 'include' }),
      },
      {
        signal: abortSignal,
        retryCount: 0,
        timeoutMs: 0,
        onUnauthorized: notifyUnauthorized,
        onMessage: adapter.handleMessage,
        onOpen: callbacks.onOpen,
      }
    )
    adapter.ensureCompleted()
  } catch (error) {
    const apiError = normalizeApiError(error, CHAT_STREAM_INTERRUPTED_MESSAGE)
    callbacks.onError?.(apiError.message)
    throw apiError
  }
}

// The entry to open for a branch: itself when it is an entry, else the newest
// entry continuing from its tail.
export const fetchBranchLeaf = async (id: string): Promise<string> =>
  requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<{ branch_id: string }>(
        `/api/branches/${encodeURIComponent(id)}/leaf`,
        { signal }
      )
      return response.data.branch_id
    },
    { retryCount: 1, timeoutMs: 10000 }
  )

export const fetchAttachmentContent = (branch: string, ref: string, signal: AbortSignal) =>
  requestWithPolicy(
    async (requestSignal) => {
      const url = `/api/branches/${encodeURIComponent(branch)}/attachments/content?ref=${encodeURIComponent(ref)}`
      const { data } = await chatApiClient.get<Blob>(url, {
        signal: requestSignal,
        responseType: 'blob',
      })
      if (!data.size || !data.type.startsWith('image/')) throw new Error('Invalid image response')
      return data
    },
    { retryCount: 0, timeoutMs: 30_000 },
    signal
  )

// The server resolves at most this many references in one request.
export const RESOLVE_ATTACHMENTS_BATCH = 64

// Resolves attachment:/ references on a branch to fresh links (or inline bytes). A
// reference the branch cannot see is left out of the result.
export const resolveBranchAttachments = async (
  branchId: string,
  refs: readonly string[]
): Promise<Record<string, ResolvedAttachment>> => {
  const unique = [...new Set(refs)]
  const batches: string[][] = []
  for (let i = 0; i < unique.length; i += RESOLVE_ATTACHMENTS_BATCH)
    batches.push(unique.slice(i, i + RESOLVE_ATTACHMENTS_BATCH))
  const results = await Promise.all(
    batches.map((batch) =>
      requestWithPolicy(
        async (signal) => {
          const response = await chatApiClient.post<{
            resolved?: Record<string, ResolvedAttachment>
          }>(
            `/api/branches/${encodeURIComponent(branchId)}/attachments/resolve`,
            { refs: batch },
            { signal }
          )
          return response.data?.resolved ?? {}
        },
        { retryCount: 1, timeoutMs: 10000 }
      )
    )
  )
  return Object.assign({}, ...results) as Record<string, ResolvedAttachment>
}

export interface FetchSessionMessagesOptions {
  limit?: number
  before?: number
  signal?: AbortSignal
}

// Branch messages API - 获取分支可见消息历史
export const fetchSessionMessages = async (
  branchId: string,
  options?: FetchSessionMessagesOptions
): Promise<SessionMessagesResponse> => {
  const params: Record<string, number> = {}
  if (options?.limit !== undefined) params.limit = options.limit
  if (options?.before !== undefined) params.before = options.before
  const hasParams = Object.keys(params).length > 0
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<SessionMessagesResponse>(
        `/api/branches/${encodeURIComponent(branchId)}/messages`,
        hasParams ? { signal, params } : { signal }
      )
      return response.data
    },
    {
      retryCount: 1,
      timeoutMs: 10000,
    },
    options?.signal
  )
}

export type ConversationMapFetchResult =
  | { kind: 'map'; treeId?: string; nodes: NativeTreeMapNode[] }
  | { kind: 'rows'; treeId?: string; messages: NativeMessageRow[] }

// Compact conversation map read via GET /api/trees/{id}/map?view=nodes.
// Falls back to GET /api/trees/{id}/messages during rolling deploys when an
// older server either ignores ?view=nodes (omitting `nodes`) or does not
// accept a branch ID on /map (returning 404).
export const fetchConversationMap = async (
  treeOrBranchId: string,
  signal?: AbortSignal
): Promise<ConversationMapFetchResult> => {
  try {
    const data = await requestWithPolicy(
      async (requestSignal) => {
        const response = await chatApiClient.get<NativeTreeMapResponse>(
          `/api/trees/${encodeURIComponent(treeOrBranchId)}/map`,
          { signal: requestSignal, params: { view: 'nodes' } }
        )
        return response.data
      },
      { retryCount: 1, timeoutMs: 10000 },
      signal
    )
    if (Array.isArray(data?.nodes)) {
      return { kind: 'map', treeId: data.tree, nodes: data.nodes }
    }
  } catch (error) {
    if (!isApiClientError(error) || error.status !== 404) {
      throw error
    }
  }
  const fallback = await fetchConversationTree(treeOrBranchId, signal)
  return { kind: 'rows', treeId: fallback.tree_id, messages: fallback.messages }
}

// Flat tree snapshot: one request regardless of the number of branches.
export const fetchConversationTree = async (
  treeOrBranchId: string,
  signal?: AbortSignal
): Promise<SessionMessagesResponse> =>
  requestWithPolicy(
    async (requestSignal) => {
      const response = await chatApiClient.get<NativeTreeMessagesResponse>(
        `/api/trees/${encodeURIComponent(treeOrBranchId)}/messages`,
        { signal: requestSignal }
      )
      const data = response.data
      const seen = new Set<number>()
      const messages = []
      for (const branch of data.branches ?? []) {
        for (const row of branch.messages ?? []) {
          if (seen.has(row.no)) continue
          seen.add(row.no)
          messages.push(row)
        }
      }
      return { tree_id: data.tree_id, messages }
    },
    { retryCount: 1, timeoutMs: 10000 },
    signal
  )

// A cancellation receipt also fences a still-in-flight admission for this exact run.
// onRetry: the receipt is held up by an outage and is being retried.
export const cancelRunAdmission = async (runId: string, onRetry?: () => void): Promise<void> => {
  const { signal: accountSignal, cleanup } = linkAccountSignal()
  try {
    await requestWithPolicy(
      async (signal) => {
        await chatApiClient.post('/api/runs/stop', { key: runId }, { signal })
      },
      {
        retryCount: Infinity,
        retryDelayMs: 1000,
        retryMaxDelayMs: 5000,
        timeoutMs: 10000,
        shouldRetry: isServiceRecovering,
        onRetry,
      },
      accountSignal
    )
  } finally {
    cleanup()
  }
}

// Branch API - 取消运行（204 No Content）
export const cancelRun = async (branchId: string, activeId?: string): Promise<void> => {
  await requestWithPolicy(
    async (signal) => {
      await chatApiClient.post(`/api/branches/${encodeURIComponent(branchId)}/cancel`, undefined, {
        ...(activeId ? { params: { active_id: activeId } } : {}),
        signal,
      })
    },
    {
      retryCount: 0,
      timeoutMs: 10000,
    }
  )
}

// The branch's run stops retrying its channel and switches now: to the channel
// given (to, a provider id), or else to the next one. from: the provider the
// user saw the run on; the run drops the request once it is on another.
export const switchChannel = async (
  branchId: string,
  { to, from }: { to?: string; from?: string } = {}
): Promise<void> => {
  await chatApiClient.post(`/api/branches/${encodeURIComponent(branchId)}/switch-channel`, {
    ...(to ? { to } : {}),
    ...(from ? { from } : {}),
  })
}

export interface AskUserAnswerPayload {
  selected: string[]
  other?: string
}

export interface AskUserAnswerOptions {
  kind?: 'question' | 'approval'
  prompt?: {
    options: readonly { label: string }[]
  }
}

// One client's report on a pending question; watching renews a short server lease.
// seq increases on every report from one client instance, so the server can drop
// a report that arrives after a newer one.
export interface AskUserPresencePayload {
  client: string
  seq: number
  watching: boolean
  engaged: boolean
}

// Native question payload (GET /api/branches/{id}/questions and live ask_user_question events).
export interface AskUserQuestionPayload {
  id?: string
  question_id?: string
  tool_call_id: string
  kind?: 'question' | 'approval' | (string & {})
  status: string
  engaged?: boolean
  expires_in_ms?: number
  timeout_ms?: number
  prompts?: unknown
  prompt?: unknown
  subject?: unknown
}

// accepted: the server took this submission. settled: the question was already
// answered, timed out or closed; the stream/history carries the outcome.
export type AskUserAnswerResult = 'accepted' | 'settled'

const buildQuestionAnswerBody = (
  answers: AskUserAnswerPayload[],
  options?: AskUserAnswerOptions
): Record<string, unknown> => {
  if (options?.kind === 'approval') {
    const picked = answers[0]?.selected[0]
    const approveLabel = options.prompt?.options[0]?.label
    const approve = approveLabel !== undefined && picked === approveLabel
    return { verdict: approve ? { approve: true, scope: 'session' } : { approve: false } }
  }
  return {
    selections: answers.map((answer) => ({
      labels: answer.selected,
      ...(answer.other ? { other: answer.other } : {}),
    })),
  }
}

// AskUserQuestion - 提交回答；已作答/已超时/已关闭返回 404 或 409，以流里的结果为准
export const answerQuestion = async (
  questionId: string,
  answers: AskUserAnswerPayload[],
  options?: AskUserAnswerOptions
): Promise<AskUserAnswerResult> => {
  const body = buildQuestionAnswerBody(answers, options)
  const { signal: accountSignal, cleanup } = linkAccountSignal()
  try {
    await requestWithPolicy(
      async (signal) => {
        await chatApiClient.post(`/api/questions/${encodeURIComponent(questionId)}/answer`, body, {
          signal,
        })
      },
      // The answer is idempotent. Keep the submitted payload until accepted or
      // explicitly settled, including a server replacement or a lost response.
      {
        retryCount: Infinity,
        retryDelayMs: 1000,
        retryMaxDelayMs: 5000,
        timeoutMs: 10000,
        shouldRetry: isServiceRecovering,
      },
      accountSignal
    )
    return 'accepted'
  } catch (error) {
    const status = normalizeApiError(error).status
    if (status === 404 || status === 409) return 'settled'
    throw error
  } finally {
    cleanup()
  }
}

// AskUserQuestion - 上报本页是否在看(可见+聚焦+近期有操作)及是否已开始作答；
// 没人在看才计时，超时不带答案，模型自行判断
export const reportQuestionPresence = async (
  questionId: string,
  presence: AskUserPresencePayload
): Promise<void> =>
  requestWithPolicy(
    async (signal) => {
      await chatApiClient.post(
        `/api/questions/${encodeURIComponent(questionId)}/presence`,
        presence,
        { signal }
      )
    },
    // Heartbeats repeat on their own; a retry would only report stale state.
    { retryCount: 0, timeoutMs: 10000 }
  )

// AskUserQuestion - 打开/续接会话时取回仍在等待的问题；会话不存在(404)、旧后端无此接口(405)或不支持(503)都视为没有
export const fetchPendingQuestions = async (
  branchId: string
): Promise<AskUserQuestionPayload[]> => {
  try {
    return await requestWithPolicy(
      async (signal) => {
        const response = await chatApiClient.get<{ questions?: unknown }>(
          `/api/branches/${encodeURIComponent(branchId)}/questions`,
          { signal }
        )
        const questions = response.data?.questions
        return Array.isArray(questions) ? (questions as AskUserQuestionPayload[]) : []
      },
      { retryCount: 1, timeoutMs: 10000 }
    )
  } catch (error) {
    const status = normalizeApiError(error).status
    if (status === 404 || status === 405 || status === 503) return []
    throw error
  }
}

// Session inbox - 运行中排队一条用户消息，下一个模型调用边界送达（空闲时直接唤醒）
export const queueMessage = async (
  branchId: string,
  message: TurnInputMessage & {
    submission_id?: string
    deliver?: InboxDelivery
    agent?: NativeAgentSelection
  }
): Promise<QueuedMessageResponse> => {
  const key = message.submission_id || `inbox_${randomUUID()}`
  const agent = message.agent ? encodeAgentSelection(message.agent, true) : undefined
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<NativeAdmitResponse>(
        `/api/branches/${encodeURIComponent(branchId)}/messages`,
        {
          key,
          queue: true,
          deliver: message.deliver ?? 'next_call',
          message: toNativeMessage(message),
          ...(agent ? { agent } : {}),
        },
        { signal }
      )
      return normalizeInboxItem({ ...response.data, key: response.data.key || key })
    },
    // Not idempotent when submission_id is missing; caller drives retries with the same key.
    { retryCount: 0, timeoutMs: 30000 }
  )
}

export const fetchSessionInbox = async (
  branchId: string,
  submissionId?: string
): Promise<InboxSnapshotResponse> =>
  requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<{ items?: NativeInboxItemResponse[] }>(
        `/api/branches/${encodeURIComponent(branchId)}/inbox`,
        { signal, params: submissionId ? { key: submissionId } : undefined }
      )
      return {
        items: (response.data?.items ?? []).map(normalizeInboxItem),
      }
    },
    { retryCount: 0, timeoutMs: 10000 }
  )

// Session inbox - 送达前撤回（204 No Content）；已送达返回 409
export const withdrawQueuedMessage = async (itemId: string): Promise<void> => {
  await requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(`/api/inbox/${encodeURIComponent(itemId)}`, { signal })
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

// Session inbox - 改送达时机：now 立即（运行中的工具转后台）/ next_call / run_end；已送达返回 409
export const setQueuedDelivery = async (
  itemId: string,
  deliver: InboxDeliveryRequest
): Promise<QueuedMessageResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.patch<NativeInboxItemResponse>(
        `/api/inbox/${encodeURIComponent(itemId)}/delivery`,
        { deliver },
        { signal }
      )
      return normalizeInboxItem(response.data)
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

// Pin and delete act on one entry (branch).
export const setSessionPinned = async (branchId: string, pinned: boolean): Promise<void> => {
  await requestWithPolicy(
    async (signal) => {
      await chatApiClient.patch(
        `/api/branches/${encodeURIComponent(branchId)}`,
        { pinned },
        { signal }
      )
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

export const deleteSession = async (branchId: string): Promise<void> => {
  await requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(`/api/branches/${encodeURIComponent(branchId)}`, { signal })
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}
