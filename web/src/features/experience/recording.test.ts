import axios, { type InternalAxiosRequestConfig } from 'axios'
import { IDBFactory } from 'fake-indexeddb'
import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ChatActions, ShellActions } from '@/features/experience/actions'
import { decodeBytes, type RecordingEvent } from '@/shared/experience/types'

// Each test gets fresh module state (consent, open turns, seam) and a fresh database.
type Recorder = typeof import('@/shared/experience/recorder')
type Seam = typeof import('@/shared/api/transport')
type Upload = {
  schema_version: number
  sent_at: string
  summary: { title: string; preview: string; model: string }
  events: RecordingEvent[]
}
type Put = { id: string; status: number; body: Upload }
let recorder: Recorder
let seam: Seam
let user = 'alice'
let uninstall: (() => void) | undefined
let puts: Put[]
let putStatuses: number[]
const decoder = new TextDecoder()
const encoder = new TextEncoder()

const frame = (event: Record<string, unknown>) =>
  encoder.encode(`data: ${JSON.stringify(event)}\n\n`)
const started = (runId: string, extra: Record<string, unknown> = {}) =>
  frame({ type: 'RUN_STARTED', runId, threadId: 'tree_s1', sessionId: 's1', ...extra })
const finished = (runId: string) => frame({ type: 'RUN_FINISHED', runId })
// A response whose body is the given frames.
const stream = (...frames: Uint8Array[]) =>
  new Response(
    new ReadableStream<Uint8Array>({
      start(controller) {
        for (const bytes of frames) controller.enqueue(bytes)
        controller.close()
      },
    }),
    { headers: { 'Content-Type': 'text/event-stream' } }
  )
// A network stream the test feeds chunk by chunk.
function liveStream() {
  let controller!: ReadableStreamDefaultController<Uint8Array>
  const body = new ReadableStream<Uint8Array>({ start: (c) => void (controller = c) })
  return {
    response: new Response(body, { headers: { 'Content-Type': 'text/event-stream' } }),
    push: (bytes: Uint8Array) => controller.enqueue(bytes),
    close: () => controller.close(),
    fail: (error: unknown) => controller.error(error),
  }
}
type Handler = (url: string, init: RequestInit) => Response | Promise<Response>
type AdapterHandler = (
  config: InternalAxiosRequestConfig
) => { status?: number; data?: unknown } | Promise<{ status?: number; data?: unknown }>

const ADMIT_BRANCH = /^\/api\/branches\/([^/]+)\/(?:messages|send-now|continue|regenerate)$/
const ADMIT_FORK = /^\/api\/trees\/([^/]+)\/fork$/

function defaultAdmit(
  path: string,
  config: InternalAxiosRequestConfig
): { status: number; data: unknown } | undefined {
  if ((config.method ?? 'GET').toUpperCase() !== 'POST') return undefined
  const body =
    typeof config.data === 'string' && config.data
      ? (JSON.parse(config.data) as Record<string, unknown>)
      : ((config.data ?? {}) as Record<string, unknown>)
  const key = String(body.key ?? 'run-default')
  if (path === '/api/trees')
    return {
      status: 202,
      data: { run: key, exec: 'exec-new', tree: 'tree_new', branch: 'b_new', queued: false },
    }
  const fork = path.match(ADMIT_FORK)
  if (fork?.[1]) {
    const tree = decodeURIComponent(fork[1])
    const branch = tree.startsWith('tree_') ? tree.slice(5) : tree
    return { status: 202, data: { run: key, exec: 'exec-fork', tree, branch, queued: false } }
  }
  const branchMatch = path.match(ADMIT_BRANCH)
  if (branchMatch?.[1]) {
    const branch = decodeURIComponent(branchMatch[1])
    return {
      status: 202,
      data: {
        run: key,
        exec: `exec-${branch}`,
        tree: `tree_${branch}`,
        branch,
        queued: body.queue === true,
      },
    }
  }
  return undefined
}

// The implementation under the seam: the turn upload, stream stubs and API stubs.
function network(
  streams: Record<string, Handler> = {},
  api: Record<string, AdapterHandler | Record<string, unknown> | unknown[]> = {}
) {
  return {
    fetch: vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
      const url = String(input)
      const turn = url.match(/\/api\/experience\/turns\/([^/?]+)$/)
      if (turn?.[1]) {
        const status = putStatuses.shift() ?? 200
        if (status === 0) throw new TypeError('Failed to fetch')
        puts.push({ id: turn[1], status, body: JSON.parse(String(init.body)) as Upload })
        return new Response('{}', { status })
      }
      const key = Object.keys(streams).find((path) => url.includes(path))
      if (!key) throw new Error('unexpected fetch ' + url)
      return streams[key]!(url, init)
    }),
    adapter: vi.fn(async (config: InternalAxiosRequestConfig) => {
      const path = new URL(config.url ?? '', 'http://h').pathname
      const entry = api[path]
      let status = 200
      let payload: unknown = { ok: true }
      if (typeof entry === 'function') {
        const result = await (entry as AdapterHandler)(config)
        status = result.status ?? 200
        payload = result.data ?? { ok: true }
      } else if (entry !== undefined) {
        payload = entry
      } else {
        const admitted = defaultAdmit(path, config)
        if (admitted) {
          status = admitted.status
          payload = admitted.data
        }
      }
      // Raw reply text, as the real adapter hands it to axios.
      const response = {
        data: JSON.stringify(payload),
        status,
        statusText: status === 202 ? 'Accepted' : 'OK',
        headers: {},
        config,
      }
      if (status >= 400)
        throw new axios.AxiosError(
          `Request failed with status code ${status}`,
          status >= 500 ? 'ERR_BAD_RESPONSE' : 'ERR_BAD_REQUEST',
          config,
          undefined,
          response
        )
      return response
    }),
  }
}
async function settle() {
  for (let i = 0; i < 30; i++) await new Promise((resolve) => setTimeout(resolve, 0))
}
async function read(response: Response) {
  const reader = response.body!.getReader()
  let text = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) return text
    text += decoder.decode(value, { stream: true })
  }
}
const accepted = () => puts.filter((put) => put.status === 200)
const kinds = (events: RecordingEvent[]) => events.map((event) => event.kind)
const text = (event: RecordingEvent) => decoder.decode(decodeBytes(event.body))
const urls = (events: RecordingEvent[]) =>
  events
    .filter((event) => event.kind === 'stream_open' || event.kind === 'api_request')
    .map((event) => `${String(event.meta?.method ?? 'GET')} ${String(event.meta?.url)}`)

// Native 2-step chat run: admit via REST POST (202), open the branch SSE
// stream, then read the closing branch messages.
async function chatRun(options: {
  path?: string
  sessionId?: string
  treeId?: string
  key: string
  body?: Record<string, unknown>
}) {
  const { chatApiClient } = await import('@/shared/api/base')
  const admitPath =
    options.path ??
    (options.sessionId ? `/api/branches/${options.sessionId}/messages` : '/api/trees')
  const { data } = await chatApiClient.post<{
    run?: string
    tree?: string
    branch?: string
    queued?: boolean
  }>(admitPath, {
    key: options.key,
    ...(options.body ?? { message: { content: 'hi' } }),
  })
  if (data.queued) return
  const branch = data.branch ?? options.sessionId
  if (!branch) return
  const run = data.run ?? options.key
  await read(
    await seam.transportFetch(
      `http://h/api/branches/${branch}/events?run=${encodeURIComponent(run)}`
    )
  )
  await chatApiClient.get(`/api/branches/${branch}/messages`)
}
const conversation = (id: string, extra: Record<string, unknown> = {}) => ({
  id,
  treeId: `tree_${id}`,
  sessionId: id,
  title: `Title ${id}`,
  updatedAt: 0,
  unreadCount: 0,
  ...extra,
})
let store: ReturnType<(typeof import('@/features/chat/stores/chatStore'))['useChatStore']>
let pinia: import('pinia').Pinia
// The shell's actions as a stub whose entries each run one native chat turn.
function stubShell(source: Partial<ShellActions> = {}): ShellActions {
  const sessionOf = (id: string) => store.conversations.find((c) => c.id === id)?.sessionId
  const treeOf = (id: string) => store.conversations.find((c) => c.id === id)?.treeId
  const stub = {
    sendMessage: vi.fn(async ({ text: content }: { text: string }) => {
      const id = store.activeConversationId!
      const sessionId = sessionOf(id)
      await chatRun({
        sessionId,
        key: `run-${id}`,
        body: { message: { content }, reject_busy: true },
      })
    }),
    regenerateMessage: vi.fn(async (id: string) => {
      const sessionId = sessionOf(id)!
      await chatRun({
        path: `/api/branches/${sessionId}/regenerate`,
        sessionId,
        key: `run-${id}`,
        body: { tree: treeOf(id) },
      })
    }),
    continueRun: vi.fn(async (id: string) => {
      const sessionId = sessionOf(id)!
      await chatRun({
        path: `/api/branches/${sessionId}/continue`,
        sessionId,
        key: `run-${id}`,
        body: {},
      })
    }),
    editMessage: vi.fn(async (id: string) => {
      const treeId = treeOf(id)!
      await chatRun({
        path: `/api/trees/${treeId}/fork`,
        sessionId: sessionOf(id),
        treeId,
        key: `run-${id}`,
        body: { from_no: 1, message: { content: 'edited' } },
      })
    }),
    switchMessageBranch: vi.fn(),
    compactRun: vi.fn(async () => ({ ok: true })),
    selectMapTarget: vi.fn(),
    stopStreaming: vi.fn(),
    ...source,
  } as unknown as ShellActions
  return stub
}
// The shell's recorded actions over that stub.
async function shell(source: Partial<ShellActions> = {}): Promise<ChatActions> {
  const { createApp } = await import('vue')
  const actions = await import('@/features/experience/actions')
  const app = createApp({ render: () => null })
  app.use(pinia)
  return app.runWithContext(() => actions.recordChatActions(stubShell(source)))
}
// Branch event streams answering each run from its ?run= query parameter.
const runs = (
  respond: (runId: string, branch: string) => Response = (id, branch) =>
    stream(
      started(id, {
        threadId: branch === 'b_new' ? 'tree_new' : `tree_${branch}`,
        sessionId: branch,
      }),
      finished(id)
    )
) => ({
  '/api/branches/': (url: string) => {
    const parsed = new URL(url, 'http://h')
    const branch = parsed.pathname.match(/\/api\/branches\/([^/]+)\/events$/)?.[1] ?? 's1'
    const runId = parsed.searchParams.get('run') ?? `run-${branch}`
    return respond(runId, branch)
  },
})

beforeEach(async () => {
  vi.resetModules()
  vi.stubGlobal('indexedDB', new IDBFactory())
  localStorage.clear()
  user = 'alice'
  puts = []
  putStatuses = []
  seam = await import('@/shared/api/transport')
  recorder = await import('@/shared/experience/recorder')
  const { createPinia, setActivePinia } = await import('pinia')
  pinia = createPinia()
  setActivePinia(pinia)
  const { useChatStore } = await import('@/features/chat/stores/chatStore')
  store = useChatStore()
  store.conversations.push(conversation('s1'), conversation('s2'))
  store.activeConversationId = 's1'
  recorder.configureRecording(
    () => user,
    (conversationId) => ({
      path: '/chat',
      chat: { conversations: store.conversations.filter((c) => c.id === conversationId) },
    })
  )
})
afterEach(() => {
  uninstall?.()
  uninstall = undefined
  seam.setTransport()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('I/O seam', () => {
  it('is the only adapter and fetch override in application code', () => {
    const root = join(process.cwd(), 'src')
    const files = (dir: string): string[] =>
      readdirSync(dir, { withFileTypes: true }).flatMap((entry) =>
        entry.isDirectory()
          ? files(join(dir, entry.name))
          : /\.(ts|vue)$/.test(entry.name) && !/\.test\.ts$/.test(entry.name)
            ? [join(dir, entry.name)]
            : []
      )
    expect(files(root).length).toBeGreaterThan(100)
    const offenders = files(root).filter((file) =>
      /defaults\.adapter\s*=|setTransportFetch/.test(readFileSync(file, 'utf8'))
    )
    expect(offenders).toEqual([])
  })

  it.each(['recording first', 'implementation first'])(
    'records through the decorator regardless of install order (%s)',
    async (order) => {
      const impl = network(runs())
      if (order === 'recording first') uninstall = recorder.installRecording()
      seam.setTransport(impl)
      if (order !== 'recording first') uninstall = recorder.installRecording()
      recorder.setRecordingConsent(true)
      await (await shell()).sendMessage({ text: 'hi' })
      await settle()
      expect(kinds(accepted()[0]!.body.events)).toEqual(
        expect.arrayContaining(['api_request', 'api_response', 'stream_open', 'stream_chunk'])
      )
      // Step-1 admit POST + Step-3 closing history GET.
      expect(impl.adapter).toHaveBeenCalledTimes(2)
    }
  )

  it('captures original bytes before decoding, keeping split UTF-8, repeats and whitespace', async () => {
    const bytes = encoder.encode(
      'data: {"type":"RUN_STARTED","threadId":"tree_s1","sessionId":"s1","runId":"run-s1"}\r\n\r\ndata: {"text":"中文  中文"}\n\ndata: {"text":"中文  中文"}\n\n'
    )
    const split = bytes.findIndex((byte) => byte >= 128) + 1
    const pieces = [bytes.slice(0, split), bytes.slice(split, split + 1), bytes.slice(split + 1)]
    seam.setTransport(network({ '/api/branches/s1/events': () => stream(...pieces) }))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const { chatApiClient } = await import('@/shared/api/base')
    const { streamSse } = await import('@/shared/api/sse/sseClient')
    const messages: string[] = []
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        await chatApiClient.post('/api/branches/s1/messages', {
          key: 'run-s1',
          message: { content: 'hi' },
        })
        await streamSse(
          'http://localhost/api/branches/s1/events?run=run-s1',
          { method: 'GET' },
          { onMessage: (message) => messages.push(message.data) }
        )
      }),
    })
    await actions.sendMessage({ text: 'hi' })
    await settle()
    const events = accepted()[0]!.body.events
    const chunks = events.filter((event) => event.kind === 'stream_chunk')
    expect(chunks.map((event) => Array.from(decodeBytes(event.body)))).toEqual(
      pieces.map((piece) => Array.from(piece))
    )
    expect(messages).toHaveLength(3)
    expect(messages[1]).toEqual(messages[2])
    expect(events.find((event) => event.kind === 'stream_identity')).toMatchObject({
      thread_id: 'tree_s1',
      run_id: 'run-s1',
    })
    expect(kinds(events).at(-1)).toBe('stream_end')
  })
})

describe('what a turn holds (AI output only)', () => {
  it('records nothing outside a turn: API calls, health, streams', async () => {
    const impl = network({
      '/api/branches/s1/events': () => stream(started('r0'), finished('r0')),
    })
    seam.setTransport(impl)
    uninstall = recorder.installRecording()
    const opened = vi.spyOn(indexedDB, 'open')
    recorder.setRecordingConsent(true)
    const { chatApiClient } = await import('@/shared/api/base')
    await chatApiClient.get('/api/health')
    await chatApiClient.get('/api/branches/s1/messages')
    await chatApiClient.post('/api/channels', { name: 'x' })
    await chatApiClient.post('/api/branches/s1/messages', { key: 'r0', message: { content: 'hi' } })
    await read(await seam.transportFetch('http://h/api/branches/s1/events?run=r0'))
    await settle()
    expect(puts).toEqual([])
    // A client that never ran a turn never opens the outbox.
    expect(opened).not.toHaveBeenCalled()
    expect(localStorage.getItem('experience-outbox-used')).toBeNull()
  })

  it("keeps only the run's admission, stream and its session's history reads: no other API, no other stream", async () => {
    const live = liveStream()
    const impl = network({
      '/api/branches/s1/events': () => live.response,
      '/api/activity/stream': () => stream(frame({ type: 'activity' })),
    })
    seam.setTransport(impl)
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const { chatApiClient } = await import('@/shared/api/base')
    const actions = await shell()
    const turn = actions.sendMessage({ text: 'hi' })
    await settle()
    live.push(started('run-s1'))
    await settle()
    await read(await seam.transportFetch('http://h/api/activity/stream'))
    await chatApiClient.get('/api/health')
    await chatApiClient.get('/api/activity/list')
    await chatApiClient.get('/api/channels')
    await chatApiClient.get('/api/branches/s2/messages')
    await chatApiClient.post('/api/catalog', { key: 'm', name: 'm' })
    // Global state reads and the session's other calls are not the turn's either.
    for (const path of [
      'models',
      'agents',
      'memory/settings',
      'experience/consent',
      'model/settings',
    ])
      await chatApiClient.get(`/api/${path}`)
    await chatApiClient.post('/api/activity/trees/tree_s1/ack', { runs: ['run-s1'] })
    await chatApiClient.get('/api/branches/s1/inbox')
    await chatApiClient.post('/api/branches/s1/messages', {
      key: 'sub-1',
      queue: true,
      deliver: 'next_call',
      message: { content: 'queued' },
    })
    await chatApiClient.get('/api/trees/tree_s1/tasks')
    await chatApiClient.post('/api/questions/q_1/answer', { selections: [] })
    live.push(finished('run-s1'))
    live.close()
    await turn
    await settle()
    const events = accepted()[0]!.body.events
    expect(urls(events)).toEqual([
      'POST /api/branches/s1/messages',
      'GET /api/branches/s1/events?run=run-s1',
      'GET /api/branches/s1/messages',
    ])
    expect(new Set(kinds(events))).toEqual(
      new Set([
        'client_snapshot',
        'ui_action',
        'api_request',
        'api_response',
        'stream_open',
        'stream_response',
        'stream_chunk',
        'stream_identity',
        'stream_end',
      ])
    )
  })

  it('keeps a branch recordable only by kinds the backend accepts', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const actions = await import('@/features/experience/actions')
    expect('recordNavigations' in actions).toBe(false)
    await (await shell()).sendMessage({ text: 'hi' })
    await settle()
    for (const kind of kinds(accepted()[0]!.body.events))
      expect(['navigation', 'api_error', 'activity_identity', 'recording_start']).not.toContain(
        kind
      )
  })

  it('masks credentials in the run request, history reads and the snapshot, keeping attachments', async () => {
    const secret = 'sk-live-should-not-leave'
    const impl = network(runs(), {
      '/api/branches/s1/messages': (config) => {
        if ((config.method ?? 'GET').toUpperCase() === 'GET') {
          return {
            status: 200,
            data: { messages: [{ api_key: secret, base_url: 'https://x' }] },
          }
        }
        return {
          status: 202,
          data: { run: 'run-s1', exec: 'e1', tree: 'tree_s1', branch: 's1', queued: false },
        }
      },
    })
    seam.setTransport(impl)
    uninstall = recorder.installRecording()
    const { chatApiClient } = await import('@/shared/api/base')
    recorder.setRecordingConsent(true)
    await chatApiClient.get('/api/branches/s1/messages')
    const data = 'aGVsbG8='
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        await chatRun({
          sessionId: 's1',
          key: 'run-s1',
          body: {
            api_key: secret,
            message: { parts: [{ t: 'image', data, mime: 'image/png' }] },
          },
        })
      }),
    })
    await actions.sendMessage({ text: 'hi' })
    await settle()
    const events = accepted()[0]!.body.events
    expect(events.map((e) => text(e) + JSON.stringify(e.meta)).join('\n')).not.toContain(secret)
    const admit = JSON.parse(
      text(events.find((e) => e.kind === 'api_request' && e.meta?.method === 'POST')!)
    ) as {
      api_key: string
      message: { parts: [{ data: string }] }
    }
    expect(admit.api_key).toBe('[已脱敏]')
    expect(admit.message.parts[0].data).toBe(data)
    const snapshot = events.find((e) => e.kind === 'client_snapshot')!
    const held = (snapshot.meta?.api as Array<{ key: string; body: string }>).find(
      (item) => item.key === 'GET /api/branches/s1/messages'
    )
    expect(JSON.parse(decoder.decode(decodeBytes(held!.body)))).toEqual({
      messages: [expect.objectContaining({ api_key: '[已脱敏]', base_url: 'https://x' })],
    })
  })
})

describe('a turn: an entry call until it settles', () => {
  const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
  const settings = { kind: 'temporary' as const, chat: false, model: 'glm-5' }

  it('opens one turn per entry, starting from its snapshot and the action with its arguments', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const actions = await shell()
    await actions.sendMessage({ text: 'hi', selection: settings })
    await actions.regenerateMessage('s1', 'a1', settings)
    await actions.continueRun('s1', settings)
    await actions.editMessage('s1', 'u1', 'again', settings)
    await settle()
    expect(accepted().map((put) => put.body.events[1]?.meta)).toEqual([
      { action: 'sendMessage', args: [{ text: 'hi', selection: settings }] },
      { action: 'regenerateMessage', args: ['s1', 'a1', settings] },
      { action: 'continueRun', args: ['s1', settings] },
      { action: 'editMessage', args: ['s1', 'u1', 'again', settings] },
    ])
    for (const put of accepted()) {
      expect(put.id).toMatch(UUID)
      expect(put.body.schema_version).toBe(1)
      expect(Date.parse(put.body.sent_at)).not.toBeNaN()
      expect(put.body.events[0]).toMatchObject({ kind: 'client_snapshot' })
      expect(put.body.events[0]!.meta).toMatchObject({
        state: { path: '/chat', chat: { conversations: [expect.objectContaining({ id: 's1' })] } },
        viewport: expect.any(Object),
        version: expect.any(String),
      })
      expect(put.body.summary).toMatchObject({ title: 'Title s1', model: 'glm-5' })
      // Every event names the turn, and the tree the server knows it by.
      for (const event of put.body.events)
        expect(event).toMatchObject({ recording_id: put.id, thread_id: 'tree_s1' })
    }
    expect(new Set(accepted().map((put) => put.id)).size).toBe(4)
    expect(accepted()[0]!.body.summary.preview).toBe('hi')
    expect(accepted()[3]!.body.summary.preview).toBe('again')
  })

  it('drops a turn whose run never started: queued, busy 409, queued 202, failed', async () => {
    let n = 0
    let mode = 'queue'
    seam.setTransport(
      network(runs(), {
        '/api/branches/s1/messages': (config) => {
          if ((config.method ?? 'GET').toUpperCase() === 'GET') return { status: 200, data: {} }
          const body = JSON.parse(String(config.data)) as { key: string; queue?: boolean }
          if (mode === 'fail') throw new TypeError('Failed to fetch')
          if (mode === 'busy')
            return { status: 409, data: { error: 'Conflict', code: 'RUN_ACTIVE' } }
          if (mode === '202' || body.queue)
            return {
              status: 202,
              data: { tree: 'tree_s1', branch: 's1', queued: true, item: 'it-1' },
            }
          return {
            status: 202,
            data: { run: body.key, exec: 'e1', tree: 'tree_s1', branch: 's1', queued: false },
          }
        },
      })
    )
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        if (mode === 'queue') {
          const { chatApiClient } = await import('@/shared/api/base')
          await chatApiClient.post('/api/branches/s1/messages', {
            key: `sub-${++n}`,
            queue: true,
            deliver: 'next_call',
            message: { content: 'queued' },
          })
          return
        }
        await chatRun({ sessionId: 's1', key: `run-${++n}` })
      }),
    })
    await actions.sendMessage({ text: 'queued' })
    mode = 'busy'
    await expect(actions.sendMessage({ text: 'busy' })).rejects.toThrow()
    mode = '202'
    await actions.sendMessage({ text: 'accepted later' })
    mode = 'fail'
    await expect(actions.sendMessage({ text: 'failed' })).rejects.toThrow('Failed to fetch')
    await settle()
    expect(puts).toEqual([])
    // Nothing left claimed: the next send binds its own run.
    mode = 'ok'
    await actions.sendMessage({ text: 'ok' })
    await settle()
    expect(accepted()).toHaveLength(1)
    expect(accepted()[0]!.body.events[1]?.meta).toEqual({
      action: 'sendMessage',
      args: [{ text: 'ok' }],
    })
  })

  it('claims admission retries under the same key onto the same open turn', async () => {
    let attempts = 0
    seam.setTransport(
      network(runs(), {
        '/api/branches/s1/messages': (config) => {
          if ((config.method ?? 'GET').toUpperCase() === 'GET') return { status: 200, data: {} }
          attempts++
          if (attempts === 1) return { status: 503, data: { error: 'restarting' } }
          return {
            status: 202,
            data: { run: 'run-retry', exec: 'e1', tree: 'tree_s1', branch: 's1', queued: false },
          }
        },
      })
    )
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const { chatApiClient } = await import('@/shared/api/base')
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        await chatApiClient
          .post('/api/branches/s1/messages', { key: 'run-retry', message: { content: 'hi' } })
          .catch(() => undefined)
        await chatRun({ sessionId: 's1', key: 'run-retry' })
      }),
    })
    await actions.sendMessage({ text: 'hi' })
    await settle()
    expect(accepted()).toHaveLength(1)
    const events = accepted()[0]!.body.events
    expect(urls(events)).toEqual([
      'POST /api/branches/s1/messages',
      'POST /api/branches/s1/messages',
      'GET /api/branches/s1/events?run=run-retry',
      'GET /api/branches/s1/messages',
    ])
  })

  it('binds two sessions sending at once each to its own run', async () => {
    const lives = { 'run-s1': liveStream(), 'run-s2': liveStream() }
    seam.setTransport(network(runs((id) => lives[id as keyof typeof lives].response)))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const actions = await shell()
    const first = actions.sendMessage({ text: 'one' })
    store.activeConversationId = 's2'
    const second = actions.sendMessage({ text: 'two' })
    await settle()
    lives['run-s2'].push(started('run-s2', { threadId: 'tree_s2', sessionId: 's2' }))
    lives['run-s1'].push(started('run-s1'))
    for (const [id, live] of Object.entries(lives)) {
      live.push(finished(id))
      live.close()
    }
    await Promise.all([first, second])
    await settle()
    const bySession: Record<string, RecordingEvent[]> = Object.fromEntries(
      accepted().map((put) => [
        put.body.events.find((e) => e.kind === 'stream_identity')?.session_id,
        put.body.events,
      ])
    )
    expect(Object.keys(bySession).sort()).toEqual(['s1', 's2'])
    for (const [session, events] of Object.entries(bySession)) {
      const runIds = new Set(events.filter((e) => e.run_id).map((e) => e.run_id))
      expect(runIds).toEqual(new Set([`run-${session}`]))
      expect(urls(events)).toContain(`GET /api/branches/${session}/messages`)
    }
  })

  it("joins a resume by its first RUN_STARTED, dropping another run's and a run-less one", async () => {
    const firstStream = liveStream()
    seam.setTransport(
      network({
        '/api/branches/s1/events': (url) => {
          if (url.includes('run=run-s1')) return firstStream.response
          if (url.includes('cursor=1.1'))
            return stream(started('run-s1'), frame({ type: 'TEXT' }), finished('run-s1'))
          if (url.includes('cursor=1.0')) return stream(started('run-wake'), frame({ type: 'X' }))
          return stream(frame({ type: 'CUSTOM', name: 'replay_end' }))
        },
      })
    )
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const { chatApiClient } = await import('@/shared/api/base')
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        await chatApiClient.post('/api/branches/s1/messages', {
          key: 'run-s1',
          message: { content: 'hi' },
        })
        const response = await seam.transportFetch('http://h/api/branches/s1/events?run=run-s1')
        await read(response).catch(() => undefined)
        // A dropped stream resumes; a wake run's and an empty one are not this turn's.
        await read(await seam.transportFetch('http://h/api/branches/s1/events?cursor=1.0'))
        await read(await seam.transportFetch('http://h/api/branches/s1/events?from=round'))
        await read(await seam.transportFetch('http://h/api/branches/s1/events?cursor=1.1'))
      }),
    })
    const turn = actions.sendMessage({ text: 'hi' })
    await settle()
    firstStream.push(started('run-s1'))
    await settle()
    firstStream.fail(new TypeError('network error'))
    await turn
    await settle()
    const events = accepted()[0]!.body.events
    expect(urls(events)).toEqual([
      'POST /api/branches/s1/messages',
      'GET /api/branches/s1/events?run=run-s1',
      'GET /api/branches/s1/events?cursor=1.1',
    ])
    expect(events.some((e) => e.run_id === 'run-wake')).toBe(false)
    const resumed = events.filter((e) => e.meta?.url === '/api/branches/s1/events?cursor=1.1')
    // Held until RUN_STARTED named the run, then stamped with it.
    expect(resumed[0]).toMatchObject({ kind: 'stream_open', run_id: 'run-s1', session_id: 's1' })
    const connections = new Set(
      events.filter((e) => e.kind.startsWith('stream_')).map((e) => e.connection_id)
    )
    expect(connections.size).toBe(2)
    expect(events.filter((e) => e.kind === 'stream_end').map((e) => e.meta?.error !== '')).toEqual([
      true,
      false,
    ])
  })

  it('records the closing history read after the stream ends (messages and history)', async () => {
    seam.setTransport(
      network(runs(), {
        '/api/branches/s1/messages': (config) =>
          (config.method ?? 'GET').toUpperCase() === 'GET'
            ? { status: 200, data: { messages: ['done'] } }
            : {
                status: 202,
                data: { run: 'run-s1', exec: 'e1', tree: 'tree_s1', branch: 's1', queued: false },
              },
        '/api/branches/s1/history': { messages: ['raw'] },
      })
    )
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const { chatApiClient } = await import('@/shared/api/base')
    await (
      await shell({
        sendMessage: vi.fn(async () => {
          await chatRun({ sessionId: 's1', key: 'run-s1' })
          await chatApiClient.get('/api/branches/s1/history')
        }),
      })
    ).sendMessage({ text: 'hi' })
    await settle()
    const events = accepted()[0]!.body.events
    expect(kinds(events).slice(-5)).toEqual([
      'stream_end',
      'api_request',
      'api_response',
      'api_request',
      'api_response',
    ])
    const messagesResp = events.at(-3)!
    expect(messagesResp.meta).toMatchObject({ url: '/api/branches/s1/messages', status: 200 })
    expect(JSON.parse(text(messagesResp))).toEqual({ messages: ['done'] })
    const historyResp = events.at(-1)!
    expect(historyResp.meta).toMatchObject({ url: '/api/branches/s1/history', status: 200 })
    expect(JSON.parse(text(historyResp))).toEqual({ messages: ['raw'] })
  })

  it("takes a question's answer, given while the run waits, into the turn", async () => {
    const { mount, flushPromises } = await import('@vue/test-utils')
    const { computed, defineComponent, h, ref } = await import('vue')
    const { default: ToolCallAskUserView } =
      await import('@/components/chat/toolCall/ToolCallAskUserView.vue')
    const { recordChatActions } = await import('@/features/experience/actions')
    const { provideChatActions } = await import('@/features/chat/composables/chatActions')
    const { provideAskUserQuestion } = await import('@/features/chat/composables/askUserQuestion')
    const { useAskUserCard } = await import('@/features/chat/composables/useAskUserCard')
    const live = liveStream()
    const impl = network({ '/api/branches/s1/events': () => live.response })
    seam.setTransport(impl)
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const question = {
      question: 'Which DB?',
      header: 'DB',
      multiSelect: false,
      options: [
        { label: 'Postgres', description: '' },
        { label: 'MySQL', description: '' },
      ],
    }
    const Host = defineComponent({
      setup() {
        const card = useAskUserCard({
          toolCallId: computed(() => 'call_1'),
          askUser: ref({ status: 'pending', expiresAt: Date.now() + 60000, timeoutMs: 60000 }),
        })
        return () =>
          h(ToolCallAskUserView, {
            view: { kind: 'ask-user', displayName: '提问', questions: [question] },
            card,
          })
      },
    })
    let actions: ChatActions | undefined
    const Shell = defineComponent({
      setup() {
        actions = recordChatActions(stubShell())
        provideChatActions(actions)
        provideAskUserQuestion(ref('s1'))
        return () => h(Host)
      },
    })
    const w = mount(Shell, { global: { plugins: [pinia] }, attachTo: document.body })
    const turn = actions!.sendMessage({ text: 'pick one' })
    await settle()
    live.push(started('run-s1'))
    await settle()
    const mysql = w.findAll('input').find((input) => input.element.value === 'MySQL')!
    await mysql.setValue()
    await w.get('.ask-user-submit').trigger('click')
    await flushPromises()
    live.push(finished('run-s1'))
    live.close()
    await turn
    await settle()
    const events = accepted()[0]!.body.events
    const answers = [{ selected: ['MySQL'] }]
    expect(events.filter((e) => e.kind === 'ui_action').map((e) => e.meta)).toEqual([
      { action: 'sendMessage', args: [{ text: 'pick one' }] },
      { action: 'answerQuestion', args: ['s1', 'call_1', answers] },
    ])
    // The card's own answer POST is not recorded: replay drives the card by the action.
    expect(urls(events).some((u) => u.includes('/answer'))).toBe(false)
    w.unmount()
  })

  it('records actions on its own conversation only', async () => {
    const live = liveStream()
    seam.setTransport(network({ '/api/branches/s1/events': () => live.response }))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const actions = await shell()
    const turn = actions.sendMessage({ text: 'hi' })
    await settle()
    live.push(started('run-s1'))
    await settle()
    actions.stopStreaming('s2')
    actions.selectMapTarget('s2', { sessionId: 's2', messages: [], anchor: 1, branch: true })
    actions.stopStreaming()
    live.push(frame({ type: 'RUN_ERROR', code: 'cancelled' }))
    live.close()
    await turn
    await settle()
    const events = accepted()[0]!.body.events
    expect(events.filter((e) => e.kind === 'ui_action').map((e) => e.meta?.action)).toEqual([
      'sendMessage',
      'stopStreaming',
    ])
  })
})

// A new conversation's draft is no entry, and its key stays in this client:
// - its send's turn holds the send that started it
// - until the 202, the turn takes the draft's later actions too (a stop), matched here by the
//   draft's key; a retry inside it opens its own turn (see "a retry on a draft")
// - nothing recorded or uploaded holds that key: the draft is named by the recorded key
describe('a turn on a new conversation’s draft', () => {
  const openDraft = async () => {
    const { useDraftStore } = await import('@/features/chat/stores/draftStore')
    const drafts = useDraftStore()
    const { key } = drafts.ensureEmptyDraft()
    drafts.open(key)
    return { drafts, key }
  }
  const actionsOf = (put?: Put) =>
    put?.body.events.filter((e) => e.kind === 'ui_action').map((e) => e.meta)

  it('holds the send that started it, and a stop before its 202, under the recorded key', async () => {
    const { RECORDED_DRAFT_KEY } = await import('@/features/experience/recordedDraft')
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    let admit: () => void = () => {}
    const admitted = new Promise<void>((resolve) => (admit = resolve))
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        await admitted
        await chatRun({ key: 'run-new' })
      }),
    })
    const { key } = await openDraft()
    const selection = { kind: 'temporary' as const, chat: false, model: 'glm-5' }
    const sending = actions.sendMessage({ text: 'first', selection })
    actions.stopStreaming(key)
    // Another conversation's stop is not this turn's.
    actions.stopStreaming('s2')
    admit()
    await sending
    await settle()
    expect(accepted()).toHaveLength(1)
    const put = accepted().at(0)
    expect(actionsOf(put)).toEqual([
      { action: 'sendMessage', args: [{ text: 'first', selection }] },
      { action: 'stopStreaming', args: [RECORDED_DRAFT_KEY] },
    ])
    expect(JSON.stringify(put?.body)).not.toContain(key)
  })
})

describe('how a turn ends', () => {
  // The stream_end of a turn whose run stream got `frames`, or was aborted.
  async function endOf(frames: Uint8Array[] | 'abort') {
    const live = liveStream()
    seam.setTransport(network({ '/api/branches/s1/events': () => live.response }))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const { chatApiClient } = await import('@/shared/api/base')
    let reader: ReadableStreamDefaultReader<Uint8Array> | undefined
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        await chatApiClient.post('/api/branches/s1/messages', {
          key: 'run-s1',
          message: { content: 'hi' },
        })
        const response = await seam.transportFetch('http://h/api/branches/s1/events?run=run-s1')
        reader = response.body!.getReader()
        while (!(await reader.read()).done);
      }),
    })
    const turn = actions.sendMessage({ text: 'hi' })
    await settle()
    live.push(started('run-s1'))
    await settle()
    if (frames === 'abort') await reader!.cancel('AbortError')
    else {
      for (const bytes of frames) live.push(bytes)
      live.close()
    }
    await turn
    await settle()
    return accepted()[0]!.body.events.find((e) => e.kind === 'stream_end')!.meta
  }

  it("writes a run's error into stream_end", async () => {
    const meta = await endOf([
      frame({ type: 'RUN_ERROR', message: '模型不可用', code: 'provider_error' }),
    ])
    expect(meta).toEqual({
      error: '',
      run_error: { message: '模型不可用', code: 'provider_error' },
    })
  })

  it('does not count a stop or an abort as an error of the run', async () => {
    const stopped = await endOf([
      frame({ type: 'RUN_ERROR', message: 'stopped', code: 'cancelled' }),
    ])
    expect(stopped).toEqual({ error: '' })
  })

  it('records an abort as the stream ending, not as a run error', async () => {
    const meta = await endOf('abort')
    expect(meta?.error).toContain('AbortError')
    expect(meta?.run_error).toBeUndefined()
  })
})

describe('consent', () => {
  it('opens no turn while consent is off or not yet confirmed for this account', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    const actions = await shell()
    await actions.sendMessage({ text: 'unknown' })
    recorder.setRecordingConsent(false)
    await actions.sendMessage({ text: 'off' })
    recorder.setRecordingConsent(true)
    user = 'bob'
    await actions.sendMessage({ text: 'another account' })
    await settle()
    expect(puts).toEqual([])
  })

  it('pauses a turn when consent is turned off in it, and still uploads what it held', async () => {
    const live = liveStream()
    seam.setTransport(network({ '/api/branches/s1/events': () => live.response }))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const actions = await shell()
    const turn = actions.sendMessage({ text: 'hi' })
    await settle()
    live.push(started('run-s1'))
    await settle()
    recorder.setRecordingConsent(false)
    live.push(frame({ type: 'TEXT_MESSAGE_CONTENT', delta: 'after' }))
    live.push(finished('run-s1'))
    live.close()
    await turn
    await settle()
    const events = accepted()[0]!.body.events
    expect(kinds(events)).toEqual([
      'client_snapshot',
      'ui_action',
      'api_request',
      'api_response',
      'stream_open',
      'stream_response',
      'stream_chunk',
      'stream_identity',
      'recording_paused',
    ])
    // Turning it back on does not resume a paused turn.
    recorder.setRecordingConsent(true)
    await settle()
    expect(accepted()).toHaveLength(1)
  })
})

describe('size', () => {
  it('stops keeping bodies past the turn limit and marks the turn truncated', async () => {
    recorder.RECORDING_LIMITS.turnBytes = 8000
    const big = frame({ type: 'TEXT_MESSAGE_CONTENT', delta: 'x'.repeat(1000) })
    seam.setTransport(
      network(
        runs((id) => stream(started(id), ...Array.from({ length: 10 }, () => big), finished(id)))
      )
    )
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    await (await shell()).sendMessage({ text: 'hi' })
    await settle()
    const events = accepted()[0]!.body.events
    const size = events.reduce((sum, e) => sum + encoder.encode(JSON.stringify(e)).byteLength, 0)
    expect(size).toBeLessThanOrEqual(8000 + 2048)
    const bodies = events.filter((e) => e.body !== undefined)
    expect(
      bodies.reduce((sum, e) => sum + encoder.encode(JSON.stringify(e)).byteLength, 0)
    ).toBeLessThanOrEqual(8000)
    const chunks = events.filter((e) => e.kind === 'stream_chunk').length
    expect(chunks).toBeGreaterThan(0)
    expect(chunks).toBeLessThan(12)
    // The run still ends where it ended; the loss is marked once, last.
    expect(kinds(events)).toContain('stream_end')
    expect(events.at(-1)).toMatchObject({
      kind: 'recording_error',
      meta: { recording_error: 'truncated' },
    })
  })

  it('caps a turn at 16MB by default', () => {
    expect(recorder.RECORDING_LIMITS.turnBytes).toBe(16 << 20)
  })
})

describe('state reads', () => {
  it("starts a turn from its session's last history read alone once consent is on", async () => {
    seam.setTransport(
      network(runs(), {
        '/api/branches/s1/messages': (config) =>
          (config.method ?? 'GET').toUpperCase() === 'GET'
            ? { status: 200, data: { messages: ['s1 before'] } }
            : {
                status: 202,
                data: { run: 'run-s1', exec: 'e1', tree: 'tree_s1', branch: 's1', queued: false },
              },
        '/api/branches/s2/messages': { messages: ['s2'] },
        '/api/models': [{ id: 'm' }],
      })
    )
    uninstall = recorder.installRecording()
    const { chatApiClient } = await import('@/shared/api/base')
    recorder.setRecordingConsent(true)
    await chatApiClient.get('/api/branches/s1/messages')
    await chatApiClient.get('/api/branches/s2/messages')
    // Global reads and the session's other reads are not where a turn starts.
    for (const path of [
      'models',
      'channels',
      'agents',
      'memory/settings',
      'experience/consent',
      'model/settings',
      'branches/s1/inbox',
    ])
      await chatApiClient.get(`/api/${path}`)
    await (await shell()).sendMessage({ text: 'hi' })
    await settle()
    const api = accepted()[0]!.body.events[0]!.meta?.api as Array<{ key: string; body: string }>
    expect(api.map((item) => item.key)).toEqual(['GET /api/branches/s1/messages'])
    const history = api.find((item) => item.key === 'GET /api/branches/s1/messages')!
    expect(JSON.parse(decoder.decode(decodeBytes(history.body)))).toEqual({
      messages: ['s1 before'],
    })
  })

  it('does not retain history reads before consent, and clears stored state on opt-out or account reset', async () => {
    seam.setTransport(
      network(runs(), {
        '/api/branches/s1/messages': (config) =>
          (config.method ?? 'GET').toUpperCase() === 'GET'
            ? { status: 200, data: { messages: ['private'] } }
            : {
                status: 202,
                data: { run: 'run-s1', exec: 'e1', tree: 'tree_s1', branch: 's1', queued: false },
              },
      })
    )
    uninstall = recorder.installRecording()
    const { chatApiClient } = await import('@/shared/api/base')
    const { notifyAccountReset } = await import('@/shared/lib/accountReset')

    // History read while consent is unknown or disabled must not be buffered.
    await chatApiClient.get('/api/branches/s1/messages')
    recorder.setRecordingConsent(false)
    await chatApiClient.get('/api/branches/s1/messages')
    recorder.setRecordingConsent(true)
    await (await shell()).sendMessage({ text: 'after-consent' })
    await settle()
    expect(accepted()[0]!.body.events[0]!.meta?.api).toEqual([])

    // History read while consent is enabled is cleared when consent turns off.
    await chatApiClient.get('/api/branches/s1/messages')
    recorder.setRecordingConsent(false)
    recorder.setRecordingConsent(true)
    await (await shell()).sendMessage({ text: 'after-reenable' })
    await settle()
    expect(accepted()[1]!.body.events[0]!.meta?.api).toEqual([])

    // Account reset clears both consent confirmation and buffered histories.
    await chatApiClient.get('/api/branches/s1/messages')
    notifyAccountReset()
    await (await shell()).sendMessage({ text: 'after-reset-without-consent' })
    await settle()
    expect(accepted()).toHaveLength(2)

    recorder.setRecordingConsent(true)
    await (await shell()).sendMessage({ text: 'after-reset-with-consent' })
    await settle()
    expect(accepted()).toHaveLength(3)
    expect(accepted()[2]!.body.events[0]!.meta?.api).toEqual([])
  })

  it('a new conversation starts with no history; a branch run with its source session', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    const { chatApiClient } = await import('@/shared/api/base')
    recorder.setRecordingConsent(true)
    await chatApiClient.get('/api/branches/s1/messages')
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        // A new conversation posts to /api/trees; the 202 binds tree & branch onto the turn.
        await chatRun({ key: 'run-new' })
      }),
    })
    // A send from a new conversation's draft, which is no entry.
    const { useDraftStore } = await import('@/features/chat/stores/draftStore')
    const drafts = useDraftStore()
    drafts.open(drafts.ensureEmptyDraft().key)
    await actions.sendMessage({ text: 'first' })
    await actions.editMessage('s1', 'u1', 'branch')
    await settle()
    const keys = accepted().map((put) =>
      (put.body.events[0]!.meta?.api as Array<{ key: string }>).map((item) => item.key)
    )
    expect(keys).toEqual([[], ['GET /api/branches/s1/messages']])
    expect(accepted()[0]!.body.events.every((e) => e.thread_id === 'tree_new')).toBe(true)
    expect(urls(accepted()[0]!.body.events)).toEqual([
      'POST /api/trees',
      'GET /api/branches/b_new/events?run=run-new',
      'GET /api/branches/b_new/messages',
    ])
  })

  it('a retry on a draft records no session, never its key; one under a fork, its entry', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    const { useDraftStore } = await import('@/features/chat/stores/draftStore')
    const drafts = useDraftStore()
    // A new conversation whose first send failed, and a fork shown over s1.
    const fresh = drafts.create()
    fresh.messages.push(
      { id: 'u0', conversationId: '', role: 'user', content: 'first', timestamp: 0 },
      { id: 'a0', conversationId: '', role: 'assistant', content: '', timestamp: 0 }
    )
    store.showView({ sourceId: 's1', session: 's1', path: [], messages: [] })
    const actions = await shell({
      // The failed send goes again in full, to a new tree; the fork's edit forks s1's tree.
      regenerateMessage: vi.fn(async () => chatRun({ key: 'run-retry' })),
      editMessage: vi.fn(async () =>
        chatRun({
          path: '/api/trees/tree_s1/fork',
          treeId: 'tree_s1',
          key: 'run-edit',
          body: { from_no: 1, message: { content: 'edited' } },
        })
      ),
    })
    await actions.regenerateMessage(fresh.key, 'a0')
    await actions.editMessage('s1', 'u1', 'edited')
    await settle()
    expect(accepted().map((put) => urls(put.body.events))).toEqual([
      [
        'POST /api/trees',
        'GET /api/branches/b_new/events?run=run-retry',
        'GET /api/branches/b_new/messages',
      ],
      [
        'POST /api/trees/tree_s1/fork',
        'GET /api/branches/s1/events?run=run-edit',
        'GET /api/branches/s1/messages',
      ],
    ])
    expect(accepted()[0]?.body.summary.preview).toBe('first')
    // The retry is its turn's own start, the draft named by the recorded key alone.
    const { RECORDED_DRAFT_KEY } = await import('@/features/experience/recordedDraft')
    const start = accepted()
      .at(0)
      ?.body.events.find((event) => event.kind === 'ui_action')
    expect(start?.meta).toEqual({
      action: 'regenerateMessage',
      args: [RECORDED_DRAFT_KEY, 'a0'],
    })
    expect(JSON.stringify(accepted().map((put) => put.body))).not.toContain(fresh.key)
  })

  it('keeps the last history of 20 sessions', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    const { chatApiClient } = await import('@/shared/api/base')
    recorder.setRecordingConsent(true)
    for (let i = 0; i <= 20; i++) await chatApiClient.get(`/api/branches/x${i}/messages`)
    store.conversations.push(conversation('x0'), conversation('x1'))
    const actions = await shell()
    // x0, read first, is gone; x1 is the oldest kept.
    for (const id of ['x1', 'x0']) {
      store.activeConversationId = id
      await actions.sendMessage({ text: id })
    }
    await settle()
    const keys = accepted().map((put) =>
      (put.body.events[0]!.meta?.api as Array<{ key: string }>).map((item) => item.key)
    )
    expect(keys).toEqual([['GET /api/branches/x1/messages'], []])
  })
})

describe('upload', () => {
  // Backoff delays, recorded instead of waited for: only direct triggers retry.
  let delays: number[]
  beforeEach(() => {
    delays = []
    const real = globalThis.setTimeout
    vi.stubGlobal('setTimeout', ((run: () => void, ms?: number) => {
      if ((ms ?? 0) < 1000) return real(run, ms)
      delays.push(ms!)
      return 0
    }) as typeof setTimeout)
  })
  async function oneTurn() {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    await (await shell()).sendMessage({ text: 'hi' })
    await settle()
  }

  it('retries 401, 408, 429 and 5xx with a backoff from 1s doubling to a minute', async () => {
    putStatuses = [503, 401, 429, 408, 500, 502, 503, 504]
    await oneTurn()
    expect(delays).toEqual([1000])
    expect(recorder.recordingError.value).toContain('录制等待重传：HTTP 503')
    await recorder.flushRecordings()
    expect(recorder.recordingError.value).toContain('重新登录')
    for (let i = 0; i < 6; i++) await recorder.flushRecordings()
    expect(delays).toEqual([1000, 2000, 4000, 8000, 16000, 32000, 60000, 60000])
    await recorder.flushRecordings()
    expect(puts.map((put) => put.status)).toEqual([503, 401, 429, 408, 500, 502, 503, 504, 200])
    expect(new Set(puts.map((put) => put.id)).size).toBe(1)
    expect(recorder.recordingError.value).toBe('')
  })

  it('retries a network failure, and uploads at once when back online or visible', async () => {
    putStatuses = [0, 503]
    await oneTurn()
    expect(recorder.recordingError.value).toContain('Failed to fetch')
    window.dispatchEvent(new Event('online'))
    await settle()
    document.dispatchEvent(new Event('visibilitychange'))
    await settle()
    expect(puts.map((put) => put.status)).toEqual([503, 200])
  })

  it.each([400, 404, 413])('drops a turn the server refuses (%i) and says so', async (status) => {
    putStatuses = [status]
    await oneTurn()
    expect(recorder.recordingError.value).toContain(`HTTP ${status}`)
    await recorder.flushRecordings()
    await settle()
    expect(puts.map((put) => put.status)).toEqual([status])
    expect(localStorage.getItem('experience-outbox-used')).toBeNull()
  })

  it('keeps a sealed turn in IndexedDB across a reload', async () => {
    putStatuses = [503]
    await oneTurn()
    const id = puts[0]!.id
    uninstall?.()
    vi.resetModules()
    seam = await import('@/shared/api/transport')
    recorder = await import('@/shared/experience/recorder')
    recorder.configureRecording(
      () => user,
      () => ({})
    )
    seam.setTransport(network())
    uninstall = recorder.installRecording()
    await recorder.flushRecordings()
    await settle()
    expect(accepted().map((put) => put.id)).toEqual([id])
    expect(accepted()[0]!.body.events.length).toBeGreaterThan(0)
  })

  it("uploads only the signed-in account's turns", async () => {
    putStatuses = [503]
    await oneTurn()
    user = 'bob'
    await recorder.flushRecordings()
    await settle()
    expect(puts).toHaveLength(1)
    user = 'alice'
    await recorder.flushRecordings()
    await settle()
    expect(accepted()).toHaveLength(1)
  })

  it('starts deleting the old outbox when installed, without waiting for it', async () => {
    const remove = vi.spyOn(indexedDB, 'deleteDatabase')
    uninstall = recorder.installRecording()
    expect(remove).toHaveBeenCalledWith('experience-recordings-v1')
  })
})

describe('chat actions and replay', () => {
  it('hands the same recorded instance to the replay slot, one handler per listed action', async () => {
    const { createApp, defineComponent, h } = await import('vue')
    const actions = await import('@/features/experience/actions')
    const { replayChatAction } = await import('@/features/experience/replayAction')
    const source = stubShell()
    let wrapped: ChatActions | undefined
    const app = createApp(
      defineComponent({
        setup() {
          wrapped = actions.recordChatActions(source)
          return () => h('div')
        },
      })
    )
    app.use(pinia)
    const slot = actions.provideChatActionsSlot(app)
    expect(() => replayChatAction(slot, 'sendMessage', [])).toThrow()
    app.mount(document.createElement('div'))
    expect(slot.value).toBe(wrapped)
    expect(Object.keys(slot.value!).sort()).toEqual([...actions.RECORDED_CHAT_ACTIONS].sort())
    const target = { sessionId: 's1', messages: [], anchor: 3, branch: true }
    replayChatAction(slot, 'selectMapTarget', ['t1', target])
    expect(source.selectMapTarget).toHaveBeenCalledWith('t1', target)
    expect(() => replayChatAction(slot, 'loadSessionMessages', [])).toThrow()
    app.unmount()
  })

  it('keeps no drawn value in a turn, and replays scripted values in order', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    let draws = 0
    const draw = () => `v${++draws}`
    expect(recorder.recordedValue('id', draw)).toBe('v1')
    const actions = await shell({
      sendMessage: vi.fn(async () => {
        recorder.recordedValue('id', draw)
        await chatRun({ sessionId: 's1', key: 'run-s1' })
      }),
    })
    await actions.sendMessage({ text: 'hi' })
    await settle()
    const actionsOf = accepted()[0]!.body.events.filter((e) => e.kind === 'ui_action')
    expect(actionsOf.map((e) => e.meta?.action)).toEqual(['sendMessage'])
    const replayed = ['r1', 'r2']
    recorder.setRecordedValueSource((name) => (name === 'id' ? replayed.shift() : undefined))
    expect([recorder.recordedValue('id', draw), recorder.recordedValue('id', draw)]).toEqual([
      'r1',
      'r2',
    ])
    // Past the script: draw again rather than stall.
    expect(recorder.recordedValue('id', draw)).toBe('v3')
    recorder.setRecordedValueSource()
  })

  it('plays a recorded turn back leniently: the action, its admission, its stream and its closing read', async () => {
    seam.setTransport(
      network(runs(), {
        '/api/branches/s1/messages': (config) =>
          (config.method ?? 'GET').toUpperCase() === 'GET'
            ? { status: 200, data: { messages: ['done'] } }
            : {
                status: 202,
                data: { run: 'run-s1', exec: 'e1', tree: 'tree_s1', branch: 's1', queued: false },
              },
      })
    )
    uninstall = recorder.installRecording()
    recorder.setRecordingConsent(true)
    await (await shell()).sendMessage({ text: 'hi' })
    await settle()
    const { events } = accepted()[0]!.body
    const { createReplayTransport } = await import('@/features/experience/replayTransport')
    vi.useFakeTimers({ now: 0 })
    const errors: string[] = []
    const unrecorded: string[] = []
    const turn = createReplayTransport(
      { schema_version: 1, events },
      () => Date.now(),
      (error) => errors.push(error),
      { lenient: true, unrecorded: (key) => unrecorded.push(key) }
    )
    const sent: unknown[] = []
    let reply: Promise<string> | undefined
    turn.inputs({
      action: (name, args) => {
        sent.push([name, args])
        reply = turn
          .adapter({
            method: 'post',
            url: '/api/branches/s1/messages',
            data: JSON.stringify({
              key: 'run-replayed',
              message: { content: 'hi' },
              reject_busy: true,
            }),
            headers: {},
          } as InternalAxiosRequestConfig)
          .then(() => turn.fetch('http://localhost/api/branches/s1/events?run=run-replayed'))
          .then(read)
      },
    })
    const history = turn.adapter({
      method: 'get',
      url: '/api/branches/s1/messages',
      headers: {},
    } as InternalAxiosRequestConfig)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sent).toEqual([['sendMessage', [{ text: 'hi' }]]])
    await expect(reply).resolves.toBe(
      decoder.decode(started('run-s1')) + decoder.decode(finished('run-s1'))
    )
    await expect(history).resolves.toMatchObject({ status: 200, data: { messages: ['done'] } })
    expect(errors).toEqual([])
    expect(unrecorded).toEqual([])
    turn.dispose()
  })

  it('records nothing inside a replay', async () => {
    seam.setTransport(network(runs()))
    uninstall = recorder.installRecording()
    recorder.disableRecordingForReplay()
    recorder.setRecordingConsent(true)
    await (await shell()).sendMessage({ text: 'hi' })
    await settle()
    expect(puts).toEqual([])
  })
})
