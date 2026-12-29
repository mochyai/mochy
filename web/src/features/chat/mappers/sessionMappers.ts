import { shouldShowTimeSeparator } from '../utils/conversationLabels'
import { spanFields, joinedSpan } from '../utils/contentTiming'
import {
  displayMeta,
  displayRecord,
  parseImageGenMeta,
  parseImageItem,
  parseSystemReminder,
} from './displayMetadata'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import { quoteOf } from '../utils/imageQuote'
import { nodeView } from './nodeView'
import { responderAvatars } from '@/features/chat/utils/responders'
import { previewMessage } from '@/features/chat/utils/conversationPreview'
import type { Conversation, ImageAttachment, Message, ToolCallState } from '@/features/chat/types'
import { parseTokenUsage } from '../usage'
import type {
  BranchActivity,
  ContextStart,
  ConversationActivity,
  NativeContextNotice,
  NativeMessageOrigin,
  NativeMessageRow,
  NativeSiblings,
  SessionMessage,
  SessionMessagesResponse,
} from '@/features/chat/wire'
import { hasMessageBody, messageUid, persistedToolMessageId } from '@/features/chat/messageIdentity'

const BUILTIN_AGENT_PREFIX = 'builtin:'

const mapSiblings = (siblings: NativeSiblings | undefined): Message['branch'] => {
  if (!siblings || siblings.total <= 1) return undefined
  return {
    current: siblings.current,
    total: siblings.total,
    options: siblings.options.map((opt) => ({
      messageId: opt.no,
      sessionId: opt.branch_id,
    })),
  }
}

const normalizeOrigin = (origin: NativeMessageOrigin | undefined) => {
  const rawAgent = origin?.agent || origin?.agent_id
  const agent = rawAgent && !rawAgent.startsWith(BUILTIN_AGENT_PREFIX) ? rawAgent : undefined
  const agentName = agent ? origin?.agent_name || undefined : undefined
  const mode: Message['mode'] =
    origin?.mode === 'agent' ? 'agent' : origin?.mode === 'chat' ? 'chat' : undefined
  const speakerModel = origin?.model || undefined
  const model = origin?.upstream || origin?.model || undefined
  return {
    agent,
    agentName,
    mode,
    speakerModel,
    model,
    replyRun: origin?.run || undefined,
  }
}

export const extractUserAttachments = (msg: SessionMessage): ImageAttachment[] => {
  const parts = msg.user_input_multi_content || []
  const attachments: ImageAttachment[] = []
  for (const part of parts) {
    if (
      part.type === 'image_url' &&
      (part.image?.url ||
        part.image?.base64data ||
        part.image?.extra?.s3_key ||
        part.image?.extra?.file_id)
    ) {
      attachments.push({
        mimeType: part.image?.mime_type || 'image/png',
        data: part.image?.base64data || '',
        url: part.image?.url,
        // The signed URL is only a preview; edits must resend the durable storage key.
        s3Key: part.image?.extra?.s3_key,
        ...(part.image?.extra?.file_id ? { fileId: part.image.extra.file_id } : {}),
        ...(typeof part.image?.extra?.size === 'number' && Number.isFinite(part.image.extra.size)
          ? { size: part.image.extra.size }
          : {}),
        ...(part.image?.extra?.ref ? { ref: part.image.extra.ref } : {}),
        ...quoteOf(part.image?.extra?.quoted_ref),
      })
    } else if (
      part.type === 'file_url' &&
      (part.file?.url || part.file?.extra?.s3_key || part.file?.extra?.file_id)
    ) {
      attachments.push({
        kind: 'file',
        mimeType: part.file?.mime_type || 'application/octet-stream',
        data: '',
        ...(part.file?.name ? { name: part.file.name } : {}),
        ...(typeof part.file?.size === 'number' && Number.isFinite(part.file.size)
          ? { size: part.file.size }
          : {}),
        ...(part.file?.url ? { url: part.file.url } : {}),
        ...(part.file?.extra?.s3_key ? { s3Key: part.file.extra.s3_key } : {}),
        ...(part.file?.extra?.file_id ? { fileId: part.file.extra.file_id } : {}),
      })
    }
  }
  return attachments
}

export const buildSessionUserDisplayContent = (msg: SessionMessage): string => {
  const rawContent = msg.content || ''
  if (rawContent.trim().length > 0) return rawContent

  const textFromParts = (msg.user_input_multi_content || [])
    .filter((part) => part.type === 'text')
    .map((part) => part.text || '')
    .join('')
    .trim()
  if (textFromParts.length > 0) return textFromParts

  return ''
}

// 后端条目（一条枝）的 run 状态，带上所在树的版本号。
export const branchToActivity = (
  branch: BranchActivity,
  version: number
): ConversationActivity => ({
  version,
  running: branch.running,
  has_unread: branch.has_unread,
  marked_unread: branch.marked_unread,
  ...(branch.read_up_to !== undefined ? { read_up_to: branch.read_up_to } : {}),
  active_run: branch.active_run,
  latest_run: branch.latest_run,
  unread_runs: branch.unread_runs ?? [],
})

// 后端条目（一条枝）-> 前端 Conversation ViewModel。run 状态另存在 chatStore.activities。
export const branchToConversation = (branch: BranchActivity): Conversation => {
  const { session_id, tree_id, title, last_message, pinned, updated_at, origin, group } = branch
  const updatedAt = new Date(updated_at).getTime()
  return {
    ...(origin ? { origin } : {}),
    ...(group ? { group, primary: !!branch.primary } : {}),
    avatars: branch.responders?.length ? responderAvatars(branch.responders) : undefined,
    id: session_id,
    treeId: tree_id,
    sessionId: session_id,
    title,
    ...(branch.previous_titles?.length ? { previousTitles: branch.previous_titles } : {}),
    pinned,
    updatedAt,
    unreadCount: 0,
    lastMessage: last_message
      ? previewMessage({
          id: `last-${session_id}`,
          conversationId: session_id,
          role: 'assistant',
          content: last_message,
          timestamp: updatedAt,
        })
      : undefined,
  }
}

const asHiddenNotice = (mapped: Message): Message => {
  mapped.hidden = true
  mapped.notice = true
  return mapped
}

// Live agui.InboxEntry.message -> Message ViewModel (used by live inbox_delivered events).
export const inboxNoticeToMessage = (
  msg: SessionMessage,
  conversationId: string,
  index: number
): Message => asHiddenNotice(sessionMessageToMessage(msg, conversationId, index))

export const sessionMessageToMessage = (
  msg: SessionMessage,
  conversationId: string,
  index: number
): Message => {
  const role = (msg.role === 'tool' ? 'assistant' : msg.role) as Message['role']
  const attachments = role === 'user' ? extractUserAttachments(msg) : []
  const display = displayRecord(msg.extra?.['_display'])
  const peer = displayRecord(display?.session_message)
  const fromSessionId = typeof peer?.from_session_id === 'string' ? peer.from_session_id : undefined
  const content =
    fromSessionId && typeof peer?.message === 'string'
      ? peer.message
      : role === 'user'
        ? buildSessionUserDisplayContent(msg)
        : msg.content || ''
  const uid = messageUid(msg.extra)
  const dbId = typeof msg.id === 'number' ? msg.id : undefined

  return {
    id: uid || (dbId ? `${conversationId}-${dbId}` : `${conversationId}-index-${index}`),
    sourceMessageId: uid,
    dbId,
    parentDbId: msg.parent_id,
    sessionId: msg.session,
    conversationId,
    role,
    content,
    ...(role === 'user' ? { inputText: content } : {}),
    attachments: attachments.length > 0 ? attachments : undefined,
    timestamp: msg.created_at ? new Date(msg.created_at).getTime() : Date.now() - (1000 - index),
    status: 'sent',
    model: msg.model,
    agent: msg.agent_id || undefined,
    mode: msg.mode,
    agent_name: msg.agent_name ?? undefined,
    startsBranch: msg.starts_branch,
    continuesRun: msg.extra?.['_continues_run'] === true || undefined,
    fromSessionId,
    systemReminder: parseSystemReminder(display?.system_reminder, display),
    incomplete: msg.extra?.['_incomplete'] === true || undefined,
    superseded: msg.extra?.['_superseded'] === true || undefined,
    usage: role === 'assistant' ? parseTokenUsage(msg.response_meta?.usage) : undefined,
  }
}

/** Whether a mapped message belongs to the server's compaction context start. */
export const matchesContextStart = (m: Message, start?: ContextStart | null): boolean =>
  !!start && (start.uid ? m.sourceMessageId === start.uid : m.dbId === start.no)

/**
 * Puts the compaction divider above the first message built from the context
 * start; replaces any earlier one. Matched by public identity, or by DB id for
 * messages saved without one.
 */
export const markContextStart = (list: Message[], start?: ContextStart | null): void => {
  const at = start ? list.findIndex((m) => matchesContextStart(m, start)) : -1
  const summary = start?.summary?.trim() ? start.summary : undefined
  list.forEach((m, i) => {
    // Assigned on every message: a history reconcile only copies keys it carries.
    m.compactedAbove = i === at || undefined
    m.compactionSummary = i === at ? summary : undefined
  })
}

export const contextNoticeToMessage = (
  notice: NativeContextNotice,
  conversationId: string
): Message => {
  const parsedTime = notice.created_at ? Date.parse(notice.created_at) : NaN
  const timestamp = Number.isFinite(parsedTime) && parsedTime > 0 ? parsedTime : 0
  return {
    id: notice.id,
    sourceMessageId: notice.id,
    conversationId,
    role: 'user',
    content: notice.text,
    timestamp,
    ...(timestamp > 0 ? { contentEnd: timestamp } : {}),
    status: 'sent',
    hidden: true,
    notice: true,
    continuesRun: true,
    systemReminder: {
      type: 'skill_update',
      ...(notice.skills?.added?.length ? { added: notice.skills.added } : {}),
      ...(notice.skills?.updated?.length ? { updated: notice.skills.updated } : {}),
      ...(notice.skills?.removed?.length ? { removed: notice.skills.removed } : {}),
    },
  }
}

/**
 * Inserts a live skill-update context notice into the conversation list, deduping by id.
 * If an empty streaming assistant placeholder sits at the tail, the notice lands right
 * above it so the upcoming reply remains below the notice.
 */
export const insertLiveContextNotice = (
  list: Message[],
  notice: NativeContextNotice,
  conversationId: string,
  activeMsg: Message | null
): void => {
  if (list.some((m) => m.id === notice.id)) return
  const msg = contextNoticeToMessage(notice, conversationId)
  const trailingPlaceholder =
    activeMsg &&
    list.at(-1) === activeMsg &&
    activeMsg.status === 'streaming' &&
    !hasMessageBody(activeMsg.content, activeMsg.images, activeMsg.imageItems) &&
    !activeMsg.reasoning_content &&
    !activeMsg.tool_calls?.length
  if (trailingPlaceholder) {
    list.splice(list.length - 1, 0, msg)
    return
  }
  list.push(msg)
}

/**
 * Interleaves persisted context notices into mapped history messages by `after_no` in a
 * single linear pass (O(N+M) for log-ordered notices). Tracks each mapped message's
 * originating row number across split tool-call rows, preserving log order on ties.
 */
export const interleaveContextNotices = (
  mapped: Message[],
  notices: readonly NativeContextNotice[] | undefined,
  conversationId: string
): Message[] => {
  if (!notices?.length) return mapped
  const existingIds = new Set(mapped.map((m) => m.id))
  const originNos: number[] = []
  let lastDbId = 0
  for (const m of mapped) {
    if (m.dbId !== undefined) lastDbId = m.dbId
    originNos.push(lastDbId)
  }
  const beforeAll: Message[] = []
  const afterIndex = new Map<number, Message[]>()
  let cursor = -1
  let prevAfterNo = 0
  for (const notice of notices) {
    if (existingIds.has(notice.id)) continue
    existingIds.add(notice.id)
    const msg = contextNoticeToMessage(notice, conversationId)
    const afterNo = notice.after_no ?? 0
    if (afterNo < prevAfterNo) cursor = -1
    prevAfterNo = afterNo
    while (cursor + 1 < originNos.length && (originNos[cursor + 1] ?? Infinity) <= afterNo) cursor++
    const anchor = afterNo > 0 && cursor >= 0 && (originNos[cursor] ?? 0) > 0 ? cursor : -1
    if (anchor < 0) {
      beforeAll.push(msg)
    } else {
      let bucket = afterIndex.get(anchor)
      if (!bucket) {
        bucket = []
        afterIndex.set(anchor, bucket)
      }
      bucket.push(msg)
    }
  }
  const out: Message[] = [...beforeAll]
  mapped.forEach((m, idx) => {
    out.push(m)
    const bucket = afterIndex.get(idx)
    if (bucket) out.push(...bucket)
  })
  return out
}

export const mapBranchHistoryMessages = (
  response: Pick<SessionMessagesResponse, 'messages' | 'context_notices' | 'context_start'>,
  conversationId: string
): Message[] => {
  const loaded = interleaveContextNotices(
    mapSessionMessages(response.messages, conversationId),
    response.context_notices,
    conversationId
  )
  markContextStart(loaded, response.context_start)
  return loaded
}

// 原生后端消息列表 → 前端 Message 列表（直接映射 wire.Node：拆分 assistant(content+tc)、折叠 tool_result）
export function mapSessionMessages(rows: NativeMessageRow[], conversationId: string): Message[] {
  const result: Message[] = []
  // Tool calls by id, so a tool result finds its call without scanning back. A later
  // call with the same id replaces an earlier one, as the backward scan preferred it.
  const toolCalls = new Map<string, ToolCallState>()

  for (const row of rows) {
    const { node } = row
    // injection 节点只供模型读取，不进入可见历史；服务端历史接口已过滤，这里按 fail-closed 兜底。
    if (node.role === 'injection') continue
    const parts = node.parts ?? []
    const display = displayRecord(node.display)

    // tool 消息 → 折叠到对应 tool call Message 的 result 字段
    if (node.role === 'tool') {
      const resultPart = parts.find((part) => part.t === 'tool_result')
      const tcId = resultPart?.call
      if (tcId) {
        const tc = toolCalls.get(tcId)
        if (tc) {
          if (!tc.name && resultPart?.name) tc.name = resultPart.name
          tc.result =
            resultPart?.text ??
            parts
              .filter((part) => part.t === 'text')
              .map((part) => part.text ?? '')
              .join('')
          const imageItems: MessageImageItem[] = []
          for (const part of parts) {
            const item = part.t === 'image' ? parseImageItem(part) : undefined
            if (item) imageItems.push(item)
          }
          if (imageItems.length > 0) {
            const srcs = imageItems.map((item) => item.src).filter(Boolean)
            if (srcs.length > 0) tc.images = srcs
            tc.imageItems = imageItems
          }
          const meta = displayMeta(display)
          if (meta) tc.meta = { ...tc.meta, ...meta }
        }
      }
      continue
    }

    const view = nodeView(node)
    const uid = view.uid || undefined
    const origin = normalizeOrigin(node.origin)
    const parentDbId = row.parent_no || undefined
    const branch = mapSiblings(row.siblings)
    const ts = row.created_at
      ? new Date(row.created_at).getTime()
      : Date.now() - (1000 - result.length)

    if (node.role === 'assistant') {
      const textParts: string[] = []
      const reasoningParts: string[] = []
      const images: string[] = []
      const imageItems: MessageImageItem[] = []
      const assistantFiles: ImageAttachment[] = []
      const calls: Array<{ id: string; name: string; args: string }> = []
      for (const part of parts) {
        if (part.t === 'text' && part.text) textParts.push(part.text)
        else if (part.t === 'reasoning' && part.text) reasoningParts.push(part.text)
        else if (part.t === 'image') {
          const item = parseImageItem(part)
          if (item) {
            if (item.src) images.push(item.src)
            imageItems.push(item)
          }
        } else if (part.t === 'file') {
          if (!part.url && !part.data && !part.key && !part.ref && !part.file_id && !part.deleted) {
            continue
          }
          assistantFiles.push({
            kind: 'file',
            mimeType: part.mime || 'application/octet-stream',
            data: part.deleted ? '' : part.data || '',
            url: part.deleted ? undefined : part.url,
            ...(part.name ? { name: part.name } : {}),
            ...(typeof part.size === 'number' && Number.isFinite(part.size)
              ? { size: part.size }
              : {}),
            ...(part.file_id ? { fileId: part.file_id } : {}),
            ...(part.object_id ? { objectId: part.object_id } : {}),
            ...(part.key ? { s3Key: part.key } : {}),
            ...(part.ref ? { ref: part.ref } : {}),
            ...(part.deleted ? { deleted: true } : {}),
          })
        } else if (part.t === 'tool_call' && part.call) {
          calls.push({ id: part.call, name: part.name ?? '', args: part.args ?? '' })
        }
      }
      const content = textParts.join('')
      const reasoningContent = reasoningParts.length > 0 ? reasoningParts.join('') : undefined
      const reasoningMs =
        reasoningContent && node.reasoning_ms && node.reasoning_ms > 0
          ? node.reasoning_ms
          : undefined
      const usage = parseTokenUsage(node.usage)
      const imageGen = parseImageGenMeta(display?.image_gen)
      const body: Message = {
        id:
          uid ||
          (row.no ? `${conversationId}-${row.no}` : `${conversationId}-index-${result.length}`),
        sourceMessageId: uid,
        dbId: row.no,
        parentDbId,
        sessionId: row.branch_id,
        conversationId,
        role: 'assistant',
        content,
        reasoning_content: reasoningContent,
        reasoningStatus: reasoningContent ? 'done' : undefined,
        reasoningMs,
        images: images.length > 0 ? images : undefined,
        ...(imageItems.length > 0 ? { imageItems } : {}),
        ...(assistantFiles.length > 0 ? { attachments: assistantFiles } : {}),
        ...(view.resolved_attachments ? { resolvedAttachments: view.resolved_attachments } : {}),
        ...(imageGen ? { imageGen } : {}),
        timestamp: ts,
        ...spanFields(node.timing?.body),
        speakerModel: origin.speakerModel,
        replyRun: origin.replyRun,
        status: 'sent',
        model: origin.model,
        agent: origin.agent,
        mode: origin.mode,
        agent_name: origin.agentName,
        branch,
        startsBranch: row.starts_branch,
        continuesRun: node.continues_run || undefined,
        incomplete: node.incomplete || undefined,
        superseded: node.superseded || undefined,
        usage,
      }

      const firstTool = calls[0]
      if (firstTool) {
        const firstCall = node.timing?.tools?.[firstTool.id]
        const separateThought =
          !!body.reasoning_content &&
          !!firstCall?.start &&
          shouldShowTimeSeparator(body, {
            timestamp: firstCall.start,
            previousContentAt: firstCall.previous,
          })
        const hasBody =
          hasMessageBody(body.content, body.images, body.imageItems) || separateThought
        if (hasBody) result.push(body)

        for (let i = 0; i < calls.length; i++) {
          const tc = calls[i]
          if (!tc) continue
          const shouldCarryReasoning = i === 0 && !hasBody && !!reasoningContent
          const call: ToolCallState = {
            id: tc.id,
            name: tc.name,
            args: tc.args,
            status: 'done',
            notExecuted: node.superseded || undefined,
          }
          if (!node.superseded) toolCalls.set(tc.id, call)
          result.push({
            id: persistedToolMessageId(conversationId, uid, row.no, tc.id),
            sourceMessageId: uid,
            dbId: i === 0 ? row.no : undefined,
            parentDbId: i === 0 ? parentDbId : undefined,
            sessionId: row.branch_id,
            conversationId,
            role: 'assistant',
            content: '',
            ...(shouldCarryReasoning
              ? {
                  reasoning_content: reasoningContent,
                  reasoningStatus: 'done' as const,
                  reasoningMs,
                }
              : {}),
            timestamp: ts,
            ...spanFields(
              shouldCarryReasoning
                ? joinedSpan(node.timing?.body, node.timing?.tools?.[tc.id])
                : node.timing?.tools?.[tc.id]
            ),
            replyRun: origin.replyRun,
            speakerModel: origin.speakerModel,
            status: 'sent',
            model: origin.model,
            agent: origin.agent,
            mode: origin.mode,
            agent_name: origin.agentName,
            branch: i === 0 ? branch : undefined,
            startsBranch: i === 0 && row.starts_branch,
            incomplete: node.incomplete || undefined,
            superseded: node.superseded || undefined,
            usage: i === 0 && !hasBody ? usage : undefined,
            tool_calls: [call],
          })
        }
        continue
      }

      result.push(body)
      continue
    }

    // user / system → 直接映射
    const role: Message['role'] = node.role === 'system' ? 'system' : 'user'
    const attachments: ImageAttachment[] = []
    if (role === 'user') {
      for (const part of parts) {
        if (part.t !== 'image' && part.t !== 'file') continue
        if (!part.url && !part.data && !part.key && !part.file_id && !part.ref && !part.deleted) {
          continue
        }
        attachments.push({
          ...(part.t === 'file' ? { kind: 'file' as const } : {}),
          mimeType: part.mime || (part.t === 'file' ? 'application/octet-stream' : 'image/png'),
          data: part.deleted ? '' : part.data || '',
          url: part.deleted ? undefined : part.url,
          ...(part.name ? { name: part.name } : {}),
          ...(typeof part.size === 'number' && Number.isFinite(part.size)
            ? { size: part.size }
            : {}),
          ...(part.file_id ? { fileId: part.file_id } : {}),
          ...(part.object_id ? { objectId: part.object_id } : {}),
          // The signed URL is only a preview; edits must resend the durable storage key.
          s3Key: part.key,
          ...(part.ref ? { ref: part.ref } : {}),
          // Only an explicit quote names what it quotes; an upload reusing a key does not.
          ...quoteOf(part.quoted_ref),
          ...(part.deleted ? { deleted: true } : {}),
        })
      }
    }
    const text = parts
      .filter((part) => part.t === 'text')
      .map((part) => part.text ?? '')
      .join('')
    const peer = displayRecord(display?.session_message)
    const fromSessionId =
      typeof peer?.from_session_id === 'string' ? peer.from_session_id : undefined
    const content = fromSessionId && typeof peer?.message === 'string' ? peer.message : text

    const mapped: Message = {
      id:
        uid ||
        (row.no ? `${conversationId}-${row.no}` : `${conversationId}-index-${result.length}`),
      sourceMessageId: uid,
      dbId: row.no,
      parentDbId,
      sessionId: row.branch_id,
      conversationId,
      role,
      content,
      ...(role === 'user' ? { inputText: content } : {}),
      attachments: attachments.length > 0 ? attachments : undefined,
      timestamp: ts,
      ...spanFields(node.timing?.body),
      replyRun: origin.replyRun,
      status: 'sent',
      model: origin.model,
      agent: origin.agent,
      mode: origin.mode,
      agent_name: origin.agentName,
      branch,
      startsBranch: row.starts_branch,
      continuesRun: node.continues_run || undefined,
      fromSessionId,
      systemReminder: parseSystemReminder(display?.system_reminder, display),
      inboxId: view.inbox_seq,
      incomplete: node.incomplete || undefined,
      superseded: node.superseded || undefined,
    }
    result.push(view.notice ? asHiddenNotice(mapped) : mapped)
  }

  return result
}
