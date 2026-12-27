import {
  encodeBytes,
  CLIENT_VALUE,
  requestKey,
  SCHEMA_VERSION,
  type ClientKind,
  type RecordingBundle,
  type RecordingEvent,
  type SnapshotExchange,
} from './types'
import type { BackgroundTask } from '@/features/chat/composables/backgroundTasks'
import type { ImageAttachment, Message } from '@/features/chat/types'

// A constructed scenario is written as a client recording: the same events the
// recorder captures (client_snapshot, api_*, stream_*, ui_action), replayed by
// the same transport. The writer only keeps the server-side state a scripted
// conversation needs to write consistent responses. Nothing here runs during
// replay.
export const ASK_USER_LAB_TIMEOUT_MS = 15_000
const ASK_USER_ENGAGED_MS = 30 * 60_000
const EPOCH = Date.UTC(2026, 9, 1, 2, 0, 0)
const TREE = 'tree_motion_lab'
const MODEL = 'deepseek-v4.1-flash'

interface NativeMessagePart {
  t: 'text' | 'tool_call' | 'tool_result'
  text?: string
  call?: string
  name?: string
  args?: string
}

interface NativeMessageRow {
  no: number
  parent_no: number
  branch_id: string
  created_at: string
  starts_branch: boolean
  siblings?: {
    current: number
    total: number
    options: Array<{ no: number; branch_id: string }>
  }
  node: {
    id: string
    role: 'user' | 'assistant' | 'tool'
    parts: NativeMessagePart[]
    origin: { mode: string; model?: string }
    client_id?: string
    continues_run?: boolean
    display?: Record<string, unknown>
    view: { uid?: string; notice?: boolean; inbox_seq?: number }
  }
}

interface ScriptedToolRow {
  kind: 'call' | 'result'
  callId: string
  createdAt: string
  parentMessageId?: string
  name?: string
  args?: string
  content?: string
}

type ScriptedMessage = Pick<
  Message,
  'id' | 'role' | 'content' | 'inboxId' | 'notice' | 'continuesRun'
> & {
  createdAt: string
  display?: Record<string, unknown>
}

interface ScriptedQueueRow {
  item: string
  seq: number
  key: string
  status: 'queued' | 'delivered' | 'withdrawn'
  deliver: 'next_call' | 'run_end'
  content: string
  queued_at: string
  message_id?: string
}

export function createScenarioWriter() {
  const events: RecordingEvent[] = []
  const encoder = new TextEncoder()
  const json = (value: unknown) => encoder.encode(JSON.stringify(value ?? null))
  let time = 0
  let sequence = 0
  let counter = 0
  const iso = (at = time) => new Date(EPOCH + at).toISOString()
  const uid = (prefix: string) => prefix + '-' + ++counter
  const push = (
    kind: ClientKind,
    meta?: Record<string, unknown>,
    body?: Uint8Array,
    connection?: string,
    at = time
  ) =>
    events.push({
      id: 'scenario-' + ++sequence,
      recording_id: 'scenario',
      source: 'client',
      kind,
      connection_id: connection,
      sequence,
      at: iso(at),
      offset_ms: at,
      ...(body ? { body: encodeBytes(body) } : {}),
      meta,
    })
  // One request/response pair. `repeat` marks standing server state: it answers
  // every matching request with the latest value at that time.
  const exchange = (
    method: string,
    url: string,
    response: unknown,
    options: { body?: unknown; latency?: number; repeat?: boolean; status?: number } = {}
  ) => {
    const id = uid('api')
    const key = requestKey(method, url)
    const meta = { url, method, key, ...(options.repeat ? { repeat: true } : {}) }
    // A scripted request without a body leaves the body unchecked on replay.
    push('api_request', meta, 'body' in options ? json(options.body) : undefined, id)
    const status = options.status ?? 200
    push('api_response', { url, status }, json(response), id, time + (options.latency ?? 0))
  }
  const written = new Map<string, string>()
  const standing = (url: string, response: unknown, method = 'GET') => {
    const text = JSON.stringify(response)
    if (written.get(method + url) === text) return
    written.set(method + url, text)
    exchange(method, url, response, { repeat: true })
  }
  const stream = (method: string, url: string, repeat = false, status = 200) => {
    const id = uid('stream')
    push(
      'stream_open',
      { url, method, partial: false, ...(repeat ? { repeat: true } : {}) },
      undefined,
      id
    )
    push(
      'stream_response',
      { status, content_type: status < 400 ? 'text/event-stream' : 'application/json' },
      undefined,
      id
    )
    return id
  }
  const chunk = (connection: string, text: string) =>
    push('stream_chunk', undefined, encoder.encode(text), connection)
  const end = (connection: string) => push('stream_end', { error: '' }, undefined, connection)
  // Server state the scripted conversation implies.
  const branchPath = (id = TREE) => '/api/branches/' + id
  const treePath = (id = TREE) => '/api/trees/' + id
  const branchReads = (id: string) => ({
    [branchPath(id) + '/agent-selection']: { from: 'legacy', version: 0 },
    [branchPath(id) + '/environment']: { mounts: [] },
    [branchPath(id) + '/questions']: { questions: [] },
  })
  // A recording opens with the client snapshot: what the client holds at the
  // start, first-screen reads included (client_snapshot.meta.api).
  const firstScreen: Record<string, unknown> = {
    '/api/capabilities': {
      form: 'single',
      identity: 'local',
      sandboxes: ['docker'],
      web_search: true,
      blob_public_url: false,
      cloud_space: true,
    },
    '/api/activity/list': { trees: {} },
    '/api/models': [{ id: MODEL, key: MODEL, name: MODEL, position: 0, version: 1 }],
    [`/api/models/${MODEL}/route-preview`]: { candidates: [], skipped: [], hops: [], thinking: '' },
    '/api/channels': [],
    '/api/channels/official': { channels: [] },
    '/api/request-formats': { formats: ['openai', 'openairesponses'] },
    '/api/agents': {
      agents: [],
      default_config: {
        model: MODEL,
        model_key: MODEL,
        thinking: '',
        instructions: '',
        tool_groups: ['runner'],
        skills: [],
      },
    },
    '/api/tools': { tools: [], groups: ['runner', 'web_search', 'web_fetch'] },
    '/api/skills': { skills: [] },
    '/api/machines': { machines: [] },
    '/api/machines/host': { pairing: true, host: null },
    '/api/environment/default': { machine_id: '', host_id: '', sandbox: true },
    '/api/memory/settings': { enabled: false, model: '' },
    '/api/model/settings': { manual_channel_switch: false },
    ...branchReads(TREE),
  }
  const api: SnapshotExchange[] = Object.entries(firstScreen).map(([url, body]) => ({
    key: requestKey('GET', url),
    status: 200,
    body: encodeBytes(json(body)),
    at: iso(0),
  }))
  push('client_snapshot', {
    state: {
      path: `/chat/c/${TREE}`,
      chat: {
        conversations: [{ id: TREE, treeId: TREE, sessionId: TREE, title: '构造场景' }],
        messages: {},
      },
    },
    api,
    focus: { focused: true, visibility: 'visible' },
    viewport: { width: 1280, height: 800, dpr: 1 },
    version: 'scenario',
  })
  const messages: ScriptedMessage[] = []
  const toolHistory: ScriptedToolRow[] = []
  const toolMetadata = new Map<string, Record<string, unknown>>()
  const tasks: BackgroundTask[] = []
  const rows: ScriptedQueueRow[] = []
  let running = false
  let runId = 0
  let currentRunId = ''
  let pendingRunId: string | undefined
  let version = 0
  let sseSeq = 0
  let terminal = 'succeeded'
  let runConnections: string[] = []
  let pendingChat: string | undefined
  let activityInitialized = false
  // The account activity feed: one long-lived stream, as in production.
  const activity = stream('POST', '/api/activity/stream', true)
  // Resuming a run reads the branch's event stream; with no run the server says 404.
  const idle = (branch = TREE) => {
    const id = stream('GET', branchPath(branch) + '/events', true, 404)
    chunk(id, JSON.stringify({ error: 'no active run' }))
    end(id)
  }
  idle()
  const latestRun = () =>
    currentRunId
      ? {
          run_id: currentRunId,
          status: running ? 'running' : terminal,
          final_message_id: messages.length,
        }
      : undefined
  const siblings = [
    { no: 1, branch_id: 'mock-branch-a' },
    { no: 2, branch_id: 'mock-branch-b' },
  ]
  let forked: ScriptedMessage | undefined
  const historyOf = (branch: string): NativeMessageRow[] => {
    const messageRows: NativeMessageRow[] = messages.map((m, i) => {
      const deliveryUid =
        m.role === 'user' && (m.inboxId !== undefined || m.notice) ? m.id : undefined
      return {
        no: i + 1,
        parent_no: i,
        branch_id: branch,
        created_at: m.createdAt,
        starts_branch: false,
        ...(m === forked
          ? {
              siblings: {
                current: branch === 'mock-branch-b' ? 2 : 1,
                total: siblings.length,
                options: siblings,
              },
            }
          : {}),
        node:
          m.role === 'user'
            ? {
                id: `node_user_${i + 1}`,
                role: 'user',
                parts: m.content ? [{ t: 'text', text: m.content }] : [],
                origin: { mode: 'agent' },
                ...(deliveryUid ? { client_id: deliveryUid } : {}),
                ...(m.continuesRun ? { continues_run: true } : {}),
                ...(m.display ? { display: m.display } : {}),
                view: {
                  ...(deliveryUid ? { uid: deliveryUid } : {}),
                  ...(m.notice ? { notice: true } : {}),
                  ...(m.inboxId !== undefined ? { inbox_seq: m.inboxId } : {}),
                },
              }
            : {
                id: m.id,
                role: 'assistant',
                parts: m.content ? [{ t: 'text', text: m.content }] : [],
                origin: { mode: 'agent', model: MODEL },
                view: { uid: m.id },
              },
      }
    })
    const toolRows: NativeMessageRow[] = toolHistory.map((item, i) => {
      if (item.kind === 'call') {
        const id = item.parentMessageId ?? `node_call_${i + 1}`
        return {
          no: i + 1,
          parent_no: i,
          branch_id: branch,
          created_at: item.createdAt,
          starts_branch: false,
          node: {
            id,
            role: 'assistant',
            parts: [
              {
                t: 'tool_call',
                call: item.callId,
                name: item.name ?? '',
                args: item.args ?? '',
              },
            ],
            origin: { mode: 'agent', model: MODEL },
            view: { uid: id },
          },
        }
      }
      const display = toolMetadata.get(item.callId)
      return {
        no: i + 1,
        parent_no: i,
        branch_id: branch,
        created_at: item.createdAt,
        starts_branch: false,
        node: {
          id: `node_result_${i + 1}`,
          role: 'tool',
          parts: [{ t: 'tool_result', call: item.callId, text: item.content ?? '' }],
          origin: { mode: 'agent' },
          ...(display ? { display } : {}),
          view: {},
        },
      }
    })
    return [...messageRows, ...toolRows]
      .sort((a, b) => a.created_at.localeCompare(b.created_at))
      .map((row, i) => ({ ...row, no: i + 1, parent_no: i }))
  }
  // Every read the client may make reflects the state at this moment.
  const sync = () => {
    const main = historyOf(TREE)
    const writeHistory = (id: string, messages: NativeMessageRow[]) =>
      standing(branchPath(id) + '/messages', {
        branch_id: id,
        tree_id: TREE,
        messages,
        context_start: null,
      })
    writeHistory(TREE, main)
    if (forked) {
      for (const { branch_id } of siblings) writeHistory(branch_id, historyOf(branch_id))
    }
    standing(treePath() + '/messages', {
      tree_id: TREE,
      branches: [{ branch_id: TREE, messages: main }],
    })
    standing(treePath() + '/tasks', { tasks })
    standing(branchPath() + '/inbox', {
      items: rows.map((row) => ({
        item: row.item,
        branch: TREE,
        seq: row.seq,
        deliver: row.deliver,
        status: row.status,
        key: row.key,
        ...(row.message_id ? { message_id: row.message_id } : {}),
        message: { text: row.content },
        queued_at: row.queued_at,
      })),
    })
  }
  const touch = () => {
    const run = latestRun()
    const value = {
      trees: {
        [TREE]: {
          version: ++version,
          branches: [
            {
              branch_id: TREE,
              tree_id: TREE,
              title: '构造场景',
              last_message: '',
              pinned: false,
              created_at: iso(0),
              updated_at: iso(0),
              status: running ? 'active' : 'idle',
              responders: [{ mode: 'agent', model: MODEL }],
              running,
              has_unread: false,
              read_up_to: 0,
              latest_run: run,
              active_run: running ? run : undefined,
              unread_runs: [],
            },
          ],
        },
      },
    }
    const eventName = activityInitialized ? 'trees' : 'snapshot'
    activityInitialized = true
    chunk(activity, `event: ${eventName}\ndata: ${JSON.stringify(value)}\n\n`)
    sync()
  }
  const closeRun = () => {
    running = false
    for (const id of runConnections) end(id)
    runConnections = []
    idle()
    touch()
  }
  const emit = (event: Record<string, unknown>) => {
    if (event.type === 'TOOL_CALL_START')
      toolHistory.push({
        kind: 'call',
        callId: String(event.toolCallId),
        name: String(event.toolCallName),
        args: '',
        parentMessageId: String(event.parentMessageId ?? uid('tool-message')),
        createdAt: iso(),
      })
    if (event.type === 'TOOL_CALL_ARGS') {
      const call = toolHistory.find((m) => m.kind === 'call' && m.callId === event.toolCallId)
      if (call) call.args = (call.args ?? '') + String(event.delta ?? '')
    }
    if (event.type === 'TOOL_CALL_RESULT')
      toolHistory.push({
        kind: 'result',
        callId: String(event.toolCallId),
        content: String(event.content ?? ''),
        createdAt: iso(),
      })
    if (event.type === 'CUSTOM' && event.name === 'tool_result_metadata') {
      const value = event.value as Record<string, unknown>
      toolMetadata.set(String(value.tool_call_id), value)
    }
    let persistNotice = false
    if (event.type === 'CUSTOM' && event.name === 'inbox_delivered') {
      const entry = event.value as {
        seq?: number
        kind?: string
        message_id?: string
        message?: { content?: string; extra?: Record<string, unknown> }
      }
      if (entry.kind === 'task_notification') {
        const seq = typeof entry.seq === 'number' && entry.seq > 0 ? entry.seq : undefined
        const deliveryUid = entry.message_id || (seq ? `inbox_${seq}` : uid('notice'))
        const extra = entry.message?.extra
        const rawDisplay = extra?.['_display']
        const display =
          rawDisplay && typeof rawDisplay === 'object' && !Array.isArray(rawDisplay)
            ? (rawDisplay as Record<string, unknown>)
            : { system_reminder: true }
        messages.push({
          id: deliveryUid,
          role: 'user',
          content: String(entry.message?.content ?? ''),
          createdAt: iso(),
          notice: true,
          continuesRun: extra?.['_continues_run'] === true || undefined,
          inboxId: seq,
          display,
        })
        persistNotice = true
      }
    }
    if (event.type === 'TEXT_MESSAGE_START')
      messages.push({
        id: String(event.messageId),
        role: 'assistant',
        content: '',
        createdAt: iso(),
      })
    if (event.type === 'TEXT_MESSAGE_CONTENT') {
      const message = messages.find((x) => x.id === event.messageId)
      if (message) message.content += String(event.delta ?? '')
    }
    const data = `id: 1.${++sseSeq}\ndata: ${JSON.stringify(event)}\n\n`
    for (const id of runConnections) chunk(id, data)
    if (persistNotice) sync()
    if (event.type === 'RUN_ERROR') {
      terminal = event.code === 'cancelled' ? 'cancelled' : 'failed'
      closeRun()
    }
  }
  // Run `apply` as of `delay` later, then return to the current time.
  const later = (delay: number, apply: () => void) => {
    const now = time
    time += delay
    apply()
    time = now
  }
  const action = (name: string, args: unknown[]) => push('ui_action', { action: name, args })
  const sendArgs = (content: string, attachments?: ImageAttachment[]) => [
    { text: content, model: MODEL, thinking: false, attachments, mode: 'agent' },
  ]
  // The user sends through the real composer path; idle, that admits a run via
  // POST /api/branches/{id}/messages (202) and opens GET /api/branches/{id}/events.
  const user = (content: string, attachments?: ImageAttachment[]) => {
    action('sendMessage', sendArgs(content, attachments))
    const nextRun = 'fixture-run-' + ++runId
    pendingRunId = nextRun
    exchange(
      'POST',
      branchPath() + '/messages',
      { run: nextRun, exec: 'fixture-exec-' + runId, tree: TREE, branch: TREE, queued: false },
      { status: 202 }
    )
    pendingChat = stream('GET', branchPath() + '/events?run=' + encodeURIComponent(nextRun))
    messages.push({
      id: uid('user'),
      role: 'user',
      content,
      createdAt: iso(),
    })
  }
  const start = () => {
    running = true
    terminal = 'succeeded'
    currentRunId = pendingRunId ?? 'fixture-run-' + ++runId
    pendingRunId = undefined
    sseSeq = 0
    runConnections = [
      ...(pendingChat ? [pendingChat] : []),
      stream('GET', branchPath() + '/events', true),
    ]
    pendingChat = undefined
    emit({
      type: 'RUN_STARTED',
      threadId: TREE,
      sessionId: TREE,
      runId: currentRunId,
      execId: 'fixture-exec-' + runId,
      mode: 'agent',
      model: MODEL,
      startedAt: iso(),
      protocolVersion: '2.0',
    })
    touch()
  }
  const finish = () => {
    emit({ type: 'RUN_FINISHED', threadId: TREE, runId: currentRunId })
    closeRun()
  }
  // The user presses stop: the shell's cancel request, then the run's terminal event.
  const cancel = () => {
    action('stopStreaming', [])
    exchange('POST', branchPath() + '/cancel', {}, { status: 204, latency: 80 })
    later(100, () => emit({ type: 'RUN_ERROR', code: 'cancelled', message: 'cancelled' }))
  }
  // A message sent while a run is active is queued in the branch inbox via
  // POST /api/branches/{id}/messages with queue: true.
  const queue = (content: string) => {
    action('sendMessage', sendArgs(content))
    const submission = 'submission-' + ++counter
    action(CLIENT_VALUE, ['inbox_submission_id', submission])
    const seq = ++counter
    const row: ScriptedQueueRow = {
      item: 'item-' + seq,
      seq,
      key: submission,
      status: 'queued',
      deliver: 'next_call',
      content,
      queued_at: iso(),
    }
    exchange(
      'POST',
      branchPath() + '/messages',
      {
        tree: TREE,
        branch: TREE,
        queued: true,
        item: row.item,
        seq: row.seq,
        deliver: row.deliver,
        status: row.status,
        key: row.key,
        message: { text: row.content },
        queued_at: row.queued_at,
      },
      {
        status: 202,
        body: {
          key: submission,
          queue: true,
          deliver: 'next_call',
          message: { content },
          agent: {
            model: MODEL,
            thinking: 'off',
            inline: { instructions: '', tools: [], skills: [] },
          },
        },
        latency: 180,
      }
    )
    // Visible to inbox reads only once the client holds the reply.
    later(200, () => {
      rows.push(row)
      sync()
    })
  }
  const inboxEntry = (row: ScriptedQueueRow) => ({
    item: row.item,
    seq: row.seq,
    kind: 'user_message',
    key: row.key,
    ...(row.message_id ? { message_id: row.message_id } : {}),
    message: { role: 'user', content: row.content },
  })
  // The person withdraws a queued turn from its row (QueuedTurns).
  const withdraw = (row: ScriptedQueueRow) => {
    if (row.status !== 'queued') return
    action('withdrawQueued', [TREE, 'queued-' + row.key])
    row.status = 'withdrawn'
    exchange('DELETE', `/api/inbox/${row.item}`, {}, { status: 204, latency: 120 })
    later(120, () => {
      emit({ type: 'CUSTOM', name: 'inbox_withdrawn', value: [inboxEntry(row)] })
      sync()
    })
  }
  const deliver = (row: ScriptedQueueRow) => {
    if (row.status !== 'queued') return
    row.status = 'delivered'
    row.message_id = `inbox_${row.seq}`
    const entry = inboxEntry(row)
    // Delivered input is persisted into the conversation, as the backend does.
    messages.push({
      id: row.message_id,
      role: 'user',
      content: row.content,
      createdAt: iso(),
      inboxId: row.seq,
    })
    emit({ type: 'CUSTOM', name: 'inbox_delivered', value: entry })
    sync()
  }
  // An exec_command still running when its yield time ends: the session ID is the task ID.
  const background = (callId: string, output = '', name = 'exec_command') => {
    const id = uid('task')
    tasks.push({
      id,
      call_id: callId,
      run_id: currentRunId || 'fixture-run-' + runId,
      tool: name,
      status: 'running',
      created_at: iso(),
      started_at: iso(),
    })
    emit({
      type: 'CUSTOM',
      name: 'tool_result_metadata',
      value: { tool_call_id: callId, background_task: { task_id: id, status: 'running' } },
    })
    emit({
      type: 'TOOL_CALL_RESULT',
      toolCallId: callId,
      content: `Wall time: 10.0020 seconds\nProcess running with session ID ${id}\nOutput:\n${output}`,
    })
    touch()
  }
  const settleTask = (status: BackgroundTask['status']) => {
    const task = tasks[0]
    if (task?.status !== 'running') return
    task.status = status
    task.finished_at = iso()
    touch()
  }
  // History reload is not a user action: a settled run is announced and the
  // production activity sync reconciles messages exactly as it does online.
  const refresh = () => {
    currentRunId = 'fixture-run-' + ++runId
    touch()
  }
  const history = (count: number) => {
    messages.splice(
      0,
      messages.length,
      ...Array.from({ length: count }, (_, i) => ({
        id: uid('history'),
        role: (i % 2 ? 'assistant' : 'user') as Message['role'],
        content: '历史消息 ' + (i + 1) + '\n\n检查滚动和历史恢复。',
        createdAt: iso(),
      }))
    )
    refresh()
  }
  const branch = () => {
    forked = messages.at(-1)
    refresh()
  }
  const switchBranch = (id: string) => {
    standing(branchPath(id) + '/leaf', { branch_id: id })
    for (const [url, body] of Object.entries(branchReads(id))) standing(url, body)
    standing(branchPath(id) + '/inbox', { items: [] })
    idle(id)
    action('switchMessageBranch', [TREE, id])
  }
  // AskUserQuestion, as the backend registry answers it: the away clock runs only
  // while nobody watches, the countdown is published only before the user
  // engages, and an unwatched question settles with no answer.
  const questions = new Map<
    string,
    { id: string; texts: string[]; engaged: boolean; settled: boolean }
  >()
  const askEvent = (value: Record<string, unknown>) =>
    emit({ type: 'CUSTOM', name: 'ask_user_question', value })
  const windowOf = (engaged: boolean) => (engaged ? ASK_USER_ENGAGED_MS : ASK_USER_LAB_TIMEOUT_MS)
  const countdown = (call: string, qid: string) => ({
    question_id: qid,
    tool_call_id: call,
    status: 'pending',
    expires_in_ms: ASK_USER_LAB_TIMEOUT_MS,
    timeout_ms: ASK_USER_LAB_TIMEOUT_MS,
  })
  const ask = (call: string, texts: string[]) => {
    const qid = 'q-' + call
    questions.set(call, { id: qid, texts, engaged: false, settled: false })
    // Presence reports are acknowledged; the published state below is the reaction.
    exchange('POST', `/api/questions/${qid}/presence`, {}, { status: 204, repeat: true })
    // The server starts unwatched; this page's first report stops the clock.
    askEvent(countdown(call, qid))
    later(40, () => askEvent({ question_id: qid, tool_call_id: call, status: 'pending' }))
  }
  const away = (call: string) => {
    action('page_focus', [{ focused: false }])
    const question = questions.get(call)
    if (question && !question.engaged) askEvent(countdown(call, question.id))
  }
  const back = (call: string) => {
    action('page_focus', [{ focused: true }])
    const question = questions.get(call)
    if (question && !question.engaged && !question.settled)
      askEvent({ question_id: question.id, tool_call_id: call, status: 'pending' })
  }
  const engage = (call: string) => {
    const question = questions.get(call)
    if (!question || question.engaged) return
    question.engaged = true
    askEvent({ question_id: question.id, tool_call_id: call, status: 'pending', engaged: true })
  }
  const settle = (call: string, answers?: Array<{ selected: string[]; other?: string }>) => {
    const question = questions.get(call)
    if (!question || question.settled) return
    question.settled = true
    const status = answers ? 'answered' : 'timed_out'
    const parts = question.texts.map((text, i) => {
      const a = answers?.[i]
      return `"${text}"="${[...(a?.selected ?? []), ...(a?.other ? [a.other] : [])].join(', ')}"`
    })
    askEvent({ question_id: question.id, tool_call_id: call, status })
    emit({
      type: 'CUSTOM',
      name: 'tool_result_metadata',
      value: { tool_call_id: call, ask_user_question: answers ? { status, answers } : { status } },
    })
    emit({
      type: 'TOOL_CALL_RESULT',
      toolCallId: call,
      messageId: uid('result'),
      content: answers
        ? `User has answered your questions: ${parts.join(', ')}. You can now continue with the user's answers in mind.`
        : `No response: the user was away for ${windowOf(question.engaged) / 1000}s without answering. Proceed using your best judgment based on the context so far, tell the user what you assumed, and re-ask later if it is still relevant.`,
    })
  }
  // The person clicks the real card; its submission reaches the server.
  const click = (selector: string, value?: string) =>
    action('dom_click', [{ selector, ...(value === undefined ? {} : { value }) }])
  const answer = (call: string, answers: Array<{ selected: string[]; other?: string }>) => {
    const qid = questions.get(call)?.id ?? call
    exchange(
      'POST',
      `/api/questions/${qid}/answer`,
      { status: 'answered' },
      {
        body: {
          selections: answers.map((a) => ({
            labels: a.selected,
            ...(a.other ? { other: a.other } : {}),
          })),
        },
        latency: 60,
      }
    )
    later(60, () => settle(call, answers))
  }
  // Marking messages read is acknowledged whenever the client reports it.
  exchange('POST', '/api/activity/trees/' + TREE + '/ack', {}, { status: 204, repeat: true })
  touch()

  return {
    uid,
    tasks,
    rows,
    /** Move the writer to an absolute scenario time. */
    at(value: number) {
      time = value
    },
    emit,
    start,
    finish,
    cancel,
    user,
    queue,
    withdraw,
    deliver,
    background,
    settleTask,
    history,
    persist: refresh,
    branch,
    switchBranch,
    ask,
    away,
    back,
    engage,
    settle,
    click,
    answer,
    bundle(): RecordingBundle {
      return {
        schema_version: SCHEMA_VERSION,
        events: [...events].sort((a, b) => a.offset_ms - b.offset_ms || a.sequence - b.sequence),
      }
    },
  }
}
