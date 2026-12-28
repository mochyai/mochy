import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { nextTick } from 'vue'
import MotionTimeline from './MotionTimeline.vue'
import type { TimelineMark, TimelineRow } from './timeline'
import { event } from './fixtures'

// Requirements under test: the merged timeline renders only what is on
// screen however long the recording is, asks for further pages at its end,
// shows each event's own end and own wall clock, and is the click source and
// scroll target of two-way locate.
// Positions no recorded row stands for (a run not replayed, a stall's
// unreached point) are marked in axis order without shifting row indexes.

const ROW = 34
let viewport = 340
beforeEach(() => {
  viewport = 340
  // jsdom has no layout: the virtualizer reads the viewport through offsetHeight.
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
    configurable: true,
    get(this: HTMLElement) {
      return this.classList?.contains('timeline') ? viewport : 0
    },
  })
  HTMLElement.prototype.scrollTo = function (this: HTMLElement, opts?: ScrollToOptions | number) {
    this.scrollTop = typeof opts === 'object' ? (opts.top ?? 0) : 0
    this.dispatchEvent(new Event('scroll'))
  } as HTMLElement['scrollTo']
})
let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  delete (HTMLElement.prototype as { offsetHeight?: number }).offsetHeight
  delete (HTMLElement.prototype as { scrollTo?: unknown }).scrollTo
})

const rows = (count: number): TimelineRow[] =>
  Array.from({ length: count }, (_, index) => {
    const source = index % 2 ? 'server' : 'client'
    return {
      key: `k${index}`,
      lane: source,
      event: event({
        id: `e${index}`,
        source,
        // The server's wall clock runs an hour ahead: shown as is.
        at: new Date(Date.UTC(2026, 9, 7, 10 + (index % 2), 0, 0, index)).toISOString(),
      }),
      at: index * 10,
      label: `row ${index}`,
      callId: index === 3 || index === 6 ? 'llm1' : undefined,
      messageIds: index === 2 ? ['m1'] : [],
      toolCallIds: [],
    }
  })
async function render(count: number, props: Record<string, unknown> = {}) {
  wrapper = mount(MotionTimeline, {
    props: { rows: rows(count), ...props },
    attachTo: document.body,
  })
  await nextTick()
  await nextTick()
  return wrapper
}
const labels = (w: VueWrapper) => w.findAll('.label').map((item) => item.text())
const scroll = async (w: VueWrapper, top: number) => {
  const element = w.get('.timeline').element as HTMLElement
  element.scrollTop = top
  await w.get('.timeline').trigger('scroll')
  await nextTick()
}

describe('MotionTimeline', () => {
  it('mounts only the rows near the viewport of a 5000-row recording', async () => {
    const w = await render(5000)
    const mounted = w.findAll('.timeline-row').length
    expect(mounted).toBeGreaterThanOrEqual(viewport / ROW)
    expect(mounted).toBeLessThan(30)
    expect(labels(w)[0]).toBe('row 0')
    await scroll(w, 3000 * ROW)
    expect(labels(w)).toContain('row 3000')
    expect(labels(w)).not.toContain('row 0')
    expect(w.findAll('.timeline-row').length).toBeLessThan(40)
  })

  it('shows each event on its own end with its own wall clock', async () => {
    const w = await render(2)
    const [client, server] = w.findAll('.timeline-row')
    expect(client?.find('.source').text()).toBe('客户端')
    expect(server?.find('.source').text()).toBe('服务端')
    expect(client?.find('.wall').attributes('datetime')).toBe('2026-10-07T10:00:00.000Z')
    expect(server?.find('.wall').attributes('datetime')).toBe('2026-10-07T11:00:00.001Z')
    expect(client?.find('.axis').text()).toBe('0.000')
    expect(server?.find('.axis').text()).toBe('0.010')
  })

  it('asks for further pages once the end is on screen, once per row count', async () => {
    const w = await render(200)
    expect(w.emitted('end')).toBeUndefined()
    await scroll(w, 200 * ROW - viewport)
    expect(w.emitted('end')).toHaveLength(1)
    await scroll(w, 200 * ROW - viewport - ROW)
    expect(w.emitted('end')).toHaveLength(1)
    await w.setProps({ rows: rows(300) })
    await scroll(w, 300 * ROW - viewport)
    expect(w.emitted('end')).toHaveLength(2)
  })

  it('a short timeline asks for more right away', async () => {
    const w = await render(3)
    expect(w.emitted('end')).toHaveLength(1)
  })

  it('a clicked row is selected; a double-click seeks to it', async () => {
    const w = await render(10)
    await w.findAll('.timeline-row')[3]?.trigger('click')
    expect(w.emitted('select')?.[0]?.[1]).toBe(3)
    expect((w.emitted('select')?.[0]?.[0] as TimelineRow).key).toBe('k3')
    await w.findAll('.timeline-row')[4]?.trigger('dblclick')
    expect(w.emitted('seek')?.[0]).toEqual([40])
  })

  it('marks the selected row, rows of the same call and the playback row', async () => {
    const w = await render(10, {
      selected: 'k3',
      focus: { callId: 'llm1', messageIds: ['m1'], toolCallIds: [] },
      current: 5,
    })
    const classes = (index: number) => w.findAll('.timeline-row')[index]?.classes() ?? []
    expect(classes(3)).toContain('is-selected')
    expect(classes(3)).not.toContain('is-related')
    expect(classes(6)).toContain('is-related')
    expect(classes(2)).toContain('is-related')
    expect(classes(4)).not.toContain('is-related')
    expect(classes(5)).toContain('is-current')
  })

  it('scrolls a located row outside the window into view', async () => {
    const w = await render(5000)
    // The virtualizer clamps to scrollHeight - clientHeight, which jsdom reports as 0.
    Object.defineProperty(w.get('.timeline').element, 'scrollHeight', { value: 5000 * ROW })
    ;(w.vm as unknown as { scrollToIndex(index: number): void }).scrollToIndex(4000)
    await nextTick()
    await nextTick()
    expect(labels(w)).toContain('row 4000')
  })

  describe('marks', () => {
    const mark = (key: string, at: number, label: string, tone: TimelineMark['tone']) => ({
      key,
      at,
      label,
      tone,
    })
    const order = (w: VueWrapper) =>
      w.findAll('[role="listitem"]').map((item) => item.find('.label').text())

    it('sits before the first row at or after its position', async () => {
      const w = await render(5, {
        marks: [
          mark('d', 30, '回放停滞：未到达的录制点', 'difference'),
          mark('s', 15, '未回放：记忆抽取', 'skipped'),
        ],
      })
      expect(order(w)).toEqual([
        'row 0',
        'row 1',
        '未回放：记忆抽取',
        'row 2',
        '回放停滞：未到达的录制点',
        'row 3',
        'row 4',
      ])
      const skipped = w.findAll('.timeline-mark')[0]!
      expect(skipped.attributes('data-tone')).toBe('skipped')
      expect(skipped.find('.axis').text()).toBe('0.015')
    })

    it('after every loaded row when its position is beyond them', async () => {
      const w = await render(2, { marks: [mark('d', 999, 'later', 'difference')] })
      expect(order(w)).toEqual(['row 0', 'row 1', 'later'])
    })

    it('alone on an empty timeline', async () => {
      const w = await render(0, { marks: [mark('s', 0, '未回放：x', 'skipped')] })
      expect(order(w)).toEqual(['未回放：x'])
      expect(w.emitted('end')).toBeUndefined()
    })

    it('is not a row: no selection, and row indexes stay those of rows', async () => {
      const w = await render(4, {
        marks: [mark('s', 5, '未回放：x', 'skipped')],
        current: 1,
      })
      expect(w.find('.timeline-mark button').exists()).toBe(false)
      await w.get('.timeline-mark').trigger('click')
      expect(w.emitted('select')).toBeUndefined()
      const rowsShown = w.findAll('.timeline-row')
      expect(rowsShown[1]?.classes()).toContain('is-current')
      await rowsShown[1]?.trigger('click')
      expect(w.emitted('select')?.[0]?.[1]).toBe(1)
    })

    it('scrolls a mark or a row far down into view', async () => {
      const w = await render(5000, { marks: [mark('d', 45_000, 'stall here', 'difference')] })
      Object.defineProperty(w.get('.timeline').element, 'scrollHeight', { value: 5001 * ROW })
      const vm = w.vm as unknown as {
        scrollToMark(key: string): void
        scrollToIndex(index: number): void
      }
      vm.scrollToMark('d')
      await nextTick()
      await nextTick()
      expect(labels(w)).toContain('stall here')
      expect(labels(w)).toContain('row 4500')
      vm.scrollToIndex(4900)
      await nextTick()
      await nextTick()
      expect(labels(w)).toContain('row 4900')
    })
  })
})
