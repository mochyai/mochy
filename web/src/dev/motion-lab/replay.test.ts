import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { bodyText, type RecordingBundle } from './types'

// Requirements under test:
// - constructed scenarios are client recordings, replayed through the client entry
// - a write the recording lacks fails, is reported once and stops playback
// - a read the recording lacks (today's page reads more than the recorded build)
//   never stops playback: it is answered as a server without the route and
//   reported once; a read repeated past its recording gets the latest answer
// - credential-bearing responses are recorded redacted, not skipped
// - AskUserQuestion scenarios replay end to end through the real card's requests
// - replay never reaches the native transport
type Seam = typeof import('@/shared/api/transport')
type Replay = typeof import('./replayTransport')
type Scenarios = typeof import('./scenarios')
let seam: Seam
let replay: Replay
let scenarios: Scenarios
let errors: string[]
let unrecorded: string[]
let transport: ReturnType<Replay['createReplayTransport']> | undefined
let native: { fetch: ReturnType<typeof vi.fn>; adapter: ReturnType<typeof vi.fn> }

const CLIENT_KINDS = new Set([
  'client_snapshot',
  'api_request',
  'api_response',
  'api_error',
  'stream_open',
  'stream_response',
  'stream_chunk',
  'stream_end',
  'ui_action',
  'navigation',
])

beforeEach(async () => {
  vi.resetModules()
  vi.useFakeTimers({ now: 0 })
  errors = []
  unrecorded = []
  seam = await import('@/shared/api/transport')
  replay = await import('./replayTransport')
  scenarios = await import('./scenarios')
  // Any call reaching the implementation under the seam is a real network call.
  native = {
    fetch: vi.fn(() => Promise.reject(new Error('native fetch'))),
    adapter: vi.fn(() => Promise.reject(new Error('native adapter'))),
  }
  seam.nativeTransport.fetch = native.fetch
  seam.nativeTransport.adapter = native.adapter
  vi.stubGlobal('fetch', native.fetch)
})
afterEach(() => {
  transport?.dispose()
  transport = undefined
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  vi.useRealTimers()
  expect(native.fetch).not.toHaveBeenCalled()
  expect(native.adapter).not.toHaveBeenCalled()
})

function start(bundle: RecordingBundle) {
  transport = replay.createReplayTransport(
    bundle,
    () => Date.now(),
    (e) => errors.push(e),
    { unrecorded: (key) => unrecorded.push(key) }
  )
  transport.install()
  return transport
}
async function read(response: Response) {
  const reader = response.body!.getReader()
  const decoder = new TextDecoder()
  let text = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) return text
    text += decoder.decode(value, { stream: true })
  }
}
// Run the logical clock while a request waits for its recorded response and chunks.
async function drain(request: Promise<Response>, until: number) {
  const text = request.then(read)
  await vi.advanceTimersByTimeAsync(until)
  return text
}
// Resolve a request on the logical clock (standing answers are due "now").
async function settled<T>(request: Promise<T>, by = 0) {
  const result = request.then(
    (value) => ({ value }),
    (error: unknown) => ({ error })
  )
  await vi.advanceTimersByTimeAsync(by)
  return result
}
const chat = () => import('@/shared/api/base').then((m) => m.chatApiClient)
const endOf = (bundle: RecordingBundle) => bundle.events.at(-1)!.offset_ms + 1000
const actionsOf = (bundle: RecordingBundle) =>
  bundle.events.filter((e) => e.kind === 'ui_action').map((e) => e.meta?.action)

describe('constructed scenarios are client recordings', () => {
  it('every scenario writes only client recording events, opening with a snapshot', () => {
    expect(scenarios.scenarios).toHaveLength(26)
    for (const { id } of scenarios.scenarios) {
      const { bundle, stages } = scenarios.buildScenario(id)
      expect(bundle.schema_version, id).toBe(1)
      expect(bundle.events[0]?.kind, id).toBe('client_snapshot')
      for (const event of bundle.events) {
        expect(event.source, id).toBe('client')
        expect(CLIENT_KINDS.has(event.kind), `${id}: ${event.kind}`).toBe(true)
      }
      const offsets = bundle.events.map((e) => e.offset_ms)
      expect(offsets, id).toEqual([...offsets].sort((a, b) => a - b))
      expect(stages.length, id).toBeGreaterThan(0)
      expect(
        stages.every((stage) => !('apply' in stage)),
        id
      ).toBe(true)
    }
  })

  it('the snapshot carries the first-screen reads, channels and split preferences included', () => {
    const { bundle } = scenarios.buildScenario('text')
    const keys = (bundle.events[0]!.meta!.api as Array<{ key: string }>).map((item) => item.key)
    for (const key of [
      'GET /api/activity/list',
      'GET /api/branches/tree_motion_lab/agent-selection',
      'GET /api/models',
      'GET /api/channels',
      'GET /api/agents',
      'GET /api/memory/settings',
      'GET /api/model/settings',
    ])
      expect(keys).toContain(key)
  })

  it('the replay frame has one entry for scenarios and client recordings', () => {
    const frame = readFileSync(join(process.cwd(), 'src/dev/motion-lab/frame.ts'), 'utf8')
    expect(frame).not.toMatch(/fixtureServer|createFixtureServer|setFixtureRecordingSink/)
    expect(frame.match(/createReplayTransport\(/g)).toHaveLength(1)
    expect(frame).toMatch(/buildScenario\(scenario\)/)
    expect(frame).toMatch(/transport\.inputs\(/)
  })

  it('product code, the replay frame included, never imports the local dev entries', () => {
    const sources = (dir: string): string[] =>
      readdirSync(dir, { withFileTypes: true }).flatMap((entry) =>
        entry.isDirectory()
          ? entry.name === 'dev'
            ? []
            : sources(join(dir, entry.name))
          : /\.(ts|vue)$/.test(entry.name)
            ? [join(dir, entry.name)]
            : []
      )
    const offenders = sources(join(process.cwd(), 'src')).filter((file) =>
      /from '@\/dev\/|import\('@\/dev\/|vi\.mock\('@\/dev\//.test(readFileSync(file, 'utf8'))
    )
    expect(offenders).toEqual([])
    const html = readFileSync(join(process.cwd(), 'chat-motion-lab-frame.html'), 'utf8')
    expect(html).toContain('/src/dev/motion-lab/frame.ts')
  })

  it('user sends, stops and branch switches are recorded shell actions', () => {
    expect(actionsOf(scenarios.buildScenario('text').bundle)).toContain('sendMessage')
    expect(actionsOf(scenarios.buildScenario('stop').bundle)).toContain('stopStreaming')
    expect(actionsOf(scenarios.buildScenario('branch').bundle)).toContain('switchMessageBranch')
  })

  it('persists scripted notices and emits server-matching views on both branch and tree reads', () => {
    const latestJson = <T>(bundle: RecordingBundle, url: string): T => {
      const response = [...bundle.events]
        .reverse()
        .find((e) => e.kind === 'api_response' && e.meta?.url === url)
      if (!response) throw new Error(`missing recorded response for ${url}`)
      return JSON.parse(bodyText(response)) as T
    }
    type Row = {
      node: {
        role: string
        client_id?: string
        display?: Record<string, unknown>
        view?: { uid?: string; notice?: boolean; inbox_seq?: number }
      }
    }
    type BranchResp = { messages: Row[] }
    type TreeResp = { branches: Array<{ messages: Row[] }> }

    for (const id of ['background', 'interactive'] as const) {
      const { bundle } = scenarios.buildScenario(id)
      const branchRows = latestJson<BranchResp>(
        bundle,
        '/api/branches/tree_motion_lab/messages'
      ).messages
      const treeRows =
        latestJson<TreeResp>(bundle, '/api/trees/tree_motion_lab/messages').branches[0]?.messages ??
        []
      expect(treeRows, id).toEqual(branchRows)

      const directUsers = branchRows.filter(
        (r) =>
          r.node.role === 'user' && !r.node.view?.notice && r.node.view?.inbox_seq === undefined
      )
      expect(directUsers.length, id).toBeGreaterThan(0)
      for (const row of directUsers) {
        expect(row.node.client_id, id).toBeUndefined()
        expect(row.node.view, id).toEqual({})
      }

      const toolResults = branchRows.filter((r) => r.node.role === 'tool')
      expect(toolResults.length, id).toBeGreaterThan(0)
      for (const row of toolResults) {
        expect(row.node.client_id, id).toBeUndefined()
        expect(row.node.view, id).toEqual({})
      }

      const notices = branchRows.filter((r) => r.node.view?.notice)
      expect(notices, id).toHaveLength(1)
      const notice = notices[0]
      expect(notice?.node.client_id, id).toMatch(/^inbox_[1-9]\d*$/)
      expect(notice?.node.display?.system_reminder, id).toBeTruthy()
      expect(notice?.node.view, id).toEqual({
        uid: notice?.node.client_id,
        notice: true,
        inbox_seq: Number(notice?.node.client_id?.slice('inbox_'.length)),
      })
    }

    const queue = scenarios.buildScenario('queue').bundle
    const queueRows = latestJson<BranchResp>(
      queue,
      '/api/branches/tree_motion_lab/messages'
    ).messages
    const delivered = queueRows.filter((r) => r.node.role === 'user' && r.node.view?.inbox_seq)
    expect(delivered).toHaveLength(1)
    expect(delivered[0]?.node.client_id).toBe(`inbox_${delivered[0]?.node.view?.inbox_seq}`)
    expect(delivered[0]?.node.view).toEqual({
      uid: delivered[0]?.node.client_id,
      inbox_seq: delivered[0]?.node.view?.inbox_seq,
    })
  })
})

describe('replaying a constructed scenario', () => {
  it('serves first-screen reads and the 2-step native chat run from the bundle', async () => {
    const { bundle } = scenarios.buildScenario('text')
    start(bundle)
    const client = await chat()
    const activity = await seam.transportFetch('/api/activity/stream', {
      method: 'POST',
      body: JSON.stringify({ limit: 50 }),
    })
    await vi.advanceTimersByTimeAsync(0)
    const snapshot = await activity.body?.getReader().read()
    expect(new TextDecoder().decode(snapshot?.value)).toContain('event: snapshot')
    const models = await settled(client.get('/api/models'))
    expect('value' in models && models.value.data).toEqual([
      expect.objectContaining({ id: 'deepseek-v4.1-flash' }),
    ])
    const send = async () => {
      const { data } = await client.post<{ run: string }>('/api/branches/tree_motion_lab/messages')
      return seam.transportFetch(
        `http://localhost/api/branches/tree_motion_lab/events?run=${encodeURIComponent(data.run)}`
      )
    }
    const first = await drain(send(), 4000)
    expect(first).toContain('RUN_STARTED')
    expect(first).toContain('消息与工具处理完')
    expect(first).toContain('RUN_FINISHED')
    // Each send consumes the next recorded admission & branch event stream, in order.
    const second = await drain(send(), endOf(bundle))
    expect(second).toContain('这里是第二轮回复')
    expect(errors).toEqual([])
  })

  it('schedules recorded shell actions at their recorded time', async () => {
    const { bundle } = scenarios.buildScenario('text')
    const calls: Array<[string, number]> = []
    start(bundle).inputs({
      action: (name) => void calls.push([name, Date.now()]),
    })
    await vi.advanceTimersByTimeAsync(endOf(bundle))
    const sends = bundle.events.filter((e) => e.meta?.action === 'sendMessage')
    expect(calls.filter(([name]) => name === 'sendMessage')).toEqual(
      sends.map((e) => ['sendMessage', e.offset_ms])
    )
  })
})

describe('a request the recording lacks', () => {
  it('a read is answered 404, reported once, and playback goes on', async () => {
    const { bundle } = scenarios.buildScenario('text')
    const calls: string[] = []
    start(bundle).inputs({ action: (name) => void calls.push(name) })
    const client = await chat()
    for (let i = 0; i < 2; i++) {
      const miss = await settled(client.get('/api/not-recorded'))
      expect('error' in miss && miss.error).toMatchObject({ response: { status: 404 } })
    }
    expect(unrecorded).toEqual(['GET /api/not-recorded'])
    expect(errors).toEqual([])
    expect(transport!.halted).toBe(false)
    // Recorded reads and inputs still play.
    const models = await settled(client.get('/api/models'))
    expect('value' in models && models.value.status).toBe(200)
    await vi.advanceTimersByTimeAsync(endOf(bundle))
    expect(calls.filter((name) => name === 'sendMessage')).toHaveLength(
      actionsOf(bundle).filter((name) => name === 'sendMessage').length
    )
  })

  it('a write fails, is reported once, and stops playback there', async () => {
    const { bundle } = scenarios.buildScenario('text')
    const calls: string[] = []
    start(bundle).inputs({ action: (name) => void calls.push(name) })
    const client = await chat()
    const miss = await settled(client.post('/api/not-recorded'))
    expect('error' in miss && String(miss.error)).toContain(
      '回放与录制不一致：POST /api/not-recorded（录制里没有这个请求）'
    )
    expect(errors).toEqual(['回放与录制不一致：POST /api/not-recorded（录制里没有这个请求）'])
    expect(transport!.halted).toBe(true)
    // Nothing after the difference plays: recorded requests and inputs stop too.
    const after = await settled(client.get('/api/models'))
    expect('error' in after && String(after.error)).toContain('回放已停止')
    await vi.advanceTimersByTimeAsync(endOf(bundle))
    expect(calls).toEqual([])
    expect(errors).toHaveLength(1)
  })

  it('a mutation never falls back to another recorded path or a standing read', async () => {
    start(scenarios.buildScenario('text').bundle)
    const client = await chat()
    const miss = await settled(client.post('/api/branches/tree_motion_lab/cancel'))
    expect('error' in miss).toBe(true)
    expect(errors[0]).toMatch(/^回放与录制不一致：POST \/api\/branches\/tree_motion_lab\/cancel/)
  })

  it('a recorded request used up is a difference, not a repeat', async () => {
    const { bundle } = scenarios.buildScenario('text')
    start(bundle)
    const client = await chat()
    const send = async () => {
      const { data } = await client.post<{ run: string }>('/api/branches/tree_motion_lab/messages')
      return seam.transportFetch(
        `http://localhost/api/branches/tree_motion_lab/events?run=${encodeURIComponent(data.run)}`
      )
    }
    await drain(send(), 4000)
    await drain(send(), endOf(bundle))
    const third = await settled(client.post('/api/branches/tree_motion_lab/messages'))
    expect('error' in third).toBe(true)
    expect(errors).toEqual([
      '回放与录制不一致：POST /api/branches/tree_motion_lab/messages（录制里只有 2 次，已用完）',
    ])
  })

  it('a missing interface element stops playback', async () => {
    const { bundle } = scenarios.buildScenario('ask_answer')
    start(bundle).inputs({ action: () => undefined })
    await vi.advanceTimersByTimeAsync(endOf(bundle))
    expect(errors[0]).toMatch(/^回放找不到界面元素：\[data-testid="ask-user"\] input（预发/)
  })
})

describe('AskUserQuestion scenarios replay end to end', () => {
  // The card as the person sees it: its inputs and submit call the production API.
  async function mountCard(
    questions: Array<{ multi: boolean; labels: string[] }>,
    questionId: () => string
  ) {
    const { answerQuestion, reportQuestionPresence } = await import('@/features/chat/api/chatApi')
    const card = document.createElement('div')
    card.dataset.testid = 'ask-user'
    const picked = questions.map(() => [] as string[])
    const submit = () =>
      answerQuestion(
        questionId(),
        picked.map((selected) => ({ selected }))
      )
    questions.forEach((question, index) => {
      for (const label of question.labels) {
        const input = document.createElement('input')
        input.type = question.multi ? 'checkbox' : 'radio'
        input.value = label
        input.addEventListener('click', () => {
          picked[index] = question.multi ? [...picked[index]!, label] : [label]
          void reportQuestionPresence(questionId(), {
            client: 'c',
            seq: 1,
            watching: true,
            engaged: true,
          })
        })
        card.append(input)
      }
    })
    const button = document.createElement('button')
    button.className = 'ask-user-submit'
    button.addEventListener('click', () => void submit())
    card.append(button)
    document.body.append(card)
  }
  // Play a whole scenario: send through the recorded 2-step chat flow, run the inputs.
  async function play(id: string, card?: Array<{ multi: boolean; labels: string[] }>) {
    const { bundle } = scenarios.buildScenario(id)
    const ask = bundle.events.find(
      (e) => e.kind === 'stream_chunk' && bodyText(e).includes('"toolCallName":"AskUserQuestion"')
    )
    const call = () => /"toolCallId":"([^"]+)"/.exec(ask ? bodyText(ask) : '')?.[1] ?? ''
    const questionEvent = bundle.events.find(
      (e) => e.kind === 'stream_chunk' && bodyText(e).includes('"name":"ask_user_question"')
    )
    const questionId = () =>
      /"question_id":"([^"]+)"/.exec(questionEvent ? bodyText(questionEvent) : '')?.[1] ?? call()
    if (card) await mountCard(card, questionId)
    const replayed = start(bundle)
    const answers: unknown[] = []
    const inner = replayed.adapter
    seam.setTransport({
      fetch: replayed.fetch,
      adapter: async (config) => {
        const response = await inner(config)
        if (config.url?.endsWith('/answer')) answers.push(JSON.parse(String(config.data)))
        return response
      },
    })
    const focus: boolean[] = []
    window.addEventListener('blur', () => focus.push(document.hasFocus()))
    window.addEventListener('focus', () => focus.push(document.hasFocus()))
    let stream: Promise<string> | undefined
    replayed.inputs({
      action: (name) => {
        if (name === 'sendMessage')
          stream = chat()
            .then((client) =>
              client.post<{ run: string }>('/api/branches/tree_motion_lab/messages')
            )
            .then(({ data }) =>
              seam.transportFetch(
                `http://localhost/api/branches/tree_motion_lab/events?run=${encodeURIComponent(data.run)}`
              )
            )
            .then(read)
      },
    })
    await vi.advanceTimersByTimeAsync(endOf(bundle))
    return { text: await stream!, answers, focus, call: call() }
  }
  const statuses = (text: string, call: string) =>
    [...text.matchAll(/data: (\{.*\})/g)]
      .map((m) => JSON.parse(m[1]!) as { name?: string; value?: Record<string, unknown> })
      .filter((e) => e.name === 'ask_user_question' && e.value?.tool_call_id === call)
      .map((e) => (e.value!.engaged ? 'engaged' : String(e.value!.status)))

  it('ask_answer: away shows the countdown, the real card submits, the result arrives', async () => {
    const run = await play('ask_answer', [{ multi: false, labels: ['预发 (Recommended)', '生产'] }])
    expect(errors).toEqual([])
    expect(run.focus).toEqual([false, true])
    expect(run.answers).toEqual([{ selections: [{ labels: ['预发 (Recommended)'] }] }])
    expect(statuses(run.text, run.call).at(-1)).toBe('answered')
    expect(run.text).toContain('User has answered your questions')
    expect(run.text).toContain('RUN_FINISHED')
  })

  it('ask_timeout: nobody answers, the server settles with no selection', async () => {
    const run = await play('ask_timeout')
    expect(errors).toEqual([])
    expect(run.answers).toEqual([])
    expect(statuses(run.text, run.call).at(-1)).toBe('timed_out')
    expect(run.text).toContain('No response: the user was away for 15s')
    expect(run.text).toContain('RUN_FINISHED')
  }, 30_000)

  it('ask_engaged: engaged before leaving, no countdown, submits both answers', async () => {
    const run = await play('ask_engaged', [
      { multi: false, labels: ['Postgres (Recommended)', 'MySQL'] },
      { multi: true, labels: ['登录', '计费'] },
    ])
    expect(errors).toEqual([])
    expect(run.focus).toEqual([false, true])
    expect(run.answers).toEqual([
      { selections: [{ labels: ['Postgres (Recommended)'] }, { labels: ['登录'] }] },
    ])
    const seen = statuses(run.text, run.call)
    // Once engaged, leaving publishes no countdown.
    expect(seen.slice(seen.indexOf('engaged'))).toEqual(['engaged', 'answered'])
    expect(run.text).toContain('RUN_FINISHED')
  })
})
