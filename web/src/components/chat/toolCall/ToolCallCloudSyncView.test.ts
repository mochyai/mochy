import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { describe, expect, it } from 'vitest'
import ToolCallBubble from './ToolCallBubble.vue'
import ToolCallCloudSyncView from './ToolCallCloudSyncView.vue'
import type { FriendlyCloudSyncView } from './toolCallFriendly'
import type { ToolCallState } from '@/features/chat/types'

function view(overrides: Partial<FriendlyCloudSyncView> = {}): FriendlyCloudSyncView {
  return {
    kind: 'cloud-sync',
    displayName: '推送到云端',
    direction: 'push',
    source: '/root/proj',
    target: '云端/proj',
    hasResult: false,
    newCount: 0,
    updatedCount: 0,
    unchangedCount: 0,
    errorCount: 0,
    files: [],
    createdEnvironment: false,
    ...overrides,
  }
}

const mountView = (sync: FriendlyCloudSyncView, isRunning: boolean) =>
  mount(ToolCallCloudSyncView, { props: { sync, isRunning } })

describe('ToolCallCloudSyncView', () => {
  it('renders an accessible determinate bar while running', () => {
    const wrapper = mountView(
      view({ progress: { done: 3, total: 10, bytes: 512 * 1024, total_bytes: 2 * 1024 * 1024 } }),
      true
    )
    const bar = wrapper.get('[role="progressbar"]')
    expect(bar.attributes('aria-valuenow')).toBe('25')
    expect(bar.attributes('aria-valuetext')).toBe('3 / 10 个文件 · 512.0 KB / 2.0 MB')
    expect(wrapper.get('.cloud-sync-fill').attributes('style')).toContain('translateX(-75%)')
    expect(wrapper.text()).toContain('25%')
    expect(wrapper.text()).toContain('正在推送...')
  })

  it('moves the fill toward a new value from where it is, not in one step', async () => {
    const at = (percent: number) =>
      view({ progress: { done: 0, total: 0, bytes: percent, total_bytes: 100 } })
    const wrapper = mountView(at(25), true)
    await wrapper.setProps({ sync: at(50) })
    // The next progress event bends the motion; the fill has not jumped to it.
    expect(wrapper.get('.cloud-sync-fill').attributes('style')).toContain('translateX(-75%)')
    expect(wrapper.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('50')
  })

  it('shows an indeterminate bar when totals are unknown', () => {
    const wrapper = mountView(
      view({ progress: { done: 2, total: 0, bytes: 0, total_bytes: 0 } }),
      true
    )
    expect(wrapper.find('.cloud-sync-fill--indeterminate').exists()).toBe(true)
    expect(wrapper.get('[role="progressbar"]').attributes('aria-valuenow')).toBeUndefined()
    expect(wrapper.text()).toContain('2 个文件')
  })

  it('says it is comparing files before the first progress event', () => {
    const wrapper = mountView(view(), true)
    expect(wrapper.find('[role="progressbar"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('正在比对文件...')
  })

  it('hides the bar once finished and summarizes the result', () => {
    const wrapper = mountView(
      view({
        hasResult: true,
        newCount: 2,
        updatedCount: 1,
        unchangedCount: 5,
        files: ['proj/a.txt', 'proj/b.txt'],
        progress: { done: 8, total: 8, bytes: 1, total_bytes: 1 },
      }),
      false
    )
    expect(wrapper.find('[role="progressbar"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('新增 2 · 更新 1 · 未变 5')
    expect(wrapper.findAll('li').map((li) => li.text())).toEqual([
      'proj/a.txt',
      'proj/b.txt',
      '还有 1 个文件',
    ])
  })

  it('reports an already up-to-date sync', () => {
    const wrapper = mountView(view({ hasResult: true, unchangedCount: 12 }), false)
    expect(wrapper.text()).toContain('全部已是最新 · 未变 12')
  })

  it('reports an empty sync', () => {
    const wrapper = mountView(view({ direction: 'pull', hasResult: true }), false)
    expect(wrapper.text()).toContain('没有需要同步的文件')
  })

  it('flags failures and auto-created environments', () => {
    const wrapper = mountView(
      view({
        direction: 'pull',
        hasResult: true,
        newCount: 1,
        errorCount: 2,
        createdEnvironment: true,
      }),
      false
    )
    expect(wrapper.text()).toContain('新增 1 · 失败 2')
    expect(wrapper.text()).toContain('已自动创建环境')
    expect(wrapper.find('[data-state="error"]').exists()).toBe(true)
  })
})

describe('ToolCallBubble cloud sync', () => {
  const mountBubble = (toolCall: ToolCallState) =>
    mount(ToolCallBubble, { props: { toolCall }, global: { plugins: [createPinia()] } })

  it('shows the percent in the header while running, even with details collapsed', () => {
    const wrapper = mountBubble({
      id: 'c1',
      name: 'cloud_pull',
      args: { path: 'docs' },
      status: 'done',
      awaitingResult: true,
      meta: { progress: { done: 1, total: 2, bytes: 30, total_bytes: 40 } },
    })
    expect(wrapper.get('.tool-header').text()).toContain('拉取云端文件')
    expect(wrapper.get('.tool-header').text()).toContain('75%')
  })

  it('drops the header percent once the result lands', () => {
    const wrapper = mountBubble({
      id: 'c1',
      name: 'cloud_push',
      args: { path: '/root/p' },
      status: 'done',
      result: JSON.stringify({ cloud_path: 'p', new: 1, updated: 0, unchanged: 0 }),
      meta: { progress: { done: 1, total: 1, bytes: 1, total_bytes: 1 } },
    })
    expect(wrapper.get('.tool-header').text()).toContain('推送到云端')
    expect(wrapper.get('.tool-header').text()).not.toContain('%')
  })
})
