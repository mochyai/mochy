import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import SettingsList from './SettingsList.vue'
import { useOfficialChannelStore } from '@/features/provider'
import { forceRefreshToLatest } from '@/shared/lib/staleBuildRecovery'

vi.mock('@/shared/api/systemApi', () => ({ fetchBackendVersion: async () => 'abc' }))
vi.mock('@/shared/lib/staleBuildRecovery', () => ({
  forceRefreshToLatest: vi.fn(),
}))
vi.stubGlobal('__COMMIT_HASH__', 'test')

const labels = (w: ReturnType<typeof mount>) =>
  w.findAll('.settings-navigation-row').map((r) => r.text().trim())

// The old single 模型与 Agent entry is three entries now, each its own section.
it('lists 渠道, 模型 and Agent as their own sections', async () => {
  setActivePinia(createPinia())
  const wrapper = mount(SettingsList, { props: { embedded: true } })
  await flushPromises()
  const rows = labels(wrapper)
  expect(rows).toEqual(expect.arrayContaining(['渠道', '模型', 'Agent']))
  expect(rows.some((r) => r.includes('模型与 Agent'))).toBe(false)
  const order = ['渠道', '模型', 'Agent'].map((l) => rows.indexOf(l))
  expect(order).toEqual([...order].sort((a, b) => a - b))

  await wrapper
    .findAll('.settings-navigation-row')
    .find((r) => r.text() === '渠道')!
    .trigger('click')
  expect(wrapper.emitted('select')?.[0]).toEqual(['channels'])
  wrapper.unmount()
})

it('says on 渠道 when an official channel is out of balance', async () => {
  setActivePinia(createPinia())
  useOfficialChannelStore().channels = [
    { id: 'managed:x', name: '官方', label: '', models: [], balance: 0, position: null },
  ]
  const wrapper = mount(SettingsList, { props: { embedded: true } })
  await flushPromises()
  expect(labels(wrapper).find((r) => r.startsWith('渠道'))).toContain('余额用尽')
  wrapper.unmount()
})

it('delegates force-refresh button to forceRefreshToLatest and prevents double clicks', async () => {
  vi.mocked(forceRefreshToLatest).mockClear()
  setActivePinia(createPinia())
  const wrapper = mount(SettingsList, { props: { embedded: true } })
  await flushPromises()

  const btn = wrapper.find('button[aria-label="强制刷新到最新版本"]')
  expect(btn.exists()).toBe(true)
  await btn.trigger('click')
  await btn.trigger('click')
  expect(forceRefreshToLatest).toHaveBeenCalledTimes(1)
  expect((btn.element as HTMLButtonElement).disabled).toBe(true)
  wrapper.unmount()
})
