import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { computed, defineComponent, h, toRef, type PropType } from 'vue'
import { setLocalePreference } from '@/shared/i18n'
import { useAskUserCard } from '@/features/chat/composables/useAskUserCard'
import ToolCallGateView from './ToolCallGateView.vue'
import { askUserKey, type AskUserTransport } from '@/features/chat/composables/askUserQuestion'
import type { AskUserMeta, AskUserPendingMeta, AskUserPrompt } from '@/features/chat/types'

type GatedAskUserMeta = AskUserMeta & { prompt: AskUserPrompt }

const pending = (ms = 30000): AskUserPendingMeta => ({
  status: 'pending',
  expiresAt: Date.now() + ms,
  timeoutMs: 30000,
})

// jsdom reports a visible page; focus is stubbed per test.
let focused = true
const setHidden = (hidden: boolean) => {
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (hidden ? 'hidden' : 'visible'),
  })
  document.dispatchEvent(new Event('visibilitychange'))
}

describe('ToolCallGateView (server-written prompt)', () => {
  const prompt = {
    kind: 'mount_machine',
    question: '是否允许本会话使用你的电脑「mbp」？',
    detail: '允许后，以你的身份运行命令。拒绝后，继续在容器里工作。',
    header: '使用电脑',
    options: [
      { label: '允许', description: '以你的身份运行命令' },
      { label: '拒绝', description: '继续在容器里工作' },
    ],
    default: '拒绝',
  }
  const transport = (): AskUserTransport => ({
    conversationId: 'conv-1',
    answer: vi.fn(async () => 'accepted' as const),
    presence: vi.fn(async () => {}),
  })
  // The gate renders a card its tool call owns; host one the same way.
  const GateHost = defineComponent({
    props: { askUser: { type: Object as PropType<GatedAskUserMeta>, required: true } },
    setup(props) {
      const card = useAskUserCard({
        toolCallId: computed(() => 'call_1'),
        askUser: toRef(props, 'askUser'),
      })
      return () => h(ToolCallGateView, { prompt: props.askUser.prompt, card })
    },
  })
  const promptOnly = (askUser: GatedAskUserMeta, context: Partial<AskUserTransport> = {}) => {
    const full: AskUserTransport = { ...transport(), ...context }
    const wrapper = mount(GateHost, {
      props: { askUser },
      global: {
        stubs: { transition: true },
        provide: { [askUserKey as symbol]: { bind: () => full } },
      },
      attachTo: document.body,
    })
    return { wrapper, ctx: full }
  }

  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-10-03T00:00:00Z'))
    focused = false
    vi.spyOn(document, 'hasFocus').mockImplementation(() => focused)
    setHidden(false)
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    document.body.innerHTML = ''
  })

  it('asks a two-option prompt with two buttons, the default as the quiet one', () => {
    const { wrapper } = promptOnly({ ...pending(), prompt })
    expect(wrapper.findAll('button').map((b) => b.text())).toEqual(['拒绝', '允许'])
    expect(wrapper.get('[data-testid="ask-user-action"]').classes()).toContain('is-primary')
    expect(wrapper.get('[data-testid="ask-user-fallback"]').classes()).not.toContain('is-primary')
    expect(wrapper.find('input').exists()).toBe(false)
    expect(wrapper.find('input[value="__other__"]').exists()).toBe(false)
    expect(wrapper.get('legend').text()).toBe(prompt.question)
  })

  it('lays out header, question and one detail line, the detail describing the decision', () => {
    const { wrapper } = promptOnly({ ...pending(), prompt })
    expect(wrapper.get('section').attributes('aria-label')).toBe('系统确认：使用电脑')
    expect(wrapper.get('.gate-head').text()).toBe('使用电脑系统确认')
    expect(wrapper.get('.gate-detail').text()).toBe(prompt.detail)
    const describedBy = wrapper.get('fieldset').attributes('aria-describedby') ?? ''
    expect(document.getElementById(describedBy)?.textContent).toBe(prompt.detail)
    // One visible explanation; each button still names its own effect to a screen reader.
    expect(wrapper.find('.gate-effects').exists()).toBe(false)
    const effects = wrapper
      .findAll('button')
      .map((b) => document.getElementById(b.attributes('aria-describedby') ?? '')?.textContent)
    expect(effects).toEqual([prompt.options[1]?.description, prompt.options[0]?.description])
  })

  it('shows no detail line when the prompt has none', () => {
    const { wrapper } = promptOnly({ ...pending(), prompt: { ...prompt, detail: '' } })
    expect(wrapper.find('.gate-detail').exists()).toBe(false)
    expect(wrapper.get('fieldset').attributes('aria-describedby')).toBeUndefined()
  })

  it('moves focus to the result without scrolling the conversation', async () => {
    const focus = vi.spyOn(HTMLElement.prototype, 'focus')
    const { wrapper } = promptOnly({ ...pending(), prompt })
    await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('[data-testid="ask-user-status"]').element)
    expect(focus).toHaveBeenLastCalledWith({ preventScroll: true })
  })

  it('submits the default when the quiet button is pressed', async () => {
    const { wrapper, ctx } = promptOnly({ ...pending(), prompt })
    await wrapper.get('[data-testid="ask-user-fallback"]').trigger('click')
    await flushPromises()
    expect(ctx.answer).toHaveBeenCalledWith('call_1', [{ selected: ['拒绝'] }])
  })

  it('locks both buttons while the answer is in flight', async () => {
    const { wrapper } = promptOnly(
      { ...pending(), prompt },
      { answer: () => new Promise(() => {}) }
    )
    await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('fieldset').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="ask-user-action"]').classes()).toContain('is-chosen')
    expect(wrapper.get('[data-testid="ask-user-fallback"]').classes()).not.toContain('is-chosen')
  })

  it('waits on the server once the answer is accepted', async () => {
    const { wrapper } = promptOnly({ ...pending(), prompt })
    await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="ask-user-status"]').text()).toBe('正在提交…')
    expect(wrapper.get('[data-testid="ask-user-action"]').classes()).toContain('is-chosen')
  })

  it('ignores a second press while the first is in flight', async () => {
    const answer = vi.fn(() => new Promise<'accepted'>(() => {}))
    const { wrapper } = promptOnly({ ...pending(), prompt }, { answer })
    await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
    await wrapper.get('[data-testid="ask-user-fallback"]').trigger('click')
    await flushPromises()
    expect(answer).toHaveBeenCalledTimes(1)
  })

  it('offers the buttons again after a failed submission', async () => {
    const { wrapper } = promptOnly(
      { ...pending(), prompt },
      { answer: vi.fn(async () => Promise.reject(new Error('net'))) }
    )
    await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('提交失败，请重试')
    expect(wrapper.get('fieldset').attributes('disabled')).toBeUndefined()
  })

  it('folds to the outcome alone once settled', () => {
    const { wrapper } = promptOnly({
      status: 'answered',
      answers: [{ selected: ['允许'] }],
      prompt,
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
    expect(wrapper.find('button').exists()).toBe(false)
    expect(wrapper.get('.gate-head').text()).toBe('已允许')
    expect(wrapper.find('.gate-rule').exists()).toBe(false)
    expect(wrapper.text()).not.toContain(prompt.question)
  })

  it('keeps focus on the outcome when the answer folds the gate', async () => {
    const { wrapper } = promptOnly({ ...pending(), prompt })
    await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
    await flushPromises()
    await wrapper.setProps({
      askUser: { status: 'answered', answers: [{ selected: ['允许'] }], prompt },
    })
    await flushPromises()
    const outcome = wrapper.get('.gate-head [data-testid="ask-user-status"]')
    expect(outcome.text()).toBe('已允许')
    expect(document.activeElement).toBe(outcome.element)
  })

  it('makes every server option a button, singling none out among several', async () => {
    const three = {
      ...prompt,
      options: [...prompt.options, { label: '仅本次', description: '' }],
    }
    const { wrapper, ctx } = promptOnly({ ...pending(), prompt: three })
    const buttons = wrapper.findAll('button')
    expect(buttons.map((b) => b.text())).toEqual(['拒绝', '允许', '仅本次'])
    expect(buttons.map((b) => b.classes().includes('is-primary'))).toEqual([false, false, false])
    expect(wrapper.find('input').exists()).toBe(false)
    await buttons[2]?.trigger('click')
    await flushPromises()
    expect(ctx.answer).toHaveBeenCalledWith('call_1', [{ selected: ['仅本次'] }])
  })

  it('submits the pressed button', async () => {
    const { wrapper, ctx } = promptOnly({ ...pending(), prompt })
    await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
    await flushPromises()
    expect(ctx.answer).toHaveBeenCalledWith('call_1', [{ selected: ['允许'] }])
  })

  it('says the countdown settles on the default', () => {
    const { wrapper } = promptOnly({ ...pending(), prompt })
    expect(wrapper.get('.ask-user-countdown').text()).toContain('到时将默认「拒绝」')
  })

  it('announces only the warning and the expiry, naming the default', async () => {
    const { wrapper } = promptOnly({ ...pending(), prompt })
    const live = () => wrapper.get('[aria-live="polite"]').text()
    expect(live()).toBe('')
    vi.advanceTimersByTime(19_000)
    await flushPromises()
    expect(live()).toBe('')
    vi.advanceTimersByTime(1_000)
    await flushPromises()
    expect(live()).toBe('10 秒内无人查看将默认「拒绝」')
    vi.advanceTimersByTime(10_000)
    await flushPromises()
    expect(live()).toBe('无人作答，已默认「拒绝」')
  })

  it('announces nothing once the user has engaged', async () => {
    const { wrapper } = promptOnly({ ...pending(), engaged: true, prompt })
    vi.advanceTimersByTime(30_000)
    await flushPromises()
    expect(wrapper.get('[aria-live="polite"]').text()).toBe('')
  })

  it('says a timeout dismissed the request', () => {
    const { wrapper } = promptOnly({ status: 'timed_out', prompt })
    expect(wrapper.get('[data-testid="ask-user-status"]').text()).toBe('超时驳回')
    expect(wrapper.get('.gate-icon').attributes('data-mark')).toBe('deny')
  })

  it('renders English mount approval labels while submitting exact server wire verdicts', async () => {
    setLocalePreference('en')
    try {
      const { wrapper, ctx } = promptOnly({ ...pending(), prompt })
      expect(wrapper.get('.gate-head').text()).toBe('Use ComputerConfirmation')
      expect(wrapper.get('legend').text()).toBe(
        'Allow this conversation to use your computer "mbp"?'
      )
      expect(wrapper.findAll('button').map((b) => b.text())).toEqual(['Deny', 'Allow'])

      await wrapper.get('[data-testid="ask-user-action"]').trigger('click')
      await flushPromises()
      expect(ctx.answer).toHaveBeenCalledWith('call_1', [{ selected: ['允许'] }])

      await wrapper.setProps({
        askUser: { status: 'answered', answers: [{ selected: ['允许'] }], prompt },
      })
      await flushPromises()
      expect(wrapper.get('.gate-head').text()).toBe('Selected: Allow')
    } finally {
      setLocalePreference('zh-CN')
    }
  })
})
