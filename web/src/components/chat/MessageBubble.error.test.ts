import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'
import MessageBubble from './MessageBubble.vue'
import { RUN_TROUBLE, type RunTroubleHost } from './runTrouble'
import { WAITING_INDICATOR_ATTR } from './streamWaitingIndicator'
import TroubleAttempts from './TroubleAttempts.vue'
import type { Message, RunTrouble } from '@/features/chat'

// A run's error shows in the reply's trouble line, under what the run produced:
// the run's own record while the page has it, else (history, a failed request)
// a line that says the run stopped on that error.

vi.mock('@/shared/composables/useTheme', () => ({
  useTheme: () => ({ isDark: ref(false) }),
}))

vi.mock('@/features/chat/composables/useModelManagement', () => ({
  useModelManagement: () => ({ getModelById: () => undefined }),
}))

vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({ agents: ref([]) }),
}))

const mdPreviewStub = {
  props: ['modelValue'],
  template: '<div class="md-editor"><p>{{ modelValue }}</p></div>',
}

const T0 = new Date('2026-01-01T09:08:07').getTime()
const assistant = (overrides: Partial<Message>): Message => ({
  id: 'a-1',
  conversationId: 'c-1',
  role: 'assistant',
  content: '',
  timestamp: T0,
  status: 'error',
  ...overrides,
})
const live: RunTrouble = {
  state: 'stopped',
  channel: 'A',
  attempts: [{ at: T0, channel: 'A', error: '上游 503' }],
}

function mountBubble(
  message: Message,
  options: { host?: Partial<RunTroubleHost>; hideActions?: boolean; hideRetries?: boolean } = {}
) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const host: RunTroubleHost = {
    act: vi.fn(),
    actionable: () => true,
    channels: () => Promise.resolve([]),
    ...options.host,
  }
  return mount(MessageBubble, {
    props: {
      message,
      isNew: false,
      hideActions: options.hideActions,
      hideRetries: options.hideRetries,
    },
    global: {
      plugins: [pinia],
      stubs: { MdPreview: mdPreviewStub },
      provide: { [RUN_TROUBLE as symbol]: host },
    },
  })
}
const line = (w: ReturnType<typeof mountBubble>) => w.get('[data-run-trouble]')
// An attempt's error is a button too (a click opens it in full); the line's actions are the rest.
const buttons = (w: ReturnType<typeof mountBubble>) => {
  const attempts = w.findAllComponents(TroubleAttempts).map((a) => a.element)
  return line(w)
    .findAll('button')
    .filter((b) => !attempts.some((a) => a.contains(b.element)))
    .map((b) => b.text())
    .filter(Boolean)
}

describe('MessageBubble run error', () => {
  it('history: the stopped line, its one error at the reply time, no buttons', () => {
    const w = mountBubble(assistant({ content: '写到一半', errorText: 'Error: 上游超时' }))
    expect(line(w).text()).toContain('请求失败，本轮已停止')
    expect(line(w).text()).toContain('09:08:07')
    expect(line(w).text()).toContain('Error: 上游超时')
    expect(buttons(w)).toEqual([])
  })

  it('keeps the partial answer above the line', () => {
    const w = mountBubble(assistant({ content: '写到一半', errorText: 'Error: 上游超时' }))
    const bubble = w.get('.ai-bubble')
    expect(bubble.text()).toContain('写到一半')
    expect(bubble.element.compareDocumentPosition(line(w).element)).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING
    )
  })

  it('keeps the tool calls the run produced', () => {
    const w = mountBubble(
      assistant({
        errorText: 'Error: 断开',
        tool_calls: [{ id: 'tc', name: 'WebSearch', args: {}, status: 'done', result: '结果' }],
      })
    )
    expect(w.find('[data-tool-ids="tc"]').exists()).toBe(true)
    expect(line(w).text()).toContain('Error: 断开')
  })

  it('shows only the line when nothing was produced', () => {
    const w = mountBubble(assistant({ errorText: '无权访问该会话' }))
    expect(w.find('.ai-bubble').exists()).toBe(false)
    expect(line(w).text()).toContain('无权访问该会话')
  })

  it('no error bubble any more', () => {
    const w = mountBubble(assistant({ content: '写到一半', errorText: 'Error: 上游超时' }))
    expect(w.find('[role="alert"]').exists()).toBe(false)
    expect(w.find('[data-message-surface="error"]').exists()).toBe(false)
  })

  it('the run’s own record shows instead, with its buttons where the page can act', () => {
    const w = mountBubble(
      assistant({ content: '写到一半', errorText: 'Error: 上游 503', trouble: live })
    )
    expect(line(w).text()).toContain('上游 503')
    expect(line(w).text()).not.toContain('Error: 上游 503')
    expect(buttons(w)).toEqual(['继续', '渠道设置'])
  })

  it('a button acts for the reply it is under', async () => {
    const act = vi.fn()
    const message = assistant({ errorText: 'x', trouble: live })
    const w = mountBubble(message, { host: { act } })
    await line(w)
      .findAll('button')
      .find((b) => b.text() === '继续')!
      .trigger('click')
    expect(act).toHaveBeenCalledWith('continue', expect.objectContaining({ id: 'a-1' }), undefined)
  })

  it('no old retry or switch hint under the reply, with or without a line', () => {
    for (const message of [
      assistant({
        status: 'streaming',
        retryInfo: { reason: 'request_failed', attempt: 1, max_retries: 10 },
      }),
      assistant({
        status: 'streaming',
        retryInfo: { reason: 'machine_disconnected' },
        trouble: { ...live, state: 'retrying', retry: 1, maxRetries: 10 },
      }),
    ]) {
      const w = mountBubble(message)
      expect(w.text()).not.toContain('正在重试')
      w.unmount()
    }
  })

  it('no buttons on a record the page can not act on, nor in a share export', () => {
    const message = assistant({ errorText: 'x', trouble: live })
    expect(buttons(mountBubble(message, { host: { actionable: () => false } }))).toEqual([])
    expect(buttons(mountBubble(message, { hideActions: true }))).toEqual([])
  })

  it('a streaming turn turning into an error keeps what streamed, the line under it', async () => {
    const w = mountBubble(assistant({ status: 'streaming', content: '第一段' }))
    expect(w.find('[data-run-trouble]').exists()).toBe(false)
    await w.setProps({
      message: assistant({ status: 'error', content: '第一段', errorText: 'Load failed' }),
    })
    await nextTick()
    expect(w.get('.ai-bubble').text()).toContain('第一段')
    expect(line(w).text()).toContain('Load failed')
  })

  it('has no line on a normal reply', () => {
    const w = mountBubble(assistant({ status: 'sent', content: '完整回答' }))
    expect(w.find('[data-run-trouble]').exists()).toBe(false)
  })

  // The line sits where it happened on its row.
  const recovered: RunTrouble = { ...live, state: 'recovered' }
  const before = (a: Element, b: Element) =>
    !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)
  const shown = { status: 'sent' as const, reasoning_content: '想想', content: '回答' }

  it('a line that came before what the row shows heads it, above the reasoning and answer', () => {
    const w = mountBubble(assistant({ ...shown, trouble: { ...recovered, above: true } }))
    expect(w.findAll('[data-run-trouble]')).toHaveLength(1)
    expect(before(line(w).element, w.get('.reasoning-section').element)).toBe(true)
    expect(before(line(w).element, w.get('.ai-bubble').element)).toBe(true)
  })

  it('a line that came after what the row showed trails it', () => {
    const w = mountBubble(assistant({ ...shown, trouble: recovered }))
    expect(w.findAll('[data-run-trouble]')).toHaveLength(1)
    expect(before(w.get('.ai-bubble').element, line(w).element)).toBe(true)
  })

  it('hideRetries leaves the retries out, the reply kept, wherever the line sits', () => {
    const switched: RunTrouble = { ...live, state: 'switched', from: 'A', channel: 'B' }
    const retrying: RunTrouble = { ...live, state: 'retrying', retry: 1, maxRetries: 10 }
    for (const trouble of [recovered, { ...recovered, above: true }, switched, retrying]) {
      const w = mountBubble(assistant({ ...shown, trouble }), { hideRetries: true })
      expect(w.find('[data-run-trouble]').exists()).toBe(false)
      expect(w.get('.ai-bubble').text()).toContain('回答')
      w.unmount()
    }
  })

  it('hideRetries still shows how the reply stopped: its outcome, not a retry', () => {
    for (const message of [
      assistant({ ...shown, status: 'error', trouble: live }),
      assistant({ status: 'error', errorText: '无权访问' }),
    ]) {
      const w = mountBubble(message, { hideRetries: true })
      expect(line(w).text()).toContain('本轮已停止')
      w.unmount()
    }
  })

  it('keeps waiting dots above a pure slow-TTFT notice while still streaming', () => {
    const w = mountBubble(
      assistant({
        status: 'streaming',
        retryInfo: { reason: 'slow_ttft' },
        trouble: {
          state: 'retrying',
          channel: 'A',
          channelId: 'pa',
          slowTtftSec: 20,
          switchable: true,
          attempts: [],
        },
      })
    )
    const dots = w.get(`[${WAITING_INDICATOR_ATTR}]`)
    expect(before(dots.element, line(w).element)).toBe(true)
    expect(line(w).text()).toContain('等待首字响应较慢（已超过 20s）')
    w.unmount()
  })

  it('keeps waiting dots above a switch notice while waiting for the new channel', () => {
    const w = mountBubble(
      assistant({
        status: 'streaming',
        trouble: {
          state: 'switched',
          from: 'A',
          channel: 'B',
          attempts: [{ at: T0, channel: 'A', error: '503' }],
        },
      })
    )
    const dots = w.get(`[${WAITING_INDICATOR_ATTR}]`)
    expect(before(dots.element, line(w).element)).toBe(true)
    expect(line(w).text()).toContain('已从 A 切换到 B')
    w.unmount()
  })

  it('still hides waiting dots during request-failed backoff or computer disconnect wait', () => {
    for (const message of [
      assistant({
        status: 'streaming',
        retryInfo: { reason: 'request_failed', attempt: 1, max_retries: 10 },
        trouble: { ...live, state: 'retrying', retry: 1, maxRetries: 10 },
      }),
      assistant({
        status: 'streaming',
        retryInfo: { reason: 'machine_disconnected' },
        trouble: {
          state: 'retrying',
          channel: 'My Mac',
          machine: 'waiting',
          slowTtftSec: 20,
          attempts: [],
        },
      }),
    ]) {
      const w = mountBubble(message)
      expect(w.find(`[${WAITING_INDICATOR_ATTR}]`).exists()).toBe(false)
      w.unmount()
    }
  })
})
