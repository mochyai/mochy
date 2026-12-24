import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import type { StreamHandlerConfig } from '@/features/chat/composables/streamHandlerContract'
import type { Message } from '@/features/chat/types'

function makeHandler(overrides: Partial<StreamHandlerConfig> = {}) {
  const conversationId = { current: 'conv-1' }
  const messagesMap: { value: Record<string, Message[]> } = { value: {} }
  const config: StreamHandlerConfig = {
    getConversationId: () => conversationId.current,
    messagesMap,
    onRunComplete: vi.fn(),
    onRunStarted: vi.fn(),
    ...overrides,
  }
  const effectiveMap = overrides.messagesMap ?? messagesMap
  const handler = createWireStreamHandler(config)
  return { handler, messagesMap: effectiveMap }
}

function getList(messagesMap: { value: Record<string, Message[]> }, convId = 'conv-1'): Message[] {
  return messagesMap.value[convId] ?? []
}

describe('round_remnant live reconciliation', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-01T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('inserts folded M2 ahead of M1, reconciles M1 order/args/images/usage, and accepts kept tool result', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 't1', runId: 'r1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'prefix and tail' })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'c0',
      toolCallName: 'Read',
      parentMessageId: 'm1',
    })
    handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'c0', delta: '{"path":"a"}' })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'c1',
      toolCallName: 'Write',
      parentMessageId: 'm1',
    })
    handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'c1', delta: '{"path":' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c0' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'm1' })

    handler.handleEvent({
      type: 'CUSTOM',
      name: 'round_remnant',
      value: {
        keep_id: 'm1',
        remnant_id: 'm2',
        keep_text: 'prefix',
        keep_calls: [
          {
            id: 'c0',
            name: 'Read',
            args: '{"path":"a"}',
            content_at: 2000,
            previous_content_at: 1000,
          },
        ],
        keep_usage: { input: 10, output: 5, cache_read: 2, total: 15 },
        remnant_text: ' and tail',
        remnant_calls: [{ id: 'c1', name: 'Write', args: '{"path":' }],
        remnant_images: [{ mime_type: 'image/png', url: '/blob/tail.png?sig=1' }],
        remnant_call_ids: ['c1'],
      },
    })

    const list = getList(messagesMap)
    const m2Rows = list.filter((m) => m.sourceMessageId === 'm2')
    const m1Rows = list.filter((m) => m.sourceMessageId === 'm1')
    expect(m2Rows.length).toBeGreaterThanOrEqual(2)
    expect(m2Rows.every((m) => m.incomplete && m.superseded)).toBe(true)

    const m2FirstIdx = list.findIndex((m) => m.sourceMessageId === 'm2')
    const m1FirstIdx = list.findIndex((m) => m.sourceMessageId === 'm1')
    expect(m2FirstIdx).toBeGreaterThanOrEqual(0)
    expect(m2FirstIdx).toBeLessThan(m1FirstIdx)

    const m2Body = m2Rows.find((m) => !m.tool_calls?.length)
    expect(m2Body?.content).toBe(' and tail')
    expect(m2Body?.images).toEqual(['/blob/tail.png?sig=1'])

    const m2Tool = m2Rows.find((m) => m.tool_calls?.length)
    expect(m2Tool?.tool_calls?.[0]?.id).toBe('c1')
    expect(m2Tool?.tool_calls?.[0]?.notExecuted).toBe(true)
    expect(m2Tool?.tool_calls?.[0]?.awaitingResult).toBe(false)

    // M1 must not contain remnant call c1 and must carry reconciled prefix text & usage on body row.
    expect(m1Rows.some((m) => m.tool_calls?.some((tc) => tc.id === 'c1'))).toBe(false)
    const m1Body = m1Rows.find((m) => !m.tool_calls?.length)
    expect(m1Body?.content).toBe('prefix')
    expect(m1Body?.usage).toEqual({ prompt: 10, completion: 5, cached: 2 })

    // Subsequent result for kept call c0 settles cleanly.
    handler.handleEvent({
      type: 'TOOL_CALL_RESULT',
      messageId: 'res-c0',
      toolCallId: 'c0',
      content: 'file-a',
    })
    const m1Tool = getList(messagesMap).find((m) => m.tool_calls?.some((tc) => tc.id === 'c0'))
    expect(m1Tool?.tool_calls?.[0]?.result).toBe('file-a')
  })

  it('keeps every image of a salvaged round with its identity, an unsigned one in its place', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 't1', runId: 'r1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'two pictures' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'm1' })
    const unsigned = {
      s3_key: 'u/o1/images/a.png',
      mime_type: 'image/png',
      ref: 'attachment:/m1/0',
      origin_key: 'key:u/o1/images/a.png',
    }
    const signed = {
      url: '/api/blob/b?sig=1',
      s3_key: 'u/o1/images/b.png',
      mime_type: 'image/png',
      ref: 'attachment:/m1/1',
      source_ref: 'attachment:/n0/0',
      origin_key: 'key:u/o1/images/src.png',
    }
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'round_remnant',
      value: {
        keep_id: 'm1',
        remnant_id: 'm2',
        keep_text: 'two pictures',
        keep_images: [unsigned, signed],
        remnant_images: [{ ...unsigned, ref: 'attachment:/m2/0' }],
      },
    })

    const list = getList(messagesMap)
    const keep = list.find((m) => m.sourceMessageId === 'm1' && !m.tool_calls?.length)
    expect(keep?.images).toEqual(['/api/blob/b?sig=1'])
    expect(keep?.imageItems).toEqual([
      {
        src: '',
        s3Key: 'u/o1/images/a.png',
        mimeType: 'image/png',
        ref: 'attachment:/m1/0',
        originKey: 'key:u/o1/images/a.png',
      },
      {
        src: '/api/blob/b?sig=1',
        s3Key: 'u/o1/images/b.png',
        mimeType: 'image/png',
        ref: 'attachment:/m1/1',
        sourceRef: 'attachment:/n0/0',
        originKey: 'key:u/o1/images/src.png',
      },
    ])
    const remnant = list.find((m) => m.sourceMessageId === 'm2' && !m.tool_calls?.length)
    expect(remnant?.imageItems).toEqual([
      {
        src: '',
        s3Key: 'u/o1/images/a.png',
        mimeType: 'image/png',
        ref: 'attachment:/m2/0',
        originKey: 'key:u/o1/images/a.png',
      },
    ])
  })

  it('reorders keep_calls B,A -> A,B with authoritative args and migrates reasoning/usage cleanly without duplication', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 't1', runId: 'r1' })
    handler.handleEvent({ type: 'REASONING_START', messageId: 'm1' })
    handler.handleEvent({
      type: 'REASONING_MESSAGE_START',
      messageId: 'm1:reasoning',
      role: 'reasoning',
    })
    handler.handleEvent({
      type: 'REASONING_MESSAGE_CONTENT',
      messageId: 'm1:reasoning',
      delta: 'thinking first',
    })
    handler.handleEvent({ type: 'REASONING_MESSAGE_END', messageId: 'm1:reasoning' })
    handler.handleEvent({ type: 'REASONING_END', messageId: 'm1' })
    // Live calls arrive out of canonical order (B before A) with stale args.
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'cB',
      toolCallName: 'Read',
      parentMessageId: 'm1',
    })
    handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'cB', delta: '{"p":"oldB"}' })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'cA',
      toolCallName: 'Read',
      parentMessageId: 'm1',
    })
    handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'cA', delta: '{"p":"oldA"}' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'cB' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'cA' })

    handler.handleEvent({
      type: 'CUSTOM',
      name: 'round_remnant',
      value: {
        keep_id: 'm1',
        remnant_id: 'm2',
        keep_text: '',
        keep_reasoning: 'thinking first',
        keep_reasoning_ms: 420,
        keep_usage: { input: 20, output: 8, cache_read: 0, total: 28 },
        keep_calls: [
          { id: 'cA', name: 'Read', args: '{"p":"authA"}' },
          { id: 'cB', name: 'Read', args: '{"p":"authB"}' },
        ],
        remnant_calls: [{ id: 'c1', name: 'Write', args: '{' }],
        remnant_call_ids: ['c1'],
      },
    })

    const m1Rows = getList(messagesMap).filter((m) => m.sourceMessageId === 'm1')
    expect(m1Rows).toHaveLength(2)
    expect(m1Rows[0]?.tool_calls?.[0]?.id).toBe('cA')
    expect(m1Rows[0]?.tool_calls?.[0]?.args).toBe('{"p":"authA"}')
    expect(m1Rows[0]?.reasoning_content).toBe('thinking first')
    expect(m1Rows[0]?.reasoningMs).toBe(420)
    expect(m1Rows[0]?.usage).toEqual({ prompt: 20, completion: 8, cached: 0 })

    // Former first tool row (cB) must NOT retain duplicated reasoning or usage.
    expect(m1Rows[1]?.tool_calls?.[0]?.id).toBe('cB')
    expect(m1Rows[1]?.tool_calls?.[0]?.args).toBe('{"p":"authB"}')
    expect(m1Rows[1]?.reasoning_content).toBeUndefined()
    expect(m1Rows[1]?.reasoningMs).toBeUndefined()
    expect(m1Rows[1]?.usage).toBeUndefined()
  })

  it('preserves multi-tool persisted M2 rows on F5 + ?from=round replay and keeps normal ?from=round reconnect working', () => {
    const { handler, messagesMap } = makeHandler()
    const remnantEv = {
      type: 'CUSTOM' as const,
      name: 'round_remnant',
      value: {
        keep_id: 'm1',
        remnant_id: 'm2',
        keep_text: 'prefix',
        keep_calls: [{ id: 'c0', name: 'Read', args: '{}' }],
        remnant_calls: [
          { id: 'c1', name: 'Write', args: '{' },
          { id: 'c2', name: 'Read', args: '{}' },
        ],
        remnant_call_ids: ['c1', 'c2'],
      },
    }

    // Live replay without dbId: second identical round_remnant must not duplicate M2.
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 't1', runId: 'r1' })
    handler.handleEvent(remnantEv)
    const countAfterFirst = getList(messagesMap).filter((m) => m.sourceMessageId === 'm2').length
    handler.handleEvent(remnantEv)
    expect(getList(messagesMap).filter((m) => m.sourceMessageId === 'm2')).toHaveLength(
      countAfterFirst
    )

    // Persisted history matching sessionMappers.ts: ONLY the first row of each DB node carries dbId.
    messagesMap.value['conv-1'] = [
      {
        id: 'm2:tool:c1',
        dbId: 101,
        sourceMessageId: 'm2',
        conversationId: 'conv-1',
        role: 'assistant',
        content: '',
        timestamp: 1000,
        incomplete: true,
        superseded: true,
        tool_calls: [
          {
            id: 'c1',
            name: 'Write',
            args: '{',
            status: 'done',
            notExecuted: true,
            awaitingResult: false,
          },
        ],
      },
      {
        id: 'm2:tool:c2',
        // 2nd tool row of persisted M2 has dbId === undefined, exactly like sessionMappers.ts:325.
        sourceMessageId: 'm2',
        conversationId: 'conv-1',
        role: 'assistant',
        content: '',
        timestamp: 1000,
        incomplete: true,
        superseded: true,
        tool_calls: [
          {
            id: 'c2',
            name: 'Read',
            args: '{}',
            status: 'done',
            notExecuted: true,
            awaitingResult: false,
          },
        ],
      },
      {
        id: 'm1',
        dbId: 102,
        sourceMessageId: 'm1',
        conversationId: 'conv-1',
        role: 'assistant',
        content: 'prefix',
        timestamp: 1000,
      },
      {
        id: 'm1:tool:c0',
        sourceMessageId: 'm1',
        conversationId: 'conv-1',
        role: 'assistant',
        content: '',
        timestamp: 1000,
        tool_calls: [{ id: 'c0', name: 'Read', args: '{}', status: 'done', awaitingResult: true }],
      },
    ]

    const h2 = makeHandler({ messagesMap }).handler
    h2.handleEvent({ type: 'RUN_STARTED', threadId: 't1', runId: 'r1' })
    // Existing persisted tool c0 still updates via TOOL_CALL_START (normal ?from=round reconnect).
    h2.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'c0',
      toolCallName: 'Read',
      parentMessageId: 'm1',
    })
    // Replayed TOOL_CALL_START for remnant call c1 under persisted m1 must be dropped.
    h2.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'c1',
      toolCallName: 'Write',
      parentMessageId: 'm1',
    })
    h2.handleEvent(remnantEv)
    h2.handleEvent({
      type: 'TOOL_CALL_RESULT',
      messageId: 'res-c0',
      toolCallId: 'c0',
      content: 'reconnected-result',
    })

    const listAfter = getList(messagesMap)
    // Both persisted M2 tool rows must remain intact!
    expect(listAfter.filter((m) => m.sourceMessageId === 'm2')).toHaveLength(2)
    expect(
      listAfter.some(
        (m) => m.sourceMessageId === 'm1' && m.tool_calls?.some((tc) => tc.id === 'c1')
      )
    ).toBe(false)
    const c0Row = listAfter.find((m) => m.tool_calls?.some((tc) => tc.id === 'c0'))
    expect(c0Row?.tool_calls?.[0]?.result).toBe('reconnected-result')
  })
})
