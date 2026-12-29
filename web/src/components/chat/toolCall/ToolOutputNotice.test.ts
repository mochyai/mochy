import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { ToolOutputMeta } from '@/features/chat/types'
import ToolOutputNotice from './ToolOutputNotice.vue'

const { requestOpen } = vi.hoisted(() => ({ requestOpen: vi.fn() }))
vi.mock('@/features/file-preview', () => ({ useFilePreviewStore: () => ({ requestOpen }) }))

const output: ToolOutputMeta = {
  path: '/tmp/tool-results/session/call.txt',
  environment_id: 'sandbox-original',
  original_bytes: 40000,
  saved_bytes: 40000,
  complete: true,
  preview: '正文预览',
}

describe('ToolOutputNotice', () => {
  beforeEach(() => requestOpen.mockReset())

  it('renders a cohesive clickable file row that opens the saved file in its original container', async () => {
    const wrapper = mount(ToolOutputNotice, { props: { output } })
    const row = wrapper.get('button[aria-label*="查看保存内容"]')
    expect(row.attributes('aria-label')).toBe('完整结果已保存，查看保存内容：call.txt（39.1 KB）')
    expect(row.text()).toContain('完整结果已保存')
    expect(row.text()).toContain('39.1 KB')
    expect(row.text()).toContain(output.path)
    expect(row.text()).toContain('查看')

    await row.trigger('click')
    expect(requestOpen).toHaveBeenCalledWith(
      expect.objectContaining({
        source: 'container',
        containerId: 'sandbox-original',
        name: 'call.txt',
        path: output.path,
        size: 40000,
        previewKind: 'text',
      })
    )
  })

  it('formats byte, kilobyte, and megabyte sizes cleanly', () => {
    const small = mount(ToolOutputNotice, { props: { output: { ...output, saved_bytes: 512 } } })
    expect(small.text()).toContain('512 B')

    const largeKb = mount(ToolOutputNotice, {
      props: { output: { ...output, saved_bytes: 184320 } },
    })
    expect(largeKb.text()).toContain('180 KB')

    const megabytes = mount(ToolOutputNotice, {
      props: { output: { ...output, saved_bytes: 1572864 } },
    })
    expect(megabytes.text()).toContain('1.5 MB')
  })

  it('distinguishes partial saves and failed saves without offering broken links', () => {
    const partial = mount(ToolOutputNotice, { props: { output: { ...output, complete: false } } })
    expect(partial.text()).toContain('仅保存部分结果')
    expect(partial.get('button').attributes('aria-label')).toBe(
      '仅保存部分结果，查看保存内容：call.txt（39.1 KB）'
    )

    const failed = mount(ToolOutputNotice, {
      props: { output: { ...output, path: undefined, error: 'disk full' } },
    })
    expect(failed.get('[role="status"]').text()).toContain('保存未成功')
    expect(failed.find('button').exists()).toBe(false)
  })

  it('supports framed mode for standalone workspace panes', async () => {
    const wrapper = mount(ToolOutputNotice, { props: { output, framed: true } })
    const row = wrapper.get('button[aria-label*="查看保存内容"]')
    expect(row.text()).toContain('完整结果已保存')
    await row.trigger('click')
    expect(requestOpen).toHaveBeenCalledOnce()

    const failed = mount(ToolOutputNotice, {
      props: { output: { ...output, path: undefined, error: 'disk full' }, framed: true },
    })
    expect(failed.get('[role="status"]').text()).toContain('保存未成功')
  })
})
