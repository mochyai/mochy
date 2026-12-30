import { createPinia, setActivePinia } from 'pinia'
import { usePreviewRevocations } from '@/shared/stores/previewRevocations'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createWireStreamHandler } from '@/features/chat/composables/wireStreamHandler'
import type { StreamHandlerConfig } from '@/features/chat/composables/streamHandlerContract'
import { keepsWaitingDots } from '@/features/chat/composables/runTroubleState'
import type { Message } from '@/features/chat/types'
import { toolCallDisplayStatus } from '@/features/chat/utils/toolCallDisplayStatus'
import { questionRecovery } from '@/features/chat/questionRecoveryStorage'
import type { Profile2Event, WireEvent } from '@/shared/types'
import { upcast } from '@/shared/api/sse/mochyProfile'

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

/** Minimal config factory. Each test gets an isolated handler + messagesMap. */
function makeConfig(overrides: Partial<StreamHandlerConfig> = {}) {
  const conversationId = { current: 'conv-1' }
  const messagesMap: { value: Record<string, Message[]> } = { value: {} }
  const onRunComplete = vi.fn()
  const onRunStarted = vi.fn()

  const config: StreamHandlerConfig = {
    getConversationId: () => conversationId.current,
    messagesMap,
    onRunComplete,
    onRunStarted,
    ...overrides,
    // allow overrides to supply their own messagesMap / callbacks
  }

  // If overrides supplied messagesMap, use that reference instead
  const effectiveMap = overrides.messagesMap ?? messagesMap

  return { config, conversationId, messagesMap: effectiveMap, onRunComplete, onRunStarted }
}

function makeHandler(overrides: Partial<StreamHandlerConfig> = {}) {
  const ctx = makeConfig(overrides)
  const handler = createWireStreamHandler(ctx.config)
  return { ...ctx, handler }
}

/** Shorthand to get the message list for the current conversation. */
function getList(messagesMap: { value: Record<string, Message[]> }, convId: string): Message[] {
  return messagesMap.value[convId] ?? []
}

function findAssistant(
  messagesMap: { value: Record<string, Message[]> },
  convId: string
): Message | undefined {
  const list = getList(messagesMap, convId)
  return [...list].reverse().find((m) => m.role === 'assistant')
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-01-01T00:00:00Z'))
})

afterEach(() => {
  vi.useRealTimers()
})

describe('createAgUiStreamHandler', () => {
  it('invalidates a closed preview even when the chat card is off screen', () => {
    setActivePinia(createPinia())
    const { handler } = makeHandler()
    const state = usePreviewRevocations()
    for (const tool of ['Read', 'Preview']) {
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: tool, toolCallName: tool })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: tool })
      handler.handleEvent({
        type: 'TOOL_CALL_RESULT',
        toolCallId: tool,
        content: JSON.stringify({ preview_id: 'pv-live', closed: true }),
      })
      expect(Boolean(state.revokedPreviewIds['pv-live'])).toBe(tool === 'Preview')
    }
  })

  it('shows recovery after completed tools and clears it without adding another reply', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1', runId: 'run-1' })
    handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'tool-1', toolCallName: 'Read' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tool-1' })
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'tool-1', content: 'saved result' })
    const retry = (phase: string) =>
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'run_retry',
        value: { reason: 'machine_disconnected', attempt: 1, phase },
      })
    retry('waiting')
    expect(findAssistant(messagesMap, 'conv-1')?.retryInfo).toMatchObject({
      reason: 'machine_disconnected',
      phase: 'waiting',
    })
    retry('retrying')
    expect(findAssistant(messagesMap, 'conv-1')?.retryInfo).toMatchObject({
      reason: 'machine_disconnected',
      phase: 'retrying',
    })
    const count = getList(messagesMap, 'conv-1').length
    retry('recovered')
    retry('recovered') // Replayed clears are idempotent.
    expect(getList(messagesMap, 'conv-1')).toHaveLength(count)
    expect(getList(messagesMap, 'conv-1').every((m) => !m.retryInfo)).toBe(true)
    expect(handler.findTC('tool-1')?.tc.result).toBe('saved result')
    handler.handleEvent({ type: 'REASONING_START', messageId: 'after' })
    handler.handleEvent({
      type: 'REASONING_MESSAGE_CONTENT',
      messageId: 'after:reasoning',
      delta: '继续处理',
    })
    expect(getList(messagesMap, 'conv-1').every((m) => !m.retryInfo)).toBe(true)
  })

  it('shows a retry after the tools when the text ran past its tool call start', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1', runId: 'run-1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'r1', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'r1', delta: '先看一下' })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'call-1',
      toolCallName: 'Bash',
      parentMessageId: 'r1',
    })
    // The model's last text chunk lands after the tool call opened (seen in production).
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'r1', delta: '目录。' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'call-1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'r1' })
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'call-1', content: 'ls output' })
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'run_retry',
      value: { reason: 'machine_disconnected', attempt: 1, phase: 'waiting' },
    })

    const list = getList(messagesMap, 'conv-1')
    expect(list.map((m) => m.id.split('-')[0])).toEqual(['r1', 'r1:tc:call'])
    expect(list[0]).toMatchObject({ content: '先看一下目录。', status: 'sent' })
    expect(list[0]!.retryInfo).toBeUndefined()
    expect(list[1]).toMatchObject({ retryInfo: { reason: 'machine_disconnected' } })

    // The next round opens below the tools without overwriting r1.
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'r2', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'r2', delta: '好了' })
    const after = getList(messagesMap, 'conv-1')
    expect(after).toHaveLength(3)
    expect(after[2]).toMatchObject({ id: 'r2', content: '好了', status: 'streaming' })
    expect(after[2]!.retryInfo).toBeUndefined()
    expect(after[0]!.content).toBe('先看一下目录。')
  })

  it.each(['RUN_FINISHED', 'RUN_ERROR'] as const)('clears a recovery hint on %s', (type) => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1', runId: 'run-1' })
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'run_retry',
      value: {
        reason: 'machine_disconnected',
        attempt: 1,
        phase: 'waiting',
      },
    })
    handler.handleEvent(
      type === 'RUN_ERROR'
        ? { type, code: 'machine_disconnected', message: '电脑连接中断' }
        : { type, threadId: 'thread-1', runId: 'run-1' }
    )
    expect(getList(messagesMap, 'conv-1').every((m) => !m.retryInfo)).toBe(true)
  })

  // -----------------------------------------------------------------------
  // 1. RUN_STARTED — no initialAssistantMsgId
  // -----------------------------------------------------------------------
  describe('RUN_STARTED', () => {
    it('updates agent metadata, calls onRunStarted, creates placeholder when no initialAssistantMsgId', () => {
      const { handler, messagesMap, onRunStarted } = makeHandler()

      const event: WireEvent = {
        type: 'RUN_STARTED',
        threadId: 'thread-1',
        runId: 'run-1',
        agentId: 'agent-42',
        agentName: 'MyAgent',
      }
      handler.handleEvent(event)

      expect(onRunStarted).toHaveBeenCalledWith(upcast(event as Profile2Event))

      // Placeholder created
      const list = getList(messagesMap, 'conv-1')
      expect(list).toHaveLength(1)
      const msg = list[0] as Message
      expect(msg.role).toBe('assistant')
      expect(msg.status).toBe('streaming')
      expect(msg.content).toBe('')
      expect(msg.agent).toBe('agent-42')
      expect(msg.agent_name).toBe('MyAgent')

      // state updated
      expect(handler.state.streamAgent).toBe('agent-42')
      expect(handler.state.streamAgentName).toBe('MyAgent')
      expect(handler.state.assistantMsgId).toBe(msg.id)
    })

    it('marks temporary Agent messages without inventing a preset ID', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1', mode: 'agent' })
      const message = getList(messagesMap, 'conv-1')[0]!
      expect(message.mode).toBe('agent')
      expect(message.agent).toBeUndefined()
    })

    it('clears inherited preset metadata when the server confirms Chat mode', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({
        type: 'RUN_STARTED',
        threadId: 'thread-1',
        mode: 'agent',
        agentId: 'saved',
        agentName: 'Saved',
      })
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1', mode: 'chat' })
      const message = getList(messagesMap, 'conv-1')[0]!
      expect(message.mode).toBe('chat')
      expect(message.agent).toBeUndefined()
      expect(message.agent_name).toBeUndefined()
    })

    // 2. RUN_STARTED with initialAssistantMsgId — skips placeholder
    it('skips placeholder creation when initialAssistantMsgId is provided, uses existing message', () => {
      const messagesMap: { value: Record<string, Message[]> } = { value: {} }
      const existingMsg: Message = {
        id: 'existing-123',
        conversationId: 'conv-1',
        role: 'assistant',
        content: '',
        timestamp: Date.now(),
        status: 'streaming',
      }
      messagesMap.value['conv-1'] = [existingMsg]

      const { handler, onRunStarted } = makeHandler({
        messagesMap,
        initialAssistantMsgId: 'existing-123',
      })

      handler.handleEvent({
        type: 'RUN_STARTED',
        threadId: 'thread-1',
        agentId: 'bot-7',
        agentName: 'BotSeven',
        model: 'gpt-4o',
      })

      expect(onRunStarted).toHaveBeenCalledTimes(1)
      // No new message appended — still just the one we seeded
      expect(messagesMap.value['conv-1']).toHaveLength(1)
      // Existing message updated with agent metadata
      expect(existingMsg.agent).toBe('bot-7')
      expect(existingMsg.agent_name).toBe('BotSeven')
      expect(existingMsg.model).toBe('gpt-4o')
      expect(handler.state.streamModel).toBe('gpt-4o')
      expect(handler.state.assistantMsgId).toBe('existing-123')
    })
  })

  // -----------------------------------------------------------------------
  // 3. TEXT_MESSAGE_START
  // -----------------------------------------------------------------------
  describe('TEXT_MESSAGE_START', () => {
    it('creates new message when no existing streaming msg', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'msg-100',
        role: 'assistant',
      })

      const list = getList(messagesMap, 'conv-1')
      // ensurePlaceholder creates one, then TEXT_MESSAGE_START finds it as streaming and updates its id
      expect(list).toHaveLength(1)
      expect(list[0]?.id).toBe('msg-100')
      expect(list[0]?.status).toBe('streaming')
      expect(handler.state.assistantMsgId).toBe('msg-100')
    })

    it('updates ID on existing streaming message instead of creating a new one', () => {
      const { handler, messagesMap } = makeHandler()

      // Create a placeholder via RUN_STARTED
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      expect(getList(messagesMap, 'conv-1')).toHaveLength(1)

      // TEXT_MESSAGE_START should reuse the existing streaming msg
      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'real-msg-1',
        role: 'assistant',
      })

      const list = getList(messagesMap, 'conv-1')
      expect(list).toHaveLength(1)
      expect(list[0]?.id).toBe('real-msg-1')
      expect(handler.state.assistantMsgId).toBe('real-msg-1')
    })

    it('creates new message when existing streaming msg has been marked sent', () => {
      const { handler, messagesMap } = makeHandler()

      // Create and close a first message
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'msg-a',
        delta: 'hello',
      })
      // Manually mark sent to simulate a completed message
      ;(getList(messagesMap, 'conv-1')[0] as Message).status = 'sent'

      // Now a new TEXT_MESSAGE_START should create a new message
      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'msg-b',
        role: 'assistant',
      })

      const list = getList(messagesMap, 'conv-1')
      // placeholder + new message
      expect(list).toHaveLength(2)
      expect(list[1]?.id).toBe('msg-b')
      expect(list[1]?.status).toBe('streaming')
    })
  })

  // -----------------------------------------------------------------------
  // 4. TEXT_MESSAGE_CONTENT
  // -----------------------------------------------------------------------
  describe('TEXT_MESSAGE_CONTENT', () => {
    it('appends delta to content', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'Hello' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: ' World' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.content).toBe('Hello World')
    })

    it('transitions reasoningStatus from thinking to done when text content arrives', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoningStatus).toBe('thinking')

      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'answer' })
      expect(msg?.reasoningStatus).toBe('done')
    })
  })

  // -----------------------------------------------------------------------
  // 5. REASONING_START / REASONING_MESSAGE_START
  // -----------------------------------------------------------------------
  describe('REASONING_START / REASONING_MESSAGE_START', () => {
    it('REASONING_START sets reasoningStatus to thinking', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoningStatus).toBe('thinking')
    })

    it('REASONING_MESSAGE_START sets reasoningStatus to thinking', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_START',
        messageId: 'rm1',
        role: 'reasoning',
      })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoningStatus).toBe('thinking')
    })
  })

  // -----------------------------------------------------------------------
  // 6. REASONING_MESSAGE_CONTENT
  // -----------------------------------------------------------------------
  describe('REASONING_MESSAGE_CONTENT', () => {
    it('appends delta to reasoning_content and keeps thinking status', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'step 1, ',
      })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'step 2',
      })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoning_content).toBe('step 1, step 2')
      expect(msg?.reasoningStatus).toBe('thinking')
    })
  })

  // -----------------------------------------------------------------------
  // 7. REASONING_MESSAGE_END / REASONING_END
  // -----------------------------------------------------------------------
  describe('REASONING_MESSAGE_END / REASONING_END', () => {
    it('REASONING_MESSAGE_END sets reasoningStatus to done', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoningStatus).toBe('thinking')

      handler.handleEvent({ type: 'REASONING_MESSAGE_END', messageId: 'rm1' })
      expect(msg?.reasoningStatus).toBe('done')
    })

    it('REASONING_END sets reasoningStatus to done', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'thought',
      })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'r1' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoningStatus).toBe('done')
    })

    it('does nothing if reasoningStatus is not thinking', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoningStatus).toBeUndefined()

      handler.handleEvent({ type: 'REASONING_END', messageId: 'r1' })
      expect(msg?.reasoningStatus).toBeUndefined()
    })

    it('verifies REASONING_END ownership before closing active reasoning state', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({ type: 'REASONING_MESSAGE_CONTENT', messageId: 'rm1', delta: 'first' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r2' })
      handler.handleEvent({ type: 'REASONING_MESSAGE_CONTENT', messageId: 'rm2', delta: 'second' })

      // Stale REASONING_END for r1 must not close r2's active reasoning.
      handler.handleEvent({ type: 'REASONING_END', messageId: 'r1' })
      const list = messagesMap.value['conv-1'] ?? []
      expect(list.find((m) => m.id === 'r2')?.reasoningStatus).toBe('thinking')

      // Stale REASONING_MESSAGE_END for rm1 must not close r2's active reasoning either.
      handler.handleEvent({ type: 'REASONING_MESSAGE_END', messageId: 'rm1' })
      expect(list.find((m) => m.id === 'r2')?.reasoningStatus).toBe('thinking')

      handler.handleEvent({ type: 'REASONING_END', messageId: 'r2' })
      expect(list.find((m) => m.id === 'r2')?.reasoningStatus).toBe('done')
    })

    it('uses a monotonic counter tie-breaker so same-millisecond stream placeholders get unique ids', () => {
      const nowSpy = vi.spyOn(Date, 'now').mockReturnValue(1_700_000_000_000)
      try {
        const a = makeHandler({ getConversationId: () => 'conv-a' })
        const b = makeHandler({ getConversationId: () => 'conv-b' })
        a.handler.handleEvent({ type: 'RUN_STARTED', threadId: 't1' })
        b.handler.handleEvent({ type: 'RUN_STARTED', threadId: 't2' })
        const idA = a.messagesMap.value['conv-a']?.[0]?.id
        const idB = b.messagesMap.value['conv-b']?.[0]?.id
        expect(idA).toBeTruthy()
        expect(idB).toBeTruthy()
        expect(idA).not.toBe(idB)
      } finally {
        nowSpy.mockRestore()
      }
    })
  })

  // -----------------------------------------------------------------------
  // 8. TOOL_CALL_START — empty placeholder (splice + carry reasoning)
  // -----------------------------------------------------------------------
  describe('TOOL_CALL_START', () => {
    it('turns the empty placeholder into the tool call row, reasoning included', () => {
      const { handler, messagesMap } = makeHandler()

      // Set up an empty streaming placeholder with reasoning
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'msg-1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'reasoning text',
      })

      const list = getList(messagesMap, 'conv-1')
      expect(list).toHaveLength(1)
      const placeholder = list[0]!
      const placeholderId = placeholder.id

      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'search',
        parentMessageId: 'msg-1',
      })

      // The waiting row on screen is the tool row: same object, so its bubble stays
      // mounted; it is renamed to the tool call's id.
      expect(list.find((m) => m.id === placeholderId)).toBeUndefined()
      expect(list).toHaveLength(1)
      const tcMsg = list[0]!
      expect(tcMsg).toBe(placeholder)
      expect(tcMsg.id).toBe('msg-1:tc:tc-1')
      expect(tcMsg.status).toBe('streaming')
      expect(tcMsg.tool_calls).toHaveLength(1)
      expect(tcMsg.tool_calls![0]!.id).toBe('tc-1')
      expect(tcMsg.tool_calls![0]!.name).toBe('search')
      expect(tcMsg.tool_calls![0]!.status).toBe('running')
      // Reasoning carried over
      expect(tcMsg.reasoning_content).toBe('reasoning text')
      expect(tcMsg.reasoningStatus).toBe('thinking')
    })

    // 9. TOOL_CALL_START with content — marks existing msg as sent
    it('marks existing msg as sent instead of splicing when it has content', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'm1',
        delta: 'some text',
      })

      const list = getList(messagesMap, 'conv-1')
      expect(list).toHaveLength(1)
      expect(list[0]!.content).toBe('some text')

      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-2',
        toolCallName: 'calculate',
      })

      // Original message kept and marked sent
      expect(list).toHaveLength(2)
      expect(list[0]!.status).toBe('sent')
      expect(list[0]!.content).toBe('some text')
      // New TC message appended
      expect(list[1]!.id).toBe('tc-tc-2')
      expect(list[1]!.tool_calls![0]!.name).toBe('calculate')
    })

    it('defaults tool name to "tool_call" when toolCallName is absent', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-3',
      } as WireEvent)

      const list = getList(messagesMap, 'conv-1')
      // the placeholder became the tc msg
      const tcMsg = list.find((m) => m.id === 'tc-tc-3')
      expect(tcMsg?.tool_calls![0]!.name).toBe('tool_call')
    })
  })

  // -----------------------------------------------------------------------
  // 10. TOOL_CALL_ARGS — append, not overwrite
  // -----------------------------------------------------------------------
  describe('TOOL_CALL_ARGS', () => {
    it('APPENDS delta (not overwrites) with multiple sequential deltas', () => {
      const { handler } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-a',
        toolCallName: 'search',
      })

      handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'tc-a', delta: '{"q' })
      handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'tc-a', delta: 'uery"' })
      handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'tc-a', delta: ':"hello"}' })

      const found = handler.findTC('tc-a')
      expect(found).toBeDefined()
      expect(found!.tc.args).toBe('{"query":"hello"}')
    })

    it('starts from empty string when args is initially undefined', () => {
      const { handler } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-b',
        toolCallName: 'fn',
      })

      const before = handler.findTC('tc-b')
      expect(before!.tc.args).toBeUndefined()

      handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'tc-b', delta: 'abc' })
      expect(handler.findTC('tc-b')!.tc.args).toBe('abc')
    })
  })

  // -----------------------------------------------------------------------
  // 11. TOOL_CALL_END
  // -----------------------------------------------------------------------
  describe('TOOL_CALL_END', () => {
    it('sets tc.status to done and msg.status to sent', () => {
      const { handler } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-end',
        toolCallName: 'fn',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-end' })

      const found = handler.findTC('tc-end')
      expect(found!.tc.status).toBe('done')
      expect(found!.msg.status).toBe('sent')
    })
  })

  // -----------------------------------------------------------------------
  // 12. TOOL_CALL_RESULT
  // -----------------------------------------------------------------------
  describe('TOOL_CALL_RESULT', () => {
    it('sets tc.result', () => {
      const { handler } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-res',
        toolCallName: 'fn',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_RESULT',
        toolCallId: 'tc-res',
        content: '{"answer":42}',
      })

      const found = handler.findTC('tc-res')
      expect(found!.tc.result).toBe('{"answer":42}')
    })
  })

  // Requirement: the moment a thought ends, its row learns how long it took.
  describe('CUSTOM reasoning_duration', () => {
    it('lands on the row that holds the thought, also when the round opens with a tool call', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'm1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_START',
        messageId: 'm1:reasoning',
        role: 'reasoning',
      })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'm1:reasoning',
        delta: '想',
      })
      handler.handleEvent({ type: 'REASONING_MESSAGE_END', messageId: 'm1:reasoning' })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'm1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 't1',
        toolCallName: 'Read',
        parentMessageId: 'm1',
      })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'reasoning_duration',
        value: { message_id: 'm1', duration_ms: 3400 },
      })
      const thought = getList(messagesMap, 'conv-1').find((m) => m.reasoning_content)
      expect(thought?.reasoningMs).toBe(3400)
    })

    it("moves with the thought when the round's text arrives after its tool call", () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'm1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'm1:reasoning',
        delta: '想',
      })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'm1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 't1',
        toolCallName: 'Read',
        parentMessageId: 'm1',
      })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'reasoning_duration',
        value: { message_id: 'm1', duration_ms: 5100 },
      })
      handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '答' })
      const rows = getList(messagesMap, 'conv-1').filter((m) => m.sourceMessageId === 'm1')
      const thought = rows.filter((m) => m.reasoning_content)
      expect(thought).toHaveLength(1)
      expect(thought[0]?.content).toBe('答')
      expect(thought[0]?.reasoningMs).toBe(5100)
      expect(rows.filter((m) => m.reasoningMs !== undefined)).toHaveLength(1)
    })

    it('ignores an unknown round or an unreadable value', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'm1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'm1:reasoning',
        delta: '想',
      })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'reasoning_duration',
        value: { message_id: 'other', duration_ms: 10 },
      })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'reasoning_duration',
        value: { message_id: 'm1', duration_ms: 'x' },
      })
      expect(
        getList(messagesMap, 'conv-1').find((m) => m.reasoning_content)?.reasoningMs
      ).toBeUndefined()
    })
  })

  describe('CUSTOM message_usage', () => {
    const usage = { input: 1200, output: 30, cache_read: 1000 }

    it('lands on the round that ended, also when it opened with a tool call', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 't1',
        toolCallName: 'Read',
        parentMessageId: 'm1',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 't1' })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'message_usage',
        value: { message_id: 'm1', usage },
      })
      handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm2', role: 'assistant' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm2', delta: 'done' })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'message_usage',
        value: { message_id: 'm2', usage: { ...usage, input: 1300 } },
      })

      const list = getList(messagesMap, 'conv-1').filter((m) => m.role === 'assistant')
      expect(list.map((m) => [m.sourceMessageId, m.usage?.prompt])).toEqual([
        ['m1', 1200],
        ['m2', 1300],
      ])
    })

    it('ignores usage for an unknown round or in an unreadable shape', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'hi' })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'message_usage',
        value: { message_id: 'other', usage },
      })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'message_usage',
        value: { message_id: 'm1', usage: 'x' },
      })
      handler.handleEvent({ type: 'CUSTOM', name: 'message_usage', value: { usage } })

      expect(findAssistant(messagesMap, 'conv-1')?.usage).toBeUndefined()
    })
  })

  // A switch shows only as the reply's trouble line (switched), whatever made it.
  describe('CUSTOM provider_fallback', () => {
    it('a switch the run made on its own: the switched line, no other hint', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'provider_fallback',
        value: {
          from_provider_name: 'Provider 1',
          from_model: 'api-a',
          to_provider_name: 'Provider 2',
          to_model: 'api-b',
          reason: 'channel_unavailable',
          attempt: 1,
        },
      })

      const list = getList(messagesMap, 'conv-1')
      expect(list).toHaveLength(1)
      expect(list[0]!.trouble).toMatchObject({
        state: 'switched',
        from: 'Provider 1',
        channel: 'Provider 2',
        attempts: [],
      })
      expect(list[0]).not.toHaveProperty('providerFallbackHint')
    })

    it('keeps the switched line after text content arrives', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'provider_fallback',
        value: {
          from_provider_name: 'Provider 1',
          to_provider_name: '默认渠道',
          reason: 'all_candidates_failed_to_config',
          attempt: 2,
        },
      })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'm1',
        delta: 'answer',
      })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.content).toBe('answer')
      expect(msg?.trouble).toMatchObject({
        state: 'switched',
        from: 'Provider 1',
        channel: '默认渠道',
      })
    })
  })

  // What went wrong on the run's request path: one trouble record per run, on
  // the last row of the reply that shows something.
  describe('run trouble', () => {
    const T0 = new Date('2026-01-01T00:00:00Z').getTime()
    const retry = (attempt: number, extra: Record<string, unknown> = {}): WireEvent => ({
      type: 'CUSTOM',
      name: 'run_retry',
      value: {
        reason: 'request_failed',
        attempt,
        max_retries: 10,
        switchable: true,
        channel: 'A',
        provider_id: 'pa',
        error: `错误 ${attempt}`,
        delay_ms: 2000,
        ...extra,
      },
    })
    const troubled = (messagesMap: { value: Record<string, Message[]> }) =>
      getList(messagesMap, 'conv-1').filter((m) => m.trouble)
    const started = () => {
      const ctx = makeHandler()
      ctx.handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      return ctx
    }

    it('run_retry: retrying on its channel, with the error and when the next retry starts', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      vi.advanceTimersByTime(5000)
      handler.handleEvent(retry(2))
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.trouble).toEqual({
        state: 'retrying',
        channel: 'A',
        channelId: 'pa',
        retry: 2,
        maxRetries: 10,
        nextAt: T0 + 5000 + 2000,
        switchable: true,
        above: true,
        attempts: [
          { at: T0, channel: 'A', error: '错误 1' },
          { at: T0 + 5000, channel: 'A', error: '错误 2' },
        ],
      })
      // The dock's run row says it retries.
      expect(rows[0]!.retryInfo).toMatchObject({
        reason: 'request_failed',
        attempt: 2,
        max_retries: 10,
      })
    })

    it('a channel without a provider id is named, not identified', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1, { provider_id: '', delay_ms: 0 }))
      const t = troubled(messagesMap)[0]!.trouble!
      expect(t.channel).toBe('A')
      expect(t).not.toHaveProperty('channelId')
      expect(t.nextAt).toBeUndefined()
    })

    it('provider_fallback: on the next channel, with the error that left the last one', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      vi.advanceTimersByTime(1000)
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'provider_fallback',
        value: {
          from_provider_id: 'pa',
          from_provider_name: 'A',
          to_provider_id: 'pb',
          to_provider_name: 'B',
          reason: 'retries_exhausted',
          error: '错误 末次',
        },
      })
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.trouble).toEqual({
        state: 'switched',
        channel: 'B',
        channelId: 'pb',
        from: 'A',
        above: true,
        attempts: [
          { at: T0, channel: 'A', error: '错误 1' },
          { at: T0 + 1000, channel: 'A', error: '错误 末次' },
        ],
      })
      expect(keepsWaitingDots(rows[0]!)).toBe(true)
    })

    // The line stays where it happened: what the run puts out after it comes below it.
    it('a retry before anything showed: recovered, heading the row above what it shows', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      handler.handleEvent({ type: 'REASONING_START', messageId: 'm1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'm1:reasoning',
        delta: '想想',
      })
      handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '好了' })
      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
      const rows = troubled(messagesMap)
      expect(rows.map((m) => m.content)).toEqual(['好了'])
      expect(rows[0]!.trouble).toMatchObject({ state: 'recovered', above: true, nextAt: undefined })
      expect(rows[0]!.trouble!.attempts).toHaveLength(1)
    })

    it('a retry after a tool row: the line stays under it, the answer below the line', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Read' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c1' })
      handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'c1', content: 'ok' })
      handler.handleEvent(retry(1))
      handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm2', role: 'assistant' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm2', delta: '好了' })
      const list = getList(messagesMap, 'conv-1')
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.tool_calls?.[0]?.id).toBe('c1')
      expect(rows[0]!.trouble).toMatchObject({ state: 'recovered' })
      expect(rows[0]!.trouble).not.toHaveProperty('above')
      const answer = list.findIndex((m) => m.content === '好了')
      expect(answer).toBeGreaterThan(list.indexOf(rows[0]!))
    })

    it('a failure after the row showed something: under it, though its first one headed it', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '一半' })
      expect(troubled(messagesMap)[0]!.trouble!.above).toBe(true)
      handler.handleEvent(retry(2))
      const t = troubled(messagesMap)[0]!.trouble!
      expect(t).toMatchObject({ state: 'retrying', retry: 2 })
      expect(t).not.toHaveProperty('above')
    })

    // Waiting for the user's computer is the same line, in its own words.
    const machine = (phase: string, extra: Record<string, unknown> = {}): WireEvent => ({
      type: 'CUSTOM',
      name: 'run_retry',
      value: {
        reason: 'machine_disconnected',
        attempt: 1,
        phase,
        channel: 'work',
        provider_id: 'pw',
        switchable: true,
        ...extra,
      },
    })

    it('the computer drops: waiting for it, then sent again, on the row that shows', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Read' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c1' })
      handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'c1', content: 'ok' })
      handler.handleEvent(machine('waiting'))
      let rows = troubled(messagesMap)
      // Under the tool row on screen, not on an empty reply below it.
      expect(rows.map((m) => m.id)).toEqual([getList(messagesMap, 'conv-1')[0]!.id])
      expect(rows[0]!.trouble).toEqual({
        state: 'retrying',
        channel: 'work',
        channelId: 'pw',
        machine: 'waiting',
        switchable: true,
        attempts: [],
      })
      handler.handleEvent(machine('retrying'))
      rows = troubled(messagesMap)
      expect(rows[0]!.trouble).toMatchObject({ state: 'retrying', machine: 'reconnected' })
      // The dock's run row still says it.
      expect(
        getList(messagesMap, 'conv-1').some((m) => m.retryInfo?.reason === 'machine_disconnected')
      ).toBe(true)
    })

    it('the computer comes back: recovered, and the line stays', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(machine('waiting'))
      handler.handleEvent(machine('retrying'))
      handler.handleEvent(machine('recovered'))
      expect(troubled(messagesMap)[0]!.trouble).toMatchObject({
        state: 'recovered',
        machine: 'reconnected',
        attempts: [],
      })
      handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '好了' })
      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
      const rows = troubled(messagesMap)
      expect(rows.map((m) => m.content)).toEqual(['好了'])
      expect(rows[0]!.trouble!.state).toBe('recovered')
    })

    it('a run that ends while it waits for the computer settles its line too', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(machine('waiting'))
      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
      expect(troubled(messagesMap)[0]!.trouble).toMatchObject({ state: 'recovered' })
    })

    it('the computer never comes back: stopped, with its error', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(machine('waiting'))
      handler.handleEvent({
        type: 'RUN_ERROR',
        code: 'machine_disconnected',
        message: '电脑连接中断',
      })
      const t = troubled(messagesMap)[0]!.trouble!
      expect(t.state).toBe('stopped')
      expect(t.attempts.map((a) => a.error)).toEqual(['电脑连接中断'])
    })

    it('a failed call, then the computer drops: the errors so far stay', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      handler.handleEvent(machine('waiting'))
      const t = troubled(messagesMap)[0]!.trouble!
      expect(t).toMatchObject({ state: 'retrying', machine: 'waiting' })
      expect(t.attempts.map((a) => a.error)).toEqual(['错误 1'])
    })

    it.each([
      [
        'a tool call',
        [{ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Bash' }] as WireEvent[],
      ],
      [
        'reasoning',
        [
          { type: 'REASONING_START', messageId: 'm1' },
          { type: 'REASONING_MESSAGE_CONTENT', messageId: 'm1:reasoning', delta: '想想' },
        ] as WireEvent[],
      ],
    ])('%s after a retry: recovered too, and the dock no longer says it retries', (_, events) => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      for (const event of events) handler.handleEvent(event)
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.trouble!.state).toBe('recovered')
      expect(getList(messagesMap, 'conv-1').filter((m) => m.retryInfo)).toEqual([])
    })

    it('reasoning after a retry under a tool row: the dock no longer says it retries', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Read' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c1' })
      handler.handleEvent(retry(1))
      expect(getList(messagesMap, 'conv-1').some((m) => m.retryInfo)).toBe(true)
      handler.handleEvent({ type: 'REASONING_START', messageId: 'm2' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'm2:reasoning',
        delta: '想想',
      })
      expect(getList(messagesMap, 'conv-1').filter((m) => m.retryInfo)).toEqual([])
    })

    const stopped = (kind: string, extra: Record<string, unknown> = {}): WireEvent => ({
      type: 'CUSTOM',
      name: 'run_stopped',
      value: {
        kind,
        channel: 'A',
        provider_id: 'pa',
        error: '上游 503',
        at: '2026-01-01T00:00:03Z',
        ...extra,
      },
    })

    it('RUN_ERROR after retries, no stop named: stopped, the retries and the error last', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      vi.advanceTimersByTime(3000)
      handler.handleEvent({ type: 'RUN_ERROR', message: '上游 503' })
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.status).toBe('error')
      // What the run went through names no stop: only run_stopped does.
      expect(rows[0]!.trouble).toEqual({
        state: 'stopped',
        channel: 'A',
        channelId: 'pa',
        above: true,
        attempts: [
          { at: T0, channel: 'A', error: '错误 1' },
          { at: T0 + 3000, channel: 'A', error: '上游 503' },
        ],
      })
    })

    it.each(['channel_failed', 'all_channels_failed'] as const)(
      'run_stopped (%s) then RUN_ERROR: stopped as the server said, on its channel',
      (kind) => {
        const { handler, messagesMap } = started()
        handler.handleEvent(retry(1))
        vi.advanceTimersByTime(3000)
        handler.handleEvent(stopped(kind, { channel: 'B', provider_id: 'pb' }))
        handler.handleEvent({ type: 'RUN_ERROR', message: '上游 503' })
        expect(troubled(messagesMap)[0]!.trouble).toEqual({
          state: 'stopped',
          stop: kind,
          channel: 'B',
          channelId: 'pb',
          above: true,
          attempts: [
            { at: T0, channel: 'A', error: '错误 1' },
            { at: T0 + 3000, channel: 'B', error: '上游 503' },
          ],
        })
      }
    )

    it('run_stopped on a first call that fails for good: no retry before, still the stop', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(stopped('channel_failed', { error: '该渠道余额已用完' }))
      handler.handleEvent({ type: 'RUN_ERROR', message: '该渠道余额已用完' })
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.trouble).toEqual({
        state: 'stopped',
        stop: 'channel_failed',
        channel: 'A',
        channelId: 'pa',
        above: true,
        attempts: [{ at: T0, channel: 'A', error: '该渠道余额已用完' }],
      })
    })

    it('a run_stopped of an unknown kind names no stop', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(stopped('something_else'))
      handler.handleEvent({ type: 'RUN_ERROR', message: '上游 503' })
      expect(troubled(messagesMap)[0]!.trouble).not.toHaveProperty('stop')
    })

    it('RUN_ERROR with no trouble before: stopped on its one error', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'RUN_ERROR', message: '无权访问' })
      expect(troubled(messagesMap)[0]!.trouble).toEqual({
        state: 'stopped',
        channel: '',
        above: true,
        attempts: [{ at: T0, channel: '', error: '无权访问' }],
      })
    })

    it('a resync streams the run again: the stop it named before is not kept', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(stopped('channel_failed'))
      handler.resetForNewStream('')
      handler.handleEvent({ type: 'RUN_ERROR', message: '断了' })
      expect(troubled(messagesMap)[0]!.trouble).not.toHaveProperty('stop')
    })

    it('RUN_ERROR after the retries served: an error of its own, not all channels failing', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '一半' })
      handler.handleEvent({ type: 'RUN_ERROR', message: '断了' })
      const t = troubled(messagesMap)[0]!.trouble!
      expect(t.state).toBe('stopped')
      expect(t.maxRetries).toBeUndefined()
      expect(t.switchable).toBeUndefined()
      expect(t.attempts.map((a) => a.error)).toEqual(['错误 1', '断了'])
    })

    it('a stop while it retries ends the line: nothing is under way any more', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '一半' })
      handler.handleEvent(retry(1))
      handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.trouble).toEqual({
        state: 'stopped',
        channel: 'A',
        channelId: 'pa',
        attempts: [{ at: T0, channel: 'A', error: '错误 1' }],
      })
    })

    it('a stop during a retry wait before anything showed keeps the row and its line', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })
      const list = getList(messagesMap, 'conv-1')
      expect(list).toHaveLength(1)
      expect(list[0]).toMatchObject({ status: 'sent', incomplete: true })
      expect(list[0]!.trouble).toEqual({
        state: 'stopped',
        channel: 'A',
        channelId: 'pa',
        above: true,
        attempts: [{ at: T0, channel: 'A', error: '错误 1' }],
      })
    })

    it('a stop with no trouble still drops a reply that put out nothing', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })
      expect(getList(messagesMap, 'conv-1')).toEqual([])
    })

    it('a client-side stop (closeStopped) during a retry wait ends the line there', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent(retry(1))
      handler.closeStopped()
      const list = getList(messagesMap, 'conv-1')
      expect(list).toHaveLength(1)
      expect(list[0]!.trouble!.state).toBe('stopped')
      expect(list[0]!.trouble).not.toHaveProperty('nextAt')
    })

    // However the run ends, a line still retrying settles: never a pulsing
    // retrying line, nor live buttons, on a run that ended.
    describe('every end of the run settles a retrying line', () => {
      const shownThenRetrying = () => {
        const ctx = started()
        ctx.handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '一半' })
        ctx.handler.handleEvent(retry(1))
        return ctx
      }

      it.each([
        [
          'RUN_FINISHED',
          (h: ReturnType<typeof started>['handler']) =>
            h.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' }),
        ],
        [
          'the stream ending (handleDone)',
          (h: ReturnType<typeof started>['handler']) => h.handleDone(),
        ],
        [
          'the history read instead (settleTrouble true)',
          (h: ReturnType<typeof started>['handler']) => h.settleTrouble(true),
        ],
      ])('finished cleanly (%s): recovered, nothing under way', (_, end) => {
        const { handler, messagesMap } = shownThenRetrying()
        end(handler)
        const rows = troubled(messagesMap)
        expect(rows).toHaveLength(1)
        expect(rows[0]!.trouble).toMatchObject({ state: 'recovered', nextAt: undefined })
        expect(rows[0]!.trouble!.attempts).toHaveLength(1)
      })

      it.each([
        ['closeAllStreaming', (h: ReturnType<typeof started>['handler']) => h.closeAllStreaming()],
        ['forceClose', (h: ReturnType<typeof started>['handler']) => h.forceClose()],
        ['closeStopped', (h: ReturnType<typeof started>['handler']) => h.closeStopped()],
        [
          'settleTrouble false',
          (h: ReturnType<typeof started>['handler']) => h.settleTrouble(false),
        ],
      ])('cut off or stopped (%s): stopped there', (_, end) => {
        const { handler, messagesMap } = shownThenRetrying()
        end(handler)
        const rows = troubled(messagesMap)
        expect(rows).toHaveLength(1)
        expect(rows[0]!.trouble).toEqual({
          state: 'stopped',
          channel: 'A',
          channelId: 'pa',
          attempts: [{ at: T0, channel: 'A', error: '错误 1' }],
        })
      })

      it('a retry with no error to show that finished cleanly leaves no line', () => {
        const { handler, messagesMap } = started()
        handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '一半' })
        handler.handleEvent(retry(1, { error: '' }))
        handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
        expect(troubled(messagesMap)).toEqual([])
      })

      it('a settled line stays as it is', () => {
        const { handler, messagesMap } = shownThenRetrying()
        handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '好了' })
        handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
        expect(troubled(messagesMap)[0]!.trouble!.state).toBe('recovered')
        handler.settleTrouble(false)
        expect(troubled(messagesMap)[0]!.trouble!.state).toBe('recovered')
      })

      it('a row that holds a newer run’s line now is left alone', () => {
        const { handler, messagesMap } = shownThenRetrying()
        const row = troubled(messagesMap)[0]!
        const newer = { state: 'retrying' as const, channel: 'B', attempts: [] }
        row.trouble = newer
        handler.settleTrouble(false)
        expect(row.trouble).toBe(newer)
      })

      it('an image-only reply after a retry recovers it', () => {
        const { handler, messagesMap } = started()
        handler.handleEvent(retry(1))
        handler.handleEvent({
          type: 'CUSTOM',
          name: 'image_content',
          value: { messageId: 'img', url: 'https://example.com/a.png' },
        })
        const rows = troubled(messagesMap)
        expect(rows).toHaveLength(1)
        expect(rows[0]!.trouble!.state).toBe('recovered')
      })
    })

    // After a tool round the run waits on an empty row; the line stays under the
    // tool row, and nothing else under the reply says the same.
    it('a retry after a tool round: one line, on the tool row', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'c1', toolCallName: 'Read' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'c1' })
      handler.handleEvent(retry(1))
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'provider_fallback',
        value: { from_provider_name: 'A', to_provider_name: 'B', reason: 'retries_exhausted' },
      })
      const list = getList(messagesMap, 'conv-1')
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.tool_calls?.[0]?.id).toBe('c1')
      expect(rows[0]!.trouble!.state).toBe('switched')
      expect(list.some((m) => 'providerFallbackHint' in m)).toBe(false)
    })

    it('a new run starts its own record', () => {
      const { handler, messagesMap } = started()
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: '一半' })
      handler.handleEvent(retry(1))
      handler.handleEvent({ type: 'RUN_ERROR', message: '停了' })
      vi.advanceTimersByTime(1000)
      handler.resetForNewStream('')
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent(retry(1, { error: '新的' }))
      // On the new run's own row: the errored one above folds away under it.
      const rows = troubled(messagesMap)
      expect(rows).toHaveLength(1)
      expect(rows[0]!.status).toBe('streaming')
      expect(rows[0]!.trouble!.attempts.map((a) => a.error)).toEqual(['新的'])
    })
  })

  // -----------------------------------------------------------------------
  // 13. RUN_FINISHED
  // -----------------------------------------------------------------------
  describe('RUN_FINISHED', () => {
    it('closes all streaming messages and calls onRunComplete', () => {
      const { handler, messagesMap, onRunComplete } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'm1',
        delta: 'content',
      })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.status).toBe('streaming')

      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1', runId: 'run-1' })

      expect(msg?.status).toBe('sent')
      expect(handler.state.runClosed).toBe(true)
      expect(onRunComplete).toHaveBeenCalledTimes(1)
    })

    it('transitions reasoning from thinking to done on finish', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoningStatus).toBe('thinking')

      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
      expect(msg?.reasoningStatus).toBe('done')
    })
  })

  describe('RUN_ERROR cancelled (user stop)', () => {
    const stop = (handler: ReturnType<typeof makeHandler>['handler']) =>
      handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: 'run was cancelled' })

    it('drops a reply that produced nothing instead of writing a placeholder', () => {
      const { handler, messagesMap, onRunComplete } = makeHandler({
        messagesMap: {
          value: {
            'conv-1': [
              { id: 'u1', conversationId: 'conv-1', role: 'user', content: 'hi', timestamp: 0 },
              {
                id: 'a1',
                conversationId: 'conv-1',
                role: 'assistant',
                content: '',
                timestamp: 0,
                status: 'streaming',
              },
            ],
          },
        },
        initialAssistantMsgId: 'a1',
      })

      stop(handler)

      expect(getList(messagesMap, 'conv-1').map((m) => m.id)).toEqual(['u1'])
      expect(handler.state.runClosed).toBe(true)
      expect(onRunComplete).toHaveBeenCalledTimes(1)
    })

    it('keeps partial text as a plain reply, with no error', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'half an' })

      stop(handler)

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.content).toBe('half an')
      expect(msg?.status).toBe('sent')
      expect(msg?.errorText).toBeUndefined()
    })

    it('keeps reasoning shown before the stop', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({ type: 'REASONING_MESSAGE_CONTENT', messageId: 'r1', delta: 'thinking' })

      stop(handler)

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoning_content).toBe('thinking')
      expect(msg?.content).toBe('')
      expect(msg?.errorText).toBeUndefined()
    })

    it('leaves an interrupted tool call without a result, so it reads as aborted', () => {
      const { handler, messagesMap } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'tc-1', toolCallName: 'Bash' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })

      stop(handler)

      const msg = findAssistant(messagesMap, 'conv-1')
      const tc = msg?.tool_calls?.[0]
      expect(msg?.content).toBe('')
      expect(msg?.errorText).toBeUndefined()
      expect(tc?.status).toBe('done')
      expect(tc?.result).toBeUndefined()
      expect(tc?.awaitingResult).toBe(false)
    })
  })

  // -----------------------------------------------------------------------
  // 14. RUN_ERROR
  // -----------------------------------------------------------------------
  describe('RUN_ERROR', () => {
    it('sets error status with the error as the server wrote it', () => {
      const { handler, messagesMap, onRunComplete } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'RUN_ERROR',
        message: 'something broke',
      })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.status).toBe('error')
      expect(msg?.errorText).toBe('something broke')
      expect(handler.state.runClosed).toBe(true)
      expect(onRunComplete).toHaveBeenCalledTimes(1)
    })

    it('hands the errored message to onRunError before onRunComplete, not on cancel', () => {
      const order: string[] = []
      const onRunError = vi.fn((m: Message) => order.push(`error:${m.status}`))
      const { handler, messagesMap } = makeHandler({
        onRunError,
        onRunComplete: () => order.push('complete'),
      })

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'RUN_ERROR', message: 'boom' })
      expect(onRunError).toHaveBeenCalledWith(findAssistant(messagesMap, 'conv-1'))
      expect(order).toEqual(['error:error', 'complete'])

      const cancel = makeHandler({ onRunError: vi.fn() })
      cancel.handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-2' })
      cancel.handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })
      expect(cancel.config.onRunError).not.toHaveBeenCalled()
    })

    it('creates placeholder for error after tool call end (no orphaned error)', () => {
      const { handler, messagesMap, onRunComplete } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'fn',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })

      // RUN_ERROR after tool call end — assistantMsgId is cleared
      handler.handleEvent({ type: 'RUN_ERROR', message: 'server crashed' })

      const list = getList(messagesMap, 'conv-1')
      // tc message + error message
      expect(list).toHaveLength(2)
      const errMsg = list[1]!
      expect(errMsg.status).toBe('error')
      expect(errMsg.errorText).toBe('server crashed')
      expect(onRunComplete).toHaveBeenCalledTimes(1)
    })

    it('preserves existing content on error (does not overwrite)', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'm1',
        delta: 'partial answer',
      })
      handler.handleEvent({ type: 'RUN_ERROR', message: 'timeout' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.content).toBe('partial answer')
      expect(msg?.status).toBe('error')
    })
  })

  // -----------------------------------------------------------------------
  // 16. handleDone
  // -----------------------------------------------------------------------
  describe('handleDone', () => {
    it('closes streaming and calls onRunComplete', () => {
      const { handler, messagesMap, onRunComplete } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'm1',
        delta: 'hi',
      })

      handler.handleDone()

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.status).toBe('sent')
      expect(handler.state.runClosed).toBe(true)
      expect(onRunComplete).toHaveBeenCalledTimes(1)
    })

    it('is idempotent after runClosed', () => {
      const { handler, onRunComplete } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleDone()
      expect(onRunComplete).toHaveBeenCalledTimes(1)

      // Second call is a no-op
      handler.handleDone()
      expect(onRunComplete).toHaveBeenCalledTimes(1)
    })

    it('is idempotent after RUN_FINISHED already closed the run', () => {
      const { handler, onRunComplete } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
      expect(onRunComplete).toHaveBeenCalledTimes(1)

      handler.handleDone()
      // RUN_FINISHED already set runClosed = true, so handleDone is a no-op
      expect(onRunComplete).toHaveBeenCalledTimes(1)
    })
  })

  // -----------------------------------------------------------------------
  // 17. closeAllStreaming
  // -----------------------------------------------------------------------
  describe('closeAllStreaming', () => {
    it('transitions all streaming assistant msgs to sent', () => {
      const messagesMap: { value: Record<string, Message[]> } = { value: {} }
      const msg1: Message = {
        id: 'a1',
        conversationId: 'conv-1',
        role: 'assistant',
        content: 'hello',
        timestamp: Date.now(),
        status: 'streaming',
        reasoningStatus: 'thinking',
      }
      const msg2: Message = {
        id: 'a2',
        conversationId: 'conv-1',
        role: 'assistant',
        content: 'world',
        timestamp: Date.now(),
        status: 'streaming',
      }
      const userMsg: Message = {
        id: 'u1',
        conversationId: 'conv-1',
        role: 'user',
        content: 'test',
        timestamp: Date.now(),
        status: 'sending',
      }
      messagesMap.value['conv-1'] = [msg1, msg2, userMsg]

      const { handler } = makeHandler({ messagesMap })

      handler.closeAllStreaming()

      expect(msg1.status).toBe('sent')
      expect(msg1.contentStreamEnded).toBe(true)
      expect(msg1.reasoningStatus).toBe('done')
      expect(msg2.status).toBe('sent')
      expect(msg2.contentStreamEnded).toBe(true)
      // User message untouched
      expect(userMsg.status).toBe('sending')
    })

    it('is a no-op when no messages exist', () => {
      const { handler } = makeHandler()
      // No messages in map; should not throw
      expect(() => handler.closeAllStreaming()).not.toThrow()
    })
  })

  // -----------------------------------------------------------------------
  // 18. getConversationId changes mid-stream
  // -----------------------------------------------------------------------
  describe('a run whose rows move to another entry', () => {
    // A draft's run moves to its branch when the server names it: the same rows,
    // listed under the branch, are what the run goes on writing.
    it('keeps writing the rows it started, now under the new id', () => {
      const conversationId = { current: 'draft' }
      const messagesMap: { value: Record<string, Message[]> } = { value: { draft: [] } }
      const { handler } = makeHandler({
        getConversationId: () => conversationId.current,
        messagesMap,
      })
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: 'hello' })
      messagesMap.value.branch = messagesMap.value.draft!
      delete messagesMap.value.draft
      conversationId.current = 'branch'
      handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta: ' world' })
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'tc-x', toolCallName: 'fn' })
      expect(getList(messagesMap, 'branch').map((m) => m.content)).toEqual(['hello world', ''])
      expect(getList(messagesMap, 'branch')[1]!.tool_calls![0]!.id).toBe('tc-x')
    })
  })

  // -----------------------------------------------------------------------
  // findMsg and findTC helpers
  // -----------------------------------------------------------------------
  describe('findMsg', () => {
    it('returns undefined when no messages exist', () => {
      const { handler } = makeHandler()
      expect(handler.findMsg()).toBeUndefined()
    })

    it('prefers streaming assistant messages over id match', () => {
      const messagesMap: { value: Record<string, Message[]> } = { value: {} }
      const sentMsg: Message = {
        id: 'target-id',
        conversationId: 'conv-1',
        role: 'assistant',
        content: 'old',
        timestamp: Date.now(),
        status: 'sent',
      }
      const streamingMsg: Message = {
        id: 'other-id',
        conversationId: 'conv-1',
        role: 'assistant',
        content: '',
        timestamp: Date.now(),
        status: 'streaming',
      }
      messagesMap.value['conv-1'] = [sentMsg, streamingMsg]

      const { handler } = makeHandler({
        messagesMap,
        initialAssistantMsgId: 'target-id',
      })

      // Should find the streaming one, not the id-matched sent one
      expect(handler.findMsg()?.id).toBe('other-id')
    })

    it('falls back to id match when no streaming assistant message exists', () => {
      const messagesMap: { value: Record<string, Message[]> } = { value: {} }
      const sentMsg: Message = {
        id: 'target-id',
        conversationId: 'conv-1',
        role: 'assistant',
        content: 'old',
        timestamp: Date.now(),
        status: 'sent',
      }
      messagesMap.value['conv-1'] = [sentMsg]

      const { handler } = makeHandler({
        messagesMap,
        initialAssistantMsgId: 'target-id',
      })

      expect(handler.findMsg()?.id).toBe('target-id')
    })
  })

  describe('findTC', () => {
    it('returns undefined when tool call id not found', () => {
      const { handler } = makeHandler()
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      expect(handler.findTC('nonexistent')).toBeUndefined()
    })

    it('finds tool call across messages scanning from the end', () => {
      const { handler } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-first',
        toolCallName: 'fn1',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-first' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-second',
        toolCallName: 'fn2',
      })

      // Can still find the first tool call
      const first = handler.findTC('tc-first')
      expect(first).toBeDefined()
      expect(first!.tc.name).toBe('fn1')

      const second = handler.findTC('tc-second')
      expect(second).toBeDefined()
      expect(second!.tc.name).toBe('fn2')
    })
  })

  // -----------------------------------------------------------------------
  // Full lifecycle integration
  // -----------------------------------------------------------------------
  describe('full lifecycle', () => {
    it('handles a complete run with reasoning, text, tool call, and finish', () => {
      const { handler, messagesMap, onRunComplete, onRunStarted } = makeHandler({
        model: 'gpt-4',
        agent: 'default',
        agentName: 'Default Agent',
      })

      // 1. Run starts
      handler.handleEvent({
        type: 'RUN_STARTED',
        threadId: 'thread-1',
        runId: 'run-1',
        agentId: 'agent-1',
        agentName: 'Agent One',
      })
      expect(onRunStarted).toHaveBeenCalledTimes(1)

      // 2. Reasoning phase
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_START',
        messageId: 'rm1',
        role: 'reasoning',
      })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'Let me think...',
      })
      handler.handleEvent({ type: 'REASONING_MESSAGE_END', messageId: 'rm1' })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'r1' })

      const msg = findAssistant(messagesMap, 'conv-1')
      expect(msg?.reasoning_content).toBe('Let me think...')
      expect(msg?.reasoningStatus).toBe('done')

      // 3. Text response
      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'msg-1',
        role: 'assistant',
      })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'msg-1',
        delta: 'I will search for that.',
      })

      // 4. Tool call
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'web_search',
        parentMessageId: 'msg-1',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_ARGS',
        toolCallId: 'tc-1',
        delta: '{"query":',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_ARGS',
        toolCallId: 'tc-1',
        delta: '"hello world"}',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_RESULT',
        toolCallId: 'tc-1',
        content: 'Search results here',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })

      const found = handler.findTC('tc-1')
      expect(found!.tc.args).toBe('{"query":"hello world"}')
      expect(found!.tc.result).toBe('Search results here')
      expect(found!.tc.status).toBe('done')

      // 5. Finish
      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1', runId: 'run-1' })
      expect(handler.state.runClosed).toBe(true)
      expect(onRunComplete).toHaveBeenCalledTimes(1)

      // All messages should be sent
      const list = getList(messagesMap, 'conv-1')
      for (const m of list) {
        if (m.role === 'assistant') {
          expect(m.status).toBe('sent')
        }
      }
    })
  })

  // -----------------------------------------------------------------------
  // Regression: reasoning after TOOL_CALL_END must go to a new message
  // -----------------------------------------------------------------------
  describe('TOOL_CALL_END clears assistantMsgId so subsequent reasoning creates new message', () => {
    it('new reasoning after tool call end goes to a fresh message, not the old tool-call message', () => {
      const { handler, messagesMap } = makeHandler()

      // 1. Run starts → thinking 1 → tool call → tool call end
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'thinking-block-1',
      })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'r1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'search',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })

      const list = getList(messagesMap, 'conv-1')
      // Tool call message should be the only one (the placeholder became it)
      expect(list).toHaveLength(1)
      const tcMsg = list[0]!
      expect(tcMsg.id).toBe('tc-tc-1')
      expect(tcMsg.status).toBe('sent')
      expect(tcMsg.reasoning_content).toBe('thinking-block-1')

      // 2. New reasoning arrives after tool call ended
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r2' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm2',
        delta: 'thinking-block-2',
      })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'r2' })

      // A new placeholder message should have been created
      expect(list).toHaveLength(2)
      const newMsg = list[1]!
      expect(newMsg.id).not.toBe('tc-tc-1')
      expect(newMsg.status).toBe('streaming')
      expect(newMsg.reasoning_content).toBe('thinking-block-2')

      // Old tool-call message must NOT have the new reasoning appended
      expect(tcMsg.reasoning_content).toBe('thinking-block-1')
    })

    it('new text after tool call end goes to a fresh message', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'fn',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })

      // TEXT_MESSAGE_START after tool call end
      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'msg-after',
        role: 'assistant',
      })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'msg-after',
        delta: 'answer text',
      })

      const list = getList(messagesMap, 'conv-1')
      // tc message + new text message
      expect(list).toHaveLength(2)
      expect(list[0]!.id).toBe('tc-tc-1')
      expect(list[0]!.status).toBe('sent')
      expect(list[1]!.id).toBe('msg-after')
      expect(list[1]!.content).toBe('answer text')
    })
  })

  // -----------------------------------------------------------------------
  // Edge case: parallel tool calls must not splice a message that has tool_calls
  // -----------------------------------------------------------------------
  describe('parallel tool calls', () => {
    it('TC_START(2) marks tc-1 as sent instead of splicing it', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'search',
      })
      // tc-1 message exists, streaming, no text content but has tool_calls

      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-2',
        toolCallName: 'calculate',
      })

      const list = getList(messagesMap, 'conv-1')
      // Both tool call messages should exist
      expect(list).toHaveLength(2)
      expect(list[0]!.id).toBe('tc-tc-1')
      expect(list[0]!.status).toBe('sent')
      expect(list[0]!.tool_calls![0]!.id).toBe('tc-1')
      expect(list[1]!.id).toBe('tc-tc-2')
      expect(list[1]!.status).toBe('streaming')
      expect(list[1]!.tool_calls![0]!.id).toBe('tc-2')
    })

    it('TC_ARGS and TC_END still work for both parallel tool calls', () => {
      const { handler } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'tc-1', toolCallName: 'fn1' })
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'tc-2', toolCallName: 'fn2' })
      handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'tc-1', delta: '{"a":1}' })
      handler.handleEvent({ type: 'TOOL_CALL_ARGS', toolCallId: 'tc-2', delta: '{"b":2}' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-2' })

      const tc1 = handler.findTC('tc-1')
      const tc2 = handler.findTC('tc-2')
      expect(tc1).toBeDefined()
      expect(tc1!.tc.args).toBe('{"a":1}')
      expect(tc1!.tc.status).toBe('done')
      expect(tc2).toBeDefined()
      expect(tc2!.tc.args).toBe('{"b":2}')
      expect(tc2!.tc.status).toBe('done')
    })
  })

  // -----------------------------------------------------------------------
  // Edge case: carried reasoningStatus finalized on TOOL_CALL_END
  // -----------------------------------------------------------------------
  describe('TOOL_CALL_END finalizes carried reasoningStatus', () => {
    it('sets reasoningStatus to done when closing a tc message that carried thinking', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'hmm...',
      })
      // Note: no REASONING_END before TC_START (interrupted reasoning)
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'fn',
      })

      const list = getList(messagesMap, 'conv-1')
      const tcMsg = list[0]!
      expect(tcMsg.reasoningStatus).toBe('thinking') // carried from placeholder

      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })
      expect(tcMsg.reasoningStatus).toBe('done')
      expect(tcMsg.status).toBe('sent')
    })
  })

  // -----------------------------------------------------------------------
  // State initialization
  // -----------------------------------------------------------------------
  describe('state initialization', () => {
    it('initializes state from config values', () => {
      const { handler } = makeHandler({
        model: 'claude-3',
        agent: 'my-agent',
        agentName: 'My Agent',
        initialAssistantMsgId: 'pre-existing',
      })

      expect(handler.state.runClosed).toBe(false)
      expect(handler.state.assistantMsgId).toBe('pre-existing')
      expect(handler.state.streamModel).toBe('claude-3')
      expect(handler.state.streamAgent).toBe('my-agent')
      expect(handler.state.streamAgentName).toBe('My Agent')
    })

    it('defaults assistantMsgId to empty string when no initial ID', () => {
      const { handler } = makeHandler()
      expect(handler.state.assistantMsgId).toBe('')
    })
  })

  // -----------------------------------------------------------------------
  // resetForNewStream
  // -----------------------------------------------------------------------
  describe('resetForNewStream', () => {
    it('resets runClosed and sets new assistantMsgId', () => {
      const { handler } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })
      expect(handler.state.runClosed).toBe(true)

      handler.resetForNewStream('new-msg-id')
      expect(handler.state.runClosed).toBe(false)
      expect(handler.state.assistantMsgId).toBe('new-msg-id')
    })
  })

  // -----------------------------------------------------------------------
  // forceClose
  // -----------------------------------------------------------------------
  describe('forceClose', () => {
    it('sets runClosed to true without calling onRunComplete', () => {
      const { handler, onRunComplete } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      expect(handler.state.runClosed).toBe(false)

      handler.forceClose()
      expect(handler.state.runClosed).toBe(true)
      expect(onRunComplete).not.toHaveBeenCalled()
    })
  })

  // -----------------------------------------------------------------------
  // Regression: reasoning after TC must not land on the TC message
  // -----------------------------------------------------------------------
  describe('findMsg skips messages with running tool calls', () => {
    it('reasoning during active TC goes to a new placeholder, not the TC message', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'search',
      })

      // TC message is streaming with a running tool call
      const list = getList(messagesMap, 'conv-1')
      const tcMsg = list.find((m) => m.tool_calls?.length)!
      expect(tcMsg.status).toBe('streaming')
      expect(tcMsg.tool_calls![0]!.status).toBe('running')

      // Reasoning arrives while TC is still running
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'new thought',
      })

      // findMsg must NOT return the TC message — it should create a new placeholder
      const reasoningMsg = handler.findMsg()
      expect(reasoningMsg).toBeDefined()
      expect(reasoningMsg!.id).not.toBe(tcMsg.id)
      expect(reasoningMsg!.reasoning_content).toBe('new thought')

      // TC message must NOT have the reasoning content
      expect(tcMsg.reasoning_content || '').not.toContain('new thought')
    })
  })

  // -----------------------------------------------------------------------
  // Regression: parallel TC_END must not break active reasoning tracking
  // -----------------------------------------------------------------------
  describe('parallel TC_END scoped to assistantMsgId', () => {
    it('TC_END on non-tracked message does not clear assistantMsgId', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })

      // TC-1 starts
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'fn1',
      })

      // TC-2 starts (seals TC-1 as sent)
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-2',
        toolCallName: 'fn2',
      })

      // TC-2 ends — this IS the tracked message, so assistantMsgId clears
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-2' })
      expect(handler.state.assistantMsgId).toBe('')

      // New reasoning → creates fresh placeholder
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'thinking...',
      })
      const reasoningMsgId = handler.state.assistantMsgId
      expect(reasoningMsgId).not.toBe('')

      // TC-1 ends (non-tracked message) — must NOT clear assistantMsgId
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })
      expect(handler.state.assistantMsgId).toBe(reasoningMsgId)

      // Continue reasoning — should still go to the same message
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: ' more',
      })

      const list = getList(messagesMap, 'conv-1')
      const reasoningMsg = list.find((m) => m.reasoning_content?.includes('thinking...'))
      expect(reasoningMsg).toBeDefined()
      expect(reasoningMsg!.reasoning_content).toBe('thinking... more')
    })
  })

  // -----------------------------------------------------------------------
  // Regression: text→reasoning transition seals reasoningStatus
  // -----------------------------------------------------------------------
  describe('text→reasoning transition seals reasoningStatus', () => {
    it('seals reasoningStatus to done when text→reasoning creates a new segment', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'thinking...',
      })
      // Text arrives (reasoning→text prelude: shared container, reasoningStatus→done)
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'r1',
        delta: 'hello',
      })
      // New reasoning → text→reasoning is a segment break (new container)
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r2' })

      const list = getList(messagesMap, 'conv-1')
      const msg = list.find((m) => m.content?.includes('hello'))!
      // First msg is sealed by the text→reasoning transition
      expect(msg.status).toBe('sent')
      expect(msg.reasoningStatus).toBe('done')

      // New reasoning message was created
      expect(list).toHaveLength(2)
      expect(list[1]!.reasoningStatus).toBe('thinking')

      // TOOL_CALL_START turns the empty reasoning placeholder into its row
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'fn1',
      })

      // First msg unchanged
      expect(msg.status).toBe('sent')
      expect(msg.reasoningStatus).toBe('done')
    })
  })

  // -----------------------------------------------------------------------
  // Regression: closeAllStreaming fixes 'sent' messages with stuck 'thinking'
  // -----------------------------------------------------------------------
  describe('closeAllStreaming fixes sent messages with stuck thinking', () => {
    it('sets reasoningStatus to done on sent messages', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })

      // Manually inject a message simulating the stuck state
      const list = getList(messagesMap, 'conv-1')
      const stuckMsg: Message = {
        id: 'stuck-msg',
        conversationId: 'conv-1',
        role: 'assistant',
        content: 'some text',
        reasoning_content: 'old thinking',
        reasoningStatus: 'thinking',
        timestamp: Date.now(),
        status: 'sent',
      }
      list.unshift(stuckMsg) // insert at beginning (old message)

      // closeAllStreaming (via RUN_FINISHED) must fix it
      handler.handleEvent({ type: 'RUN_FINISHED' })

      expect(stuckMsg.reasoningStatus).toBe('done')
    })
  })

  // =======================================================================
  // Segment state machine — new scenarios
  // =======================================================================

  describe('segment: reasoning → TC → reasoning → text (each gets own container)', () => {
    it('produces 4 messages in order', () => {
      const { handler, messagesMap } = makeHandler()

      // 1. Run + reasoning-1
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'thought-1',
      })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'r1' })

      // 2. Tool call (splices empty reasoning placeholder, carries reasoning)
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'search',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })

      // 3. Reasoning-2
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r2' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm2',
        delta: 'thought-2',
      })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'r2' })

      // 4. Text
      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'r2',
        role: 'assistant',
      })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'r2',
        delta: 'answer',
      })

      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })

      const list = getList(messagesMap, 'conv-1')
      // TC msg (carried thought-1) + reasoning-2 msg + text msg
      // reasoning-1 placeholder became the TC msg
      // reasoning-2 → text share a container (prelude)
      expect(list).toHaveLength(2)

      // msg[0]: TC with carried reasoning-1
      expect(list[0]!.tool_calls).toHaveLength(1)
      expect(list[0]!.tool_calls![0]!.id).toBe('tc-1')
      expect(list[0]!.reasoning_content).toBe('thought-1')
      expect(list[0]!.status).toBe('sent')

      // msg[1]: reasoning-2 + text (shared container via prelude rule)
      expect(list[1]!.reasoning_content).toBe('thought-2')
      expect(list[1]!.content).toBe('answer')
      expect(list[1]!.id).toBe('r2')
      expect(list[1]!.status).toBe('sent')
    })
  })

  describe('segment: parallel TC + interleaved reasoning', () => {
    it('reasoning during active TC creates a separate container', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })

      // TC-1
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-1',
        toolCallName: 'fn1',
      })

      // Reasoning while TC-1 still running
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'interleaved-thought',
      })

      // TC-2 (seals reasoning as prelude? No — reasoning has no text, TC always new segment)
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-2',
        toolCallName: 'fn2',
      })

      const list = getList(messagesMap, 'conv-1')
      // tc-1 (streaming, running TC) + reasoning placeholder turned into tc-2
      // Actually: tc-1 detached (not sealed) when reasoning starts → reasoning msg created
      // Then tc-2 starts → reasoning msg is empty placeholder → it becomes tc-2's row
      expect(list).toHaveLength(2)

      // tc-1 message — still has running tool call (not sealed by reasoning transition)
      const tc1Msg = list.find((m) => m.tool_calls?.[0]?.id === 'tc-1')
      expect(tc1Msg).toBeDefined()
      expect(tc1Msg!.tool_calls![0]!.status).toBe('running')

      // tc-2 message — carries the interleaved reasoning
      const tc2Msg = list.find((m) => m.tool_calls?.[0]?.id === 'tc-2')
      expect(tc2Msg).toBeDefined()
      expect(tc2Msg!.reasoning_content).toBe('interleaved-thought')

      // Now TC_ENDs arrive (batched at end of stream)
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-1' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-2' })

      expect(tc1Msg!.tool_calls![0]!.status).toBe('done')
      expect(tc1Msg!.status).toBe('sent')
      expect(tc2Msg!.tool_calls![0]!.status).toBe('done')
      expect(tc2Msg!.status).toBe('sent')
    })
  })

  describe('segment: batched TOOL_CALL_END (real backend behavior)', () => {
    it('handles all TC_ENDs arriving at stream end without breaking', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })

      // Three sequential tool calls
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-a',
        toolCallName: 'fn1',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-b',
        toolCallName: 'fn2',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'tc-c',
        toolCallName: 'fn3',
      })

      // TOOL_CALL_RESULT arrives before TOOL_CALL_END (real backend behavior)
      handler.handleEvent({
        type: 'TOOL_CALL_RESULT',
        toolCallId: 'tc-a',
        content: 'result-a',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_RESULT',
        toolCallId: 'tc-b',
        content: 'result-b',
      })
      handler.handleEvent({
        type: 'TOOL_CALL_RESULT',
        toolCallId: 'tc-c',
        content: 'result-c',
      })

      // Text after all TCs
      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'msg-final',
        role: 'assistant',
      })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'msg-final',
        delta: 'final answer',
      })

      // All TC_ENDs batched at stream end (real backend behavior)
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-a' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-b' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc-c' })

      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })

      const list = getList(messagesMap, 'conv-1')
      // 3 TC messages + 1 text message
      expect(list).toHaveLength(4)

      // All TC results populated
      expect(handler.findTC('tc-a')!.tc.result).toBe('result-a')
      expect(handler.findTC('tc-b')!.tc.result).toBe('result-b')
      expect(handler.findTC('tc-c')!.tc.result).toBe('result-c')

      // All TCs done
      expect(handler.findTC('tc-a')!.tc.status).toBe('done')
      expect(handler.findTC('tc-b')!.tc.status).toBe('done')
      expect(handler.findTC('tc-c')!.tc.status).toBe('done')

      // Text message has the final answer
      const textMsg = list.find((m) => m.content === 'final answer')
      expect(textMsg).toBeDefined()
      expect(textMsg!.id).toBe('msg-final')
      expect(textMsg!.status).toBe('sent')

      // TC_END on tc-c (which was NOT activeMsg when text started) does not break text msg
      // The text message should still be properly sealed by RUN_FINISHED
    })
  })

  describe('segment: reasoning → text prelude shares container', () => {
    it('reasoning followed by text reuses the same message', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'msg-1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'let me think...',
      })
      handler.handleEvent({ type: 'REASONING_END', messageId: 'msg-1' })

      handler.handleEvent({
        type: 'TEXT_MESSAGE_START',
        messageId: 'msg-1',
        role: 'assistant',
      })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'msg-1',
        delta: 'here is the answer',
      })

      handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1' })

      const list = getList(messagesMap, 'conv-1')
      // Single message containing both reasoning and text
      expect(list).toHaveLength(1)
      expect(list[0]!.reasoning_content).toBe('let me think...')
      expect(list[0]!.content).toBe('here is the answer')
      expect(list[0]!.id).toBe('msg-1')
      expect(list[0]!.reasoningStatus).toBe('done')
      expect(list[0]!.status).toBe('sent')
    })

    it('text → reasoning creates a new container (not a prelude)', () => {
      const { handler, messagesMap } = makeHandler()

      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({
        type: 'TEXT_MESSAGE_CONTENT',
        messageId: 'msg-1',
        delta: 'some text',
      })
      handler.handleEvent({ type: 'REASONING_START', messageId: 'r1' })
      handler.handleEvent({
        type: 'REASONING_MESSAGE_CONTENT',
        messageId: 'rm1',
        delta: 'new thought',
      })

      const list = getList(messagesMap, 'conv-1')
      // Two messages: text + reasoning
      expect(list).toHaveLength(2)
      expect(list[0]!.content).toBe('some text')
      expect(list[0]!.status).toBe('sent')
      expect(list[1]!.reasoning_content).toBe('new thought')
      expect(list[1]!.status).toBe('streaming')
    })
  })
})

it('merges saved output and webpage metadata in either arrival order', () => {
  const output = {
    path: '/tmp/result.txt',
    environment_id: 'env',
    original_bytes: 40000,
    saved_bytes: 40000,
    complete: true,
    preview: 'preview',
  }
  for (const reverse of [false, true]) {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'saved', toolCallName: 'WebFetch' })
    const values = [
      { tool_call_id: 'saved', tool_output: output },
      { tool_call_id: 'saved', web_fetch: { title: 'Title' } },
    ]
    if (reverse) values.reverse()
    for (const value of values)
      handler.handleEvent({ type: 'CUSTOM', name: 'tool_result_metadata', value })
    const tc = getList(messagesMap, 'conv-1')
      .flatMap((m) => m.tool_calls ?? [])
      .find((t) => t.id === 'saved')
    expect(tc?.meta?.toolOutput).toEqual(output)
    expect(tc?.meta?.webFetch?.title).toBe('Title')
  }
})

it('shows the images of a Read of an image from its live metadata', () => {
  const { handler } = makeHandler()
  handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
  handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'read', toolCallName: 'Read' })
  handler.handleEvent({
    type: 'TOOL_CALL_RESULT',
    toolCallId: 'read',
    content: 'Read image: /tmp/a.png (8x8, 69B)',
  })
  handler.handleEvent({
    type: 'CUSTOM',
    name: 'tool_result_metadata',
    value: {
      tool_call_id: 'read',
      images: [
        { mime_type: 'image/jpeg', base64data: 'AAAA' },
        { url: 'https://s3.example.com/a.png' },
        { mime_type: 'image/png' },
      ],
    },
  })
  const tc = handler.findTC('read')?.tc
  expect(tc?.result).toBe('Read image: /tmp/a.png (8x8, 69B)')
  expect(tc?.images).toEqual(['data:image/jpeg;base64,AAAA', 'https://s3.example.com/a.png'])
  expect(tc?.meta).toBeUndefined()
})

describe('tool execution visibility after argument END', () => {
  it('keeps waiting tools running visually and completes each result independently, including result-before-END', () => {
    const { handler } = makeHandler()
    for (const id of ['a', 'b']) {
      handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: id, toolCallName: 'exec_command' })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: id })
      expect(handler.findTC(id)!.tc.status).toBe('done') // args are settled for typewriter ordering
      expect(toolCallDisplayStatus(handler.findTC(id)!.tc)).toBe('running')
    }
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'a', content: '' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'a' })
    expect(toolCallDisplayStatus(handler.findTC('a')!.tc)).toBe('done')
    expect(toolCallDisplayStatus(handler.findTC('b')!.tc)).toBe('running')
  })

  it.each(['finished', 'cancelled', 'error', 'done', 'forceClose'])(
    'clears waiting lights and retry hints on %s',
    (terminal) => {
      const { handler } = makeHandler()
      handler.handleEvent({
        type: 'TOOL_CALL_START',
        toolCallId: 'a',
        toolCallName: 'exec_command',
      })
      handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'a' })
      handler.findTC('a')!.msg.retryInfo = { reason: 'request_failed' }
      if (terminal === 'finished') handler.handleEvent({ type: 'RUN_FINISHED' })
      else if (terminal === 'cancelled')
        handler.handleEvent({ type: 'RUN_ERROR', code: 'cancelled', message: '' })
      else if (terminal === 'error') handler.handleEvent({ type: 'RUN_ERROR', message: 'timeout' })
      else if (terminal === 'done') handler.handleDone()
      else handler.forceClose()
      expect(toolCallDisplayStatus(handler.findTC('a')!.tc)).toBe('done')
      expect(handler.findTC('a')!.msg.retryInfo).toBeUndefined()
    }
  )
})

describe('tool_progress custom event', () => {
  const progress = (id: string, done: number, extra: Record<string, unknown> = {}) => ({
    type: 'CUSTOM' as const,
    name: 'tool_progress',
    value: { tool_call_id: id, done, total: 4, bytes: done * 10, total_bytes: 40, ...extra },
  })

  function startTool(handler: ReturnType<typeof makeHandler>['handler'], id: string) {
    handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: id, toolCallName: 'cloud_push' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: id })
  }

  it('attaches the latest snapshot to the matching running tool call', () => {
    const { handler } = makeHandler()
    startTool(handler, 'a')
    startTool(handler, 'b')
    handler.handleEvent(progress('a', 1))
    handler.handleEvent(progress('a', 3))
    handler.handleEvent(progress('b', 2))
    expect(handler.findTC('a')!.tc.meta?.progress).toEqual({
      done: 3,
      total: 4,
      bytes: 30,
      total_bytes: 40,
    })
    expect(handler.findTC('b')!.tc.meta?.progress?.done).toBe(2)
  })

  it('keeps other metadata on the tool call', () => {
    const { handler } = makeHandler()
    startTool(handler, 'a')
    handler.findTC('a')!.tc.meta = { webFetch: { title: 'kept' } }
    handler.handleEvent(progress('a', 1))
    expect(handler.findTC('a')!.tc.meta?.webFetch?.title).toBe('kept')
  })

  it('ignores progress that arrives after the result', () => {
    const { handler } = makeHandler()
    startTool(handler, 'a')
    handler.handleEvent(progress('a', 2))
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'a', content: '{}' })
    handler.handleEvent(progress('a', 3))
    expect(handler.findTC('a')!.tc.meta?.progress?.done).toBe(2)
  })

  it.each([
    ['unknown tool call', { tool_call_id: 'missing', done: 1, total: 1, bytes: 1, total_bytes: 1 }],
    ['missing id', { done: 1, total: 1, bytes: 1, total_bytes: 1 }],
    ['non-numeric field', { tool_call_id: 'a', done: '1', total: 1, bytes: 1, total_bytes: 1 }],
    ['missing field', { tool_call_id: 'a', done: 1, total: 1, bytes: 1 }],
    ['null value', null],
  ])('drops malformed events: %s', (_, value) => {
    const { handler } = makeHandler()
    startTool(handler, 'a')
    expect(() =>
      handler.handleEvent({ type: 'CUSTOM', name: 'tool_progress', value })
    ).not.toThrow()
    expect(handler.findTC('a')!.tc.meta?.progress).toBeUndefined()
  })
})

describe('CUSTOM inbox events', () => {
  const delivered = (seq: number, text: string, kind = 'user_message') => ({
    type: 'CUSTOM' as const,
    name: 'inbox_delivered',
    value: {
      seq,
      kind,
      message_id: `msg_inbox_${seq}`,
      message: { role: 'user', content: text },
    },
  })

  function runToolRound(handler: ReturnType<typeof makeHandler>['handler']) {
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'tc1', toolCallName: 'probe' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'tc1' })
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'tc1', content: 'done' })
  }

  it('inserts the delivered turn after the tool round and before the next answer', () => {
    const onInboxDelivered = vi.fn()
    const { handler, messagesMap } = makeHandler({ onInboxDelivered })
    runToolRound(handler)
    handler.handleEvent(delivered(1, 'also check B'))
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'a2', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'a2', delta: 'final' })

    const list = getList(messagesMap, 'conv-1')
    const shape = list.map((m) => (m.tool_calls?.length ? 'tool' : `${m.role}:${m.content}`))
    expect(shape).toEqual(['tool', 'user:also check B', 'assistant:final'])
    const user = list[1]!
    expect(user.id).toBe('msg_inbox_1')
    expect(user.status).toBe('sent')
    expect(onInboxDelivered).toHaveBeenCalledWith(
      expect.objectContaining({ seq: 1 }),
      expect.objectContaining({ id: 'msg_inbox_1' })
    )
  })

  it('moves an empty waiting placeholder below the delivered turn', () => {
    const { handler, messagesMap } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    const placeholder = findAssistant(messagesMap, 'conv-1')!
    handler.handleEvent(delivered(2, 'queued before first call'))
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'a1', delta: 'hi' })

    const list = getList(messagesMap, 'conv-1')
    expect(list.map((m) => m.role)).toEqual(['user', 'assistant'])
    expect(list[1]!.id).toBe(placeholder.id)
    expect(list[1]!.content).toBe('hi')
  })

  it('is idempotent across replays of the same delivery', () => {
    const { handler, messagesMap } = makeHandler()
    runToolRound(handler)
    handler.handleEvent(delivered(3, 'once'))
    handler.handleEvent(delivered(3, 'once'))
    expect(getList(messagesMap, 'conv-1').filter((m) => m.role === 'user')).toHaveLength(1)
  })

  it('renders notification kinds as collapsed notices, not user bubbles', () => {
    const onInboxDelivered = vi.fn()
    const { handler, messagesMap } = makeHandler({ onInboxDelivered })
    runToolRound(handler)
    const event = delivered(4, '<system-reminder>done</system-reminder>', 'task_notification')
    handler.handleEvent({
      ...event,
      value: {
        ...event.value,
        message: { ...event.value.message, extra: { _continues_run: true } },
      },
    })
    const notice = getList(messagesMap, 'conv-1').find((m) => m.id === 'msg_inbox_4')
    expect(notice).toMatchObject({ hidden: true, notice: true, continuesRun: true })
    expect(notice!.content).toBe('<system-reminder>done</system-reminder>')
    expect(onInboxDelivered).toHaveBeenCalledWith(
      expect.objectContaining({ seq: 4 }),
      expect.objectContaining({ id: 'msg_inbox_4' })
    )
  })

  it('reports withdrawn entries and drops malformed ones', () => {
    const onInboxWithdrawn = vi.fn()
    const { handler } = makeHandler({ onInboxWithdrawn })
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'inbox_withdrawn',
      value: [{ seq: 5, kind: 'user_message' }, { bogus: true }],
    })
    handler.handleEvent({ type: 'CUSTOM', name: 'inbox_withdrawn', value: [{ nope: 1 }] })
    handler.handleEvent({ type: 'CUSTOM', name: 'inbox_delivered', value: { seq: 'x' } })
    expect(onInboxWithdrawn).toHaveBeenCalledTimes(1)
    expect(onInboxWithdrawn).toHaveBeenCalledWith([{ seq: 5, kind: 'user_message' }])
  })
})

it('delivers typed background receipt and completion through existing live events', () => {
  const { handler, messagesMap } = makeHandler()
  handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
  handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: 'call', toolCallName: 'exec_command' })
  handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'call' })
  handler.handleEvent({
    type: 'TOOL_CALL_RESULT',
    toolCallId: 'call',
    content: 'plain receipt',
  })
  handler.handleEvent({
    type: 'CUSTOM',
    name: 'tool_result_metadata',
    value: {
      tool_call_id: 'other',
      background_task: { task_id: 'wrong', status: 'running' },
    },
  })
  handler.handleEvent({
    type: 'CUSTOM',
    name: 'tool_result_metadata',
    value: {
      tool_call_id: 'call',
      background_task: { task_id: 'task', status: 'running' },
    },
  })
  const tool = getList(messagesMap, 'conv-1')
    .flatMap((m) => m.tool_calls ?? [])
    .find((tc) => tc.id === 'call')
  expect(tool).toMatchObject({
    result: 'plain receipt',
    meta: { backgroundTask: { task_id: 'task', status: 'running' } },
  })
  const reminder = { type: 'background_task', task_id: 'task', status: 'completed', output: 'DONE' }
  handler.handleEvent({
    type: 'CUSTOM',
    name: 'inbox_delivered',
    value: {
      seq: 9,
      kind: 'task_notification',
      message_id: 'inbox_9',
      message: {
        role: 'user',
        content: '<system-reminder>DONE</system-reminder>',
        extra: {
          _message_uid: 'inbox_9',
          _inbox_kind: 'task_notification',
          _inbox_id: 9,
          _display: { system_reminder: reminder },
        },
      },
    },
  })
  const notice = getList(messagesMap, 'conv-1').find((m) => m.inboxId === 9)
  expect(notice).toMatchObject({ notice: true, systemReminder: reminder })
  expect(notice?.content).toContain('DONE')
})

describe('cursor reception lifecycle', () => {
  it('ends text reception without sealing the segment, and tracks disconnect/reconnect', () => {
    const { handler } = makeHandler()
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'conv-1', runId: 'run-1' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_START', messageId: 'body', role: 'assistant' })
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'body', delta: '回答' })
    const msg = handler.findMsg()!
    expect(msg.streamConnected).toBe(true)
    expect(msg.contentStreamEnded).toBe(false)
    handler.handleEvent({ type: 'TEXT_MESSAGE_END', messageId: 'body' })
    expect(msg.status).toBe('streaming')
    expect(msg.contentStreamEnded).toBe(true)
    handler.setStreamConnected(false)
    expect(msg.streamConnected).toBe(false)
    handler.setStreamConnected(true)
    expect(msg.streamConnected).toBe(true)
    expect(msg.contentStreamEnded).toBe(true)
    handler.handleEvent({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'body', delta: '继续' })
    expect(msg.contentStreamEnded).toBe(false)
    handler.handleDone()
    expect(msg.streamConnected).toBe(false)
    expect(msg.status).toBe('sent')
    handler.setStreamConnected(true)
    expect(msg.streamConnected).toBe(false)
  })
})

describe('ask_user_question custom event', () => {
  const askEvent = (status: string, extra: Record<string, unknown> = {}) => ({
    type: 'CUSTOM' as const,
    name: 'ask_user_question',
    value: { tool_call_id: 'q', status, ...extra },
  })

  function startQuestion(handler: ReturnType<typeof makeHandler>['handler']) {
    handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'q',
      toolCallName: 'AskUserQuestion',
    })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: 'q' })
  }

  const settledMeta = {
    status: 'answered',
    answers: [{ selected: ['MySQL'] }],
  }
  const expiresAt = (handler: ReturnType<typeof makeHandler>['handler']) => {
    const meta = handler.findTC('q')!.tc.meta?.askUser
    return meta?.status === 'pending' ? meta.expiresAt : undefined
  }

  it('turns the deadline into a local wall-clock expiry', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000, timeout_ms: 30000 }))
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({
      status: 'pending',
      expiresAt: Date.now() + 30000,
      timeoutMs: 30000,
    })
  })

  it('moves the expiry forward on each activity extension', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000, timeout_ms: 30000 }))
    vi.advanceTimersByTime(12000)
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000, timeout_ms: 30000 }))
    expect(expiresAt(handler)).toBe(Date.now() + 30000)
  })

  it('drops the countdown once the user has engaged', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000, timeout_ms: 30000 }))
    handler.handleEvent(askEvent('pending', { engaged: true }))
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'pending', engaged: true })
  })

  it('drops the countdown when someone is watching, and keeps a zero countdown', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000, timeout_ms: 30000 }))
    handler.handleEvent(askEvent('pending'))
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'pending' })
    handler.handleEvent(askEvent('pending', { expires_in_ms: 0, timeout_ms: 30000 }))
    expect(expiresAt(handler)).toBe(Date.now())
  })

  it.each(['answered', 'timed_out'])(
    'settles to %s with answers from the result metadata',
    (status) => {
      const { handler } = makeHandler()
      startQuestion(handler)
      handler.handleEvent(askEvent('pending', { expires_in_ms: 30000 }))
      handler.handleEvent(askEvent(status))
      expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status })
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'tool_result_metadata',
        value: {
          tool_call_id: 'q',
          ask_user_question: status === 'answered' ? settledMeta : { status },
        },
      })
      handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'q', content: 'done' })
      expect(handler.findTC('q')!.tc.meta?.askUser).toEqual(
        status === 'answered' ? settledMeta : { status }
      )
    }
  )

  it('ignores replayed pending events once answers are known', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'tool_result_metadata',
      value: { tool_call_id: 'q', ask_user_question: settledMeta },
    })
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000 }))
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual(settledMeta)
  })

  it('ignores events after the result arrived', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'q', content: 'done' })
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000 }))
    expect(handler.findTC('q')!.tc.meta?.askUser).toBeUndefined()
  })

  it('closes a pending question superseded by a new user message', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000, timeout_ms: 30000 }))
    handler.handleEvent(askEvent('superseded'))
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'superseded' })
    // A later close does not overwrite the server's terminal state.
    handler.closeAllStreaming()
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'superseded' })
  })

  it('ignores events with an unknown status or tool call', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('pending'))
    handler.handleEvent(askEvent('expired'))
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'ask_user_question',
      value: { tool_call_id: 'other', status: 'cancelled' },
    })
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'pending' })
  })

  it('marks a pending question cancelled when the run finishes without settling it', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('pending'))
    handler.handleEvent({ type: 'RUN_FINISHED', threadId: 'thread-1', runId: 'r' })
    handler.handleDone()
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'cancelled' })
  })

  it('leaves settled questions alone when the stream closes', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.handleEvent(askEvent('timed_out'))
    handler.closeAllStreaming()
    expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'timed_out' })
  })

  // An answer this tab could not confirm is kept for a refresh until the server
  // settles the question; no card is mounted here, the event alone settles it.
  describe('an answer kept for refresh', () => {
    const kept = () => questionRecovery('conv-1', 'q')
    beforeEach(() => {
      sessionStorage.clear()
      kept().write({ drafts: [], submitted: [{ selected: ['MySQL'] }] })
    })

    it('is dropped by the settled result metadata', () => {
      const { handler } = makeHandler()
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'tool_result_metadata',
        value: { tool_call_id: 'q', ask_user_question: settledMeta },
      })
      expect(kept().read()).toBeUndefined()
    })

    it.each(['answered', 'timed_out', 'cancelled', 'superseded'])(
      'is dropped by a %s event',
      (status) => {
        const { handler } = makeHandler()
        handler.handleEvent(askEvent(status))
        expect(kept().read()).toBeUndefined()
      }
    )

    it('is kept while the question is pending and when only the stream closed', () => {
      const { handler } = makeHandler()
      startQuestion(handler)
      handler.handleEvent(askEvent('pending', { expires_in_ms: 30000 }))
      expect(kept().read()?.submitted).toEqual([{ selected: ['MySQL'] }])
      // Cancelled here only because this stream ended; the server has not settled it.
      handler.closeAllStreaming()
      expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'cancelled' })
      expect(kept().read()?.submitted).toEqual([{ selected: ['MySQL'] }])
    })

    it("keeps another conversation's answer", () => {
      const other = questionRecovery('conv-2', 'q')
      other.write({ drafts: [], submitted: [{ selected: ['MySQL'] }] })
      const { handler } = makeHandler()
      handler.handleEvent(askEvent('answered'))
      expect(other.read()?.submitted).toEqual([{ selected: ['MySQL'] }])
    })
  })

  it('marks a still-pending question cancelled when the stream closes', () => {
    const { handler } = makeHandler()
    startQuestion(handler)
    handler.findTC('q')!.tc.meta = { webFetch: { title: 'kept' } }
    handler.handleEvent(askEvent('pending', { expires_in_ms: 30000 }))
    handler.closeAllStreaming()
    expect(handler.findTC('q')!.tc.meta).toEqual({
      webFetch: { title: 'kept' },
      askUser: { status: 'cancelled' },
    })
  })

  describe('server-written prompt', () => {
    const wirePrompt = {
      kind: 'mount_machine',
      question: '是否允许本会话使用你的电脑「mbp」？',
      detail: 'd',
      header: '使用电脑',
      options: [
        { label: '允许', description: 'a' },
        { label: '拒绝', description: 'b' },
      ],
      default: '拒绝',
    }
    const flat = wirePrompt

    it('carries the prompt on pending events', () => {
      const { handler } = makeHandler()
      startQuestion(handler)
      handler.handleEvent(askEvent('pending', { expires_in_ms: 30000, prompt: wirePrompt }))
      expect(handler.findTC('q')!.tc.meta?.askUser).toMatchObject({
        status: 'pending',
        prompt: flat,
      })
    })

    it('ignores a malformed prompt', () => {
      const { handler } = makeHandler()
      startQuestion(handler)
      handler.handleEvent(askEvent('pending', { prompt: { kind: 'mount_machine' } }))
      expect(handler.findTC('q')!.tc.meta?.askUser).toEqual({ status: 'pending' })
    })

    const settled = (status: string) => ({ status, kind: 'approval', prompt: flat })

    it('keeps the prompt when the stream closes', () => {
      const { handler } = makeHandler()
      startQuestion(handler)
      handler.handleEvent(askEvent('pending', { prompt: wirePrompt }))
      handler.closeAllStreaming()
      expect(handler.findTC('q')!.tc.meta?.askUser).toEqual(settled('cancelled'))
    })

    it('keeps the prompt in the settled metadata', () => {
      const { handler } = makeHandler()
      startQuestion(handler)
      handler.handleEvent(askEvent('pending', { prompt: wirePrompt }))
      handler.handleEvent({
        type: 'CUSTOM',
        name: 'tool_result_metadata',
        value: {
          tool_call_id: 'q',
          ask_user_question: { status: 'timed_out', prompt: wirePrompt },
        },
      })
      handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'q', content: 'denied' })
      expect(handler.findTC('q')!.tc.meta?.askUser).toEqual(settled('timed_out'))
    })
  })

  describe('machine_mount event', () => {
    it.each([
      ['a mount', { machine_id: 'm-1' }, ['m-1']],
      ['an unmount', { machine_id: '' }, ['']],
      ['a malformed value', { machine_id: 3 }, []],
      ['null', null, []],
    ])('reports %s', (_, value, want) => {
      const onMachineMount = vi.fn()
      const { handler } = makeHandler({ onMachineMount })
      handler.handleEvent({ type: 'RUN_STARTED', threadId: 'thread-1' })
      handler.handleEvent({ type: 'CUSTOM', name: 'machine_mount', value })
      expect(onMachineMount.mock.calls.map(([id]) => id)).toEqual(want)
    })
  })

  it.each([
    ['unknown status', { tool_call_id: 'q', status: 'weird' }],
    ['missing id', { status: 'pending' }],
    ['null', null],
  ])('drops malformed events: %s', (_, value) => {
    const { handler } = makeHandler()
    startQuestion(handler)
    expect(() =>
      handler.handleEvent({ type: 'CUSTOM', name: 'ask_user_question', value })
    ).not.toThrow()
    expect(handler.findTC('q')!.tc.meta?.askUser).toBeUndefined()
  })
})

describe('sub-agent progress', () => {
  // A running sub-agent reports its round on the shared tool_progress event.
  const progress = (id: string, round: number) => ({
    type: 'CUSTOM' as const,
    name: 'tool_progress',
    value: { tool_call_id: id, done: 0, total: 0, bytes: 0, total_bytes: 0, round },
  })

  function startAgent(handler: ReturnType<typeof makeHandler>['handler'], id: string) {
    handler.handleEvent({ type: 'TOOL_CALL_START', toolCallId: id, toolCallName: 'Agent' })
    handler.handleEvent({ type: 'TOOL_CALL_END', toolCallId: id })
  }

  it('tracks live rounds per parallel Agent call', () => {
    const { handler } = makeHandler()
    startAgent(handler, 'a')
    startAgent(handler, 'b')
    handler.handleEvent(progress('a', 1))
    handler.handleEvent(progress('a', 2))
    handler.handleEvent(progress('b', 1))
    expect(handler.findTC('a')!.tc.meta?.progress?.round).toBe(2)
    expect(handler.findTC('b')!.tc.meta?.progress?.round).toBe(1)
  })

  it('keeps the round beside the final metadata and ignores late progress', () => {
    const { handler } = makeHandler()
    startAgent(handler, 'a')
    handler.handleEvent(progress('a', 3))
    handler.handleEvent({ type: 'TOOL_CALL_RESULT', toolCallId: 'a', content: 'status: completed' })
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'tool_result_metadata',
      value: {
        tool_call_id: 'a',
        subagent: { status: 'completed', agent_name: 'common' },
      },
    })
    handler.handleEvent(progress('a', 5))
    const meta = handler.findTC('a')!.tc.meta
    expect(meta?.progress?.round).toBe(3)
    expect(meta?.subagent).toEqual({
      status: 'completed',
      agent_name: 'common',
    })
  })

  it('reports no round for a transfer', () => {
    const { handler } = makeHandler()
    startAgent(handler, 'a')
    handler.handleEvent({
      type: 'CUSTOM',
      name: 'tool_progress',
      value: { tool_call_id: 'a', done: 1, total: 2, bytes: 10, total_bytes: 20 },
    })
    expect(handler.findTC('a')!.tc.meta?.progress).toEqual({
      done: 1,
      total: 2,
      bytes: 10,
      total_bytes: 20,
    })
  })
})
