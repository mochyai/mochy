import { describe, expect, it } from 'vitest'
import type { Message } from '@/features/chat/types'
import { reconcileMessageList } from './reconcileMessages'

const msg = (over: Partial<Message>): Message => ({
  id: 'm1',
  conversationId: 'c1',
  role: 'assistant',
  content: '',
  timestamp: 1000,
  status: 'sent',
  ...over,
})

describe('reconcileMessageList', () => {
  it('clears vanished transient properties (awaitingResult, trouble, askUser, meta.progress) absent on authoritative messages', () => {
    const existing: Message[] = [
      msg({
        id: 'a1',
        content: 'working',
        trouble: { state: 'retrying', channel: 'A', attempts: [] },
        tool_calls: [
          {
            id: 'tc1',
            name: 'cloud_pull',
            status: 'done',
            awaitingResult: true,
            meta: {
              progress: { done: 2, total: 5, bytes: 100, total_bytes: 250 },
              askUser: { status: 'pending', questionId: 'q1' },
            },
          },
          {
            id: 'tc2',
            name: 'web_fetch',
            status: 'done',
            awaitingResult: true,
            meta: {
              webFetch: { title: 'Docs', url: 'https://example.com' },
              progress: { done: 1, total: 1, bytes: 10, total_bytes: 10 },
            },
          },
        ],
      }),
    ]

    const loaded: Message[] = [
      msg({
        id: 'a1',
        content: 'working',
        tool_calls: [
          {
            id: 'tc1',
            name: 'cloud_pull',
            status: 'done',
            result: 'ok',
          },
          {
            id: 'tc2',
            name: 'web_fetch',
            status: 'done',
            result: 'ok',
            meta: {
              webFetch: { title: 'Docs', url: 'https://example.com' },
            },
          },
        ],
      }),
    ]

    const result = reconcileMessageList(existing, loaded, 'c1')
    expect(result).toHaveLength(1)
    expect(result[0]).toBe(existing[0])
    expect(result[0]?.trouble).toBeUndefined()
    expect(result[0]?.tool_calls?.[0]?.awaitingResult).toBeUndefined()
    expect(result[0]?.tool_calls?.[0]?.meta).toBeUndefined()
    expect(result[0]?.tool_calls?.[1]?.awaitingResult).toBeUndefined()
    expect(result[0]?.tool_calls?.[1]?.meta).toEqual({
      webFetch: { title: 'Docs', url: 'https://example.com' },
    })
  })

  it('preserves a stopped run trouble line on the own tail message while clearing earlier rows', () => {
    const stopped = { state: 'stopped' as const, channel: 'A', attempts: [] }
    const existing: Message[] = [
      msg({
        id: 'a1',
        content: 'first',
        trouble: { state: 'recovered', channel: 'A', attempts: [] },
      }),
      msg({
        id: 'a2',
        content: '',
        sessionId: 'c1',
        trouble: stopped,
      }),
    ]
    const loaded: Message[] = [msg({ id: 'a1', content: 'first' }), msg({ id: 'a2', content: '' })]

    const result = reconcileMessageList(existing, loaded, 'c1')
    expect(result[0]?.trouble).toBeUndefined()
    expect(result[1]?.trouble).toEqual(stopped)
  })
})
