import { hasMessageBody, toolMessageId } from '@/features/chat/messageIdentity'
import type { Message, ToolCallState } from '@/features/chat/types'
import { parseToolImageItems } from '../mappers/displayMetadata'
import { parseTokenUsage } from '../usage'
import { joinedSpan, spanFields, type ContentSpan } from '../utils/contentTiming'
import { shouldShowTimeSeparator } from '../utils/conversationLabels'

/**
 * CUSTOM event reconciling a salvaged round (`mochy.round_remnant`) into a
 * folded Remnant message (M2) inserted ahead of the authoritative Keep message (M1).
 */
export const ROUND_REMNANT_EVENT = 'round_remnant'

export interface RoundRemnantCall {
  id: string
  name: string
  args: string
  content_at?: number
  previous_content_at?: number
}

// An image as the event signs it: without url when signing failed, its identity kept.
export interface RoundRemnantImage {
  s3_key?: string
  mime_type?: string
  url?: string
  ref?: string
  source_ref?: string
  origin_key?: string
}

export interface RoundRemnantPayload {
  keep_id?: string
  remnant_id?: string
  keep_text?: string
  keep_reasoning?: string
  keep_reasoning_ms?: number
  keep_usage?: unknown
  keep_calls?: RoundRemnantCall[]
  keep_images?: RoundRemnantImage[]
  keep_body_timing?: ContentSpan
  remnant_text?: string
  remnant_reasoning?: string
  remnant_calls?: RoundRemnantCall[]
  remnant_images?: RoundRemnantImage[]
  remnant_call_ids?: string[]
}

export interface RoundRemnantContext {
  list: Message[]
  isPersisted: (id: string | undefined) => boolean
  makeAssistantMsg: (id: string, extra?: Partial<Message>) => Message
}

// A salvaged round's images as a message holds them: the signed URLs, and the items that
// keep an unsigned image's place by its storage key.
const roundImages = (imgs?: RoundRemnantImage[]) => {
  const items = parseToolImageItems(imgs)
  return { urls: items.map((item) => item.src).filter(Boolean), items }
}

const callSpan = (c: RoundRemnantCall): ContentSpan | undefined =>
  c.content_at
    ? { start: c.content_at, end: c.content_at, previous: c.previous_content_at }
    : undefined

export function reconcileRoundRemnant(raw: unknown, ctx: RoundRemnantContext): boolean {
  if (!raw || typeof raw !== 'object') return false
  const v = raw as RoundRemnantPayload
  const keepId = typeof v.keep_id === 'string' ? v.keep_id : ''
  const remnantId = typeof v.remnant_id === 'string' ? v.remnant_id : ''
  if (!keepId || !remnantId) return false

  const { list, isPersisted, makeAssistantMsg } = ctx
  const remCallSet = new Set(v.remnant_call_ids ?? [])

  if (isPersisted(keepId)) {
    const remnantPersisted = isPersisted(remnantId)
    for (let i = list.length - 1; i >= 0; i--) {
      const m = list[i]
      if (!m || m.dbId !== undefined) continue
      if (
        (!remnantPersisted && m.sourceMessageId === remnantId) ||
        (m.sourceMessageId === keepId && m.tool_calls?.some((tc) => remCallSet.has(tc.id)))
      ) {
        list.splice(i, 1)
      }
    }
    return false
  }

  const hasRemnant = list.some((m) => m.sourceMessageId === remnantId)
  let firstM1Idx = -1
  let existingBody: Message | undefined
  const existingTools = new Map<string, Message>()
  for (let i = 0; i < list.length; i++) {
    const m = list[i]
    if (!m || (m.sourceMessageId !== keepId && m.id !== keepId)) continue
    if (firstM1Idx < 0) firstM1Idx = i
    const tc = m.tool_calls?.[0]
    if (tc) {
      if (!remCallSet.has(tc.id)) existingTools.set(tc.id, m)
    } else if (!existingBody) {
      existingBody = m
    }
  }
  if (firstM1Idx < 0) firstM1Idx = list.length

  for (let i = list.length - 1; i >= 0; i--) {
    const m = list[i]
    if (m && (m.sourceMessageId === keepId || m.id === keepId)) list.splice(i, 1)
  }

  const keepImages = roundImages(v.keep_images)
  const keepUsage = v.keep_usage ? parseTokenUsage(v.keep_usage) : undefined
  const keepCalls = v.keep_calls ?? []
  const keepText = v.keep_text ?? ''
  const keepReasoning = v.keep_reasoning ?? ''
  const keepReasoningMs =
    typeof v.keep_reasoning_ms === 'number' && v.keep_reasoning_ms > 0
      ? v.keep_reasoning_ms
      : undefined
  const bodySpan = v.keep_body_timing

  const firstKeepCall = keepCalls[0]
  const bodyProbe = {
    timestamp: bodySpan?.start ?? existingBody?.timestamp ?? 0,
    contentEnd: bodySpan?.end ?? bodySpan?.start ?? existingBody?.contentEnd ?? 0,
    previousContentAt: bodySpan?.previous ?? existingBody?.previousContentAt,
  }
  const separateThought =
    !!keepReasoning &&
    !!firstKeepCall?.content_at &&
    shouldShowTimeSeparator(bodyProbe, {
      timestamp: firstKeepCall.content_at,
      previousContentAt: firstKeepCall.previous_content_at,
    })
  const hasKeepBody = hasMessageBody(keepText, keepImages.urls, keepImages.items) || separateThought

  const keptToolRows: Message[] = keepCalls.map((kc, i) => {
    const row =
      existingTools.get(kc.id) ??
      makeAssistantMsg(toolMessageId(keepId, kc.id), {
        sourceMessageId: keepId,
        status: 'sent',
        streamConnected: false,
      })
    row.id = toolMessageId(keepId, kc.id)
    row.sourceMessageId = keepId
    row.content = ''
    row.status = 'sent'
    row.streamConnected = false
    const prevTc = row.tool_calls?.[0]
    const tc: ToolCallState = {
      ...prevTc,
      id: kc.id,
      name: kc.name,
      args: kc.args,
      contentAt: kc.content_at ?? prevTc?.contentAt,
      previousContentAt: kc.previous_content_at ?? prevTc?.previousContentAt,
      status: prevTc?.status === 'error' ? 'error' : 'done',
      awaitingResult: prevTc?.result === undefined && prevTc?.status !== 'error',
    }
    row.tool_calls = [tc]
    const toolSpan = callSpan(kc)
    const carryReasoning = i === 0 && !hasKeepBody && !!keepReasoning
    row.reasoning_content = undefined
    row.reasoningStatus = undefined
    row.reasoningMs = undefined
    row.usage = undefined
    if (carryReasoning) {
      row.reasoning_content = keepReasoning
      row.reasoningStatus = 'done'
      if (keepReasoningMs !== undefined) row.reasoningMs = keepReasoningMs
      Object.assign(row, spanFields(joinedSpan(bodySpan, toolSpan)))
    } else if (toolSpan) {
      Object.assign(row, spanFields(toolSpan))
    }
    if (i === 0 && !hasKeepBody && keepUsage) row.usage = keepUsage
    return row
  })

  const m1Rows: Message[] = []
  if (hasKeepBody) {
    const bodyRow =
      existingBody ??
      makeAssistantMsg(keepId, {
        sourceMessageId: keepId,
        reasoning_content: '',
        images: [],
      })
    bodyRow.id = keepId
    bodyRow.sourceMessageId = keepId
    bodyRow.content = keepText
    bodyRow.reasoning_content = keepReasoning
    bodyRow.reasoningStatus = keepReasoning ? 'done' : undefined
    bodyRow.reasoningMs = keepReasoningMs
    bodyRow.images = keepImages.urls
    bodyRow.imageItems = keepImages.items.length > 0 ? keepImages.items : undefined
    bodyRow.usage = keepUsage
    bodyRow.contentStreamEnded = true
    bodyRow.status = 'sent'
    bodyRow.streamConnected = false
    if (bodySpan?.start) Object.assign(bodyRow, spanFields(bodySpan))
    m1Rows.push(bodyRow)
  }
  m1Rows.push(...keptToolRows)

  const m2Rows: Message[] = []
  if (!hasRemnant) {
    const remText = v.remnant_text ?? ''
    const remReasoning = v.remnant_reasoning ?? ''
    const remImages = roundImages(v.remnant_images)
    const remCalls = v.remnant_calls ?? []
    const hasRemBody = hasMessageBody(remText, remImages.urls, remImages.items)
    const makeRemnantBody = () =>
      makeAssistantMsg(remnantId, {
        sourceMessageId: remnantId,
        content: remText,
        reasoning_content: remReasoning,
        reasoningStatus: remReasoning ? 'done' : undefined,
        images: remImages.urls,
        ...(remImages.items.length > 0 ? { imageItems: remImages.items } : {}),
        status: 'sent',
        streamConnected: false,
        contentStreamEnded: true,
        incomplete: true,
        superseded: true,
      })
    if (remCalls.length > 0) {
      if (hasRemBody) m2Rows.push(makeRemnantBody())
      for (let i = 0; i < remCalls.length; i++) {
        const rc = remCalls[i]
        if (!rc) continue
        const carryReasoning = i === 0 && !hasRemBody && !!remReasoning
        const toolSpan = callSpan(rc)
        m2Rows.push(
          makeAssistantMsg(toolMessageId(remnantId, rc.id), {
            sourceMessageId: remnantId,
            content: '',
            ...(carryReasoning
              ? { reasoning_content: remReasoning, reasoningStatus: 'done' as const }
              : {}),
            ...(toolSpan ? spanFields(toolSpan) : {}),
            status: 'sent',
            streamConnected: false,
            incomplete: true,
            superseded: true,
            tool_calls: [
              {
                id: rc.id,
                name: rc.name,
                args: rc.args,
                status: 'done',
                notExecuted: true,
                awaitingResult: false,
                contentAt: rc.content_at,
                previousContentAt: rc.previous_content_at,
              },
            ],
          })
        )
      }
    } else if (hasRemBody || remReasoning) {
      m2Rows.push(makeRemnantBody())
    }
  }

  const insertAt = Math.min(firstM1Idx, list.length)
  list.splice(insertAt, 0, ...m2Rows, ...m1Rows)
  return true
}
