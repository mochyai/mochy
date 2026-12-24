import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { describe, expect, it, vi } from 'vitest'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import ToolCallBubble from './ToolCallBubble.vue'
import { askUserKey, type AskUserTransport } from '@/features/chat/composables/askUserQuestion'
import type { ToolCallState } from '@/features/chat/types'

// Requirements: a finished call whose result is the server's text, or a failure, shows
// its tool card instead of the raw result; a failure is reported once, without an
// empty result beside it.
const transport: AskUserTransport = {
  conversationId: 'conv-1',
  answer: vi.fn(async () => 'accepted' as const),
  presence: vi.fn(async () => {}),
}
const mountBubble = (toolCall: Omit<ToolCallState, 'id'>, pinia = createPinia()) =>
  mount(ToolCallBubble, {
    props: { toolCall: { id: 't1', ...toolCall }, expandDetails: true },
    global: {
      plugins: [pinia],
      provide: { [askUserKey as symbol]: { bind: () => transport } },
    },
  })

describe('ToolCallBubble with a server text result', () => {
  it('reads current access when a historical failure remounts without refreshing it', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const machines = useMachineStore()
    const refresh = vi.spyOn(machines, 'ensureDefaultLoaded')
    const host = vi.spyOn(machines, 'loadHost')
    for (const locked of [true, true, false]) {
      machines.sandboxLocked = locked
      const wrapper = mountBubble(
        {
          name: 'exec_command',
          args: { cmd: 'pwd' },
          status: 'done',
          result: 'unavailable',
          meta: { sandboxLocked: true },
        },
        pinia
      )
      await flushPromises()
      expect(wrapper.text().includes('当前账号暂不可用云端沙箱')).toBe(locked)
      wrapper.unmount()
    }
    expect(refresh).not.toHaveBeenCalled()
    expect(host).not.toHaveBeenCalled()
  })

  it('lists the files a Grep found, not its raw text', () => {
    const wrapper = mountBubble({
      name: 'Grep',
      args: { pattern: 'RevokedHint', path: 'internal' },
      status: 'done',
      result: 'Found 2 files\ninternal/identity/hint.go\ninternal/identity/stream.go',
    })
    const text = wrapper.text()
    expect(text).toContain('搜索关键词')
    expect(text).toContain('找到 2 个文件')
    expect(text).toContain('hint.go')
    expect(text).not.toContain('Found 2 files')
  })

  it('reports a failed Grep once, without an empty result', () => {
    const wrapper = mountBubble({
      name: 'Grep',
      args: { pattern: '(' },
      status: 'done',
      result: '{"error":"search failed: regex parse error"}',
    })
    const text = wrapper.text()
    expect(text).toContain('搜索关键词')
    expect(text.split('search failed: regex parse error')).toHaveLength(2)
    expect(text).not.toContain('找到 0 个文件')
    expect(text).not.toContain('没有找到匹配')
  })

  it('shows a fetched page that starts with a link as the page', () => {
    const wrapper = mountBubble({
      name: 'WebFetch',
      args: { url: 'https://example.com/a' },
      status: 'done',
      result: '[Skip to content](https://example.com/a#main)\n\n# Release notes\n\nShipped today.',
    })
    const text = wrapper.text()
    expect(text).toContain('访问网页')
    expect(text).toContain('Shipped today.')
    expect(text).not.toContain('[]')
  })

  it('shows a saved page from its preview when that starts with a link', () => {
    const preview = '[Skip to content](https://example.com/a#main)\n\n# Release notes\n\nShipped.'
    const wrapper = mountBubble({
      name: 'WebFetch',
      args: { url: 'https://example.com/a' },
      status: 'done',
      result: 'Output too large.\n\n<persisted-output>\n…\n</persisted-output>',
      meta: {
        toolOutput: { original_bytes: 90000, saved_bytes: 90000, complete: true, preview },
      },
    })
    expect(wrapper.text()).toContain('Shipped.')
    expect(wrapper.text()).not.toContain('persisted-output')
  })

  it('keeps a switch whose mount approval timed out as the switch', () => {
    const wrapper = mountBubble({
      name: 'use_environment',
      args: { environment_id: 'm-1' },
      status: 'done',
      result: 'could not get permission to use "mbp": the user was away and did not answer',
      meta: {
        askUser: {
          status: 'timed_out',
          prompt: {
            kind: 'mount_machine',
            question: '是否允许本会话使用你的电脑「mbp」？',
            detail: '允许后，以你的身份运行命令。拒绝后，继续在容器里工作。',
            header: '使用电脑',
            options: [
              { label: '允许', description: '以你的身份运行命令' },
              { label: '拒绝', description: '继续在容器里工作' },
            ],
            default: '拒绝',
          },
        },
      },
    })
    const text = wrapper.text()
    expect(text).toContain('切换环境')
    expect(text).not.toContain('could not get permission')
  })
})
