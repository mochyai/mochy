import { test, expect, type Page } from './fixtures/cdp'
import { gate, installAgentApi } from './fixtures/agent-api'
import {
  branchMessages,
  nativeAssistantRow,
  nativeToolRow,
  nativeUserRow,
} from './fixtures/entries'

// With 停顿提示 on, waiting dots trail the reply only while the connected stream
// shows nothing new and something is still to come: never while text types out or
// a round is still open, never once the final reply is out, gone the moment output
// resumes. Events follow the backend: TEXT_MESSAGE_END closes a round after its
// tool calls.

type Step = { wait: number; event: Record<string, unknown> }
const text = (delta: string) => ({ type: 'TEXT_MESSAGE_CONTENT', messageId: 'm1', delta })
const run = { threadId: 'tree_tree-a', runId: 'run-stall' }
const call = (id: string, parent: string, cmd: string): Step[] => [
  {
    wait: 0,
    event: {
      type: 'TOOL_CALL_START',
      toolCallId: id,
      toolCallName: 'exec_command',
      parentMessageId: parent,
    },
  },
  { wait: 30, event: { type: 'TOOL_CALL_ARGS', toolCallId: id, delta: JSON.stringify({ cmd }) } },
  { wait: 30, event: { type: 'TOOL_CALL_END', toolCallId: id } },
]
const result = (id: string, content: string): Step => ({
  wait: 300,
  event: { type: 'TOOL_CALL_RESULT', toolCallId: id, messageId: `r-${id}`, content },
})
const script: Step[] = [
  { wait: 0, event: { type: 'RUN_STARTED', ...run, sessionId: 'tree-a', mode: 'agent' } },
  { wait: 50, event: { type: 'TEXT_MESSAGE_START', messageId: 'm1', role: 'assistant' } },
  ...Array.from({ length: 30 }, (_, i) => ({ wait: 60, event: text(`token${i} `) })),
  // The model thinks before its tool call: the round is still open, its cursor speaks.
  { wait: 2500, event: { type: '__MARK', name: 'pauseOver' } },
  ...call('c1', 'm1', 'pwd'),
  { wait: 0, event: { type: 'TEXT_MESSAGE_END', messageId: 'm1' } },
  result('c1', '/workspace'),
  // Gap 1: the next round is slow. It opens with a tool.
  { wait: 2500, event: { type: '__MARK', name: 'round2' } },
  ...call('c2', 'm2', 'ls'),
  result('c2', 'README.md'),
  // Gap 2: the next round is slow again. It is the final reply.
  { wait: 2500, event: { type: 'TEXT_MESSAGE_START', messageId: 'm3', role: 'assistant' } },
  { wait: 0, event: { type: 'TEXT_MESSAGE_CONTENT', messageId: 'm3', delta: 'Done.' } },
  { wait: 0, event: { type: 'TEXT_MESSAGE_END', messageId: 'm3' } },
  // The run's bookkeeping after its last round: no dots for it.
  { wait: 2200, event: { type: 'RUN_FINISHED', ...run } },
]

const ts = '2026-09-24T00:00:00Z'
const agent = { model: 'model-a', mode: 'agent', createdAt: ts }
const before = [
  nativeUserRow('tree-a', 10, 'Question tree-a', { parentNo: 0, createdAt: ts }),
  nativeAssistantRow('tree-a', 11, 'Answer tree-a', { parentNo: 10, ...agent }),
]
const fn = (id: string, cmd: string) => ({
  t: 'tool_call' as const,
  call: id,
  name: 'exec_command',
  args: JSON.stringify({ cmd }),
})
// What the session holds once the run is over: the page reloads it then.
const after = [
  ...before,
  nativeUserRow('tree-a', 12, 'go', { parentNo: 11, createdAt: ts }),
  nativeAssistantRow('tree-a', 13, '', {
    parentNo: 12,
    id: 'm1',
    ...agent,
    parts: [
      { t: 'text', text: Array.from({ length: 30 }, (_, i) => `token${i} `).join('') },
      fn('c1', 'pwd'),
    ],
  }),
  nativeToolRow('tree-a', 14, 'c1', '/workspace', { parentNo: 13, createdAt: ts }),
  nativeAssistantRow('tree-a', 15, '', {
    parentNo: 14,
    id: 'm2',
    ...agent,
    parts: [fn('c2', 'ls')],
  }),
  nativeToolRow('tree-a', 16, 'c2', 'README.md', { parentNo: 15, createdAt: ts }),
  nativeAssistantRow('tree-a', 17, 'Done.', { parentNo: 16, id: 'm3', ...agent }),
]

async function open(page: Page) {
  await installAgentApi(page)
  let over = false
  const resume = gate()
  const finish = gate()
  await page.exposeFunction('__resume', () => resume.promise)
  await page.exposeFunction('__runOver', async () => {
    await finish.promise
    over = true
  })
  await page.route(/\/api\/branches\/tree-a\/messages(?:\?|$)/, (route) => {
    if (route.request().method() === 'POST') {
      return route.fulfill({
        status: 202,
        json: {
          run: 'run-stall',
          exec: 'exec-stall',
          tree: 'tree_tree-a',
          branch: 'tree-a',
          queued: false,
        },
      })
    }
    return route.fulfill({ json: branchMessages('tree-a', 'tree_tree-a', over ? after : before) })
  })
  await page.addInitScript((steps: Step[]) => {
    localStorage.setItem('eino_flow_ui:v1:stall_indicator', 'true')
    // Per frame: is the pill on screen, has the tool's row appeared, and the
    // geometry of the pill and of each next reply's bubble once it mounts.
    const log: { at: number; shown: boolean }[] = []
    const w = window as unknown as {
      __resume: () => Promise<void>
      __runOver: () => Promise<void>
      __streams: number
      __pill: typeof log
      __toolShownAt?: number
      __opened: Record<string, Handoff>
    }
    w.__streams = 0
    w.__pill = log
    w.__opened = {}
    const box = (el: Element): Box => {
      const r = el.getBoundingClientRect()
      return { x: r.left, y: r.top, w: r.width, h: r.height }
    }
    const toolHeight = (name: string) =>
      document
        .querySelector(`[data-tool-ids="${name === 'tool' ? 'c1' : 'c2'}"]`)!
        .getBoundingClientRect().height
    const bubbleOf = (selector: string) =>
      document.querySelector(selector)?.closest('.ai-bubble') ?? null
    const watched: Record<string, string> = {
      tool: '[data-tool-ids="c2"]',
      text: '[data-message-id="m3"]',
    }
    const reply = (name: string) =>
      name === 'text'
        ? document.querySelector(watched.text!)?.querySelector('.ai-bubble')
        : bubbleOf(watched.tool!)
    // The tool above folds between paints. Read the absolute positions on
    // either side of the same DOM update, whichever row Vue patches first.
    let replacing = false
    const handoff = () => {
      if (replacing) return
      const dots =
        document
          .querySelector('[data-stall-indicator] [data-waiting-indicator]')
          ?.closest('.stall-pill, .ai-bubble') ?? null
      if (!dots) return
      replacing = true
      const name = w.__toolShownAt === undefined ? 'tool' : 'text'
      const pill = box(dots)
      queueMicrotask(() => {
        const openingY = box(reply(name)!).y
        w.__opened[name] = { pill, openingY, height: toolHeight(name), fold: 0, frames: [] }
        replacing = false
      })
    }
    const { insertBefore, removeChild } = Node.prototype
    Node.prototype.insertBefore = function <T extends Node>(child: T, ref: Node | null): T {
      if (this.isConnected && child instanceof Element && child.hasAttribute('data-message-id'))
        handoff()
      return insertBefore.call(this, child, ref) as T
    }
    Node.prototype.removeChild = function <T extends Node>(child: T): T {
      if (child instanceof Element && child.hasAttribute('data-stall-indicator')) handoff()
      return removeChild.call(this, child) as T
    }
    const sample = () => {
      const now = performance.now()
      const pill = document.querySelector('[data-stall-indicator]')
      const shown = !!pill
      if (log.at(-1)?.shown !== shown) log.push({ at: now, shown })
      if (w.__toolShownAt === undefined && document.querySelector(watched.tool!))
        w.__toolShownAt = now
      for (const [name, step] of Object.entries(w.__opened)) {
        const bubble = reply(name)
        if (!bubble || step.frames.length >= 40) continue
        if (!step.frames.length) step.fold = Math.max(0, step.height - toolHeight(name))
        step.frames.push(box(bubble))
      }
    }
    // Read each frame after it painted (rAF runs before layout and ResizeObserver
    // corrections; a task queued from it runs after the frame).
    const channel = new MessageChannel()
    channel.port1.onmessage = sample
    const tick = () => {
      channel.port2.postMessage(0)
      requestAnimationFrame(tick)
    }
    requestAnimationFrame(tick)
    const realFetch = window.fetch.bind(window)
    window.fetch = (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      const parsed = new URL(url, location.href)
      if (
        parsed.pathname !== '/api/branches/tree-a/events' ||
        parsed.searchParams.get('run') !== 'run-stall'
      )
        return realFetch(input, init)
      w.__streams++
      const encoder = new TextEncoder()
      const body = new ReadableStream<Uint8Array>({
        async start(controller) {
          for (const step of steps) {
            await new Promise((resolve) => setTimeout(resolve, step.wait))
            if (step.event.type === '__MARK') {
              ;(window as unknown as Record<string, number>)[`__${step.event.name}`] =
                performance.now()
              continue
            }
            // Leave the original reader pending with no bytes, not even a heartbeat.
            if (step.event.type === 'TEXT_MESSAGE_START' && step.event.messageId === 'm3')
              await w.__resume()
            if (step.event.type === 'RUN_FINISHED') await w.__runOver()
            controller.enqueue(encoder.encode(`data: ${JSON.stringify(step.event)}\n\n`))
          }
          controller.close()
        },
      })
      return Promise.resolve(
        new Response(body, { headers: { 'Content-Type': 'text/event-stream' } })
      )
    }
  }, script)
  await page.goto('/chat/c/tree-a')
  await expect(page.getByTestId('responder')).toBeVisible()
  return { resume: resume.release, finish: finish.release }
}

type Box = { x: number; y: number; w: number; h: number }
type Handoff = { pill: Box; openingY: number; height: number; fold: number; frames: Box[] }
const pillLog = (page: Page) =>
  page.evaluate(() => {
    const w = window as unknown as {
      __pill: { at: number; shown: boolean }[]
      __streams: number
      __pauseOver: number
      __round2: number
      __toolShownAt: number
      __opened: Record<string, Handoff>
    }
    return {
      streams: w.__streams,
      log: w.__pill,
      pauseOver: w.__pauseOver,
      round2: w.__round2,
      toolShownAt: w.__toolShownAt,
      opened: w.__opened,
    }
  })

test('dots fill the silent gaps of a connected run and nothing else', async ({ page }) => {
  const { resume, finish } = await open(page)
  await page.getByRole('textbox', { name: '消息', exact: true }).fill('go')
  await page.getByRole('button', { name: '发送消息', exact: true }).click()

  const pill = page.locator('[data-stall-indicator]')
  // Gap 1 (after the first tool's result) and gap 2 (after the second's).
  await expect(pill).toHaveCount(1, { timeout: 9000 })
  await expect(pill.locator('[role="status"]')).toHaveAttribute('aria-label', '正在生成')
  // The pill shows its three dots, not an empty bubble.
  const dots = await pill.locator('[role="status"] span').evaluateAll((spans) =>
    spans.map((span) => {
      const { width, height } = span.getBoundingClientRect()
      return { width, height }
    })
  )
  expect(dots).toHaveLength(3)
  for (const dot of dots) {
    expect(dot.width).toBeGreaterThan(0)
    expect(dot.height).toBeGreaterThan(0)
  }
  await expect(pill).toHaveCount(0, { timeout: 4000 })
  await expect(pill).toHaveCount(1, { timeout: 4000 })
  await expect(page.locator('[data-message-id] [data-stall-indicator]')).toHaveCount(1)
  const stop = page.getByRole('button', { name: '停止生成', exact: true })
  const stopped = page.getByText(/本轮已停止|本轮运行已中断|本轮运行失败/)
  const replies = page.locator('[data-message-text]').filter({ hasText: /token|Done\./ })
  const prefix = Array.from({ length: 30 }, (_, i) => `token${i}`).join(' ')
  await expect(page.locator('[data-tool-ids="c2"]')).toBeVisible()
  await expect(replies).toHaveText([prefix])
  await expect(stop).toBeVisible()
  await expect(stopped).toHaveCount(0)
  resume()
  // The final reply arrives; the run is still closing for 2s, and no dots follow it.
  await expect(
    page.locator('[data-keyboard-content]').getByText('Done.', { exact: true })
  ).toBeVisible({ timeout: 6000 })
  // Check the stream before the history response can repair missing or doubled text.
  await expect(replies).toHaveText([prefix, 'Done.'])
  await expect(stop).toBeVisible()
  const history = page.waitForResponse(
    (response) =>
      response.request().method() === 'GET' &&
      new URL(response.url()).pathname === '/api/branches/tree-a/messages'
  )
  finish()
  await expect(stop).toBeHidden()
  expect((await history).ok()).toBe(true)
  await expect(stopped).toHaveCount(0)
  await expect(replies).toHaveText([prefix, 'Done.'])
  await expect(pill).toHaveCount(0)

  const { log, streams, pauseOver, round2, toolShownAt, opened } = await pillLog(page)
  expect(streams).toBe(1)
  const shownAt = log.filter((entry) => entry.shown).map((entry) => entry.at)
  // Exactly the two gaps: not while the first round's text paused before its tool,
  // not while the final reply's run closed.
  expect(shownAt).toHaveLength(2)
  expect(shownAt[0]!).toBeGreaterThan(pauseOver)
  expect(shownAt[0]!).toBeLessThan(round2)
  // It gave way in the frame the next round's tool row appeared (same frames sampled).
  const hiddenAt = log.filter((entry) => !entry.shown).map((entry) => entry.at)
  expect(hiddenAt.find((at) => at > shownAt[0]!)).toBe(toolShownAt)

  // Each next reply opens from the dots: its first frame is the pill, then it grows
  // to its own size over several frames instead of appearing at it.
  for (const name of ['tool', 'text']) {
    const { pill, openingY, fold, frames } = opened[name]!
    const first = frames[0]!
    const widest = Math.max(...frames.map((f) => f.w))
    expect(Math.abs(first.x - pill.x), `${name} x`).toBeLessThanOrEqual(1)
    expect(Math.abs(openingY - pill.y), `${name} y`).toBeLessThanOrEqual(1)
    // Before the first paint only the measured collapse above may move the row.
    expect(Math.abs(first.y - (pill.y - fold)), `${name} painted y`).toBeLessThanOrEqual(1)
    expect(Math.abs(first.w - pill.w), `${name} w`).toBeLessThanOrEqual(1)
    expect(Math.abs(first.h - pill.h), `${name} h`).toBeLessThanOrEqual(1)
    expect(widest, `${name} grows`).toBeGreaterThan(pill.w + 20)
    const growing = frames.filter((f) => f.w > pill.w + 1 && f.w < widest - 1)
    // A frame between the dots and full size: it grew, it did not jump (a loaded
    // machine drops frames from the 220ms morph, so one is all a run can promise).
    expect(growing.length, `${name} in-between frames`).toBeGreaterThanOrEqual(1)
  }
})
