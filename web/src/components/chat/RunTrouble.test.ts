import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setLocalePreference } from '@/shared/i18n'
import RunTrouble from './RunTrouble.vue'
import TroubleAttempts from './TroubleAttempts.vue'
import type { RunTrouble as Trouble, RunTroubleAttempt } from '@/features/chat/types'
import type { RouteHop } from '@/features/provider/types'

// A reply's trouble line: what the run went through on its request path, the
// newest error, and what the user can do about it.

const T0 = new Date('2026-01-01T10:00:00').getTime()
const attempt = (i: number, channel = 'A'): RunTroubleAttempt => ({
  at: T0 + i * 1000,
  channel,
  error: `错误 ${i}`,
})
const trouble = (overrides: Partial<Trouble> = {}): Trouble => ({
  state: 'stopped',
  channel: 'A',
  attempts: [attempt(0)],
  ...overrides,
})
const hops: RouteHop[] = [
  { providerId: 'pa', providerName: 'A', executionMode: 'server', available: true },
  { providerId: 'pb', providerName: 'B', executionMode: 'server', available: true },
]

let wrapper: VueWrapper | undefined
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

function mountLine(
  t: Trouble,
  props: { actionable?: boolean; channels?: () => Promise<RouteHop[]> } = {}
) {
  wrapper = mount(RunTrouble, {
    props: {
      trouble: t,
      actionable: true,
      channels: () => Promise.resolve(hops),
      ...props,
    },
  })
  return wrapper
}

// The title shows the newest phrase (an older one may still be fading out).
const title = (w: VueWrapper) => w.get('[data-run-trouble] > div').text()
// Errors outside a closed (inert) fold are the ones on screen.
const shownErrors = (w: VueWrapper) =>
  w
    .findAll('.text-danger-ink')
    .filter((row) => !row.element.closest('[inert]'))
    .map((row) => row.text().replace(/^\d\d:\d\d:\d\d/, ''))
const chevron = (w: VueWrapper) => w.find('button[aria-expanded]')
// An attempt's error is a button too (a click opens it in full); the line's actions are the rest.
const actions = (w: VueWrapper) => {
  const attempts = w.findAllComponents(TroubleAttempts).map((a) => a.element)
  return w.findAll('button').filter((b) => !attempts.some((a) => a.contains(b.element)))
}
const buttons = (w: VueWrapper) =>
  actions(w)
    .filter((b) => b.attributes('aria-expanded') === undefined || b.text().includes('指定渠道'))
    .map((b) => b.text())

describe('titles', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(T0)
  })
  afterEach(() => vi.useRealTimers())

  it('retrying: the retry, the retries, and the seconds to the next one', async () => {
    const w = mountLine(trouble({ state: 'retrying', retry: 2, maxRetries: 10, nextAt: T0 + 3000 }))
    expect(title(w)).toContain('请求失败，重试中 2/10')
    expect(title(w)).toContain('· 3s')
    await vi.advanceTimersByTimeAsync(1000)
    expect(title(w)).toContain('· 2s')
  })

  it('retrying with a call under way: no countdown', () => {
    const w = mountLine(trouble({ state: 'retrying', retry: 1, maxRetries: 10 }))
    expect(title(w)).toContain('请求失败，重试中 1/10')
    expect(title(w)).not.toMatch(/\ds/)
  })

  it('once the wait is over the retry runs: the countdown goes, and stops ticking', async () => {
    const w = mountLine(trouble({ state: 'retrying', retry: 2, maxRetries: 10, nextAt: T0 + 1500 }))
    expect(title(w)).toContain('· 2s')
    await vi.advanceTimersByTimeAsync(1000)
    expect(title(w)).toContain('· 1s')
    await vi.advanceTimersByTimeAsync(1000)
    expect(title(w)).toContain('请求失败，重试中 2/10')
    expect(title(w)).not.toMatch(/\ds/)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('a wait already over when it shows: no countdown, no ticking', () => {
    const w = mountLine(trouble({ state: 'retrying', retry: 2, maxRetries: 10, nextAt: T0 - 1 }))
    expect(title(w)).not.toMatch(/\ds/)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('switched: from the channel left to the one in use', () => {
    const w = mountLine(trouble({ state: 'switched', from: 'A', channel: 'B' }))
    expect(title(w)).toContain('已从 A 切换到 B')
  })

  it('recovered: after how many retries', () => {
    const w = mountLine(trouble({ state: 'recovered', attempts: [attempt(0), attempt(1)] }))
    expect(title(w)).toContain('2 次重试后恢复')
  })

  it('waiting for the computer: no retries, no countdown', () => {
    const w = mountLine(trouble({ state: 'retrying', machine: 'waiting', attempts: [] }))
    expect(title(w)).toContain('电脑连接中断，等待重连')
    expect(title(w)).not.toMatch(/\ds|\d\/\d/)
    expect(chevron(w).exists()).toBe(false)
    expect(shownErrors(w)).toEqual([])
  })

  it('the computer back, the request sent again', () => {
    const w = mountLine(trouble({ state: 'retrying', machine: 'reconnected', attempts: [] }))
    expect(title(w)).toContain('电脑已重连，正在重试')
  })

  it('recovered from the computer dropping: says so, nothing to open', () => {
    const w = mountLine(trouble({ state: 'recovered', machine: 'reconnected', attempts: [] }))
    expect(title(w)).toContain('电脑连接中断后已恢复')
    expect(chevron(w).exists()).toBe(false)
  })

  it('recovered with failed calls before: after how many retries', () => {
    const w = mountLine(trouble({ state: 'recovered', machine: 'reconnected' }))
    expect(title(w)).toContain('1 次重试后恢复')
  })

  it('stopped on its channel, waiting for the user to switch: the channel that failed', () => {
    const w = mountLine(trouble({ stop: 'channel_failed' }))
    expect(title(w)).toContain('A 请求失败')
    expect(title(w)).not.toContain('本轮已停止')
  })

  it('stopped with no channel left: every channel of the model failed', () => {
    const w = mountLine(trouble({ stop: 'all_channels_failed' }))
    expect(title(w)).toContain('当前模型所有渠道请求失败，本轮已停止')
  })

  it('stopped with no stop named: any other failure', () => {
    const w = mountLine(trouble())
    expect(title(w)).toContain('请求失败，本轮已停止')
    expect(title(w)).not.toContain('所有渠道')
  })

  it('what the run went through before does not name the stop', () => {
    const w = mountLine(trouble({ switchable: true, maxRetries: 10, retry: 10 }))
    expect(title(w)).toContain('请求失败，本轮已停止')
    expect(title(w)).not.toContain('所有渠道')
    expect(title(w)).not.toContain('A 请求失败')
  })
})

describe('the errors', () => {
  const three = [attempt(0), attempt(1), attempt(2)]

  it('folded: only the newest shows; the chevron shows all and folds back to one', async () => {
    const w = mountLine(trouble({ state: 'retrying', retry: 3, maxRetries: 10, attempts: three }))
    expect(shownErrors(w)).toEqual(['错误 2'])
    expect(chevron(w).attributes('aria-label')).toBe('展开报错')
    await chevron(w).trigger('click')
    expect(shownErrors(w)).toEqual(['错误 0', '错误 1', '错误 2'])
    expect(chevron(w).attributes('aria-label')).toBe('收起报错')
    await chevron(w).trigger('click')
    expect(shownErrors(w)).toEqual(['错误 2'])
  })

  it('a stopped run shows its newest error too', () => {
    const w = mountLine(trouble({ attempts: three }))
    expect(shownErrors(w)).toEqual(['错误 2'])
  })

  it('one error: no chevron while it shows', () => {
    const w = mountLine(trouble())
    expect(shownErrors(w)).toEqual(['错误 0'])
    expect(chevron(w).exists()).toBe(false)
  })

  it.each(['switched', 'recovered'] as const)(
    'settled (%s): fully folded, the chevron opens all of them',
    async (state) => {
      const w = mountLine(trouble({ state, from: 'A', channel: 'B', attempts: three }))
      expect(shownErrors(w)).toEqual([])
      await chevron(w).trigger('click')
      expect(shownErrors(w)).toEqual(['错误 0', '错误 1', '错误 2'])
    }
  )

  it('a new state starts folded again', async () => {
    const w = mountLine(trouble({ state: 'retrying', retry: 3, maxRetries: 10, attempts: three }))
    await chevron(w).trigger('click')
    await w.setProps({ trouble: trouble({ state: 'recovered', attempts: three }) })
    expect(shownErrors(w)).toEqual([])
  })

  it('channels head their errors once there is more than one', () => {
    const w = mountLine(
      trouble({
        state: 'switched',
        from: 'A',
        channel: 'B',
        attempts: [attempt(0), attempt(1, 'B')],
      })
    )
    const headings = w.findAll('li').filter((li) => !li.classes().includes('text-danger-ink'))
    expect(headings.map((h) => h.text())).toEqual(['A', 'B'])
  })
})

describe('buttons', () => {
  const retrying = (switchable: boolean) =>
    trouble({ state: 'retrying', retry: 1, maxRetries: 10, switchable })

  it('retrying and switchable: switch now, or pick a channel', () => {
    const w = mountLine(retrying(true))
    expect(buttons(w)).toEqual(['立即切换至下一渠道', '指定渠道'])
  })

  it('waiting for the computer and switchable: switch now, or pick a channel', () => {
    const w = mountLine(
      trouble({ state: 'retrying', machine: 'waiting', switchable: true, attempts: [] })
    )
    expect(buttons(w)).toEqual(['立即切换至下一渠道', '指定渠道'])
  })

  it('retrying with nowhere to switch: none', () => {
    expect(buttons(mountLine(retrying(false)))).toEqual([])
  })

  it('stopped on its channel: switch (first), retry this one, pick', () => {
    const w = mountLine(trouble({ stop: 'channel_failed' }))
    expect(buttons(w)).toEqual(['切换至下一渠道', '重试当前渠道', '指定渠道'])
    const primary = w.findAll('button').find((b) => b.text() === '切换至下一渠道')!
    expect(primary.classes()).toContain('bg-foreground')
  })

  it.each([['all_channels_failed' as const], [undefined]])(
    'other stopped runs (%s): continue (first) and the channel settings',
    (stop) => {
      const w = mountLine(trouble({ stop, switchable: true }))
      expect(buttons(w)).toEqual(['继续', '渠道设置'])
      const primary = w.findAll('button').find((b) => b.text() === '继续')!
      expect(primary.classes()).toContain('bg-foreground')
    }
  )

  it.each(['switched', 'recovered'] as const)('%s: none', (state) => {
    expect(buttons(mountLine(trouble({ state, from: 'A', channel: 'B' })))).toEqual([])
  })

  it('not the run the page can act on: none, in any state', () => {
    for (const t of [
      retrying(true),
      trouble({ stop: 'channel_failed' }),
      trouble({ stop: 'all_channels_failed' }),
      trouble(),
    ]) {
      const w = mountLine(t, { actionable: false })
      expect(buttons(w)).toEqual([])
      w.unmount()
    }
  })

  const click = async (w: VueWrapper, label: string) =>
    w
      .findAll('button')
      .find((b) => b.text() === label)!
      .trigger('click')

  it('each button asks for its action', async () => {
    const live = mountLine(retrying(true))
    await click(live, '立即切换至下一渠道')
    expect(live.emitted('action')).toEqual([['switch-now']])
    live.unmount()

    const manual = mountLine(trouble({ stop: 'channel_failed' }))
    await click(manual, '切换至下一渠道')
    await click(manual, '重试当前渠道')
    expect(manual.emitted('action')).toEqual([['switch-continue'], ['continue']])
    manual.unmount()

    const other = mountLine(trouble())
    await click(other, '继续')
    await click(other, '渠道设置')
    expect(other.emitted('action')).toEqual([['continue'], ['open-channels']])
  })

  it('a picked channel goes with the action of the state', async () => {
    for (const [t, action] of [
      [retrying(true), 'switch-now'],
      [trouble({ stop: 'channel_failed' }), 'switch-continue'],
    ] as const) {
      const w = mountLine(t)
      await click(w, '指定渠道')
      await flushPromises()
      await w
        .findAll('[role="option"]')
        .find((o) => o.text().startsWith('B'))!
        .trigger('click')
      expect(w.emitted('action')).toEqual([[action, 'pb']])
      w.unmount()
    }
  })
})

describe('the channel list', () => {
  const retrying = () => trouble({ state: 'retrying', retry: 1, maxRetries: 10, switchable: true })
  const options = () => [...document.body.querySelectorAll('[role="option"]')]
  const open = async (w: VueWrapper) => {
    await w
      .findAll('button')
      .find((b) => b.text() === '指定渠道')!
      .trigger('click')
    await flushPromises()
  }

  it.each([
    ['recovered', trouble({ state: 'recovered' })],
    ['switched', trouble({ state: 'switched', from: 'A', channel: 'B' })],
    ['stopped with no stop named', trouble()],
  ])(
    'closes once the line stops offering it (%s), and a late pick asks for nothing',
    async (_, next) => {
      const w = mount(RunTrouble, {
        attachTo: document.body,
        props: { trouble: retrying(), actionable: true, channels: () => Promise.resolve(hops) },
      })
      wrapper = w
      await open(w)
      const late = options().find((o) => o.textContent?.startsWith('B')) as HTMLElement
      expect(late).toBeTruthy()
      await w.setProps({ trouble: next })
      await flushPromises()
      expect(options()).toEqual([])
      late.click()
      expect(w.emitted('action')).toBeUndefined()
    }
  )

  it('closes once the page can no longer act on the line', async () => {
    const w = mount(RunTrouble, {
      attachTo: document.body,
      props: { trouble: retrying(), actionable: true, channels: () => Promise.resolve(hops) },
    })
    wrapper = w
    await open(w)
    expect(options()).not.toEqual([])
    await w.setProps({ actionable: false })
    await flushPromises()
    expect(options()).toEqual([])
  })

  it('stays open while the line still offers it: retrying, then waiting for the user', async () => {
    const w = mount(RunTrouble, {
      attachTo: document.body,
      props: { trouble: retrying(), actionable: true, channels: () => Promise.resolve(hops) },
    })
    wrapper = w
    await open(w)
    await w.setProps({ trouble: trouble({ stop: 'channel_failed' }) })
    await flushPromises()
    const b = options().find((o) => o.textContent?.startsWith('B')) as HTMLElement
    b.click()
    expect(w.emitted('action')).toEqual([['switch-continue', 'pb']])
  })
})

describe('English locale rendering', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('renders localized English trouble status and server failure text', () => {
    setLocalePreference('en')
    const w = mountLine(
      trouble({
        state: 'stopped',
        stop: 'all_channels_failed',
        attempts: [
          {
            at: T0,
            channel: 'A',
            error: '该渠道余额已用完',
          },
        ],
      })
    )
    expect(title(w)).toContain('All channels failed for this model; turn stopped')
    expect(shownErrors(w)).toEqual(['Channel balance exhausted'])
  })
})
