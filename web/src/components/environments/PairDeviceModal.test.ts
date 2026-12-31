import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { notifyMachinesChanged, onMachinesChanged } from '@/shared/lib/machineEvents'
import type { UserMachine } from '@/features/machines/types'

const api = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  fetchPairPreview: vi.fn(),
  confirmPair: vi.fn(),
  fetchPairPreviewByToken: vi.fn(),
  confirmPairByToken: vi.fn(),
  fetchDownloadURL: vi.fn(),
  fetchDefaultMachine: vi.fn(),
}))

vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  ...api,
}))

vi.mock('@/shared/api/base', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/shared/api/base')>()),
  getRuntimeApiOrigin: () => 'https://mochy.example.com',
}))

import PairDeviceModal from './PairDeviceModal.vue'

const machine = (overrides: Partial<UserMachine> = {}): UserMachine => ({
  id: 'm-new',
  name: 'Studio',
  os: 'darwin',
  arch: 'arm64',
  hostname: 'studio.local',
  fingerprint: 'SHA256:xyz',
  client_version: '0.7.0',
  online: true,
  created_at: '2026-10-01T00:00:00Z',
  last_seen_at: null,
  ...overrides,
})

const preview = {
  code: 'ABCD-EFGH',
  hostname: 'studio.local',
  os: 'darwin',
  arch: 'arm64',
  fingerprint: 'SHA256:xyz',
  client_version: '0.7.0',
  expires_at: '2026-10-01T00:10:00Z',
}

type DisposablePinia = ReturnType<typeof createPinia> & { _e?: { stop: () => void } }
let activePinia: DisposablePinia | undefined
const resetPinia = () => {
  activePinia?._e?.stop()
  activePinia = createPinia() as DisposablePinia
  setActivePinia(activePinia)
  return activePinia
}

let wrapper: VueWrapper | undefined

describe('PairDeviceModal', () => {
  beforeEach(() => {
    resetPinia()
    vi.clearAllMocks()
    api.fetchDownloadURL.mockResolvedValue('https://dl.example.com/mochy/latest')
    api.fetchMachines.mockResolvedValue([])
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    api.fetchPairPreview.mockResolvedValue(preview)
    api.confirmPair.mockResolvedValue({ status: 'confirmed' })
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
    activePinia?._e?.stop()
    activePinia = undefined
    vi.useRealTimers()
  })

  it('completes pairing immediately on machine push without waiting for the 3s fallback poll', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    wrapper = mount(PairDeviceModal, {
      props: { isOpen: true },
      global: {
        stubs: {
          BaseDialog: {
            props: ['isOpen'],
            template: '<div v-if="isOpen"><slot /></div>',
          },
        },
      },
    })
    await flushPromises()

    await wrapper.get('#env-pair-code').setValue('ABCD-EFGH')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    await wrapper.get('#env-pair-name').setValue('Studio')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('请在电脑终端输入 y 确认配对')

    const paired = machine()
    api.fetchMachines.mockResolvedValue([paired])
    const defaultReadsBeforePush = api.fetchDefaultMachine.mock.calls.length
    notifyMachinesChanged({ resync: false })
    await flushPromises()

    expect(wrapper.emitted('paired')).toEqual([[paired]])
    expect(wrapper.emitted('close')).toHaveLength(1)
    // Push already triggered store.loadDefault(); finishPairing must not double-fetch default.
    expect(api.fetchDefaultMachine.mock.calls.length).toBe(defaultReadsBeforePush + 1)

    // Subsequent poll intervals must not emit duplicate paired events.
    await vi.advanceTimersByTimeAsync(6000)
    await flushPromises()
    expect(wrapper.emitted('paired')).toHaveLength(1)
  })

  it('notifies all machine subscribers through the unified refresh entry when completed via 3s fallback poll', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const notifications: Array<{ resync: boolean }> = []
    const off = onMachinesChanged((ev) => notifications.push(ev))
    try {
      wrapper = mount(PairDeviceModal, {
        props: { isOpen: true },
        global: {
          stubs: {
            BaseDialog: {
              props: ['isOpen'],
              template: '<div v-if="isOpen"><slot /></div>',
            },
          },
        },
      })
      await flushPromises()

      await wrapper.get('#env-pair-code').setValue('ABCD-EFGH')
      await wrapper.get('form').trigger('submit')
      await flushPromises()
      await wrapper.get('#env-pair-name').setValue('Studio')
      await wrapper.get('form').trigger('submit')
      await flushPromises()

      const paired = machine()
      api.fetchMachines.mockResolvedValue([paired])
      const listCallsBeforePoll = api.fetchMachines.mock.calls.length
      const defaultReadsBeforePoll = api.fetchDefaultMachine.mock.calls.length
      await vi.advanceTimersByTimeAsync(3000)
      await flushPromises()

      expect(wrapper.emitted('paired')).toEqual([[paired]])
      expect(notifications).toEqual([{ resync: false }])
      // Polling fetched /api/machines once and synced default without re-fetching /api/machines.
      expect(api.fetchMachines.mock.calls.length).toBe(listCallsBeforePoll + 1)
      expect(api.fetchDefaultMachine.mock.calls.length).toBe(defaultReadsBeforePoll + 1)
    } finally {
      off()
    }
  })
})
