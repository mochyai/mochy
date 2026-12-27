import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import type { RecordingEvent, RecordingSummary } from '@/shared/experience/types'
import { clientEvents, event, serverEvents } from '@/features/experience/lab/fixtures'

// Requirements under test, through the page as an analyst uses it (§5, §6, D21):
// - the app's Lab (remote) opens on the recording list: client turns, loaded at once;
//   the dev Lab opens on constructed scenarios and asks the backend nothing
// - each row is one turn: time, conversation title, first-line preview, model,
//   duration, whether it failed
// - filters reach the backend (errors only included); the list pages by cursor on demand
// - the open recording is in the URL (?case=<id>); a link with it opens that turn
// - opening a turn reads its bundle and every server call of its run, merges them
//   into one timeline, and hands the frame the client bundle alone (the frame
//   decides lenient vs strict by source)
// - an opened or imported turn plays as soon as the frame is ready; a constructed
//   scenario waits for play; a seek lands paused; a server call has no frame
// - timeline row, model call and chat message locate each other both ways;
//   each end's real time is shown separately
// - reads the recording lacks are listed, not treated as errors; playback stops at the end
// - export downloads the stored bundle; annotations are saved

const api = vi.hoisted(() => ({ get: vi.fn(), patch: vi.fn() }))
vi.mock('@/shared/api/base', () => ({
  chatApiClient: api,
  getRuntimeApiUrl: (path: string) => path,
}))
vi.mock('@/features/experience/lab/scenarios', () => ({
  scenarios: [{ id: 'text', label: '文本' }],
}))
const { default: ExperienceLab } = await import('./ExperienceLab.vue')

const RECORDINGS = '/api/experience/recordings'
const summary = (id: string, extra: Partial<RecordingSummary> = {}): RecordingSummary => ({
  id,
  source: 'client',
  user_id: 'u1',
  thread_id: 't1',
  run_id: 'r1',
  started_at: '2026-10-07T10:00:00Z',
  duration_ms: 12_300,
  title: '修复登录',
  preview: '登录页报错怎么办',
  model: 'glm-5',
  has_error: true,
  incomplete: [],
  event_count: 6,
  bytes: 100,
  name: '',
  notes: '',
  regression: false,
  ...extra,
})
// One client turn that streamed r1, and the one server call of r1.
const stores: Record<string, RecordingEvent[]> = { 'turn-1': clientEvents(), r1: serverEvents() }
let listed: { items: RecordingSummary[]; next_cursor?: string }

const listCalls = () => api.get.mock.calls.filter(([url]) => url === RECORDINGS)
const bundleCalls = () =>
  api.get.mock.calls.filter(([url]) => String(url).endsWith('/bundle')).map(([url]) => url)

let wrapper: VueWrapper | undefined
const pageURL = location.href
beforeEach(() => {
  history.replaceState(null, '', pageURL)
  listed = { items: [summary('turn-1')] }
  api.get.mockImplementation(async (url: string, config?: { params?: Record<string, unknown> }) => {
    const params = config?.params ?? {}
    if (url === RECORDINGS)
      return {
        data:
          params.id !== undefined
            ? { items: listed.items.filter((item) => item.id === params.id) }
            : params.source === 'server' && params.run === 'r1' && params.user === 'u1'
              ? { items: [summary('r1', { source: 'server' })] }
              : listed,
      }
    const id = decodeURIComponent(url.split('/').at(-2) ?? '')
    return { data: { schema_version: 1, events: stores[id] ?? [] } }
  })
  api.patch.mockResolvedValue({ data: {} })
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
    configurable: true,
    get(this: HTMLElement) {
      return this.classList?.contains('timeline') ? 600 : 0
    },
  })
  HTMLElement.prototype.scrollTo = function (this: HTMLElement, opts?: ScrollToOptions | number) {
    this.scrollTop = typeof opts === 'object' ? (opts.top ?? 0) : 0
  } as HTMLElement['scrollTo']
  Element.prototype.scrollIntoView = vi.fn()
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.clearAllMocks()
  vi.restoreAllMocks()
  delete (HTMLElement.prototype as { offsetHeight?: number }).offsetHeight
  delete (HTMLElement.prototype as { scrollTo?: unknown }).scrollTo
})

async function mountLab(remote = true) {
  wrapper = mount(ExperienceLab, { attachTo: document.body, props: { remote } })
  await flushPromises()
  return wrapper
}
/** The current replay frame, with its incoming messages captured. */
function frame(w: VueWrapper) {
  const win = (w.get('iframe').element as HTMLIFrameElement).contentWindow as Window
  const posted: Array<Record<string, unknown>> = []
  win.postMessage = ((data: Record<string, unknown>) => posted.push(data)) as Window['postMessage']
  const send = async (data: Record<string, unknown>) => {
    window.dispatchEvent(
      new MessageEvent('message', { data, origin: location.origin, source: win })
    )
    await flushPromises()
  }
  const of = (type: string) => posted.filter((data) => data.type === type)
  return { posted, send, of }
}
async function openTurn(w: VueWrapper, index = 0) {
  await w.findAll('.recording-row')[index]!.trigger('click')
  await flushPromises()
  await nextTick()
  return frame(w)
}
const button = (w: VueWrapper, label: string) => {
  const found = w.findAll('button').find((item) => item.text() === label)
  if (!found) throw new Error(`button ${label} not rendered`)
  return found
}
const rowByLabel = (w: VueWrapper, label: string) => {
  const found = w.findAll('.timeline-row').find((row) => row.find('.label').text() === label)
  if (!found) throw new Error(`row ${label} not rendered`)
  return found
}

describe('opening the Lab', () => {
  it('the app’s Lab opens on the client turns, loaded at once', async () => {
    const w = await mountLab()
    expect((w.get('[aria-label="回放模式"]').element as HTMLSelectElement).value).toBe('recording')
    expect(listCalls()).toEqual([[RECORDINGS, { params: { source: 'client', limit: 100 } }]])
    expect(w.findAll('.recording-row')).toHaveLength(1)
    // Nothing plays until a turn is picked.
    expect(w.find('iframe').exists()).toBe(false)
    expect(w.get('.placeholder').text()).toContain('在左侧录制库选一轮')
  })

  it('the dev Lab opens on constructed scenarios and asks the backend nothing', async () => {
    const w = await mountLab(false)
    expect((w.get('[aria-label="回放模式"]').element as HTMLSelectElement).value).toBe('fixture')
    expect(api.get).not.toHaveBeenCalled()
    const replay = frame(w)
    await replay.send({ type: 'experience:loaded' })
    expect(replay.of('experience:init')).toEqual([
      {
        type: 'experience:init',
        bundle: { schema_version: 1, events: [] },
        scenario: 'text',
      },
    ])
    // A scenario waits for play.
    await replay.send({ type: 'experience:ready' })
    expect(replay.of('experience:control')).toEqual([])
  })

  it('a row is one turn: time, title, preview, model, duration, failure', async () => {
    listed = {
      items: [
        summary('turn-1'),
        summary('turn-2', {
          title: '',
          preview: '',
          model: '',
          has_error: false,
          incomplete: ['paused'],
        }),
      ],
    }
    const w = await mountLab()
    const [first, second] = w.findAll('.recording-row')
    expect(first!.get('strong').text()).toBe('修复登录')
    expect(first!.text()).toContain('登录页报错怎么办')
    expect(first!.text()).toContain(new Date('2026-10-07T10:00:00Z').toLocaleString('zh-CN'))
    expect(first!.text()).toContain('glm-5')
    expect(first!.text()).toContain('12.3s')
    expect(first!.text()).toContain('出错')
    expect(second!.get('strong').text()).toBe('未命名会话')
    expect(second!.text()).not.toContain('出错')
    expect(second!.text()).toContain('不完整：paused')
  })
})

describe('recording list', () => {
  it('sends every filter, regression and errors only included', async () => {
    const w = await mountLab()
    await w.get('[aria-label="录制端"]').setValue('server')
    await w.get('[aria-label="账号 ID"]').setValue('u1')
    await w.get('[aria-label="会话 ID"]').setValue('t1')
    await w.get('[aria-label="Run ID"]').setValue('r1')
    await w.get('[aria-label="模型"]').setValue('glm-5')
    await w.get('[aria-label="起始时间"]').setValue('2026-10-07T10:00')
    await w.get('[aria-label="结束时间"]').setValue('2026-10-07T11:00')
    await w.get('[aria-label="回归集"]').setValue('true')
    const errorsOnly = w.findAll('form.filters label').find((item) => item.text() === '仅有错误')!
    await errorsOnly.get('input[type=checkbox]').setValue(true)
    await w.get('form.filters').trigger('submit')
    await flushPromises()
    expect(listCalls().at(-1)?.[1]).toEqual({
      params: {
        source: 'server',
        user: 'u1',
        thread: 't1',
        run: 'r1',
        model: 'glm-5',
        regression: 'true',
        errors_only: true,
        from: new Date('2026-10-07T10:00').toISOString(),
        to: new Date('2026-10-07T11:00').toISOString(),
        limit: 100,
      },
    })
  })

  it('pages the list by cursor only when asked', async () => {
    listed = { items: [summary('p0')], next_cursor: 'c2' }
    const w = await mountLab()
    expect(w.findAll('.recording-row')).toHaveLength(1)
    listed = { items: [summary('p1')] }
    await button(w, '加载更多录制').trigger('click')
    await flushPromises()
    expect(listCalls().at(-1)?.[1]).toMatchObject({ params: { cursor: 'c2', limit: 100 } })
    expect(w.findAll('.recording-row')).toHaveLength(2)
    expect(w.findAll('button').some((item) => item.text() === '加载更多录制')).toBe(false)
  })

  it('writes the opened turn into the URL, and a link with it opens that turn', async () => {
    listed = { items: [summary('turn-0'), summary('turn-1')] }
    const first = await mountLab()
    await openTurn(first, 1)
    expect(new URL(location.href).searchParams.get('case')).toBe('turn-1')
    first.unmount()
    api.get.mockClear()
    const w = await mountLab()
    expect(listCalls().map(([, config]) => config)).toContainEqual({ params: { id: 'turn-1' } })
    expect(bundleCalls()).toContain(`${RECORDINGS}/turn-1/bundle`)
    expect(w.get('.recording-row[aria-current="true"]').text()).toContain('修复登录')
  })

  it('a link to a recording that is not there says so', async () => {
    history.replaceState(null, '', '?case=gone')
    const w = await mountLab()
    expect(w.get('[role="alert"]').text()).toContain('找不到录制：gone')
    expect(bundleCalls()).toEqual([])
  })

  it('the dev Lab ignores a ?case= link: it has no backend', async () => {
    history.replaceState(null, '', '?case=turn-1')
    await mountLab(false)
    expect(api.get).not.toHaveBeenCalled()
  })

  it('a failed list read is an error', async () => {
    api.get.mockRejectedValueOnce(new Error('down'))
    const w = await mountLab()
    expect(w.get('[role="alert"]').text()).toContain('录制查询失败')
  })
})

describe('playing a turn', () => {
  it('reads the turn and its run’s server calls, and merges both ends', async () => {
    const w = await mountLab()
    await openTurn(w)
    expect(bundleCalls()).toEqual([`${RECORDINGS}/turn-1/bundle`, `${RECORDINGS}/r1/bundle`])
    expect(listCalls().at(-1)?.[1]).toEqual({
      params: { source: 'server', run: 'r1', user: 'u1' },
    })
    const lanes = w.findAll('.lane').map((lane) => lane.text())
    expect(lanes).toEqual(['客户端 turn-1 · 6 条', '服务端 server:r1 · 6 条'])
    const sources = w.findAll('.timeline-row').map((row) => row.attributes('data-source'))
    expect(new Set(sources)).toEqual(new Set(['client', 'server']))
  })

  it('hands the frame the client bundle alone, and plays it once the frame is ready', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    await replay.send({ type: 'experience:loaded' })
    const [init] = replay.of('experience:init')
    expect(Object.keys(init!).sort()).toEqual(['bundle', 'type'])
    const sent = (init?.bundle as { events: RecordingEvent[] }).events
    expect(sent.map((item) => item.id)).toEqual(clientEvents().map((item) => item.id))
    expect(replay.of('experience:control')).toEqual([])
    await replay.send({ type: 'experience:ready' })
    expect(replay.of('experience:control')).toEqual([
      { type: 'experience:control', paused: false, speed: 1 },
    ])
    expect(button(w, '暂停').exists()).toBe(true)
  })

  it('a seek replays to the target and stays paused there', async () => {
    const w = await mountLab()
    await openTurn(w)
    await w.get('[aria-label="定位时间"]').setValue('500')
    await w.get('[aria-label="定位时间"]').trigger('change')
    await flushPromises()
    await nextTick()
    const replay = frame(w)
    await replay.send({ type: 'experience:loaded' })
    await replay.send({ type: 'experience:ready' })
    const controls = replay.of('experience:control')
    expect(controls).toHaveLength(1)
    expect(controls[0]).toMatchObject({ paused: true, seek: expect.any(Number) })
  })

  it('an imported file plays at once, like a stored turn', async () => {
    const w = await mountLab()
    const input = w.get('input[type=file]')
    const json = JSON.stringify({ schema_version: 1, events: clientEvents() })
    const file = new File([json], 'a.json')
    // jsdom's File has no text(); a browser's does.
    Object.defineProperty(file, 'text', { value: async () => json })
    Object.defineProperty(input.element, 'files', { value: [file] })
    await input.trigger('change')
    await flushPromises()
    await flushPromises()
    await nextTick()
    const replay = frame(w)
    await replay.send({ type: 'experience:loaded' })
    expect(Object.keys(replay.of('experience:init')[0]!).sort()).toEqual(['bundle', 'type'])
    await replay.send({ type: 'experience:ready' })
    expect(replay.of('experience:control').at(-1)).toMatchObject({ paused: false })
    // Not a stored recording: nothing to export.
    expect(button(w, '导出').attributes('disabled')).toBeDefined()
  })

  it('marks pre-cutover /api/v1/* client recordings as non-playable while keeping timeline and raw data', async () => {
    stores['turn-legacy'] = clientEvents().map((item) =>
      item.kind === 'stream_open'
        ? { ...item, meta: { method: 'POST', url: '/api/v1/chat' } }
        : item
    )
    listed = { items: [summary('turn-legacy')] }
    const w = await mountLab()
    await w
      .findAll('button')
      .find((item) => item.text().includes('修复登录'))!
      .trigger('click')
    await flushPromises()
    await nextTick()
    expect(w.find('iframe').exists()).toBe(false)
    expect(w.get('[role="status"]').text()).toContain('此客户端录制采集自旧版接口（/api/v1/*）')
    expect(w.get('[role="status"]').text()).toContain(
      '当前回放画布已切换至原生接口；仍可在左侧时间线和右侧原始数据栏查看完整事件与服务端'
    )
    expect(w.findAll('[data-source="client"]').length).toBeGreaterThan(0)
    expect(w.findAll('[data-source="server"]').length).toBeGreaterThan(0)
    await w.get('[data-source="server"]').trigger('click')
    expect(w.get('[data-testid="own-time"]').text()).toBe('2026-10-07T11:00:00.050Z')
  })

  it('a server call has no frame; its events are on the timeline', async () => {
    listed = { items: [summary('r1', { source: 'server' })] }
    const w = await mountLab()
    await w.get('.recording-row').trigger('click')
    await flushPromises()
    expect(w.find('iframe').exists()).toBe(false)
    expect(w.get('.placeholder').text()).toContain('服务端调用没有画面')
    expect(w.findAll('.timeline-row').length).toBe(serverEvents().length)
    // Nothing else is looked up for a server call.
    expect(listCalls()).toHaveLength(1)
  })

  it('a recording opened while the previous frame still reports takes none of its events', async () => {
    let bundle: (value: unknown) => void = () => {}
    const get = api.get.getMockImplementation()!
    api.get.mockImplementation((url: string, config?: unknown) =>
      url === `${RECORDINGS}/turn-1/bundle`
        ? new Promise((resolve) => (bundle = resolve))
        : get(url, config)
    )
    // The dev Lab: the scenario frame is playing when a stored turn is opened.
    const w = await mountLab(false)
    const old = frame(w)
    await w.get('form.filters').trigger('submit')
    await flushPromises()
    await w.get('.recording-row').trigger('click')
    await flushPromises()
    await old.send({ type: 'experience:fixture-event', event: event({ id: 'scenario-1' }) })
    bundle(await get(`${RECORDINGS}/turn-1/bundle`))
    await flushPromises()
    await nextTick()
    const replay = frame(w)
    await replay.send({ type: 'experience:loaded' })
    const ids = (
      replay.of('experience:init')[0]?.bundle as { events: RecordingEvent[] }
    ).events.map((item) => item.id)
    expect(ids).not.toContain('scenario-1')
    expect(ids[0]).toBe('c1')
  })

  it('lists requests the recording lacks without an error, and forgets them on restart', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    for (const key of ['GET /api/health', 'GET /api/a', 'POST /api/b', 'GET /api/c'])
      await replay.send({ type: 'experience:unrecorded', key })
    expect(w.text()).toContain('录制里没有这些请求')
    expect(w.text()).toContain('写入按成功应答')
    expect(w.text()).toContain('GET /api/health，GET /api/a，POST /api/b 等 4 个')
    expect(w.find('[role="alert"]').exists()).toBe(false)
    await button(w, '重播').trigger('click')
    await flushPromises()
    expect(w.text()).not.toContain('录制里没有这些请求')
  })

  it('stops the frame clock at the end of the recording', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    await replay.send({ type: 'experience:loaded' })
    // Opened, it plays as soon as the frame is ready.
    await replay.send({ type: 'experience:ready' })
    expect(replay.of('experience:control').at(-1)).toMatchObject({ paused: false })
    // The last event is at 0.9 s on the client axis; the end is 1.2 s after it.
    await replay.send({ type: 'experience:position', elapsed: 2000 })
    expect(replay.of('experience:control')).toHaveLength(1)
    await replay.send({ type: 'experience:position', elapsed: 2200 })
    expect(replay.of('experience:control').at(-1)).toMatchObject({ paused: true })
    expect(w.findAll('button').some((item) => item.text() === '播放')).toBe(true)
    expect(w.get('.lab-toolbar output').text()).toBe('2.10 / 2.10s')
  })

  it('an error the frame reports pauses playback and is shown', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    await replay.send({ type: 'experience:error', message: '回放与录制不一致：x' })
    expect(w.get('[role="alert"]').text()).toBe('回放与录制不一致：x')
    expect(replay.of('experience:control').at(-1)).toMatchObject({ paused: true })
  })

  it('steps across very large recordings without overflowing the call stack', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    await replay.send({ type: 'experience:loaded' })
    await replay.send({ type: 'experience:ready' })
    const largeStages = Array.from({ length: 150_000 }, (_, i) => ({
      at: 500 + i,
      label: `s-${i}`,
    }))
    await replay.send({ type: 'experience:stages', stages: largeStages })
    await replay.send({ type: 'experience:position', elapsed: 499 })

    await button(w, '下一事件').trigger('click')
    const last = replay.of('experience:control').at(-1)
    expect(last).toMatchObject({ paused: true })
    expect((last as { step?: number })?.step).toBeCloseTo(1.01, 2)
  })
})

describe('locating', () => {
  it('a clicked timeline row locates its message in the replay', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    await rowByLabel(w, 'TEXT_MESSAGE_CONTENT').trigger('click')
    expect(replay.of('experience:locate')).toEqual([
      { type: 'experience:locate', messageIds: ['m1'], toolCallIds: [] },
    ])
    // Rows of the same message and model call light up on both ends.
    const related = w
      .findAll('.timeline-row.is-related')
      .map((row) => row.attributes('data-source'))
    expect(related).toContain('server')
    expect(related).toContain('client')
  })

  it('a clicked chat message selects its timeline row without bouncing back', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    await replay.send({ type: 'experience:message', id: 'm1:tc:tc1' })
    expect(w.get('.timeline-row.is-selected').attributes('data-source')).toBe('client')
    expect(w.get('.call[aria-pressed="true"]').text()).toContain('glm-5')
    expect(replay.of('experience:locate')).toEqual([])
    await replay.send({ type: 'experience:message', id: 'not-recorded' })
    expect(w.get('.lab-notice').text()).toContain('时间线里没有该消息的事件')
  })

  it('a model call locates its first event and everything it rendered', async () => {
    const w = await mountLab()
    const replay = await openTurn(w)
    const call = w.findAll('.call').find((item) => item.text().includes('glm-5'))
    await call!.trigger('click')
    expect(replay.of('experience:locate')).toEqual([
      { type: 'experience:locate', messageIds: ['m1'], toolCallIds: ['tc1'] },
    ])
    expect(w.get('.timeline-row.is-selected').attributes('data-source')).toBe('server')
    await replay.send({ type: 'experience:located', found: false })
    expect(w.get('.lab-notice').text()).toContain('回放画面里还没有这条消息')
  })

  it('shows each end’s real time separately, never converted', async () => {
    const w = await mountLab()
    await openTurn(w)
    const call = w.findAll('.call').find((item) => item.text().includes('glm-5'))
    await call!.trigger('click')
    const labels = w.findAll('.times dt').map((item) => item.text())
    expect(labels).toContain('服务端真实时间')
    expect(labels).toContain('客户端真实时间')
    // The server's own clock (an hour ahead) and the client's own clock.
    expect(w.get('[data-testid="own-time"]').text()).toBe('2026-10-07T11:00:00.060Z')
    expect(w.get('[data-testid="other-time"]').text()).toBe('2026-10-07T10:00:01.500Z')
  })
})

describe('export and annotation', () => {
  it('export downloads the stored bundle; nothing to export before a turn is picked', async () => {
    const hrefs: string[] = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
      this: HTMLAnchorElement
    ) {
      hrefs.push(this.getAttribute('href') ?? '')
    })
    const w = await mountLab()
    expect(button(w, '导出').attributes('disabled')).toBeDefined()
    await openTurn(w)
    await button(w, '导出').trigger('click')
    expect(hrefs).toEqual([`${RECORDINGS}/turn-1/bundle?download=1`])
  })

  it('saves name, notes and the regression flag of the opened recording', async () => {
    const w = await mountLab()
    await openTurn(w)
    await w.get('[aria-label="案例名称"]').setValue('登录卡住')
    await w.get('[aria-label="问题与分析记录"]').setValue('流式中断')
    await w.get('.annotation input[type=checkbox]').setValue(true)
    await button(w, '保存标注').trigger('click')
    await flushPromises()
    expect(api.patch).toHaveBeenCalledWith(`${RECORDINGS}/turn-1`, {
      name: '登录卡住',
      notes: '流式中断',
      regression: true,
    })
  })
})
