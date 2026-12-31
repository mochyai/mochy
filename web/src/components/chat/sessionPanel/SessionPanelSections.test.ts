import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const api = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  fetchSessionMachine: vi.fn(),
  fetchDefaultMachine: vi.fn(),
  fetchHostMachine: vi.fn(),
}))

vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  ...api,
}))

import SessionPanelSections from './SessionPanelSections.vue'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { draft as makeDraft, machine } from './testSupport'

let wrapper: VueWrapper | undefined

describe('SessionPanelSections mounted machine status', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    api.fetchMachines.mockResolvedValue([machine({ id: 'm-1', online: true })])
    api.fetchSessionMachine.mockResolvedValue('')
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: 'm-host', sandbox: true })
    api.fetchHostMachine.mockResolvedValue({
      pairing: false,
      host: machine({ id: 'm-host', name: 'Studio', hostname: 'studio', online: false }),
    })
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
  })

  it('treats unknown/revoked mounted machines and offline host machines as offline instead of defaulting to online', async () => {
    const machines = useMachineStore()
    await machines.load()
    await machines.loadDefault()
    await machines.loadHost()
    machines.branchEnvs['thread-1'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '',
      mountedMachineIds: ['m-revoked', 'm-host', 'm-1'],
      mountedWorlds: [],
    }

    wrapper = mount(SessionPanelSections, {
      props: {
        draft: makeDraft(),
        section: 'machine',
        conversationId: 'thread-1',
        tools: [],
        skills: [],
        running: [],
        ended: [],
        monitors: { active: [], ended: [] },
      },
    })
    await flushPromises()

    expect(
      wrapper.get('[data-mounted-env="machine:m-revoked"] button').attributes('disabled')
    ).toBeDefined()
    expect(
      wrapper.get('[data-mounted-env="machine:m-host"] button').attributes('disabled')
    ).toBeDefined()
    expect(
      wrapper.get('[data-mounted-env="machine:m-1"] button').attributes('disabled')
    ).toBeUndefined()
  })
})
