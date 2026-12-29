import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChannelRoutingSection from './ChannelRoutingSection.vue'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import type { RoutingPolicy } from '@/features/provider/types'
import type { RoutingPolicyDraft } from '@/features/provider/routingPolicy'
import { draftProblem, type ChannelDraft } from '@/features/settings/channels/channelRules'

const mockGetRoutingPolicy = vi.fn()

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
  updateRoutingPolicy: vi.fn(),
}))

const defaults: RoutingPolicy = {
  stickyTtlSec: 300,
  slowTtftSec: 60,
  slowTtftAuto: false,
  firstFrameTimeoutSec: 300,
}

let wrapper: VueWrapper | undefined

beforeEach(() => {
  mockGetRoutingPolicy.mockReset()
  mockGetRoutingPolicy.mockResolvedValue({ ...defaults })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

async function mountHost(initial: RoutingPolicyDraft = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const model = ref<RoutingPolicyDraft>({ ...initial })
  const Host = defineComponent({
    components: { ChannelRoutingSection },
    setup: () => ({ model }),
    template: '<ChannelRoutingSection v-model="model" />',
  })
  wrapper = mount(Host, { global: { plugins: [pinia] } })
  await flushPromises()
  return { wrapper, model }
}

const radioByText = (w: VueWrapper, groupLabel: string, label: string) =>
  w
    .get(`[role="radiogroup"][aria-label="${groupLabel}"]`)
    .findAll('[role="radio"]')
    .find((el) => el.text() === label)!

describe('ChannelRoutingSection', () => {
  it('starts collapsed with user defaults summary, allows per-field override and one-click reset', async () => {
    const { wrapper: w, model } = await mountHost()

    const toggle = w.get('button[aria-expanded]')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(w.text()).toContain('全部跟随全局默认')
    expect(w.text()).toContain('粘性 5 分钟')

    await toggle.trigger('click')
    expect(toggle.attributes('aria-expanded')).toBe('true')

    await radioByText(w, '单渠道缓存粘性窗口模式', '自定义').trigger('click')
    await radioByText(w, '单渠道缓存粘性窗口', '30 分钟').trigger('click')
    expect(model.value).toEqual({ stickyTtlSec: 1800 })
    expect(w.text()).toContain('已覆盖 1 项')

    await radioByText(w, '单渠道首字超时红线模式', '自定义').trigger('click')
    await radioByText(w, '单渠道首字超时红线', '180 秒').trigger('click')
    expect(model.value).toEqual({ stickyTtlSec: 1800, firstFrameTimeoutSec: 180 })
    expect(w.text()).toContain('已覆盖 2 项')

    await w
      .findAll('button')
      .find((b) => b.text() === '恢复跟随默认')!
      .trigger('click')
    expect(model.value).toEqual({})
    expect(w.text()).toContain('全部跟随全局默认')
  })

  it('shows cross-layer warning when slow_ttft override meets or exceeds inherited redline', async () => {
    const { wrapper: w } = await mountHost({ slowTtftSec: 300 })
    await w.get('button[aria-expanded]').trigger('click')

    expect(w.find('[role="alert"]').exists()).toBe(false)
    expect(w.text()).toContain('建议同时调大红线')
  })

  it('shows role=alert on same-layer invalid override', async () => {
    const { wrapper: w } = await mountHost({ slowTtftSec: 120, firstFrameTimeoutSec: 60 })
    expect(w.get('[role="alert"]').text()).toBe('首字超时红线须大于慢首字响应阈值')
  })

  it('veils slow_ttft_auto and warns when global manual channel switch is enabled', async () => {
    const { wrapper: w } = await mountHost({ slowTtftAuto: true })
    const prefs = usePreferenceStore()
    prefs.manualChannelSwitch = true
    await flushPromises()

    await w.get('button[aria-expanded]').trigger('click')
    expect(
      w.get('[role="radiogroup"][aria-label="单渠道慢首字处理方式"]').attributes('aria-disabled')
    ).toBe('true')
    expect(w.text()).toContain('全局「渠道切换」为手动模式')
  })

  it('initializes exact non-preset user defaults when toggling fields from inherit to custom', async () => {
    mockGetRoutingPolicy.mockResolvedValue({
      stickyTtlSec: 45,
      slowTtftSec: 25,
      slowTtftAuto: false,
      firstFrameTimeoutSec: 90,
    })
    const { wrapper: w, model } = await mountHost()
    await w.get('button[aria-expanded]').trigger('click')

    await radioByText(w, '单渠道缓存粘性窗口模式', '自定义').trigger('click')
    expect(model.value.stickyTtlSec).toBe(45)
    expect(
      (w.get('input[aria-label="单渠道自定义缓存粘性窗口"]').element as HTMLInputElement).value
    ).toBe('45')
    expect(radioByText(w, '单渠道缓存粘性窗口单位', '秒').attributes('aria-checked')).toBe('true')

    await radioByText(w, '单渠道慢首字响应阈值模式', '自定义').trigger('click')
    expect(model.value.slowTtftSec).toBe(25)
    expect(
      (w.get('input[aria-label="单渠道自定义慢首字响应阈值"]').element as HTMLInputElement).value
    ).toBe('25')

    await radioByText(w, '单渠道首字超时红线模式', '自定义').trigger('click')
    expect(model.value.firstFrameTimeoutSec).toBe(90)
    expect(
      (w.get('input[aria-label="单渠道自定义首字超时红线"]').element as HTMLInputElement).value
    ).toBe('90')
  })

  it('stores invalid custom drafts without emitting NaN, shows 待修正 in summary, and clears on fix or inherit', async () => {
    const { wrapper: w, model } = await mountHost({ stickyTtlSec: 45 })
    await w.get('button[aria-expanded]').trigger('click')

    const input = w.get('input[aria-label="单渠道自定义缓存粘性窗口"]')
    expect((input.element as HTMLInputElement).value).toBe('45')

    await input.setValue('abc')
    expect(model.value.stickyTtlSec).toEqual({ raw: '', unit: 'sec' })
    expect(w.text()).not.toContain('NaN')
    expect(w.text()).toContain('粘性 待修正')
    expect(w.get('[role="alert"]').text()).toBe('请输入有效的整数时长')

    await input.setValue('12.5')
    expect(model.value.stickyTtlSec).toEqual({ raw: '12.5', unit: 'sec' })
    expect(w.text()).not.toContain('NaN')
    expect(w.text()).toContain('粘性 待修正')
    expect(w.get('[role="alert"]').text()).toBe('请输入有效的整数时长')

    await input.setValue('')
    expect(model.value.stickyTtlSec).toEqual({ raw: '', unit: 'sec' })
    expect(w.text()).not.toContain('NaN')
    expect(w.get('[role="alert"]').text()).toBe('请输入有效的整数时长')

    await input.setValue('15')
    expect(model.value.stickyTtlSec).toEqual({ raw: '15', unit: 'sec' })
    expect(w.get('[role="alert"]').text()).toContain('30–86400')
    expect(w.text()).toContain('粘性 待修正')

    await input.setValue('75')
    expect(model.value.stickyTtlSec).toBe(75)
    expect(w.find('[role="alert"]').exists()).toBe(false)
    expect(w.text()).toContain('粘性 75 秒')

    await input.setValue('')
    expect(w.get('[role="alert"]').text()).toBe('请输入有效的整数时长')
    await radioByText(w, '单渠道缓存粘性窗口模式', '跟随默认').trigger('click')
    expect(model.value).toEqual({})
    expect(w.find('[role="alert"]').exists()).toBe(false)
  })

  it('preserves invalid custom duration across step-switch unmount/remount and resets cleanly from draft', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const step = ref(0)
    const draft = ref<ChannelDraft>({
      name: 'Relay',
      baseUrl: 'https://api.example.com/v1',
      apiKey: '',
      formats: ['openai'],
      endpoints: {},
      executionMode: 'server',
      machineId: '',
      routingPolicy: {},
    })

    const Host = defineComponent({
      components: { ChannelRoutingSection },
      setup: () => ({ step, draft }),
      template: '<ChannelRoutingSection v-if="step === 0" v-model="draft.routingPolicy" />',
    })
    wrapper = mount(Host, { global: { plugins: [pinia] } })
    await flushPromises()

    await wrapper.get('button[aria-expanded]').trigger('click')
    await radioByText(wrapper, '单渠道缓存粘性窗口模式', '自定义').trigger('click')
    await radioByText(wrapper, '单渠道缓存粘性窗口', '自定义').trigger('click')
    const input = wrapper.get('input[aria-label="单渠道自定义缓存粘性窗口"]')
    await input.setValue('9999')

    expect(draft.value.routingPolicy.stickyTtlSec).toEqual({ raw: '9999', unit: 'min' })
    expect(draftProblem(draft.value)).toContain('30–86400')
    expect(wrapper.text()).toContain('粘性 待修正')

    // Switching to Step 2 unmounts ChannelRoutingSection; draft still holds the invalid input
    // and draftProblem still blocks submission.
    step.value = 1
    await flushPromises()
    expect(wrapper.find('input[aria-label="单渠道自定义缓存粘性窗口"]').exists()).toBe(false)
    expect(draft.value.routingPolicy.stickyTtlSec).toEqual({ raw: '9999', unit: 'min' })
    expect(draftProblem(draft.value)).toContain('30–86400')

    // Switching back to Step 1 auto-expands the section and restores the exact typed value and unit.
    step.value = 0
    await flushPromises()
    expect(wrapper.get('button[aria-expanded]').attributes('aria-expanded')).toBe('true')
    const restored = wrapper.get('input[aria-label="单渠道自定义缓存粘性窗口"]')
    expect((restored.element as HTMLInputElement).value).toBe('9999')
    expect(restored.attributes('aria-invalid')).toBe('true')
    expect(radioByText(wrapper, '单渠道缓存粘性窗口单位', '分钟').attributes('aria-checked')).toBe(
      'true'
    )
    expect(wrapper.get('[role="alert"]').text()).toContain('30–86400')
    expect(wrapper.text()).toContain('粘性 待修正')

    // Replacing draft.routingPolicy externally (as Cancel/Reset does) resets inputs with no ref chain.
    draft.value.routingPolicy = { stickyTtlSec: 300 }
    await flushPromises()
    expect(wrapper.find('input[aria-label="单渠道自定义缓存粘性窗口"]').exists()).toBe(false)
    expect(radioByText(wrapper, '单渠道缓存粘性窗口', '5 分钟').attributes('aria-checked')).toBe(
      'true'
    )
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)
    expect(draftProblem(draft.value)).toBe('')
  })
})
