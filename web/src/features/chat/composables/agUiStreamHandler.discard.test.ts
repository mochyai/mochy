import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import { ROUND_DISCARD_EVENT } from './agUiStreamHandler'
import type { Message } from '../types'
import type { WireEvent } from '@/shared/types'

function makeHandler() {
  const messagesMap = { value: {} as Record<string, Message[]> }
  const handler = createWireStreamHandler({
    getConversationId: () => 'conv-1',
    messagesMap,
    onRunComplete: vi.fn(),
  })
  return { handler, messagesMap }
}

function getList(messagesMap: { value: Record<string, Message[]> }, convId: string) {
  return messagesMap.value[convId] ?? []
}

function findAssistant(messagesMap: { value: Record<string, Message[]> }, convId: string) {
  return getList(messagesMap, convId).findLast((m) => m.role === 'assistant')
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-01-01T00:00:00Z'))
})

afterEach(() => {
  vi.useRealTimers()
})

describe(`CUSTOM ${ROUND_DISCARD_EVENT}`, () => {
  const discard = (messageId: string, preserved = false): WireEvent => ({
    type: 'CUSTOM',
    name: ROUND_DISCARD_EVENT,
    value: { message_id: messageId, preserved },
  })

  const deadRound = (handler: ReturnType<typeof makeHandler>['handler']) => {
    handler.handleEvent({ type: 'REASONING_START', messageId: 'dead' })
    handler.handleEvent({ type: 'REASONING_MESSAGE_START', messageId: 'dead:reasoning' })
    handler.handleEvent({
      type: 'REASONING_MESSAGE_CONTENT',
      messageId: 'dead:reasoning',
      delta: 'pondering',
    })
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'dead', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'dead', delta: 'half a' })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'call-dead',
      toolCallName: 'Read',
      parentMessageId: 'dead',
    })
    handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'call-dead', delta: '{"pa' })
  }

  it('keeps a persisted attempt with its images and unfinished tools, then starts a new reply', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    deadRound(handler)
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'image_content',
      value: { messageId: 'dead', url: 'https://example.test/image.png' },
    })
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'run_retry',
      value: { reason: 'request_failed', attempt: 1, max_retries: 10 },
    })
    const event = {
      type: 'CUSTOM',
      name: ROUND_DISCARD_EVENT,
      value: { message_id: 'dead', preserved: true },
    } as WireEvent
    handler.handleEvent(event)
    handler.handleEvent(event)
    const list = getList(messagesMap, 'conv-1')
    const archived = list.filter((m) => m.sourceMessageId === 'dead')
    expect(archived).toHaveLength(2)
    expect(archived.every((m) => m.superseded && m.incomplete && m.status === 'sent')).toBe(true)
    expect(archived.map((m) => m.content).join('')).toBe('half a')
    expect(archived.map((m) => m.reasoning_content ?? '').join('')).toBe('pondering')
    expect(archived.flatMap((m) => m.images ?? [])).toEqual(['https://example.test/image.png'])
    expect(archived.flatMap((m) => m.tool_calls ?? [])).toEqual([
      expect.objectContaining({
        id: 'call-dead',
        args: '{"pa',
        status: 'done',
        awaitingResult: false,
        notExecuted: true,
      }),
    ])
    expect(list.filter((m) => m.retryInfo)).toHaveLength(1)
    expect(list.at(-1)?.superseded).toBeUndefined()
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'fresh', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'fresh', delta: 'new answer' })
    expect(list.at(-1)?.content).toBe('new answer')
    expect(list.filter((m) => m.superseded)).toHaveLength(2)
    expect(archived.every((m) => !m.trouble)).toBe(true)
    expect(list.at(-1)?.trouble?.state).toBe('recovered')
  })

  // The retry notice and the discard of the failed round come from two
  // sides of the server and may arrive in either order.
  it.each([
    ['retry first', false],
    ['discard first', false],
    ['retry first', true],
    ['discard first', true],
  ] as const)(
    'keeps the retry hint across a withdrawn round (%s, preserved=%s)',
    (order, preserved) => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      deadRound(handler)
      const retry: WireEvent = {
        type: 'CUSTOM',
        name: 'run_retry',
        value: { reason: 'request_failed', attempt: 3, max_retries: 10, switchable: true },
      }
      for (const event of order === 'retry first'
        ? [retry, discard('dead', preserved)]
        : [discard('dead', preserved), retry])
        handler.handleEvent(event)

      const waiting = getList(messagesMap, 'conv-1')
      expect(waiting).toHaveLength(preserved ? 3 : 1)
      expect(waiting.at(-1)!.retryInfo).toMatchObject({
        reason: 'request_failed',
        attempt: 3,
        max_retries: 10,
      })
      expect(waiting.at(-1)!.trouble).toMatchObject({ state: 'retrying', switchable: true })
      expect(waiting.filter((m) => m.trouble)).toHaveLength(1)
      handler.handleEvent({ type: 'RUN_ERROR', message: 'upstream unavailable' })
      expect(waiting.find((m) => m.trouble)?.trouble?.state).toBe('stopped')
      expect(waiting.filter((m) => m.superseded).every((m) => !m.trouble)).toBe(true)
    }
  )

  it('a later retry that cannot switch withdraws the switch with its hint', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    const retry = (switchable: boolean): WireEvent => ({
      type: 'CUSTOM',
      name: 'run_retry',
      value: { reason: 'request_failed', attempt: 1, max_retries: 10, switchable },
    })
    handler.handleEvent(retry(true))
    deadRound(handler)
    handler.handleEvent(discard('dead'))
    handler.handleEvent(retry(false))
    const list = getList(messagesMap, 'conv-1')
    expect(list.filter((m) => m.retryInfo)).toHaveLength(1)
    expect(list.filter((m) => m.trouble)).toHaveLength(1)
    expect(list.find((m) => m.trouble)!.trouble!.switchable).toBe(false)
  })

  it('withdraws the round in progress and shows the regenerated one on its own', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    deadRound(handler)
    expect(getList(messagesMap, 'conv-1')).toHaveLength(2)

    handler.handleEvent(discard('dead'))

    const waiting = getList(messagesMap, 'conv-1')
    expect(waiting).toHaveLength(1)
    expect(waiting[0]).toMatchObject({ role: 'assistant', status: 'streaming', content: '' })
    expect(waiting[0]!.reasoning_content).toBeFalsy()
    expect(waiting[0]!.tool_calls).toBeUndefined()
    expect(handler.findTC('call-dead')).toBeUndefined()
    expect(handler.findMsg()).toBe(waiting[0])

    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'fresh', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'fresh', delta: 'whole' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'fresh' })
    handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })

    const list = getList(messagesMap, 'conv-1')
    expect(list).toHaveLength(1)
    expect(list[0]).toMatchObject({ id: 'fresh', content: 'whole', status: 'sent' })
    expect(list[0]!.reasoning_content).toBeFalsy()
  })

  it('keeps the earlier rounds of the reply', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'r1', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'r1', delta: 'first' })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'call-1',
      toolCallName: 'Read',
      parentMessageId: 'r1',
    })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'call-1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'r1' })
    handler.handleEvent({
      type: 'TOOL_CALL_RESULT',
      toolCallId: 'call-1',
      content: 'file',
    })
    deadRound(handler)

    handler.handleEvent(discard('dead'))
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'r2', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'r2', delta: 'second' })

    const list = getList(messagesMap, 'conv-1')
    expect(list.map((m) => m.content)).toEqual(['first', '', 'second'])
    expect(list[1]!.tool_calls?.[0]).toMatchObject({ id: 'call-1', result: 'file' })
    expect(list.some((m) => m.sourceMessageId === 'dead')).toBe(false)
    expect(list[2]).toMatchObject({ id: 'r2', status: 'streaming' })
  })

  it('a regenerated round that opens with a tool call claims the waiting row', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    deadRound(handler)
    handler.handleEvent(discard('dead'))
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'call-fresh',
      toolCallName: 'Read',
      parentMessageId: 'fresh',
    })

    const list = getList(messagesMap, 'conv-1')
    expect(list).toHaveLength(1)
    expect(list[0]!.tool_calls?.map((tc) => tc.id)).toEqual(['call-fresh'])
  })

  it('a discard that names no shown message leaves the screen as it is', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    const placeholder = findAssistant(messagesMap, 'conv-1')
    handler.handleEvent(discard(''))
    handler.handleEvent(discard('unknown'))

    expect(getList(messagesMap, 'conv-1')).toEqual([placeholder])
    expect(handler.findMsg()).toBe(placeholder)
  })
})
