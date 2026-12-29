import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { DEFAULT_ROUTING_POLICY, type ProbeResult, type ProbeTarget } from '@/features/provider'
import ChannelNewPage from './ChannelNewPage.vue'

const mockProbeChannel =
  vi.fn<(target: ProbeTarget, signal?: AbortSignal) => Promise<ProbeResult>>()

vi.mock('@/features/provider/api/providerApi', () => ({
  fetchProviders: vi.fn(async () => []),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(),
  reorderProviders: vi.fn(),
  resetProviders: vi.fn(),
  addBinding: vi.fn(),
  updateBinding: vi.fn(),
  replaceBinding: vi.fn(),
  deleteBinding: vi.fn(),
  fetchRequestFormats: vi.fn(async () => ['openai', 'openairesponses', 'anthropic', 'google']),
  fetchProviderPresets: vi.fn(async () => []),
  fetchBalance: vi.fn(),
  fetchOfficialChannels: vi.fn(async () => []),
  getRoutingPolicy: vi.fn(async () => ({ ...DEFAULT_ROUTING_POLICY })),
  updateRoutingPolicy: vi.fn(),
  probeChannel: (target: ProbeTarget, signal?: AbortSignal) => mockProbeChannel(target, signal),
  matchUpstream: vi.fn(async () => ''),
}))

vi.mock('@/features/provider/api/modelApi', () => ({
  fetchModelPresets: vi.fn(async () => []),
}))

vi.mock('@/features/machines/api/machineApi', () => ({
  fetchMachines: vi.fn(async () => []),
}))

vi.mock('@/shared/api/capabilitiesApi', () => ({
  fetchCapabilities: vi.fn(async () => ({ browser_model_requests: false })),
}))

let wrapper: VueWrapper | undefined

async function mountPage() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      {
        name: 'settings',
        path: '/chat/settings/:section?/:sub*',
        component: { template: '<div />' },
      },
    ],
  })
  await router.push('/chat/settings/channels/new')
  await router.isReady()
  wrapper = mount(ChannelNewPage, {
    attachTo: document.body,
    global: { plugins: [pinia, router] },
  })
  await flushPromises()
  return wrapper
}

const baseInput = (w: VueWrapper) => w.get('input[type="url"]')
const keyInput = (w: VueWrapper) => w.get('input[type="password"]')
const formatButton = (w: VueWrapper) => w.get('button[aria-haspopup="dialog"]')

beforeEach(() => {
  vi.useFakeTimers()
  mockProbeChannel.mockReset()
  mockProbeChannel.mockResolvedValue({ auth: 'ok', models: [] })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  document.body.innerHTML = ''
  vi.useRealTimers()
})

describe('ChannelNewPage custom channel auto-detection', () => {
  it('normalizes pasted endpoint tails on Base URL blur and switches format locally', async () => {
    const w = await mountPage()
    const input = baseInput(w)

    await input.setValue('https://relay.example.com/v1/responses')
    await input.trigger('blur')
    await flushPromises()

    expect((input.element as HTMLInputElement).value).toBe('https://relay.example.com/v1')
    expect(formatButton(w).text()).toContain('OpenAI Responses')
  })

  it('infers format locally from exclusive API key prefixes before probing completes', async () => {
    const w = await mountPage()
    await keyInput(w).setValue('sk-ant-api03-secret')
    await flushPromises()

    expect(formatButton(w).text()).toContain('Anthropic')
  })

  it('debounces Step-1 probe for custom channels, applies detected formats/endpoints, and does not loop', async () => {
    mockProbeChannel.mockResolvedValue({
      auth: 'ok',
      models: [{ id: 'gpt-5' }, { id: 'claude-sonnet-4-5' }],
      detectedFormats: ['openai', 'openairesponses', 'anthropic'],
      detectedEndpoints: {
        anthropic: { mode: 'base', url: 'https://relay.example.com' },
      },
    })

    const w = await mountPage()
    await baseInput(w).setValue('https://relay.example.com/v1')
    await keyInput(w).setValue('sk-relay-key')
    await flushPromises()
    expect(mockProbeChannel).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(600)
    await flushPromises()

    expect(mockProbeChannel).toHaveBeenCalledTimes(1)
    expect(formatButton(w).text()).toBe('OpenAI 兼容 · OpenAI Responses · Anthropic')
    expect(w.get('[role="status"]').text()).toContain(
      '已识别 OpenAI 兼容 / OpenAI Responses / Anthropic'
    )

    // Waiting another full debounce cycle must not trigger a duplicate probe.
    await vi.advanceTimersByTimeAsync(1200)
    await flushPromises()
    expect(mockProbeChannel).toHaveBeenCalledTimes(1)
  })

  it('stops auto-overwriting formats once the user manually edits them', async () => {
    mockProbeChannel.mockResolvedValue({
      auth: 'ok',
      models: [{ id: 'gpt-5' }],
      detectedFormats: ['openai', 'openairesponses', 'anthropic'],
    })

    const w = await mountPage()
    await formatButton(w).trigger('click')
    await flushPromises()

    const googleBox = [
      ...document.querySelectorAll<HTMLButtonElement>(
        '[role="group"][aria-label="接口格式"] [role="checkbox"]'
      ),
    ].find((el) => el.textContent?.includes('Gemini'))!
    googleBox.click()
    await flushPromises()

    const doneBtn = [...document.querySelectorAll<HTMLButtonElement>('button')].find(
      (b) => b.textContent?.trim() === '完成'
    )!
    doneBtn.click()
    await flushPromises()

    expect(formatButton(w).text()).toBe('OpenAI 兼容 · Gemini')

    // Local URL tail normalization, key prefix, and backend detection must all respect user choice.
    const urlEl = baseInput(w)
    await urlEl.setValue('https://relay.example.com/v1/responses')
    await urlEl.trigger('blur')
    await keyInput(w).setValue('sk-ant-api03-test')
    await vi.advanceTimersByTimeAsync(600)
    await flushPromises()

    expect((urlEl.element as HTMLInputElement).value).toBe('https://relay.example.com/v1/responses')
    expect(formatButton(w).text()).toBe('OpenAI 兼容 · Gemini')
  })

  it('normalizes pasted endpoint tails before probing even without blur', async () => {
    mockProbeChannel.mockResolvedValue({
      auth: 'ok',
      models: [{ id: 'gpt-5' }],
      detectedFormats: ['openairesponses'],
    })

    const w = await mountPage()
    await keyInput(w).setValue('sk-relay-key')
    await baseInput(w).setValue('https://relay.example.com/v1/responses')
    await vi.advanceTimersByTimeAsync(600)
    await flushPromises()

    expect(mockProbeChannel).toHaveBeenCalledTimes(1)
    expect(mockProbeChannel.mock.calls[0]?.[0]).toMatchObject({
      baseUrl: 'https://relay.example.com/v1',
      formats: ['openairesponses'],
    })
    expect((baseInput(w).element as HTMLInputElement).value).toBe('https://relay.example.com/v1')
  })

  it('clears auto-detected endpoints when Base URL changes to another host', async () => {
    mockProbeChannel
      .mockResolvedValueOnce({
        auth: 'ok',
        models: [{ id: 'claude-sonnet-4-5' }],
        detectedFormats: ['openai', 'anthropic'],
        detectedEndpoints: {
          anthropic: { mode: 'base', url: 'https://site-a.example.com' },
        },
      })
      .mockResolvedValueOnce({
        auth: 'ok',
        models: [{ id: 'gpt-5' }],
        detectedFormats: ['openai'],
      })

    const w = await mountPage()
    await baseInput(w).setValue('https://site-a.example.com/v1')
    await keyInput(w).setValue('sk-site-a')
    await vi.advanceTimersByTimeAsync(600)
    await flushPromises()
    expect(formatButton(w).text()).toBe('OpenAI 兼容 · Anthropic')

    // Switching Base URL to site B must clear site A's auto-detected endpoint before probing.
    await baseInput(w).setValue('https://site-b.example.com/v1')
    await keyInput(w).setValue('sk-site-b')
    await vi.advanceTimersByTimeAsync(600)
    await flushPromises()

    expect(mockProbeChannel).toHaveBeenCalledTimes(2)
    expect(mockProbeChannel.mock.calls[1]?.[0]).toMatchObject({
      baseUrl: 'https://site-b.example.com/v1',
      formats: ['openai'],
      endpoints: {},
    })
    expect(formatButton(w).text()).toBe('OpenAI 兼容')
  })

  it('auto-probes local loopback URLs on Step 1 even without an API key', async () => {
    mockProbeChannel.mockResolvedValue({
      auth: 'unknown',
      models: [{ id: 'qwen3:8b' }],
      detectedFormats: ['openai'],
    })

    const w = await mountPage()
    await baseInput(w).setValue('http://localhost:11434/v1')
    await vi.advanceTimersByTimeAsync(600)
    await flushPromises()

    expect(mockProbeChannel).toHaveBeenCalledTimes(1)
    expect(w.get('[role="status"]').text()).toContain('已识别 OpenAI 兼容 · 渠道有 1 个模型')
  })
})
