import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import type { ContainerDetail } from '@/features/container-inspector'
import type { UserMachine } from '@/features/machines/types'

const routerMock = vi.hoisted(() => ({
  push: vi.fn(),
  replace: vi.fn(),
}))

const routeMock = vi.hoisted(() => ({
  query: {} as Record<string, unknown>,
}))

const containerApi = vi.hoisted(() => ({
  fetchContainers: vi.fn(),
}))

const machineApi = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  fetchHostMachine: vi.fn(),
  fetchDefaultMachine: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRoute: () => routeMock,
  useRouter: () => routerMock,
}))

vi.mock('@/features/container-inspector/api/containerApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/container-inspector/api/containerApi')>()),
  ...containerApi,
}))

vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  ...machineApi,
}))

import EnvironmentsMasterList from './EnvironmentsMasterList.vue'
import { VIRTUAL_EMPTY_ID } from './envDisplay'
import { notifyMachinesChanged } from '@/shared/lib/machineEvents'

const makeEnv = (overrides: Partial<ContainerDetail> = {}): ContainerDetail => ({
  id: 'c-1',
  world_id: 'w-1',
  kind: 'container',
  lifecycle: 'persistent_workspace',
  trust: 'personal',
  persistent: true,
  is_default: true,
  image: 'debian:bookworm-slim',
  state: 'running',
  status: 'Up 5m',
  work_dir: '/workspace',
  network_mode: 'mochy-sandbox',
  created: 1700000000,
  ...overrides,
})

const makeMachine = (overrides: Partial<UserMachine> = {}): UserMachine => ({
  id: 'm-1',
  name: 'MacBook Pro',
  os: 'darwin',
  arch: 'arm64',
  hostname: 'mbp',
  fingerprint: 'SHA256:abc',
  client_version: '0.7.0',
  online: true,
  created_at: '2026-10-01T00:00:00Z',
  last_seen_at: null,
  ...overrides,
})

let wrapper: VueWrapper | undefined

describe('EnvironmentsMasterList', () => {
  beforeEach(() => {
    routeMock.query = {}
    routerMock.push.mockResolvedValue(undefined)
    routerMock.replace.mockResolvedValue(undefined)
    containerApi.fetchContainers.mockResolvedValue([])
    machineApi.fetchMachines.mockResolvedValue([])
    machineApi.fetchHostMachine.mockResolvedValue({ pairing: true, host: null })
    machineApi.fetchDefaultMachine.mockResolvedValue({
      machineId: '',
      hostId: '',
      sandbox: true,
    })

    const capabilities = useCapabilitiesStore()
    capabilities.loaded = true
    capabilities.sandboxes = ['docker']
    capabilities.machinesEnabled = true
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
  })

  it('shows the access notice once across the list and the detail pane', async () => {
    machineApi.fetchDefaultMachine.mockResolvedValueOnce({
      machineId: '',
      hostId: '',
      sandbox: false,
      sandboxLocked: true,
    })
    machineApi.fetchMachines.mockResolvedValueOnce([makeMachine()])
    containerApi.fetchContainers.mockResolvedValueOnce([makeEnv()])
    wrapper = mount(EnvironmentsMasterList, { props: { activeId: 'w-1', detailVisible: true } })
    await flushPromises()
    const notice = '当前账号暂不可用云端沙箱'
    expect(wrapper.text()).not.toContain(notice)
    expect(wrapper.find('[data-testid="sidebar-create-workspace-invite"]').exists()).toBe(false)
    await wrapper.setProps({ activeId: 'm-1' })
    expect(wrapper.text()).toContain(notice)
    await wrapper.setProps({ activeId: 'w-1', detailVisible: false })
    expect(wrapper.text()).toContain(notice)
    await wrapper.setProps({ collapsed: true })
    expect(wrapper.text()).not.toContain(notice)
  })

  it('shows 0-VM workspace invite and hides empty computers section', async () => {
    wrapper = mount(EnvironmentsMasterList)
    await flushPromises()

    expect(wrapper.find('[data-testid="env-section-computers"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="env-section-ephemeral"]').exists()).toBe(false)

    const invite = wrapper.get('[data-testid="sidebar-create-workspace-invite"]')
    expect(invite.text()).toContain('新建工作区')
    await invite.trigger('click')
    expect(wrapper.emitted('select')).toEqual([[VIRTUAL_EMPTY_ID]])

    expect(wrapper.find('[data-testid="add-device-bottom-btn"]').exists()).toBe(true)
  })

  it('renders a single persistent workspace as neutral 工作区 without a 默认 badge', async () => {
    containerApi.fetchContainers.mockResolvedValue([
      makeEnv({ id: 'c-1', world_id: 'w-1', is_default: true, name: '' }),
    ])

    wrapper = mount(EnvironmentsMasterList)
    await flushPromises()

    const section = wrapper.get('[data-testid="env-section-workspaces"]')
    expect(section.text()).toContain('工作区')
    expect(section.text()).not.toContain('默认')
    expect(wrapper.find('[data-testid="sidebar-create-workspace-invite"]').exists()).toBe(false)
  })

  it('shows the 默认 badge when multiple persistent workspaces exist', async () => {
    containerApi.fetchContainers.mockResolvedValue([
      makeEnv({ id: 'c-2', world_id: 'w-2', is_default: false, name: '数据实验', created: 2 }),
      makeEnv({ id: 'c-1', world_id: 'w-1', is_default: true, name: '主力工作区', created: 1 }),
    ])

    wrapper = mount(EnvironmentsMasterList)
    await flushPromises()

    const section = wrapper.get('[data-testid="env-section-workspaces"]')
    const buttons = section.findAll('button')
    expect(buttons).toHaveLength(2)
    expect(buttons[0]?.text()).toContain('主力工作区')
    expect(buttons[0]?.text()).toContain('默认')
    expect(buttons[1]?.text()).toContain('数据实验')
    expect(buttons[1]?.text()).not.toContain('默认')
  })

  it('collapses ephemeral sandboxes by default and expands on toggle or active selection', async () => {
    containerApi.fetchContainers.mockResolvedValue([
      makeEnv({ id: 'c-1', world_id: 'w-1', is_default: true }),
      makeEnv({
        id: 'c-tmp',
        world_id: 'w-tmp',
        lifecycle: 'ephemeral_sandbox',
        trust: 'isolated',
        persistent: false,
        is_default: false,
        source_title: '审 PR',
      }),
    ])

    wrapper = mount(EnvironmentsMasterList)
    await flushPromises()

    const toggle = wrapper.get('[data-testid="toggle-ephemeral-btn"]')
    expect(toggle.text()).toContain('临时环境 (1)')
    expect(toggle.attributes('aria-expanded')).toBe('false')

    await toggle.trigger('click')
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-testid="env-section-ephemeral"]').text()).toContain(
      '临时沙箱 · 审 PR'
    )

    wrapper.unmount()
    wrapper = mount(EnvironmentsMasterList, { props: { activeId: 'w-tmp' } })
    await flushPromises()
    expect(wrapper.get('[data-testid="toggle-ephemeral-btn"]').attributes('aria-expanded')).toBe(
      'true'
    )
    const machines = useMachineStore()
    machines.sandboxLocked = true
    await flushPromises()
    expect(wrapper.find('[data-testid="env-section-ephemeral"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="env-section-workspaces"]').exists()).toBe(false)
    machines.sandboxLocked = false
    await flushPromises()
    expect(wrapper.find('[data-testid="env-section-ephemeral"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="env-section-workspaces"]').exists()).toBe(true)
  })

  it('lists personal computers ahead of virtual environments with 本机 and 默认 chips', async () => {
    const host = makeMachine({ id: 'm-host', name: 'Studio', hostname: 'studio' })
    const laptop = makeMachine({ id: 'm-laptop', name: 'MacBook Pro', hostname: 'mbp' })
    machineApi.fetchHostMachine.mockResolvedValue({ pairing: true, host })
    machineApi.fetchMachines.mockResolvedValue([laptop])
    machineApi.fetchDefaultMachine.mockResolvedValue({
      machineId: 'm-laptop',
      hostId: 'm-host',
      sandbox: true,
    })

    wrapper = mount(EnvironmentsMasterList)
    await flushPromises()

    const computers = wrapper.get('[data-testid="env-section-computers"]')
    expect(computers.text()).toContain('Studio')
    expect(computers.text()).toContain('本机')
    expect(computers.text()).toContain('MacBook Pro')
    expect(computers.text()).toContain('默认')
    expect(wrapper.find('[data-testid="add-device-btn"]').exists()).toBe(true)
  })

  it('retains environment view while mounted so machine pushes refresh containers even after initial failure', async () => {
    containerApi.fetchContainers
      .mockRejectedValueOnce(new Error('temporary error'))
      .mockResolvedValueOnce([
        makeEnv({ id: 'm-1', world_id: undefined, kind: 'user_machine', name: 'MacBook Pro' }),
      ])

    wrapper = mount(EnvironmentsMasterList)
    await flushPromises()
    expect(containerApi.fetchContainers).toHaveBeenCalledTimes(1)

    notifyMachinesChanged({ resync: false })
    await flushPromises()
    expect(containerApi.fetchContainers).toHaveBeenCalledTimes(2)
  })
})
