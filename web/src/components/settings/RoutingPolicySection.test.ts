import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import RoutingPolicySection from './RoutingPolicySection.vue'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useProviderStore } from '@/features/provider'
import type { RoutingPolicy, RoutingPolicyOverride } from '@/features/provider/types'

const mockGetRoutingPolicy = vi.fn()
const mockUpdateRoutingPolicy = vi.fn()

vi.mock('@/features/provider/api/providerApi', () => ({
  fetchProviders: vi.fn(),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(),
  reorderProviders: vi.fn(),
  resetProviders: vi.fn(),
  addBinding: vi.fn(),
  updateBinding: vi.fn(),
  deleteBinding: vi.fn(),
  fetchRequestFormats: vi.fn(),
  fetchProviderPresets: vi.fn(),
  fetchBalance: vi.fn(),
  fetchOfficialChannels: vi.fn(),
  getRoutingPolicy: () => mockGetRoutingPolicy(),
  updateRoutingPolicy: (patch: RoutingPolicyOverride) => mockUpdateRoutingPolicy(patch),
}))

let currentPolicy: RoutingPolicy
let wrapper: VueWrapper | undefined

beforeEach(() => {
  currentPolicy = {
    stickyTtlSec: 300,
    slowTtftSec: 60,
    slowTtftAuto: false,
    firstFrameTimeoutSec: 300,
  }
  mockGetRoutingPolicy.mockReset()
  mockUpdateRoutingPolicy.mockReset()
  mockGetRoutingPolicy.mockImplementation(async () => ({ ...currentPolicy }))
  mockUpdateRoutingPolicy.mockImplementation(async (patch: RoutingPolicyOverride) => {
    currentPolicy = { ...currentPolicy, ...patch }
    return { ...currentPolicy }
  })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

async function mountSection() {
  const pinia = createPinia()
  setActivePinia(pinia)
  wrapper = mount(RoutingPolicySection, { global: { plugins: [pinia] } })
  await flushPromises()
  return { wrapper, pinia }
}

const radioByText = (w: VueWrapper, groupLabel: string, label: string) =>
  w
    .get(`[role="radiogroup"][aria-label="${groupLabel}"]`)
    .findAll('[role="radio"]')
    .find((el) => el.text() === label)!

describe('RoutingPolicySection', () => {
  it('fetches policy on mount and saves preset selections', async () => {
    const { wrapper: w } = await mountSection()
    expect(mockGetRoutingPolicy).toHaveBeenCalledTimes(1)

    await radioByText(w, '缓存粘性窗口', '15 分钟').trigger('click')
    await flushPromises()
    expect(mockUpdateRoutingPolicy).toHaveBeenLastCalledWith({ stickyTtlSec: 900 })

    await radioByText(w, '慢首字响应阈值', '30 秒').trigger('click')
    await flushPromises()
    expect(mockUpdateRoutingPolicy).toHaveBeenLastCalledWith({ slowTtftSec: 30 })

    await radioByText(w, '慢首字处理方式', '自动切换').trigger('click')
    await flushPromises()
    expect(mockUpdateRoutingPolicy).toHaveBeenLastCalledWith({ slowTtftAuto: true })

    await radioByText(w, '首字超时红线', '180 秒').trigger('click')
    await flushPromises()
    expect(mockUpdateRoutingPolicy).toHaveBeenLastCalledWith({ firstFrameTimeoutSec: 180 })
  })

  it('validates custom durations and enforces first_frame_timeout > slow_ttft', async () => {
    const { wrapper: w } = await mountSection()

    await radioByText(w, '首字超时红线', '自定义').trigger('click')
    const hardInput = w.get('input[aria-label="自定义首字超时红线"]')
    await hardInput.setValue('60')
    await hardInput.trigger('keydown', { key: 'Enter' })
    await flushPromises()

    expect(w.get('[role="alert"]').text()).toBe('首字超时红线须大于慢首字响应阈值')
    expect(mockUpdateRoutingPolicy).not.toHaveBeenCalled()

    await hardInput.setValue('150')
    await hardInput.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(mockUpdateRoutingPolicy).toHaveBeenLastCalledWith({ firstFrameTimeoutSec: 150 })
    expect(w.find('[role="alert"]').exists()).toBe(false)
  })

  it('supports seconds and minutes for custom sticky TTL and rejects out-of-range values', async () => {
    const { wrapper: w } = await mountSection()

    await radioByText(w, '缓存粘性窗口', '自定义').trigger('click')
    await radioByText(w, '缓存粘性窗口单位', '秒').trigger('click')
    const input = w.get('input[aria-label="自定义缓存粘性窗口"]')
    await input.setValue('15')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()

    expect(w.get('[role="alert"]').text()).toContain('30–86400')
    expect(mockUpdateRoutingPolicy).not.toHaveBeenCalled()

    await input.setValue('45')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(mockUpdateRoutingPolicy).toHaveBeenLastCalledWith({ stickyTtlSec: 45 })
  })

  it('rejects non-integer custom durations and clears the error when selecting a preset', async () => {
    const { wrapper: w } = await mountSection()

    await radioByText(w, '慢首字响应阈值', '自定义').trigger('click')
    const input = w.get('input[aria-label="自定义慢首字响应阈值"]')
    await input.setValue('12.5')
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()

    expect(w.get('[role="alert"]').text()).toBe('请输入有效的整数秒数')
    expect(mockUpdateRoutingPolicy).not.toHaveBeenCalled()

    await radioByText(w, '慢首字响应阈值', '60 秒（默认）').trigger('click')
    await flushPromises()
    expect(w.find('[role="alert"]').exists()).toBe(false)
    expect(w.find('input[aria-label="自定义慢首字响应阈值"]').exists()).toBe(false)
    expect(mockUpdateRoutingPolicy).not.toHaveBeenCalled()
  })

  it('veils slow-TTFT action in place without removing it when slow_ttft is off or global switching is manual', async () => {
    const { wrapper: w } = await mountSection()
    const preferenceStore = usePreferenceStore()

    // Turning off slow_ttft keeps the radiogroup mounted but veiled and disabled.
    await radioByText(w, '慢首字响应阈值', '关闭').trigger('click')
    await flushPromises()
    const slowGroup = w.get('[role="radiogroup"][aria-label="慢首字处理方式"]')
    expect(slowGroup.attributes('aria-disabled')).toBe('true')
    expect(w.find('[data-veiled="true"]').exists()).toBe(true)
    expect(w.text()).toContain('已关闭慢首字响应检测')

    mockUpdateRoutingPolicy.mockClear()
    await radioByText(w, '慢首字处理方式', '自动切换').trigger('click')
    await flushPromises()
    expect(mockUpdateRoutingPolicy).not.toHaveBeenCalled()

    // Re-enabling slow_ttft but turning on global manual channel switching veils with manual reason.
    await radioByText(w, '慢首字响应阈值', '60 秒（默认）').trigger('click')
    await flushPromises()
    expect(slowGroup.attributes('aria-disabled')).toBeUndefined()

    preferenceStore.manualChannelSwitch = true
    await flushPromises()
    expect(slowGroup.attributes('aria-disabled')).toBe('true')
    expect(w.text()).toContain('全局「渠道切换」为手动模式')
  })

  it('shows role=alert when saving fails', async () => {
    const { wrapper: w } = await mountSection()
    mockUpdateRoutingPolicy.mockRejectedValueOnce(new Error('network'))

    await radioByText(w, '缓存粘性窗口', '1 小时').trigger('click')
    await flushPromises()

    expect(w.get('[role="alert"]').text()).toBe('路由策略保存失败，请重试')
  })

  it('collapses custom inputs and restores preset radios when policy refreshes back to presets', async () => {
    currentPolicy = {
      stickyTtlSec: 45,
      slowTtftSec: 25,
      slowTtftAuto: false,
      firstFrameTimeoutSec: 90,
    }
    const { wrapper: w } = await mountSection()
    const providerStore = useProviderStore()

    expect(radioByText(w, '缓存粘性窗口', '自定义').attributes('aria-checked')).toBe('true')
    expect(
      (w.get('input[aria-label="自定义缓存粘性窗口"]').element as HTMLInputElement).value
    ).toBe('45')
    expect(radioByText(w, '慢首字响应阈值', '自定义').attributes('aria-checked')).toBe('true')
    expect(
      (w.get('input[aria-label="自定义慢首字响应阈值"]').element as HTMLInputElement).value
    ).toBe('25')
    expect(radioByText(w, '首字超时红线', '自定义').attributes('aria-checked')).toBe('true')
    expect(
      (w.get('input[aria-label="自定义首字超时红线"]').element as HTMLInputElement).value
    ).toBe('90')

    currentPolicy = {
      stickyTtlSec: 300,
      slowTtftSec: 60,
      slowTtftAuto: false,
      firstFrameTimeoutSec: 300,
    }
    await providerStore.fetchRoutingPolicy(true)
    await flushPromises()

    expect(w.find('input[aria-label="自定义缓存粘性窗口"]').exists()).toBe(false)
    expect(w.find('input[aria-label="自定义慢首字响应阈值"]').exists()).toBe(false)
    expect(w.find('input[aria-label="自定义首字超时红线"]').exists()).toBe(false)
    expect(radioByText(w, '缓存粘性窗口', '5 分钟（默认）').attributes('aria-checked')).toBe('true')
    expect(radioByText(w, '缓存粘性窗口', '自定义').attributes('aria-checked')).toBe('false')
    expect(radioByText(w, '慢首字响应阈值', '60 秒（默认）').attributes('aria-checked')).toBe(
      'true'
    )
    expect(radioByText(w, '慢首字响应阈值', '自定义').attributes('aria-checked')).toBe('false')
    expect(radioByText(w, '首字超时红线', '300 秒（默认）').attributes('aria-checked')).toBe('true')
    expect(radioByText(w, '首字超时红线', '自定义').attributes('aria-checked')).toBe('false')
  })
})
