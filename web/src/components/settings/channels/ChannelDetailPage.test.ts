import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { computed, ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { DeploymentUI } from '@/extensions/ui'
import {
  DEFAULT_ROUTING_POLICY,
  useOfficialChannelStore,
  useProviderStore,
  type ChannelBalance,
  type OfficialChannel,
  type Provider,
} from '@/features/provider'
import BalanceCard from '../ui/BalanceCard.vue'
import ChannelDetailPage from './ChannelDetailPage.vue'

const deploymentUI = ref<DeploymentUI | undefined>(undefined)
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
  fetchOfficialChannels: () => Promise.resolve([]),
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

async function mountDetail(
  id: string,
  seed: { official?: OfficialChannel[]; providers?: Provider[] }
) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const officialStore = useOfficialChannelStore()
  const providerStore = useProviderStore()
  if (seed.official) officialStore.channels = seed.official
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
  await router.push(`/chat/settings/channels/${id}`)
  await router.isReady()

  wrapper = mount(ChannelDetailPage, {
    props: { id },
    global: { plugins: [pinia, router] },
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  localStorage.clear()
  deploymentUI.value = undefined
  mockFetchBalance.mockReset()
  mockFetchBalance.mockResolvedValue({ kind: 'account', amount: '15.00', currency: 'USD' })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

describe('ChannelDetailPage deployment balance formatter seam', () => {
  it('formats official channel balance when formatChannelBalance is provided', async () => {
    const formatter = vi.fn<NonNullable<DeploymentUI['formatChannelBalance']>>(() => '125 pts')
    deploymentUI.value = { id: 'ext', formatChannelBalance: formatter }

    const w = await mountDetail(officialFixture.id, { official: [{ ...officialFixture }] })

    expect(formatter).toHaveBeenCalledWith({
      id: 'managed:default',
      balance: 12.5,
      currency: 'USD',
    })
    expect(w.findComponent(BalanceCard).props('value')).toBe('125 pts')
    expect(w.text()).toContain('125 pts')
  })

  it('preserves default money formatting when formatChannelBalance is absent or returns empty', async () => {
    const wDefault = await mountDetail(officialFixture.id, {
      official: [{ ...officialFixture, currency: undefined }],
    })
    expect(wDefault.findComponent(BalanceCard).props('value')).toBe('¥12.50')
    wDefault.unmount()

    const emptyFormatter = vi.fn<NonNullable<DeploymentUI['formatChannelBalance']>>(() => '')
    deploymentUI.value = { id: 'ext', formatChannelBalance: emptyFormatter }
    const wEmpty = await mountDetail(officialFixture.id, { official: [{ ...officialFixture }] })
    expect(emptyFormatter).toHaveBeenCalledWith({
      id: 'managed:default',
      balance: 12.5,
      currency: 'USD',
    })
    expect(wEmpty.findComponent(BalanceCard).props('value')).toBe('$12.50')
  })

  it('leaves user-added BYOK channel balances untouched', async () => {
    const formatter = vi.fn<NonNullable<DeploymentUI['formatChannelBalance']>>(() => '999 pts')
    deploymentUI.value = { id: 'ext', formatChannelBalance: formatter }

    const w = await mountDetail(ownProviderFixture.id, { providers: [{ ...ownProviderFixture }] })

    expect(formatter).not.toHaveBeenCalled()
    expect(w.findComponent(BalanceCard).props('value')).toBe('$15.00')
    expect(w.text()).toContain('$15.00')
  })
})
