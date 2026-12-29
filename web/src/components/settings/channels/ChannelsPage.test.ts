import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { computed, ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { DeploymentUI } from '@/extensions/ui'
import {
  DEFAULT_ROUTING_POLICY,
  useProviderStore,
  type ChannelBalance,
  type OfficialChannel,
  type Provider,
} from '@/features/provider'
import ChannelsPage from './ChannelsPage.vue'

const deploymentUI = ref<DeploymentUI | undefined>(undefined)
const mockFetchOfficialChannels = vi.fn<() => Promise<OfficialChannel[]>>()
const mockFetchBalance = vi.fn<(id: string) => Promise<ChannelBalance>>()

vi.mock('@/extensions/ui', () => ({
  useDeploymentUI: () => computed(() => deploymentUI.value),
}))

vi.mock('@/features/provider/api/providerApi', () => ({
  fetchProviders: () => Promise.resolve([]),
  createProvider: vi.fn(),
  updateProvider: vi.fn(),
  deleteProvider: vi.fn(),
  reorderProviders: vi.fn(),
  resetProviders: vi.fn(),
  addBinding: vi.fn(),
  updateBinding: vi.fn(),
  replaceBinding: vi.fn(),
  deleteBinding: vi.fn(),
  fetchRequestFormats: () => Promise.resolve(['openai']),
  fetchProviderPresets: () => Promise.resolve([]),
  fetchBalance: (id: string) => mockFetchBalance(id),
  fetchOfficialChannels: () => mockFetchOfficialChannels(),
  getRoutingPolicy: () => Promise.resolve({ ...DEFAULT_ROUTING_POLICY }),
  updateRoutingPolicy: vi.fn(),
  probeChannel: vi.fn(),
  matchUpstream: () => Promise.resolve(''),
}))

vi.mock('@/features/provider/api/modelApi', () => ({
  fetchModels: () => Promise.resolve([]),
  fetchModelPresets: () => Promise.resolve([]),
  createModel: vi.fn(),
  updateModel: vi.fn(),
  deleteModel: vi.fn(),
  reorderModels: vi.fn(),
  resetModels: vi.fn(),
}))

vi.mock('@/features/machines/api/machineApi', () => ({
  fetchMachines: () => Promise.resolve([]),
  fetchDefaultMachine: () => Promise.resolve(null),
  fetchHostMachine: () => Promise.resolve({ pairing: false, host: null }),
}))

vi.mock('@/shared/api/capabilitiesApi', () => ({
  fetchCapabilities: () => Promise.resolve({ browser_model_requests: false }),
}))

const officialFixture: OfficialChannel = {
  id: 'managed:default',
  name: 'Hosted Channel',
  label: '官方',
  currency: 'USD',
  models: ['gpt-5'],
  balance: 12.5,
  position: 0,
}

const ownProviderFixture: Provider = {
  id: 'own-1',
  name: 'My Relay',
  enabled: true,
  executionMode: 'server',
  machineId: '',
  inlineImages: false,
  baseUrl: 'https://relay.example.com/v1',
  hasApiKey: true,
  supportedFormats: ['openai'],
  endpoints: {},
  bindings: [],
  position: 1,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
  balanceAdapter: 'billing_compat',
}

let wrapper: VueWrapper | undefined

async function mountPage(seed: { official?: OfficialChannel[]; providers?: Provider[] }) {
  const pinia = createPinia()
  setActivePinia(pinia)
  mockFetchOfficialChannels.mockResolvedValue(seed.official ?? [])
  const providerStore = useProviderStore()
  if (seed.providers) providerStore.providers = seed.providers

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
  await router.push('/chat/settings/channels')
  await router.isReady()

  wrapper = mount(ChannelsPage, {
    global: { plugins: [pinia, router] },
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  localStorage.clear()
  deploymentUI.value = undefined
  mockFetchOfficialChannels.mockReset()
  mockFetchOfficialChannels.mockResolvedValue([])
  mockFetchBalance.mockReset()
  mockFetchBalance.mockResolvedValue({ kind: 'account', amount: '15.00', currency: 'USD' })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

describe('ChannelsPage deployment balance formatter seam', () => {
  it('formats official channel row balances while keeping user-added BYOK balances untouched', async () => {
    const formatter = vi.fn<NonNullable<DeploymentUI['formatChannelBalance']>>(() => '125 pts')
    deploymentUI.value = { id: 'ext', formatChannelBalance: formatter }

    const w = await mountPage({
      official: [{ ...officialFixture }],
      providers: [{ ...ownProviderFixture }],
    })

    expect(formatter).toHaveBeenCalledWith({
      id: 'managed:default',
      balance: 12.5,
      currency: 'USD',
    })
    for (const call of formatter.mock.calls) {
      expect(call[0]).toEqual({
        id: 'managed:default',
        balance: 12.5,
        currency: 'USD',
      })
    }

    const officialBadge = w.get('[aria-label="余额 125 pts"]')
    expect(officialBadge.text()).toBe('125 pts')
    expect(officialBadge.attributes('title')).toBe('余额 125 pts')

    const ownBadge = w.get('[aria-label="余额 $15.00"]')
    expect(ownBadge.text()).toBe('$15.00')
    expect(ownBadge.attributes('title')).toBe('余额 $15.00')
  })

  it('keeps exhausted status and low-balance label when formatting an exhausted official channel', async () => {
    deploymentUI.value = { id: 'ext', formatChannelBalance: () => '0 pts' }

    const w = await mountPage({
      official: [{ ...officialFixture, balance: 0 }],
    })

    const badge = w.get('[aria-label="余额不足 0 pts"]')
    expect(badge.text()).toBe('0 pts')
    expect(badge.attributes('title')).toBe('余额不足 0 pts')
    expect(w.text()).toContain('渠道余额已用尽 · 将被跳过')
  })

  it('preserves default money formatting when formatChannelBalance is absent or returns empty', async () => {
    const wDefault = await mountPage({
      official: [{ ...officialFixture, currency: undefined }],
    })
    expect(wDefault.get('[aria-label="余额 ¥12.50"]').text()).toBe('¥12.50')
    wDefault.unmount()

    deploymentUI.value = { id: 'ext', formatChannelBalance: () => '' }
    const wEmpty = await mountPage({
      official: [{ ...officialFixture }],
    })
    expect(wEmpty.get('[aria-label="余额 $12.50"]').text()).toBe('$12.50')
  })
})
