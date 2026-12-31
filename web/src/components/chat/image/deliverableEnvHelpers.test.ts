import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, nextTick, ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiClientError } from '@/shared/api/errors'
import { setLocalePreference } from '@/shared/i18n'

const containerApi = vi.hoisted(() => ({
  fetchContainers: vi.fn(),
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
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { notifyMachinesChanged } from '@/shared/lib/machineEvents'
import { useAuthStore } from '@/features/auth'
import { useContainerInspectorStore, type ContainerDetail } from '@/features/container-inspector'
import { useMachineStore } from '@/features/machines'
import {
  ensureEnvContainersLoaded,
  envStatusLabel,
  formatEnvFileError,
  isEnvContainersLoaded,
  isUnauthenticatedView,
  MAX_ENV_SAVE_BYTES,
  resolveActiveFocusEnv,
  useActiveFocusEnv,
} from './deliverableEnvHelpers'

const makeContainer = (overrides: Partial<ContainerDetail> = {}): ContainerDetail => ({
  id: 'env-1',
  world_id: 'world-1',
  kind: 'container',
  lifecycle: 'persistent_workspace',
  image: 'mochy/dev',
  state: 'running',
  status: 'Up',
  created: 1,
  name: '研发工作区',
  work_dir: '/workspace',
  network_mode: 'bridge',
  ...overrides,
})

type DisposablePinia = ReturnType<typeof createPinia> & { _e?: { stop: () => void } }
let activePinia: DisposablePinia | undefined
const resetPinia = () => {
  activePinia?._e?.stop()
  activePinia = createPinia() as DisposablePinia
  setActivePinia(activePinia)
  return activePinia
}

describe('deliverableEnvHelpers', () => {
  beforeEach(() => {
    resetPinia()
    vi.clearAllMocks()
    notifyAccountReset()
    containerApi.fetchContainers.mockResolvedValue([])
    machineApi.fetchMachines.mockResolvedValue([])
    machineApi.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
    machineApi.fetchHostMachine.mockResolvedValue({ pairing: true, host: null })
  })

  afterEach(() => {
    activePinia?._e?.stop()
    activePinia = undefined
  })

  it('exposes 100 MiB save cap and status labels', () => {
    expect(MAX_ENV_SAVE_BYTES).toBe(100 * 1024 * 1024)
    expect(envStatusLabel('loading')).toBe('正在检查环境状态…')
    expect(envStatusLabel('offline')).toBe('所在设备已离线')
    expect(envStatusLabel('sleeping')).toBe('所在环境已休眠')
    expect(envStatusLabel('unavailable')).toBe('所在环境不可用')

    try {
      setLocalePreference('en')
      expect(envStatusLabel('loading')).toBe('Checking environment status…')
      expect(envStatusLabel('offline')).toBe('Device is offline')
      expect(envStatusLabel('sleeping')).toBe('Environment is sleeping')
      expect(envStatusLabel('unavailable')).toBe('Environment is unavailable')
    } finally {
      setLocalePreference('zh-CN')
    }
  })

  it('differentiates environment HTTP error statuses and codes', () => {
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 404, message: 'nf' }), 'x')
    ).toBe('文件不存在或已被删除')
    expect(
      formatEnvFileError(
        new ApiClientError({
          kind: 'http',
          status: 409,
          code: 'file_changed',
          message: 'changed',
        }),
        'x'
      )
    ).toBe('文件在读取期间发生变更，请重试')
    expect(
      formatEnvFileError(
        new ApiClientError({ kind: 'http', status: 409, code: 'machine_offline', message: 'off' }),
        'x'
      )
    ).toBe('设备当前不在线')
    expect(
      formatEnvFileError(
        new ApiClientError({
          kind: 'http',
          status: 409,
          code: 'container_not_running',
          message: 'stop',
        }),
        'x'
      )
    ).toBe('环境当前未运行')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 409, message: 'sleep' }), 'x')
    ).toBe('所在环境已休眠')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 413, message: 'big' }), 'x')
    ).toBe('文件过大，无法在线预览')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 415, message: 'no' }), 'x')
    ).toBe('暂不支持在线预览此文件类型')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 501, message: 'no fs' }), 'x')
    ).toBe('当前环境不支持文件浏览')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'network', message: 'offline' }), 'x')
    ).toBe('网络异常，请重试')
    expect(formatEnvFileError(new Error('network blip'), '回退')).toBe('network blip')

    try {
      setLocalePreference('en')
      expect(
        formatEnvFileError(
          new ApiClientError({ kind: 'http', status: 404, code: 'file_not_found', message: 'nf' }),
          'x'
        )
      ).toBe('File not found or already deleted')
      expect(
        formatEnvFileError(new ApiClientError({ kind: 'http', status: 409, message: 'sleep' }), 'x')
      ).toBe('Environment is sleeping')
    } finally {
      setLocalePreference('zh-CN')
    }
  })

  it('distinguishes loading vs sleeping on cold chat open and loads containers on demand once', async () => {
    resetPinia()
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()

    let releaseLoad!: (list: ContainerDetail[]) => void
    containerApi.fetchContainers.mockImplementationOnce(
      () =>
        new Promise<ContainerDetail[]>((resolve) => {
          releaseLoad = resolve
        })
    )

    machineStore.branchEnvs['b-cold'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '研发工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }

    // Unloaded containers must report 'loading', NEVER falsely 'sleeping'.
    expect(isEnvContainersLoaded(containerStore)).toBe(false)
    expect(resolveActiveFocusEnv('b-cold', machineStore, containerStore)?.status).toBe('loading')

    ensureEnvContainersLoaded(containerStore)
    ensureEnvContainersLoaded(containerStore)
    expect(containerApi.fetchContainers).toHaveBeenCalledTimes(1)

    releaseLoad([])
    await flushPromises()
    expect(isEnvContainersLoaded(containerStore)).toBe(true)
    // After load completes and sandbox still absent -> genuinely 'sleeping'.
    expect(resolveActiveFocusEnv('b-cold', machineStore, containerStore)?.status).toBe('sleeping')
  })

  it('does not mark env containers primed when fetchContainers fails, ignores stale pre-reset responses, and retries cleanly', async () => {
    resetPinia()
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()

    machineStore.branchEnvs['b-err'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '研发工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    machineStore.branchEnvs['b-mach-err'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-1',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '个人电脑',
      mountedMachineIds: ['m-1'],
      mountedWorlds: [],
    }

    let resolveStale!: (list: ContainerDetail[]) => void
    containerApi.fetchContainers
      .mockRejectedValueOnce(new Error('network blip'))
      .mockImplementationOnce(
        () =>
          new Promise<ContainerDetail[]>((resolve) => {
            resolveStale = resolve
          })
      )
      .mockResolvedValueOnce([makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running' })])

    ensureEnvContainersLoaded(containerStore)
    await flushPromises()
    expect(isEnvContainersLoaded(containerStore)).toBe(false)
    expect(resolveActiveFocusEnv('b-err', machineStore, containerStore)?.status).toBe('unavailable')
    expect(resolveActiveFocusEnv('b-mach-err', machineStore, containerStore)?.status).toBe(
      'unavailable'
    )

    // Account reset mid-flight must NOT prime the new account when the stale promise settles.
    ensureEnvContainersLoaded(containerStore)
    notifyAccountReset()
    resolveStale([])
    await flushPromises()
    expect(isEnvContainersLoaded(containerStore)).toBe(false)

    // Re-seed branch env and verify subsequent successful load recovers cleanly to 'online'.
    machineStore.branchEnvs['b-err'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '研发工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    ensureEnvContainersLoaded(containerStore)
    await flushPromises()
    expect(containerApi.fetchContainers).toHaveBeenCalledTimes(3)
    expect(isEnvContainersLoaded(containerStore)).toBe(true)
    expect(resolveActiveFocusEnv('b-err', machineStore, containerStore)?.status).toBe('online')
  })

  it('gates lazy loadContainers watcher in useActiveFocusEnv behind enabled()', async () => {
    const pinia = resetPinia()
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()
    const loadSpy = vi.spyOn(containerStore, 'loadContainers').mockResolvedValue(undefined)
    machineStore.branchEnvs['b-lazy'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }

    const enabled = ref(false)
    let state!: ReturnType<typeof useActiveFocusEnv>
    const wrapper = mount(
      defineComponent({
        setup() {
          state = useActiveFocusEnv(
            () => 'b-lazy',
            () => enabled.value
          )
          return () => h('div')
        },
      }),
      { global: { plugins: [pinia] } }
    )
    await nextTick()
    expect(loadSpy).not.toHaveBeenCalled()
    expect(state.focusEnv.value?.status).toBe('loading')

    enabled.value = true
    await nextTick()
    expect(loadSpy).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('resolves active focus environment across machine, sandbox, desktop host, and never guesses mountedMachineIds[0]', () => {
    resetPinia()
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()
    const authStore = useAuthStore()

    expect(isUnauthenticatedView(authStore)).toBe(false)
    authStore.isLoading = false
    authStore.isAuthenticated = false
    expect(isUnauthenticatedView(authStore)).toBe(true)

    expect(resolveActiveFocusEnv('capability-demo', machineStore, containerStore)).toBeNull()

    // Focus none with mountedMachineIds must NEVER substitute mountedMachineIds[0].
    machineStore.branchEnvs['b-none'] = {
      envLocked: false,
      focusKind: 'none',
      focusMachineId: '',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '',
      mountedMachineIds: ['m-1'],
      mountedWorlds: [],
    }
    expect(resolveActiveFocusEnv('b-none', machineStore, containerStore)).toBeNull()

    // Machine focus falls back to machineView when absent from containers list.
    machineStore.machines = [
      {
        id: 'm-off',
        name: 'MacBook',
        os: 'darwin',
        arch: 'arm64',
        hostname: 'mbp',
        fingerprint: 'fp',
        client_version: '1.0',
        online: false,
        created_at: '',
        last_seen_at: null,
      },
    ]
    machineStore.branchEnvs['b-off'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-off',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '',
      mountedMachineIds: ['m-off'],
      mountedWorlds: [],
    }
    expect(resolveActiveFocusEnv('b-off', machineStore, containerStore)).toEqual({
      envId: 'm-off',
      name: 'MacBook',
      workDir: '/',
      isMachine: true,
      status: 'offline',
    })

    // Sandbox focus matched by environment_id -> running, sleeping, unavailable, or missing.
    containerStore.containers = [
      makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running', work_dir: '/workspace' }),
      makeContainer({ id: 'c-2', world_id: 'w-2', state: 'stopped', work_dir: '/tmp/work' }),
      makeContainer({ id: 'c-3', world_id: 'w-3', state: 'creating', work_dir: '' }),
      makeContainer({
        id: 'm-win',
        world_id: undefined,
        kind: 'user_machine',
        state: 'running',
        name: 'WinPC',
        work_dir: 'C:\\Users\\alice',
      }),
    ]
    machineStore.branchEnvs['b-run'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    expect(resolveActiveFocusEnv('b-run', machineStore, containerStore)).toEqual({
      envId: 'w-1',
      name: '研发工作区',
      workDir: '/workspace',
      isMachine: false,
      status: 'online',
    })

    machineStore.branchEnvs['b-sleep'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-2',
      focusWorldId: 'w-2',
      focusName: '',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    expect(resolveActiveFocusEnv('b-sleep', machineStore, containerStore)?.status).toBe('sleeping')

    machineStore.branchEnvs['b-creating'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-3',
      focusWorldId: 'w-3',
      focusName: '',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    expect(resolveActiveFocusEnv('b-creating', machineStore, containerStore)?.status).toBe(
      'unavailable'
    )

    // Machine focus normalizes Windows work_dir.
    machineStore.branchEnvs['b-win'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-win',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '',
      mountedMachineIds: ['m-win'],
      mountedWorlds: [],
    }
    expect(resolveActiveFocusEnv('b-win', machineStore, containerStore)).toEqual({
      envId: 'm-win',
      name: 'WinPC',
      workDir: '/C:/Users/alice',
      isMachine: true,
      status: 'online',
    })

    // Desktop single-host fallback: online when present in containers, loading before
    // /api/environments loads, unavailable if absent after load.
    machineStore.hostId = 'm-win'
    machineStore.sandbox = false
    machineStore.machines = []
    expect(resolveActiveFocusEnv('b-desktop', machineStore, containerStore)).toMatchObject({
      envId: 'm-win',
      isMachine: true,
      status: 'online',
      workDir: '/C:/Users/alice',
    })

    containerStore.containers = []
    expect(resolveActiveFocusEnv('b-desktop-bare', machineStore, containerStore)).toEqual({
      envId: 'm-win',
      name: '本机',
      workDir: '/',
      isMachine: true,
      status: 'loading',
    })
    expect(
      resolveActiveFocusEnv('b-desktop-bare', machineStore, containerStore, {
        containersLoaded: true,
      })
    ).toEqual({
      envId: 'm-win',
      name: '本机',
      workDir: '/',
      isMachine: true,
      status: 'unavailable',
    })
  })

  it('waits for /api/environments work_dir on cold start for online personal machines and desktop local host', async () => {
    const pinia = resetPinia()
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()

    machineStore.machines = [
      {
        id: 'm-online',
        name: 'MacBook',
        os: 'darwin',
        arch: 'arm64',
        hostname: 'mbp',
        fingerprint: 'fp',
        client_version: '1.0',
        online: true,
        created_at: '',
        last_seen_at: null,
      },
    ]
    machineStore.branchEnvs['b-online-mach'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-online',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: 'MacBook',
      mountedMachineIds: ['m-online'],
      mountedWorlds: [],
    }

    // Online machine without loaded containers must report 'loading' (NOT 'online' with '/').
    expect(resolveActiveFocusEnv('b-online-mach', machineStore, containerStore)).toEqual({
      envId: 'm-online',
      name: 'MacBook',
      workDir: '/',
      isMachine: true,
      status: 'loading',
    })
    // Loaded containers without matching machine falls back to 'offline'.
    expect(
      resolveActiveFocusEnv('b-online-mach', machineStore, containerStore, {
        containersLoaded: true,
      })?.status
    ).toBe('offline')

    let releaseLoad!: () => void
    const loadSpy = vi.spyOn(containerStore, 'loadContainers').mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          releaseLoad = () => {
            containerStore.containers = [
              makeContainer({
                id: 'm-online',
                world_id: undefined,
                kind: 'user_machine',
                state: 'running',
                name: 'MacBook',
                work_dir: '/Users/alice',
              }),
            ]
            resolve()
          }
        })
    )

    let state!: ReturnType<typeof useActiveFocusEnv>
    const wrapper = mount(
      defineComponent({
        setup() {
          state = useActiveFocusEnv(() => 'b-online-mach')
          return () => h('div')
        },
      }),
      { global: { plugins: [pinia] } }
    )
    await nextTick()
    expect(loadSpy).toHaveBeenCalledTimes(1)
    expect(state.focusEnv.value?.status).toBe('loading')

    releaseLoad()
    await flushPromises()
    expect(state.focusEnv.value).toEqual({
      envId: 'm-online',
      name: 'MacBook',
      workDir: '/Users/alice',
      isMachine: true,
      status: 'online',
    })
    wrapper.unmount()

    // Desktop single-host cold start also triggers loadContainers and populates real work_dir.
    notifyAccountReset()
    machineApi.fetchHostMachine.mockResolvedValueOnce({
      pairing: false,
      host: {
        id: 'm-local',
        name: 'LocalMac',
        os: 'darwin',
        arch: 'arm64',
        hostname: 'local',
        fingerprint: 'fp',
        client_version: '1.0',
        online: true,
        created_at: '',
        last_seen_at: null,
      },
    })
    containerStore.containers = []
    machineStore.machines = []
    machineStore.hostId = 'm-local'
    machineStore.sandbox = false
    const desktopLoadSpy = vi
      .spyOn(containerStore, 'loadContainers')
      .mockImplementation(async () => {
        containerStore.containers = [
          makeContainer({
            id: 'm-local',
            world_id: undefined,
            kind: 'user_machine',
            state: 'running',
            name: 'LocalMac',
            work_dir: '/Users/local',
          }),
        ]
      })

    let desktopState!: ReturnType<typeof useActiveFocusEnv>
    const desktopWrapper = mount(
      defineComponent({
        setup() {
          desktopState = useActiveFocusEnv(() => 'b-desktop-cold')
          return () => h('div')
        },
      }),
      { global: { plugins: [pinia] } }
    )
    await flushPromises()
    expect(desktopLoadSpy).toHaveBeenCalled()
    expect(desktopState.focusEnv.value).toEqual({
      envId: 'm-local',
      name: 'LocalMac',
      workDir: '/Users/local',
      isMachine: true,
      status: 'online',
    })
    desktopWrapper.unmount()
  })

  it('unifies containersPrimed with containerStore and updates focusEnv when machine push refreshes containers', async () => {
    resetPinia()
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()

    // Direct store load (e.g. from EnvironmentsMasterList) primes isEnvContainersLoaded immediately.
    expect(isEnvContainersLoaded(containerStore)).toBe(false)
    containerApi.fetchContainers.mockResolvedValueOnce([])
    await containerStore.loadContainers()
    expect(isEnvContainersLoaded(containerStore)).toBe(true)

    const reconnMachine = {
      id: 'm-reconn',
      name: 'Studio',
      os: 'darwin',
      arch: 'arm64',
      hostname: 'studio',
      fingerprint: 'fp',
      client_version: '1.0',
      online: true,
      created_at: '',
      last_seen_at: null,
    }
    machineStore.machines = [reconnMachine]
    machineApi.fetchMachines.mockResolvedValueOnce([reconnMachine])
    machineStore.branchEnvs['b-reconn'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-reconn',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: 'Studio',
      mountedMachineIds: ['m-reconn'],
      mountedWorlds: [],
    }

    // Primed without container entry -> offline until machine push refreshes containers.
    expect(resolveActiveFocusEnv('b-reconn', machineStore, containerStore)?.status).toBe('offline')

    containerApi.fetchContainers.mockResolvedValueOnce([
      makeContainer({
        id: 'm-reconn',
        world_id: undefined,
        kind: 'user_machine',
        state: 'running',
        name: 'Studio',
        work_dir: '/Users/studio',
      }),
    ])

    notifyMachinesChanged({ resync: false })
    await flushPromises()
    expect(containerApi.fetchContainers).toHaveBeenCalledTimes(2)
    expect(resolveActiveFocusEnv('b-reconn', machineStore, containerStore)).toEqual({
      envId: 'm-reconn',
      name: 'Studio',
      workDir: '/Users/studio',
      isMachine: true,
      status: 'online',
    })
  })

  it('prevents stale running env cache from overriding offline machine/host and reports loading during reconnect refresh', async () => {
    resetPinia()
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()

    // Stale running container must NEVER override an offline machineView.
    machineStore.machines = [
      {
        id: 'm-stale',
        name: 'MacBook',
        os: 'darwin',
        arch: 'arm64',
        hostname: 'mbp',
        fingerprint: 'fp',
        client_version: '1.0',
        online: false,
        created_at: '',
        last_seen_at: null,
      },
    ]
    machineStore.branchEnvs['b-stale'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-stale',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: 'MacBook',
      mountedMachineIds: ['m-stale'],
      mountedWorlds: [],
    }
    containerStore.containers = [
      makeContainer({
        id: 'm-stale',
        world_id: undefined,
        kind: 'user_machine',
        state: 'running',
        name: 'MacBook',
        work_dir: '/Users/alice',
      }),
      makeContainer({ id: 'other-sandbox', world_id: 'w-other', state: 'running' }),
    ]
    expect(resolveActiveFocusEnv('b-stale', machineStore, containerStore)?.status).toBe('offline')

    // Reconnecting machine with stale offline env or missing env reports 'loading' while loadContainers is in flight.
    machineStore.machines = [{ ...machineStore.machines[0]!, online: true }]
    containerStore.containers = [
      makeContainer({
        id: 'm-stale',
        world_id: undefined,
        kind: 'user_machine',
        state: 'offline',
        name: 'MacBook',
        work_dir: '/Users/alice',
      }),
      makeContainer({ id: 'other-sandbox', world_id: 'w-other', state: 'running' }),
    ]
    let resolveRefresh!: (list: ContainerDetail[]) => void
    containerApi.fetchContainers.mockImplementationOnce(
      () =>
        new Promise<ContainerDetail[]>((resolve) => {
          resolveRefresh = resolve
        })
    )
    const refreshTask = containerStore.loadContainers()
    expect(resolveActiveFocusEnv('b-stale', machineStore, containerStore)?.status).toBe('loading')

    // Also 'loading' when machine env is absent while other containers exist and load is in flight.
    containerStore.containers = [
      makeContainer({ id: 'other-sandbox', world_id: 'w-other', state: 'running' }),
    ]
    expect(resolveActiveFocusEnv('b-stale', machineStore, containerStore)?.status).toBe('loading')

    resolveRefresh([
      makeContainer({
        id: 'm-stale',
        world_id: undefined,
        kind: 'user_machine',
        state: 'running',
        name: 'MacBook',
        work_dir: '/Users/alice',
      }),
    ])
    await refreshTask
    expect(resolveActiveFocusEnv('b-stale', machineStore, containerStore)?.status).toBe('online')

    // Desktop single-host fallback respects offline host even with stale running container.
    machineStore.machines = []
    machineStore.hostId = 'm-local'
    machineStore.sandbox = false
    machineStore.host = {
      id: 'm-local',
      name: 'Local',
      os: 'darwin',
      arch: 'arm64',
      hostname: 'local',
      fingerprint: 'fp',
      client_version: '1.0',
      online: false,
      created_at: '',
      last_seen_at: null,
    }
    containerStore.containers = [
      makeContainer({
        id: 'm-local',
        world_id: undefined,
        kind: 'user_machine',
        state: 'running',
        name: 'Local',
        work_dir: '/Users/local',
      }),
    ]
    expect(resolveActiveFocusEnv('b-desktop-off', machineStore, containerStore)?.status).toBe(
      'offline'
    )

    // Confirmed-missing (e.g. revoked) paired device stays offline even if stale running container remains.
    machineStore.loaded = true
    machineStore.machines = []
    machineStore.branchEnvs['b-revoked'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-revoked',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: 'OldMac',
      mountedMachineIds: ['m-revoked'],
      mountedWorlds: [],
    }
    containerStore.containers = [
      makeContainer({
        id: 'm-revoked',
        world_id: undefined,
        kind: 'user_machine',
        state: 'running',
        name: 'OldMac',
        work_dir: '/Users/old',
      }),
    ]
    expect(resolveActiveFocusEnv('b-revoked', machineStore, containerStore)?.status).toBe('offline')
  })
})
