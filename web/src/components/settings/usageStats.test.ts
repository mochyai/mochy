import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { nextTick } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import SettingsList from '@/components/chat/SettingsList.vue'
import UsageStatsView from '@/components/chat/UsageStatsView.vue'
import { useAuthStore } from '@/features/auth/stores/authStore'
import { getUsageSummary, type UsageCell } from '@/shared/api/usageApi'

vi.mock('@/shared/api/usageApi', () => ({ getUsageSummary: vi.fn() }))
vi.mock('@/shared/api/systemApi', () => ({ fetchBackendVersion: async () => 'test' }))

const summary = vi.mocked(getUsageSummary)
const openReport = () => mount(UsageStatsView, { global: { stubs: { AgentAvatar: true } } })

afterEach(() => {
  summary.mockReset()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
})

it('only offers usage to admins and waits for the report to be opened before fetching', async () => {
  vi.stubGlobal('__COMMIT_HASH__', 'test')
  const pinia = createPinia()
  const auth = useAuthStore(pinia)
  auth.setAuthResult({ isAuthenticated: true, user: { sub: 'member' } })
  const list = mount(SettingsList, { global: { plugins: [pinia] } })
  try {
    expect(list.text()).not.toContain('用量统计')
    auth.setAuthResult({ isAuthenticated: true, user: { sub: 'admin', is_admin: true } })
    await nextTick()
    expect(list.text()).toContain('用量统计')
    expect(summary).not.toHaveBeenCalled()
  } finally {
    list.unmount()
  }
})

it('shows the dimension picker immediately and keeps the same totals across both groupings', async () => {
  const cell = (
    user_id: string,
    model: string,
    total_tokens: number,
    user_name = ''
  ): UsageCell => ({
    user_id,
    user_name,
    model,
    calls: 1,
    prompt_tokens: 1,
    completion_tokens: total_tokens - 1,
    total_tokens,
    cached_tokens: 0,
    avg_latency_ms: 0,
    failures: 1,
  })
  let resolve!: (cells: UsageCell[]) => void
  summary.mockReturnValueOnce(new Promise((r) => (resolve = r)))
  const view = openReport()
  try {
    expect(view.text()).toContain('按维度')
    expect(view.text()).not.toContain('暂无用量数据')
    expect(view.find('table').exists()).toBe(false)
    resolve([cell('a', 'first', 3), cell('a', 'second', 6, 'Alice'), cell('b', 'first', 5)])
    await vi.waitFor(() => expect(view.find('table').exists()).toBe(true))
    const labels = () => view.findAll('tbody tr').map((row) => row.get('td').text())
    const totals = () => view.findAll('tfoot td').map((td) => td.text())
    expect(labels()).toEqual(['Alice', 'second', 'first', 'b', 'first'])
    expect(totals()).toEqual(['合计', '3', '3', '11', '14', '3'])
    await view.findAll('[role="radio"]')[1]?.trigger('click')
    expect(labels()).toEqual(['first', 'second'])
    expect(
      view
        .get('tbody tr')
        .findAll('td')
        .map((td) => td.text())
    ).toEqual(['first', '2', '2', '6', '8', '2'])
    expect(totals()).toEqual(['合计', '3', '3', '11', '14', '3'])
    expect(summary).toHaveBeenCalledTimes(1)
  } finally {
    view.unmount()
  }
})

it('shows errors for a failed module or denied request and recovers on re-entry', async () => {
  vi.doMock('@/components/settings/usageStats', () => {
    throw new Error('offline')
  })
  summary.mockResolvedValueOnce([])
  const failed = openReport()
  try {
    await vi.waitFor(() => expect(failed.text()).toContain('加载用量数据失败'))
  } finally {
    failed.unmount()
    vi.doUnmock('@/components/settings/usageStats')
  }
  summary.mockRejectedValueOnce(new Error('Forbidden'))
  const denied = openReport()
  try {
    await vi.waitFor(() => expect(denied.text()).toContain('加载用量数据失败'))
    expect(denied.find('table').exists()).toBe(false)
  } finally {
    denied.unmount()
  }
  summary.mockResolvedValueOnce([])
  const retry = openReport()
  try {
    await vi.waitFor(() => expect(retry.text()).toContain('暂无用量数据'))
  } finally {
    retry.unmount()
  }
})
