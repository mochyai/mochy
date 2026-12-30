import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import type { StreamHandlerConfig } from '@/features/chat/composables/streamHandlerContract'
import { keepsWaitingDots } from '@/features/chat/composables/runTroubleState'
import type { Message } from '@/features/chat/types'
import type { WireEvent } from '@/shared/types'

const T0 = new Date('2026-01-01T00:00:00Z').getTime()

function makeHandler(overrides: Partial<StreamHandlerConfig> = {}) {
  const conversationId = { current: 'conv-1' }
  const messagesMap: { value: Record<string, Message[]> } = { value: {} }
  const onRunComplete = vi.fn()
  const handler = createWireStreamHandler({
    getConversationId: () => conversationId.current,
    messagesMap,
    onRunComplete,
    ...overrides,
  })
  handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1', runId: 'run-1' })
  return { handler, messagesMap, onRunComplete }
}

const getList = (messagesMap: { value: Record<string, Message[]> }) =>
  messagesMap.value['conv-1'] ?? []

const troubled = (messagesMap: { value: Record<string, Message[]> }) =>
  getList(messagesMap).filter((m) => m.trouble)

const slowEvent = (extra: Record<string, unknown> = {}): WireEvent => ({
  type: 'CUSTOM',
  name: 'run_retry',
  value: {
    reason: 'slow_ttft',
    attempt: 0,
    switchable: true,
    channel: 'Channel A',
    provider_id: 'pa',
    delay_ms: 20_000,
    ...extra,
  },
})

const failedRetry = (attempt: number): WireEvent => ({
  type: 'CUSTOM',
  name: 'run_retry',
  value: {
    reason: 'request_failed',
    attempt,
    max_retries: 10,
    switchable: true,
    channel: 'Channel A',
    provider_id: 'pa',
    error: `错误 ${attempt}`,
    delay_ms: 2000,
  },
})

describe('agUiStreamHandler slow-TTFT trouble handling', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(T0)
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('records slowTtftSec, switchable, and dock retryHint below waiting dots without a retry countdown', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent(slowEvent())

    const rows = troubled(messagesMap)
    expect(rows).toHaveLength(1)
    expect(rows[0]!.retryInfo).toMatchObject({ reason: 'slow_ttft' })
    expect(rows[0]!.trouble).toEqual({
      state: 'retrying',
      channel: 'Channel A',
      channelId: 'pa',
      slowTtftSec: 20,
      switchable: true,
      attempts: [],
    })
    expect(rows[0]!.trouble).not.toHaveProperty('above')
    expect(rows[0]!.trouble).not.toHaveProperty('nextAt')
  })

  it('keeps slow-TTFT retryHint and trouble on a completed tool row without adding an empty placeholder', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Read' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c1' })
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'c1', content: 'ok' })
    handler.handleEvent(slowEvent())

    const list = getList(messagesMap)
    expect(list).toHaveLength(1)
    expect(list[0]!.tool_calls?.[0]?.id).toBe('c1')
    expect(list[0]!.retryInfo).toMatchObject({ reason: 'slow_ttft' })
    expect(list[0]!.trouble).toMatchObject({
      state: 'retrying',
      slowTtftSec: 20,
      switchable: true,
    })

    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm2', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm2', delta: '继续' })
    expect(troubled(messagesMap)).toEqual([])
    expect(getList(messagesMap).filter((m) => m.retryInfo)).toEqual([])
  })

  it('keeps retryHint and trouble together on the tool row across retries, machine wait, and slow-TTFT', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Read' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c1' })
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'c1', content: 'ok' })
    handler.handleEvent(failedRetry(1))
    handler.handleEvent(slowEvent())

    const list = getList(messagesMap)
    expect(list).toHaveLength(1)
    expect(list[0]!.retryInfo).toMatchObject({ reason: 'slow_ttft' })
    expect(list[0]!.trouble).toMatchObject({ state: 'retrying', slowTtftSec: 20 })
    expect(list[0]!.trouble).not.toHaveProperty('above')

    // Computer disconnect wait followed by slow-TTFT also keeps no orphan streaming placeholder.
    const ctx2 = makeHandler()
    ctx2.handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'c2', toolCallName: 'Read' })
    ctx2.handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c2' })
    ctx2.handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'c2', content: 'ok' })
    ctx2.handler.handleEvent({
      type: 'CUSTOM',
      name: 'run_retry',
      value: {
        reason: 'machine_disconnected',
        attempt: 1,
        phase: 'waiting',
        channel: 'My Mac',
        provider_id: 'pm',
      },
    })
    ctx2.handler.handleEvent(slowEvent({ channel: 'My Mac', provider_id: 'pm' }))
    const list2 = getList(ctx2.messagesMap)
    expect(list2).toHaveLength(1)
    expect(list2[0]!.trouble).toMatchObject({ machine: 'waiting', slowTtftSec: 20 })
  })

  it.each([
    [
      'text output',
      [
        { type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' },
        { type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '你好' },
      ] as WireEvent[],
    ],
    [
      'reasoning output',
      [
        { type: 'REASONING_START', messageId: 'm1' },
        { type: 'REASONING_MESSAGE_CONTENT', messageId: 'm1:reasoning', delta: '思考中' },
      ] as WireEvent[],
    ],
    [
      'tool call start',
      [{ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Read' }] as WireEvent[],
    ],
  ])(
    'clears a pure slow-TTFT notice on %s instead of turning into 0-retry recovery',
    (_, events) => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent(slowEvent())
      for (const ev of events) handler.handleEvent(ev)

      expect(troubled(messagesMap)).toEqual([])
      expect(getList(messagesMap).filter((m) => m.retryInfo)).toEqual([])
    }
  )

  it.each([
    [
      'RUN_ERROR cancelled',
      (h: ReturnType<typeof makeHandler>['handler']) =>
        h.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' }),
    ],
    ['closeStopped', (h: ReturnType<typeof makeHandler>['handler']) => h.closeStopped()],
    [
      'settleTrouble(false)',
      (h: ReturnType<typeof makeHandler>['handler']) => h.settleTrouble(false),
    ],
    [
      'RUN_FINISHED',
      (h: ReturnType<typeof makeHandler>['handler']) =>
        h.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' }),
    ],
    [
      'settleTrouble(true)',
      (h: ReturnType<typeof makeHandler>['handler']) => h.settleTrouble(true),
    ],
  ])('clears a pure slow-TTFT notice on %s without leaving a stopped-error bubble', (_, finish) => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent(slowEvent())
    finish(handler)

    expect(troubled(messagesMap)).toEqual([])
  })

  it('drops the empty placeholder when user stops during a pure slow-TTFT wait', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent(slowEvent())
    handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })

    expect(getList(messagesMap)).toEqual([])
  })

  it('keeps prior failed attempts and transitions to recovered or stopped when slow-TTFT follows retries', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent(failedRetry(1))
    handler.handleEvent(slowEvent({ delay_ms: 15_000 }))
    expect(troubled(messagesMap)[0]!.trouble).toMatchObject({
      state: 'retrying',
      slowTtftSec: 15,
      attempts: [{ at: T0, channel: 'Channel A', error: '错误 1' }],
    })

    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '恢复了' })
    const recovered = troubled(messagesMap)[0]!.trouble!
    expect(recovered.state).toBe('recovered')
    expect(recovered.attempts).toHaveLength(1)
    expect(recovered).not.toHaveProperty('slowTtftSec')

    // Stopping during a slow wait that already had failed attempts keeps the stopped trouble.
    const ctx2 = makeHandler()
    ctx2.handler.handleEvent(failedRetry(1))
    ctx2.handler.handleEvent(slowEvent())
    ctx2.handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })
    expect(troubled(ctx2.messagesMap)[0]!.trouble).toMatchObject({
      state: 'stopped',
      attempts: [{ at: T0, channel: 'Channel A', error: '错误 1' }],
    })
  })

  // The line stays where it happened on a row that shows nothing yet; only the
  // dots come and go.
  it('keeps a failure heading an empty row there when the retry turns slow, its dots below', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent(failedRetry(1))
    const row = troubled(messagesMap)[0]!
    expect(row.trouble).toMatchObject({ state: 'retrying', retry: 1, above: true })
    expect(keepsWaitingDots(row)).toBe(false)

    handler.handleEvent(slowEvent())
    expect(troubled(messagesMap)).toEqual([row])
    expect(row.trouble).toMatchObject({ state: 'retrying', slowTtftSec: 20, above: true })
    expect(keepsWaitingDots(row)).toBe(true)

    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '来了' })
    expect(troubled(messagesMap)[0]!.trouble).toMatchObject({ state: 'recovered', above: true })
  })

  it('keeps a slow wait below where its dots were when the request then fails', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent(slowEvent())
    handler.handleEvent(failedRetry(1))
    const row = troubled(messagesMap)[0]!
    expect(row.trouble).toMatchObject({ state: 'retrying', retry: 1 })
    expect(row.trouble).not.toHaveProperty('above')
    expect(keepsWaitingDots(row)).toBe(false)
  })

  it('preserves computer reconnect record across a slow-TTFT notice until first output', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'run_retry',
      value: {
        reason: 'machine_disconnected',
        attempt: 1,
        phase: 'waiting',
        channel: 'My Mac',
        provider_id: 'pm',
        switchable: true,
      },
    })
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'run_retry',
      value: {
        reason: 'machine_disconnected',
        attempt: 1,
        phase: 'retrying',
        channel: 'My Mac',
        provider_id: 'pm',
        switchable: true,
      },
    })
    handler.handleEvent(slowEvent({ channel: 'My Mac', provider_id: 'pm', delay_ms: 20_000 }))

    expect(troubled(messagesMap)[0]!.trouble).toMatchObject({
      state: 'retrying',
      channel: 'My Mac',
      channelId: 'pm',
      machine: 'reconnected',
      slowTtftSec: 20,
      switchable: true,
      attempts: [],
    })

    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '恢复输出' })
    const recovered = troubled(messagesMap)[0]!.trouble!
    expect(recovered).toMatchObject({
      state: 'recovered',
      channel: 'My Mac',
      channelId: 'pm',
      machine: 'reconnected',
      attempts: [],
    })
    expect(recovered).not.toHaveProperty('slowTtftSec')
  })

  it('still shows a real RUN_ERROR that ends a pure slow-TTFT wait', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent(slowEvent())
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'run_stopped',
      value: {
        kind: 'all_channels_failed',
        channel: 'Channel A',
        provider_id: 'pa',
        error: '首字超时',
        at: '2026-01-01T00:02:00Z',
      },
    })
    handler.handleEvent({ type: 'RUN_ERROR', message: '首字超时' })

    const rows = troubled(messagesMap)
    expect(rows).toHaveLength(1)
    expect(rows[0]!.trouble).toMatchObject({
      state: 'stopped',
      stop: 'all_channels_failed',
      channel: 'Channel A',
    })
    expect(rows[0]!.trouble!.attempts.map((a) => a.error)).toEqual(['首字超时'])
  })

  it.each(['slow_ttft', 'first_frame_timeout'] as const)(
    'preserves switchReason=%s on provider_fallback',
    (reason) => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent(slowEvent())
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'provider_fallback',
        value: {
          from_provider_id: 'pa',
          from_provider_name: 'Channel A',
          to_provider_id: 'pb',
          to_provider_name: 'Channel B',
          reason,
        },
      })

      expect(troubled(messagesMap)[0]!.trouble).toMatchObject({
        state: 'switched',
        from: 'Channel A',
        channel: 'Channel B',
        channelId: 'pb',
        switchReason: reason,
      })
    }
  )

  it('omits switchReason for ordinary fallback reasons', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'provider_fallback',
      value: {
        from_provider_id: 'pa',
        from_provider_name: 'Channel A',
        to_provider_id: 'pb',
        to_provider_name: 'Channel B',
        reason: 'retries_exhausted',
      },
    })

    expect(troubled(messagesMap)[0]!.trouble).not.toHaveProperty('switchReason')
  })

  it('keeps switched state folded during slow-TTFT on the new channel and restores switched on first output', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'provider_fallback',
      value: {
        from_provider_id: 'pa',
        from_provider_name: 'Channel A',
        to_provider_id: 'pb',
        to_provider_name: 'Channel B',
        reason: 'retries_exhausted',
        error: '上游 503',
      },
    })
    handler.handleEvent(slowEvent({ channel: 'Channel B', provider_id: 'pb', delay_ms: 20_000 }))

    const waiting = troubled(messagesMap)[0]!.trouble!
    expect(waiting).toEqual({
      state: 'switched',
      from: 'Channel A',
      channel: 'Channel B',
      channelId: 'pb',
      slowTtftSec: 20,
      switchable: true,
      attempts: [{ at: T0, channel: 'Channel A', error: '上游 503' }],
    })
    expect(waiting).not.toHaveProperty('above')

    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '恢复响应' })
    const settled = troubled(messagesMap)[0]!.trouble!
    expect(settled).toEqual({
      state: 'switched',
      from: 'Channel A',
      channel: 'Channel B',
      channelId: 'pb',
      attempts: [{ at: T0, channel: 'Channel A', error: '上游 503' }],
    })
    expect(settled).not.toHaveProperty('slowTtftSec')
    expect(settled).not.toHaveProperty('switchable')
  })

  it('restores switched or recovered state cleanly when cancelled during an overlaid slow-TTFT wait', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'provider_fallback',
      value: {
        from_provider_id: 'pa',
        from_provider_name: 'Channel A',
        to_provider_id: 'pb',
        to_provider_name: 'Channel B',
        reason: 'retries_exhausted',
        error: '上游 503',
      },
    })
    handler.handleEvent(slowEvent({ channel: 'Channel B', provider_id: 'pb', delay_ms: 20_000 }))
    handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })

    expect(troubled(messagesMap)[0]!.trouble).toEqual({
      state: 'switched',
      from: 'Channel A',
      channel: 'Channel B',
      channelId: 'pb',
      attempts: [{ at: T0, channel: 'Channel A', error: '上游 503' }],
    })

    // A later round hitting slow-TTFT after an earlier recovery stays recovered rather than re-opening old errors.
    const ctx2 = makeHandler()
    ctx2.handler.handleEvent(failedRetry(1))
    ctx2.handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '第一段' })
    ctx2.handler.handleEvent(slowEvent({ delay_ms: 20_000 }))
    expect(troubled(ctx2.messagesMap)[0]!.trouble).toMatchObject({
      state: 'recovered',
      slowTtftSec: 20,
      switchable: true,
    })
    ctx2.handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm2', delta: '第二段' })
    const after = troubled(ctx2.messagesMap)[0]!.trouble!
    expect(after.state).toBe('recovered')
    expect(after).not.toHaveProperty('slowTtftSec')
  })

  it('attaches post-inbox slow-TTFT, switch, and failure notices to the new waiting row instead of the earlier reply', () => {
    const inboxNotice: WireEvent = {
      type: 'CUSTOM',
      name: 'inbox_delivered',
      value: {
        seq: 7,
        kind: 'task_notification',
        message_id: 'notice-7',
        message: { role: 'user', content: '<task-notification>完成</task-notification>' },
      },
    }

    const setupAfterInbox = () => {
      const ctx = makeHandler()
      ctx.handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
      ctx.handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'm1',
        delta: '后台运行中',
      })
      ctx.handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'm1' })
      ctx.handler.handleEvent(inboxNotice)
      return ctx
    }

    // Slow-TTFT sits below the new waiting placeholder's dots, not above it on m1.
    const slowCtx = setupAfterInbox()
    slowCtx.handler.handleEvent(slowEvent())
    const slowList = getList(slowCtx.messagesMap)
    expect(slowList).toHaveLength(3)
    expect(slowList[0]!.trouble).toBeUndefined()
    expect(slowList[2]!.trouble).toMatchObject({ state: 'retrying', slowTtftSec: 20 })
    expect(slowList[2]!.trouble).not.toHaveProperty('above')
    expect(keepsWaitingDots(slowList[2]!)).toBe(true)

    // Fallback switch also attaches to the new waiting placeholder.
    const switchCtx = setupAfterInbox()
    switchCtx.handler.handleEvent({
      type: 'CUSTOM',
      name: 'provider_fallback',
      value: {
        from_provider_id: 'pa',
        from_provider_name: 'Channel A',
        to_provider_id: 'pb',
        to_provider_name: 'Channel B',
        reason: 'retries_exhausted',
      },
    })
    const switchList = getList(switchCtx.messagesMap)
    expect(switchList[0]!.trouble).toBeUndefined()
    expect(switchList[2]!.trouble).toMatchObject({
      state: 'switched',
      from: 'Channel A',
      channel: 'Channel B',
    })
    expect(switchList[2]!.trouble).not.toHaveProperty('above')
    expect(keepsWaitingDots(switchList[2]!)).toBe(true)

    // Normal request failure attaches to the waiting placeholder and hides its waiting dots.
    const failCtx = setupAfterInbox()
    failCtx.handler.handleEvent(failedRetry(1))
    const failList = getList(failCtx.messagesMap)
    expect(failList[0]!.trouble).toBeUndefined()
    expect(failList[2]!.trouble).toMatchObject({ state: 'retrying', retry: 1, above: true })
    expect(keepsWaitingDots(failList[2]!)).toBe(false)
  })
})
