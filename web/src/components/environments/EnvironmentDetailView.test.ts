import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createHttpStatusError } from '@/shared/api/errors'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useContainerInspectorStore, type ContainerDetail } from '@/features/container-inspector'

const containerApi = vi.hoisted(() => ({
  fetchContainers: vi.fn(),
  createEnvironment: vi.fn(),
  renameEnvironment: vi.fn(),
  wakeEnvironment: vi.fn(),
  sleepEnvironment: vi.fn(),
  upgradeEnvironmentSpec: vi.fn(),
  deleteEnvironment: vi.fn(),
  fetchContainerFiles: vi.fn(),
  fetchEnvironmentPreviews: vi.fn(),
  createEnvironmentPreview: vi.fn(),
}))

const machineApi = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  fetchDefaultMachine: vi.fn(),
  fetchHostMachine: vi.fn(),
}))

vi.mock('@/features/container-inspector/api/containerApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/container-inspector/api/containerApi')>()),
  ...containerApi,
}))

vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  ...machineApi,
}))

import EnvironmentDetailView from './EnvironmentDetailView.vue'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { environmentStatus, VIRTUAL_EMPTY_ID } from './envDisplay'
import { notifyMachinesChanged } from '@/shared/lib/machineEvents'

const makeEnv = (overrides: Partial<ContainerDetail> = {}): ContainerDetail => ({
  id: 'c-1',
  world_id: 'w-1',
  kind: 'container',
  lifecycle: 'persistent_workspace',
  trust: 'personal',
  persistent: true,
  is_default: true,
  profile: 'default',
  capability_tier: 'standard',
  image: 'debian:bookworm-slim',
  state: 'running',
  status: 'Up 5m',
  work_dir: '/workspace',
  network_mode: 'mochy-sandbox',
  created: 1700000000,
  ...overrides,
})

let wrapper: VueWrapper | undefined
let router: Router

const mountView = (activeId: string) =>
  mount(EnvironmentDetailView, {
    props: { activeId },
    global: { plugins: [router] },
  })

describe('EnvironmentDetailView', () => {
  beforeEach(() => {
    router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
    })
    containerApi.fetchContainers.mockResolvedValue([])
    machineApi.fetchMachines.mockResolvedValue([])
    machineApi.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    machineApi.fetchHostMachine.mockResolvedValue({ pairing: true, host: null })
    containerApi.fetchContainerFiles.mockResolvedValue({
      current_path: '/workspace',
      parent_path: '/',
      entries: [],
      next_cursor: '',
      truncated: false,
    })
    containerApi.fetchEnvironmentPreviews.mockResolvedValue([])

    const capabilities = useCapabilitiesStore()
    capabilities.loaded = true
    capabilities.machinesEnabled = true
    capabilities.sandboxes = ['docker']
    capabilities.sandboxTiers = ['standard']
    capabilities.sandboxProfiles = ['default']
    capabilities.previewMode = 'isolated_proxy'
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
  })

  it('uses the paired computer directory and closes access when the device goes offline', async () => {
    const machine = {
      id: 'pc',
      name: '笔记本',
      hostname: 'work',
      os: 'darwin',
      arch: 'arm64',
      online: true,
      fingerprint: '',
      client_version: '',
      created_at: '',
      last_seen_at: null,
    }
    useMachineStore().machines = [machine]
    const store = useContainerInspectorStore()
    const detail = makeEnv({
      id: 'pc',
      world_id: undefined,
      kind: 'user_machine',
      work_dir: '/home/desk',
    })
    store.containers = [detail]
    wrapper = mountView('pc')
    await flushPromises()
    expect(wrapper.findAll('[role="radio"]').map((tab) => tab.text())).toEqual(['文件', '终端'])
    store.containers = [{ ...detail, machine_preview: true }]
    await flushPromises()
    expect(wrapper.findAll('[role="radio"]').map((tab) => tab.text())).toEqual([
      '文件',
      '终端',
      '预览入口',
    ])
    await wrapper
      .get('[aria-label="环境视图"] button[role="radio"]:nth-of-type(3)')
      .trigger('click')
    await flushPromises()
    expect(containerApi.fetchEnvironmentPreviews).toHaveBeenCalledWith('pc', true)
    containerApi.createEnvironmentPreview.mockResolvedValueOnce({
      id: 'preview-1',
      target_kind: 'local_host',
      machine_id: 'pc',
      port: 5173,
      initial_path: '/',
      expires_at: new Date(Date.now() + 60000).toISOString(),
    })
    await wrapper.get('[data-testid="toggle-preview-form-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('input[aria-label="预览端口"]').setValue('5173')
    await wrapper.get('[data-testid="create-preview-form"]').trigger('submit')
    await flushPromises()
    expect(containerApi.createEnvironmentPreview).toHaveBeenCalledWith('pc', {
      target_kind: 'local_host',
      port: 5173,
      initial_path: '/',
    })
    await wrapper
      .get('[aria-label="环境视图"] button[role="radio"]:nth-of-type(1)')
      .trigger('click')
    await flushPromises()
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledWith(
      'pc',
      '/home/desk',
      100,
      undefined
    )
    expect(wrapper.find('[data-testid="workspace-overflow-menu-btn"]').exists()).toBe(false)
    const count = containerApi.fetchContainerFiles.mock.calls.length
    store.containers = [{ ...detail, state: 'offline' }]
    await flushPromises()
    await wrapper
      .get('[aria-label="环境视图"] button[role="radio"]:nth-of-type(2)')
      .trigger('click')
    expect(wrapper.get('header').text()).toContain('离线')
    expect(wrapper.text()).toContain('电脑已离线')
    expect(wrapper.text()).not.toContain('唤醒')
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledTimes(count)
  })

  it('shows only resource limits reported by the runtime', async () => {
    const store = useContainerInspectorStore()
    store.containers = [makeEnv({ cpu_cores: 1.5, memory_bytes: 1536 * 1024 ** 2 })]
    wrapper = mountView('w-1')
    await flushPromises()
    expect(wrapper.get('header').text()).toContain('1.5 核 CPU · 1.5 GiB 内存')
    store.containers = [makeEnv({ memory_bytes: 512 * 1024 ** 2 })]
    await flushPromises()
    expect(wrapper.get('header').text()).toContain('512 MiB 内存')
    expect(wrapper.get('header').text()).not.toContain('CPU')
  })

  it('keeps idle, active and cleanup times mutually exclusive', () => {
    const now = Date.now()
    const env = makeEnv({ idle_sleep_at: now + 30 * 60000, idle_timeout_sec: 3600 })
    expect(environmentStatus(env, now).text).toBe('运行中 · 30m 后休眠')
    const tmp = makeEnv({
      ...env,
      lifecycle: 'ephemeral_sandbox',
      persistent: false,
      never_auto_destroy: false,
    })
    expect(environmentStatus(tmp, now).text).toBe('运行中 · 30m 后休眠')
    expect(environmentStatus({ ...tmp, active_holds: ['terminal'] }, now).text).toBe('终端会话')
    expect(
      environmentStatus({ ...tmp, state: 'stopped', auto_destroy_at: now + 2 * 86400000 }, now).text
    ).toBe('已休眠 · 2d 后清理')
    expect(environmentStatus({ ...env, idle_sleep_at: now - 1 }, now).text).toBe(
      '运行中 · 即将休眠'
    )
  })

  it('restores the selected tab only for the same environment and resumes its directory', async () => {
    const store = useContainerInspectorStore()
    store.containers = [makeEnv(), makeEnv({ id: 'c-2', world_id: 'w-2', is_default: false })]
    store.selectedContainerId = 'w-2'
    store.currentPath = '/workspace/project'
    wrapper = mount(EnvironmentDetailView, {
      props: { activeId: 'w-1', selection: { id: 'w-1', tab: 'previews' } },
      global: { plugins: [router] },
    })
    await flushPromises()
    expect(wrapper.get('[role="radio"][aria-checked="true"]').text()).toContain('预览入口')
    await wrapper.setProps({ activeId: 'w-2' })
    await flushPromises()
    expect(wrapper.get('[role="radio"][aria-checked="true"]').text()).toBe('文件')
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledWith(
      'w-2',
      '/workspace/project',
      100,
      undefined
    )
  })

  it('refreshes access only when workspace creation reports a sandbox denial', async () => {
    const machines = useMachineStore()
    const refresh = vi.spyOn(machines, 'sandboxDenied').mockImplementation(() => {
      machines.sandboxLocked = true
    })
    containerApi.createEnvironment
      .mockRejectedValueOnce(createHttpStatusError(503, 'unavailable'))
      .mockRejectedValueOnce(createHttpStatusError(403, 'denied', { code: 'sandbox_locked' }))
    wrapper = mountView(VIRTUAL_EMPTY_ID)
    await wrapper.get('[data-testid="create-first-workspace-btn"]').trigger('click')
    await flushPromises()
    expect(refresh).not.toHaveBeenCalled()
    expect(wrapper.get('[role="alert"]').text()).toBeTruthy()
    await wrapper.get('[data-testid="create-first-workspace-btn"]').trigger('click')
    await flushPromises()
    expect(refresh).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="create-first-workspace-btn"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('当前账号暂不可用云端沙箱')
    expect(wrapper.emitted('select')).toBeUndefined()
  })

  it('creates the first workspace from the 0-VM empty invite and emits select', async () => {
    const created = makeEnv({ id: 'c-first', world_id: 'w-first' })
    containerApi.createEnvironment.mockResolvedValue(created)

    wrapper = mountView(VIRTUAL_EMPTY_ID)
    await flushPromises()

    expect(wrapper.text()).toContain('还没有工作区')
    await wrapper.get('[data-testid="create-first-workspace-btn"]').trigger('click')
    await flushPromises()

    expect(containerApi.createEnvironment).toHaveBeenCalledWith({
      trust: 'personal',
      persistent: true,
      confirm_additional_persistent: false,
    })
    expect(wrapper.emitted('select')).toEqual([['w-first']])
  })

  it('hides spec picker UI when both tiers and profiles have at most one option', async () => {
    const store = useContainerInspectorStore()
    store.containers = [makeEnv()]

    wrapper = mountView('w-1')
    await flushPromises()

    await wrapper.get('[data-testid="workspace-overflow-menu-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="menu-spec-item"]').exists()).toBe(false)

    await wrapper.get('[data-testid="menu-create-workspace-item"]').trigger('click')
    const modal = wrapper.get('[data-testid="create-workspace-modal"]')
    expect(modal.find('select[aria-label="规格档位"]').exists()).toBe(false)
    expect(modal.find('select[aria-label="资源配置"]').exists()).toBe(false)
  })

  it('shows profile picker when multiple sandboxProfiles exist and applies profile on upgrade and creation', async () => {
    const capabilities = useCapabilitiesStore()
    capabilities.sandboxTiers = ['standard']
    capabilities.sandboxProfiles = ['default', 'heavy']

    const ws = makeEnv({ profile: 'default' })
    const upgraded = makeEnv({ profile: 'heavy' })
    const created = makeEnv({ id: 'c-2', world_id: 'w-2', name: 'GPU 空间', profile: 'heavy' })
    containerApi.upgradeEnvironmentSpec.mockResolvedValue(upgraded)
    containerApi.createEnvironment.mockResolvedValue(created)

    const store = useContainerInspectorStore()
    store.containers = [ws]

    wrapper = mountView('w-1')
    await flushPromises()

    // Spec modal: profile picker shown, single-tier picker hidden
    await wrapper.get('[data-testid="workspace-overflow-menu-btn"]').trigger('click')
    await wrapper.get('[data-testid="menu-spec-item"]').trigger('click')

    const specModal = wrapper.get('[data-testid="env-spec-modal"]')
    expect(specModal.find('select[aria-label="规格档位"]').exists()).toBe(false)
    const profileSelect = specModal.get('select[aria-label="资源配置"]')
    expect(profileSelect.text()).toContain('默认规格')
    expect(profileSelect.text()).toContain('高性能规格')

    await profileSelect.setValue('heavy')
    await specModal.trigger('submit')
    await flushPromises()

    expect(containerApi.upgradeEnvironmentSpec).toHaveBeenCalledWith('w-1', {
      profile: 'heavy',
      startup_cmd: '',
    })

    // Create additional workspace modal: profile picker shown and submitted
    await wrapper.get('[data-testid="workspace-overflow-menu-btn"]').trigger('click')
    await wrapper.get('[data-testid="menu-create-workspace-item"]').trigger('click')

    const createModal = wrapper.get('[data-testid="create-workspace-modal"]')
    expect(createModal.find('select[aria-label="规格档位"]').exists()).toBe(false)
    await createModal.get('input[aria-label="工作区名称"]').setValue('GPU 空间')
    await createModal.get('select[aria-label="资源配置"]').setValue('heavy')
    await createModal.trigger('submit')
    await flushPromises()

    expect(containerApi.createEnvironment).toHaveBeenCalledWith({
      trust: 'personal',
      persistent: true,
      confirm_additional_persistent: true,
      name: 'GPU 空间',
      profile: 'heavy',
    })
  })

  it('executes sleep, wake, and checkbox-guarded persistent workspace deletion', async () => {
    const running = makeEnv({ state: 'running' })
    const stopped = makeEnv({ state: 'stopped' })
    containerApi.sleepEnvironment.mockResolvedValue(stopped)
    containerApi.wakeEnvironment.mockResolvedValue(running)
    containerApi.deleteEnvironment.mockResolvedValue(undefined)

    const store = useContainerInspectorStore()
    store.containers = [running]

    wrapper = mountView('w-1')
    await flushPromises()

    const sleepBtn = wrapper.findAll('button').find((b) => b.text().includes('休眠'))
    await sleepBtn?.trigger('click')
    await flushPromises()
    expect(containerApi.sleepEnvironment).toHaveBeenCalledWith('w-1')

    const wakeBtn = wrapper.findAll('button').find((b) => b.text().includes('唤醒'))
    await wakeBtn?.trigger('click')
    await flushPromises()
    expect(containerApi.wakeEnvironment).toHaveBeenCalledWith('w-1')

    await wrapper.get('[data-testid="workspace-overflow-menu-btn"]').trigger('click')
    const deleteItem = wrapper
      .findAll('button[role="menuitem"]')
      .find((b) => b.text().includes('销毁'))
    await deleteItem?.trigger('click')

    const confirmBtn = wrapper.get('[data-testid="confirm-delete-env-btn"]')
    expect(confirmBtn.attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="confirm-delete-checkbox"]').setValue(true)
    expect(confirmBtn.attributes('disabled')).toBeUndefined()
    await confirmBtn.trigger('click')
    await flushPromises()

    expect(containerApi.deleteEnvironment).toHaveBeenCalledWith('w-1')
  })

  it('refreshes paired computer environment on machine push so files and online state appear immediately', async () => {
    const machine = {
      id: 'pc-new',
      name: 'Studio',
      hostname: 'studio',
      os: 'darwin',
      arch: 'arm64',
      online: true,
      fingerprint: '',
      client_version: '',
      created_at: '',
      last_seen_at: null,
    }
    useMachineStore().machines = [machine]
    machineApi.fetchMachines.mockResolvedValue([machine])
    wrapper = mountView('pc-new')
    await flushPromises()
    expect(wrapper.text()).toContain('正在获取设备状态')

    containerApi.fetchContainers.mockResolvedValueOnce([
      makeEnv({
        id: 'pc-new',
        world_id: undefined,
        kind: 'user_machine',
        state: 'running',
        work_dir: '/Users/studio',
      }),
    ])
    notifyMachinesChanged({ resync: false })
    await flushPromises()

    expect(containerApi.fetchContainers).toHaveBeenCalledTimes(1)
    expect(wrapper.get('header').text()).toContain('在线')
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledWith(
      'pc-new',
      '/Users/studio',
      100,
      undefined
    )
  })
})
