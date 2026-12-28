import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createAgUiStreamHandler } from '@/features/chat/composables/agUiStreamHandler'
import { registerMachineMountHooks } from './machineMountHooks'
import { questionRecovery } from '@/features/chat/questionRecoveryStorage'
import type { Message, ToolCallState } from '@/features/chat/types'
import type { AguiEvent, AguiEventOf } from '@/shared/types/agui'

// A tool result in profile 3 reaches the client in one of two forms, written by hand here
// as AG-UI 1.0 frames: one TOOL_CALL_RESULT carrying its images as content parts, their
// items under mochy.images and its display metadata under mochy.display, or a
// TOOL_CALL_RESULT with the text alone followed by CUSTOM mochy.tool_result_metadata.
// Both must leave the same card.

interface Case {
  name: string
  tool: string
  text: string
  /** Signed image URLs, in node order. */
  images: string[]
  /** The node's display, as history returns it. */
  display?: Record<string, unknown>
  meta: ToolCallState['meta']
}

const answered = { status: 'answered', answers: [{ selected: ['MySQL'] }] }
const subagent = { run_id: 'run-9', status: 'completed', agent_name: 'helper' }
const todo = {
  action: 'advance' as const,
  todos: [
    { content: 'Inspect auth handler', status: 'completed' as const },
    { content: 'Update tests', status: 'in_progress' as const },
  ],
  active: { step: 2, content: 'Update tests' },
  started: { step: 2, content: 'Update tests' },
  completed: [{ step: 1, content: 'Inspect auth handler' }],
}

const read: Case = {
  name: 'a Read of two images',
  tool: 'Read',
  text: 'Read image: chart.png',
  images: ['/api/blob/u%2Fa?sig=1', 'https://s3.example.com/b.png?sig=2'],
  meta: undefined,
}

const question: Case = {
  name: 'an answered question',
  tool: 'AskUserQuestion',
  text: 'User answered: MySQL',
  images: [],
  display: { ask_user_question: answered },
  meta: { askUser: { status: 'answered', answers: [{ selected: ['MySQL'] }] } },
}

const denial: Case = {
  name: 'a sandbox access denial',
  tool: 'exec_command',
  text: 'unavailable',
  images: [],
  display: { sandbox_locked: true },
  meta: { sandboxLocked: true },
}

const cases: Case[] = [
  read,
  denial,
  {
    name: 'a background task receipt',
    tool: 'exec_command',
    text: 'Started in the background: ex_7',
    images: [],
    display: { background_task: { task_id: 'ex_7', status: 'running' } },
    meta: { backgroundTask: { task_id: 'ex_7', status: 'running' } },
  },
  {
    name: 'a fetched page with its saved output and an image',
    tool: 'WebFetch',
    text: 'Fetched',
    images: ['/api/blob/u%2Fc?sig=3'],
    display: {
      web_fetch: { title: 'Title', url: 'https://example.com' },
      tool_output: { original_bytes: 9, saved_bytes: 9, complete: true, preview: 'p' },
    },
    meta: {
      webFetch: { title: 'Title', url: 'https://example.com' },
      toolOutput: { original_bytes: 9, saved_bytes: 9, complete: true, preview: 'p' },
    },
  },
  question,
  {
    name: 'a sub-agent that finished',
    tool: 'Agent',
    text: 'status: completed',
    images: [],
    display: { subagent },
    meta: { subagent },
  },
  {
    name: 'a TodoWrite result with display snapshot',
    tool: 'TodoWrite',
    text: 'Step #1 completed; now on #2: Update tests.',
    images: [],
    display: { todo },
    meta: { todo },
  },
  {
    name: 'a result with nothing to show',
    tool: 'TodoWrite',
    text: 'ok',
    images: [],
    meta: undefined,
  },
]

const CALL = 'call_1'

const urlPart = (value: string) => ({
  type: 'image' as const,
  source: { type: 'url' as const, value, mimeType: 'image/png' },
})

// The result and its metadata as one frame.
const merged = (c: Case): AguiEvent[] => [
  {
    type: 'TOOL_CALL_RESULT',
    messageId: 'n2',
    toolCallId: CALL,
    role: 'tool',
    content:
      c.images.length > 0 ? [{ type: 'text', text: c.text }, ...c.images.map(urlPart)] : c.text,
    ...(c.display || c.images.length > 0
      ? {
          metadata: {
            ...(c.display ? { 'mochy.display': c.display } : {}),
            ...(c.images.length > 0
              ? { 'mochy.images': c.images.map((url) => ({ mime_type: 'image/png', url })) }
              : {}),
          },
        }
      : {}),
  },
]

// The result's text, then its metadata as the CUSTOM event, when it has any.
const split = (c: Case): AguiEvent[] => [
  { type: 'TOOL_CALL_RESULT', messageId: 'n2', toolCallId: CALL, role: 'tool', content: c.text },
  ...(c.display || c.images.length > 0
    ? [
        {
          type: 'CUSTOM' as const,
          name: 'mochy.tool_result_metadata',
          value: {
            tool_call_id: CALL,
            ...c.display,
            ...(c.images.length > 0
              ? { images: c.images.map((url) => ({ mime_type: 'image/png', url })) }
              : {}),
          },
        },
      ]
    : []),
]

const forms = { merged, split }

const follow = (events: AguiEvent[], { call = true, tool = 'Read' } = {}) => {
  const messagesMap: { value: Record<string, Message[]> } = { value: {} }
  const handler = createAgUiStreamHandler({
    getConversationId: () => 'conv-1',
    messagesMap,
    onRunComplete: vi.fn(),
  })
  const opening: AguiEvent[] = [
    { type: 'RUN_STARTED', threadId: 't', runId: 'r', metadata: { 'mochy.profile': 3 } },
  ]
  if (call)
    opening.push(
      { type: 'TOOL_CALL_START', toolCallId: CALL, toolCallName: tool, parentMessageId: 'n1' },
      {
        type: 'CUSTOM',
        name: 'mochy.tool_progress',
        value: { tool_call_id: CALL, done: 1, total: 2, bytes: 3, total_bytes: 4 },
      },
      { type: 'TOOL_CALL_END', toolCallId: CALL }
    )
  for (const event of [...opening, ...events]) handler.handleEvent(event)
  const tc = handler.findTC(CALL)?.tc
  return { result: tc?.result, images: tc?.images, meta: tc?.meta, status: tc?.status }
}

const progress = { done: 1, total: 2, bytes: 3, total_bytes: 4 }

describe('a tool result in either form', () => {
  beforeEach(() => {
    sessionStorage.clear()
  })

  it.each(Object.entries(forms))(
    'notifies once on a new denial despite repeated metadata: %s',
    (_, form) => {
      const sandboxDenied = vi.fn()
      const unregister = registerMachineMountHooks({
        pendingMount: vi.fn(),
        markSynced: vi.fn(),
        applyServerMount: vi.fn(),
        sandboxDenied,
      })
      try {
        follow(form(read))
        expect(sandboxDenied).not.toHaveBeenCalled()
        follow([...form(denial), ...split(denial).slice(1)], { tool: denial.tool })
        expect(sandboxDenied).toHaveBeenCalledTimes(1)
      } finally {
        unregister()
      }
    }
  )

  it.each(cases.map((c) => [c.name, c] as const))('leaves the same card: %s', (_, c) => {
    const one = follow(merged(c), { tool: c.tool })
    const two = follow(split(c), { tool: c.tool })
    expect(one).toEqual(two)
    expect(one).toEqual({
      result: c.text,
      images: c.images.length > 0 ? c.images : undefined,
      // Display metadata adds to what the call already shows, such as its progress.
      meta: { progress, ...c.meta },
      status: 'done',
    })
  })

  it.each(Object.entries(forms))(
    'forgets the answer kept for a settled question: %s',
    (_, form) => {
      const kept = () => questionRecovery('conv-1', CALL)
      for (const call of [true, false]) {
        kept().write({ drafts: [], submitted: [{ selected: ['MySQL'] }] })
        follow(form(question), { call, tool: question.tool })
        // With no card in this stream, the result alone settles it.
        expect(kept().read(), `call shown: ${call}`).toBeUndefined()
      }
    }
  )

  it.each(Object.entries(forms))('keeps the answer of a question still waiting: %s', (_, form) => {
    const waiting: Case = {
      ...question,
      display: { ask_user_question: { status: 'pending' } },
    }
    const kept = () => questionRecovery('conv-1', CALL)
    kept().write({ drafts: [], submitted: [{ selected: ['MySQL'] }] })
    follow(form(waiting), { tool: waiting.tool })
    expect(kept().read()?.submitted).toEqual([{ selected: ['MySQL'] }])
  })

  it.each(Object.entries(forms))('shows a result read again once: %s', (_, form) => {
    const once = follow(form(read))
    const twice = follow([...form(read), ...form(read)])
    expect(twice.images).toEqual(read.images)
    expect(twice).toEqual(once)
  })

  it('shows nothing for display fields that are not objects, in either form', () => {
    const odd: Case = {
      name: 'odd',
      tool: 'WebFetch',
      text: 'Fetched',
      images: [],
      display: { web_fetch: 'Title', tool_output: [1], subagent: 'done', future_key: {} },
      meta: undefined,
    }
    for (const form of Object.values(forms)) expect(follow(form(odd)).meta).toEqual({ progress })
  })

  it('reads no display from mochy.display that is not an object', () => {
    for (const display of ['background_task', [{ background_task: {} }], null]) {
      const result: AguiEventOf<'TOOL_CALL_RESULT'> = {
        type: 'TOOL_CALL_RESULT',
        messageId: 'n2',
        toolCallId: CALL,
        content: 'ok',
        metadata: { 'mochy.display': display },
      }
      expect(follow([result]).meta).toEqual({ progress })
    }
  })

  it('notifies onEnvironmentFocus when an Environment switch or create tool result settles', () => {
    const events: unknown[] = []
    const messagesMap = { value: { 'conv-1': [] as Message[] } }
    const handler = createAgUiStreamHandler({
      getConversationId: () => 'conv-1',
      messagesMap,
      onRunComplete: () => {},
      onEnvironmentFocus: (focus) => events.push(focus),
    })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'c-env-1',
      toolCallName: 'Environment',
      parentMessageId: 'm1',
    })
    handler.handleEvent({
      type: 'TOOL_CALL_RESULT',
      messageId: 'm2',
      toolCallId: 'c-env-1',
      content: JSON.stringify({
        environment_id: 'm-desktop',
        info: { id: 'm-desktop', type: 'user_machine', meta: { name: 'Desktop' } },
      }),
    })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'c-env-2',
      toolCallName: 'Environment',
      parentMessageId: 'm3',
    })
    handler.handleEvent({
      type: 'TOOL_CALL_RESULT',
      messageId: 'm4',
      toolCallId: 'c-env-2',
      content: JSON.stringify({
        environment_id: 'w-1',
        info: { id: 'w-1', type: 'workspace', meta: { name: '工作区' } },
      }),
    })
    expect(events).toEqual([
      { kind: 'machine', machineId: 'm-desktop' },
      { kind: 'sandbox', worldId: 'w-1', name: '工作区' },
    ])
  })

  it('recognizes legacy PascalCase Kind/Meta payloads from use_environment as user_machine', () => {
    const events: unknown[] = []
    const messagesMap = { value: { 'conv-1': [] as Message[] } }
    const handler = createAgUiStreamHandler({
      getConversationId: () => 'conv-1',
      messagesMap,
      onRunComplete: () => {},
      onEnvironmentFocus: (focus) => events.push(focus),
    })
    handler.handleEvent({
      type: 'TOOL_CALL_START',
      toolCallId: 'c-env-legacy',
      toolCallName: 'use_environment',
      parentMessageId: 'm1',
    })
    handler.handleEvent({
      type: 'TOOL_CALL_RESULT',
      messageId: 'm2',
      toolCallId: 'c-env-legacy',
      content: JSON.stringify({
        environment_id: 'm-legacy',
        info: { ID: 'm-legacy', Kind: 'user_machine', Meta: { Name: 'MacBook' } },
      }),
    })
    expect(events).toEqual([{ kind: 'machine', machineId: 'm-legacy' }])
  })
})
