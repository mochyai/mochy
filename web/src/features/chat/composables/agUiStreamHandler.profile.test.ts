import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import type { Message } from '@/features/chat/types'
import type { WireEvent } from '@/shared/types'
import streams from '@/shared/api/sse/testdata/profile-streams.json'

// Streams as the server writes them in each profile
// (internal/run/sse TestProfileStreamsForTheWebClient): a run stopped with
// a message open, a round withdrawn mid-call, and a client reconnected
// mid-call, which profile 3 restates.
const follow = (events: WireEvent[]) => {
  const messagesMap: { value: Record<string, Message[]> } = { value: {} }
  const onRunComplete = vi.fn()
  const onRunError = vi.fn()
  const handler = createWireStreamHandler({
    getConversationId: () => 'conv-1',
    messagesMap,
    onRunComplete,
    onRunError,
  })
  for (const event of events) handler.handleEvent(event)
  return { messages: messagesMap.value['conv-1'], onRunComplete, onRunError, handler }
}

describe('the stream handler under either profile', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-01T00:00:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it.each(streams.map((s) => [s.name, s] as const))(
    'builds the same conversation from either profile: %s',
    (_, stream) => {
      const two = follow(stream.p2 as WireEvent[])
      const three = follow(stream.p3 as WireEvent[])
      expect(three.messages).toEqual(two.messages)
      expect(three.messages?.length).toBeGreaterThan(0)
    }
  )

  it('ends a stopped run as a stop, not an error, in both', () => {
    const stop = streams.find((s) => s.name === 'stop')
    expect(stop).toBeDefined()
    for (const profile of ['p2', 'p3'] as const) {
      const run = follow((stop?.[profile] ?? []) as WireEvent[])
      expect(run.onRunComplete).toHaveBeenCalledTimes(1)
      expect(run.onRunError).not.toHaveBeenCalled()
      expect(run.handler.state.runClosed).toBe(true)
      expect(run.messages?.some((m) => m.status === 'error')).toBe(false)
    }
  })
})
