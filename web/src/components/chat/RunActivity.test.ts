import { mount } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import RunActivity from './RunActivity.vue'
import { WAITING_PHRASES } from './useRunActivity'

afterEach(() => vi.useRealTimers())
it('shows recovery visibly and clears it, preserving the run timer', async () => {
  vi.useFakeTimers()
  vi.setSystemTime(20000)
  const wrapper = mount(RunActivity, {
    props: {
      timing: { runId: 1, requestId: 1, conversationId: 'c', actorName: '助手', startedAt: 1000 },
      retryHint: '连接中断，正在重试',
    },
  })
  try {
    expect(wrapper.get('.run-activity-notice').text()).toBe('连接中断，正在重试')
    expect(wrapper.get('[role="status"]').text()).toContain('连接中断，正在重试')
    expect(wrapper.get('.run-activity-elapsed').text()).toBe('0:19')
    await vi.advanceTimersByTimeAsync(2000)
    await wrapper.setProps({ retryHint: '' })
    expect(wrapper.find('.run-activity-notice').exists()).toBe(false)
    expect(wrapper.get('[role="status"]').text()).toBe('')
    expect(wrapper.get('.run-activity-elapsed').text()).toBe('0:21')
  } finally {
    wrapper.unmount()
  }
})

it('uses the Agent symbol and keeps text visible through completion and the next run', async () => {
  vi.useFakeTimers()
  vi.setSystemTime(20000)
  const wrapper = mount(RunActivity, {
    props: {
      timing: {
        runId: 1,
        requestId: 1,
        conversationId: 'c',
        actorName: '代码助手',
        startedAt: 1000,
        finishedAt: 12000,
      },
      retryHint: '',
    },
  })
  try {
    expect(wrapper.find('[data-agent-symbol="pill-bot"]').exists()).toBe(true)
    // Finished, but the server has not said how: the symbol rests.
    expect(wrapper.getComponent(AgentSymbol).props('state')).toBe('rest')
    expect(wrapper.get('.run-activity-elapsed').text()).toBe('0:11')
    await wrapper.setProps({
      timing: {
        runId: 2,
        requestId: 2,
        conversationId: 'c',
        actorName: 'Claude',
        startedAt: 20000,
      },
    })
    await vi.advanceTimersByTimeAsync(600)
    expect(wrapper.get('.run-activity').classes()).toContain('is-visible')
    expect(wrapper.getComponent(AgentSymbol).props()).toMatchObject({
      state: 'working',
      paused: false,
    })
    const first = wrapper.get('.run-activity').attributes('title')
    expect(WAITING_PHRASES.map((phrase) => `Claude 正在${phrase}...`)).toContain(first)
    expect(wrapper.get('.run-activity-elapsed').text()).toBe('0:00')
    await vi.advanceTimersByTimeAsync(10000)
    const next = wrapper.get('.run-activity').attributes('title')
    expect(WAITING_PHRASES.map((phrase) => `Claude 正在${phrase}...`)).toContain(next)
    expect(next).not.toBe(first)
    await wrapper.setProps({ timing: null })
    // Faded out, it holds its last state where it is rather than animating unseen.
    expect(wrapper.getComponent(AgentSymbol).props()).toMatchObject({
      state: 'working',
      paused: true,
    })
    expect(wrapper.get('.run-activity').classes()).not.toContain('is-visible')
    expect(wrapper.get('.run-activity').attributes('title')).toBe(next)
  } finally {
    wrapper.unmount()
  }
})

it('shows how the run ended in the same row, in place of its words and timer', async () => {
  const timing = {
    runId: 3,
    requestId: 3,
    conversationId: 'c',
    actorName: 'Claude',
    startedAt: 1000,
    finishedAt: 5000,
  }
  const wrapper = mount(RunActivity, { props: { timing, retryHint: '' } })
  try {
    await wrapper.setProps({ notice: '本轮已停止' })
    const row = wrapper.get('.run-activity')
    expect(row.classes()).toEqual(expect.arrayContaining(['is-visible', 'has-notice']))
    expect(row.attributes('title')).toBe('本轮已停止')
    expect(wrapper.get('[role="status"]').text()).toBe('本轮已停止')
    expect(wrapper.find('.run-activity-notice').text()).toBe('本轮已停止')
    // Even with no run to time, the notice stays on screen.
    await wrapper.setProps({ timing: null, notice: '后台任务仍在运行' })
    expect(wrapper.get('.run-activity').classes()).toContain('is-visible')
    expect(wrapper.get('[role="status"]').text()).toBe('后台任务仍在运行')
    await wrapper.setProps({ notice: '' })
    // It fades out holding its last words, like a finished run.
    expect(wrapper.get('.run-activity').classes()).not.toContain('is-visible')
  } finally {
    wrapper.unmount()
  }
})

const finished = {
  runId: 4,
  requestId: 4,
  conversationId: 'c',
  actorName: 'Claude',
  startedAt: 1000,
  finishedAt: 5000,
}
const symbolState = (wrapper: ReturnType<typeof mount>) =>
  wrapper.getComponent(AgentSymbol).props('state')

it.each([
  ['succeeded', 'done'],
  ['failed', 'failed'],
  ['interrupted', 'failed'],
  ['cancelled', 'rest'],
  // The stream ended but the server still reports the run: it reads as still working.
  ['running', 'working'],
] as const)('reads a finished run the server reports %s as %s', (runStatus, state) => {
  const wrapper = mount(RunActivity, { props: { timing: finished, retryHint: '', runStatus } })
  expect(symbolState(wrapper)).toBe(state)
  wrapper.unmount()
})

it('keeps the symbol beside a failure notice, folding only the timer', async () => {
  const wrapper = mount(RunActivity, {
    props: { timing: finished, retryHint: '', runStatus: 'failed', notice: '本轮运行失败' },
  })
  expect(wrapper.get('.run-activity').classes()).toContain('has-notice')
  expect(symbolState(wrapper)).toBe('failed')
  expect(wrapper.find('[data-agent-symbol="pill-bot"]').exists()).toBe(true)
  expect(wrapper.get('.sr-only').text()).toBe('本轮已结束')
  wrapper.unmount()
})

it('shows a question waiting on the reader over the running run, and works again once answered', async () => {
  const running = { ...finished, finishedAt: undefined }
  const wrapper = mount(RunActivity, { props: { timing: running, retryHint: '', waiting: true } })
  expect(symbolState(wrapper)).toBe('waiting')
  expect(wrapper.get('.run-activity-copy').text()).toBe('正在等待你的回复')
  expect(wrapper.get('.run-activity').attributes('title')).toBe('正在等待你的回复')
  expect(wrapper.get('.sr-only').text()).toBe('正在等待你的回复')
  await wrapper.setProps({ waiting: false })
  expect(symbolState(wrapper)).toBe('working')
  expect(WAITING_PHRASES.map((phrase) => `Claude 正在${phrase}...`)).toContain(
    wrapper.get('.run-activity').attributes('title')
  )
  await wrapper.setProps({ timing: finished, runStatus: 'succeeded' })
  expect(symbolState(wrapper)).toBe('done')
  wrapper.unmount()
})

it('starts a fresh symbol once the card shows something else instead of playing its change', async () => {
  const wrapper = mount(RunActivity, {
    props: { scope: 'c', timing: { ...finished, finishedAt: undefined }, retryHint: '' },
  })
  const before = wrapper.getComponent(AgentSymbol).vm.$.uid
  await wrapper.setProps({
    scope: 'other',
    timing: { ...finished, conversationId: 'other' },
    runStatus: 'succeeded',
  })
  const symbols = wrapper.findAllComponents(AgentSymbol)
  expect(symbols.at(-1)!.vm.$.uid).not.toBe(before)
  expect(symbols.at(-1)!.props('state')).toBe('done')
  wrapper.unmount()
})

it('updates the same symbol for a change within what the card still shows', async () => {
  const wrapper = mount(RunActivity, {
    props: { scope: 'c', timing: { ...finished, finishedAt: undefined }, retryHint: '' },
  })
  const before = wrapper.getComponent(AgentSymbol).vm.$.uid
  await wrapper.setProps({ timing: finished, runStatus: 'succeeded' })
  expect(wrapper.findAllComponents(AgentSymbol)).toHaveLength(1)
  expect(wrapper.getComponent(AgentSymbol).vm.$.uid).toBe(before)
  wrapper.unmount()
})

it('keeps the symbol across a run starting after a reload showed only how the last one ended', async () => {
  // After a reload there is no local timing; the notice alone shows the row.
  const wrapper = mount(RunActivity, {
    props: {
      scope: 'c',
      timing: null,
      retryHint: '',
      notice: '本轮运行失败',
      runStatus: 'failed',
    },
  })
  const before = wrapper.getComponent(AgentSymbol).vm.$.uid
  expect(wrapper.getComponent(AgentSymbol).props('state')).toBe('failed')
  await wrapper.setProps({
    timing: { ...finished, finishedAt: undefined },
    notice: '',
    runStatus: undefined,
  })
  expect(wrapper.getComponent(AgentSymbol).vm.$.uid).toBe(before)
  expect(wrapper.getComponent(AgentSymbol).props('state')).toBe('working')
  wrapper.unmount()
})
