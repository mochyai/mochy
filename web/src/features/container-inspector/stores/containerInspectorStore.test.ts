import { usePreviewRevocations } from '@/shared/stores/previewRevocations'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createHttpStatusError } from '@/shared/api/errors'
import type { ContainerDetail, PreviewGrant } from '../types'

const api = vi.hoisted(() => ({
  fetchContainers: vi.fn(),
  fetchContainerFiles: vi.fn(),
  createEnvironment: vi.fn(),
  upgradeEnvironmentSpec: vi.fn(),
  wakeEnvironment: vi.fn(),
  sleepEnvironment: vi.fn(),
  deleteEnvironment: vi.fn(),
  fetchEnvironmentPreviews: vi.fn(),
  createEnvironmentPreview: vi.fn(),
  revokePreview: vi.fn(),
  mintPreviewOpenTicket: vi.fn(),
}))

const external = vi.hoisted(() => ({
  navigate: vi.fn(),
  close: vi.fn(),
  prepareExternalWindow: vi.fn(),
}))

vi.mock('../api/containerApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api/containerApi')>()),
  ...api,
}))

vi.mock('@/shared/services/externalLinks', () => ({
  prepareExternalWindow: external.prepareExternalWindow,
}))

import { useContainerInspectorStore } from './containerInspectorStore'
import { useContainerInspector } from '../composables/useContainerInspector'
import { notifyMachinesChanged } from '@/shared/lib/machineEvents'

const makeEnv = (overrides: Partial<ContainerDetail> = {}): ContainerDetail => ({
  id: 'c-12345678',
  world_id: 'w-primary',
  kind: 'container',
  trust: 'personal',
  tier: 'primary',
  persistent: true,
  is_default: true,
  profile: 'default',
  capability_tier: 'standard',
  image: 'debian:bookworm-slim',
  state: 'running',
  status: 'Up 10 minutes',
  work_dir: '/home/dev',
  network_mode: 'mochy-sandbox',
  created: 1700000000,
  can_upgrade_spec: true,
  ...overrides,
})

const makePreview = (overrides: Partial<PreviewGrant> = {}): PreviewGrant => ({
  id: 'pv1234567890',
  target_kind: 'sandbox',
  world_id: 'w-primary',
  port: 5173,
  initial_path: '/',
  title: 'Vite App',
  expires_at: new Date(Date.now() + 3600_000).toISOString(),
  created_at: new Date().toISOString(),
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

describe('useContainerInspectorStore', () => {
  beforeEach(() => {
    resetPinia()
    vi.clearAllMocks()
    external.navigate.mockResolvedValue(undefined)
    external.prepareExternalWindow.mockReturnValue({
      navigate: external.navigate,
      close: external.close,
    })
  })

  afterEach(() => {
    activePinia?._e?.stop()
    activePinia = undefined
  })

  it('groups environments into persistent workspaces, ephemeral sandboxes, and user machines', async () => {
    api.fetchContainers.mockResolvedValue([
      makeEnv({ id: 'c-primary', world_id: 'w-primary', persistent: true, is_default: true }),
      makeEnv({
        id: 'c-extra',
        world_id: 'w-extra',
        tier: 'persistent',
        persistent: true,
        is_default: false,
      }),
      makeEnv({
        id: 'c-iso',
        world_id: 'w-iso',
        trust: 'isolated',
        tier: 'isolated',
        persistent: false,
        is_default: false,
      }),
      makeEnv({
        id: 'm-1',
        world_id: undefined,
        kind: 'user_machine',
        name: 'MacBook Pro',
        persistent: false,
        is_default: false,
      }),
    ])

    const store = useContainerInspectorStore()
    await store.loadContainers()

    expect(store.persistentWorkspaces.map((e) => e.id)).toEqual(['c-primary', 'c-extra'])
    expect(store.ephemeralSandboxes.map((e) => e.id)).toEqual(['c-iso'])
    expect(store.userMachines.map((e) => e.id)).toEqual(['m-1'])
  })

  it('creates isolated and explicitly confirmed additional persistent environments', async () => {
    const iso = makeEnv({
      id: 'c-iso-1',
      world_id: 'w-iso-1',
      trust: 'isolated',
      tier: 'isolated',
      persistent: false,
      is_default: false,
    })
    const extra = makeEnv({
      id: 'c-extra-1',
      world_id: 'w-extra-1',
      trust: 'personal',
      tier: 'persistent',
      persistent: true,
      is_default: false,
    })
    api.createEnvironment.mockResolvedValueOnce(iso).mockResolvedValueOnce(extra)

    const store = useContainerInspectorStore()
    await store.createIsolated()
    expect(api.createEnvironment).toHaveBeenNthCalledWith(1, {
      trust: 'isolated',
      persistent: false,
    })
    expect(store.ephemeralSandboxes.map((e) => e.id)).toEqual(['c-iso-1'])

    await store.createAdditionalPersistent()
    expect(api.createEnvironment).toHaveBeenNthCalledWith(2, {
      trust: 'personal',
      persistent: true,
      confirm_additional_persistent: true,
    })
    expect(store.persistentWorkspaces.map((e) => e.id)).toEqual(['c-extra-1'])
  })

  it('surfaces active hold reasons when sleep fails with 409 world_busy', async () => {
    const env = makeEnv({ id: 'c-1', world_id: 'w-primary', state: 'running' })
    api.sleepEnvironment.mockRejectedValue(
      createHttpStatusError(409, 'Conflict', {
        error: 'world_busy',
        message: 'environment has active operations',
        active_holds: ['terminal', 'bg_exec'],
      })
    )

    const store = useContainerInspectorStore()
    store.containers = [env]
    const result = await store.sleep(env)

    expect(result).toBeNull()
    expect(store.envErrors['w-primary']).toContain('终端会话')
    expect(store.envErrors['w-primary']).toContain('后台命令')
  })

  it('wakes, upgrades spec, and deletes environments cleanly', async () => {
    const stopped = makeEnv({ id: 'c-1', world_id: 'w-1', state: 'stopped', profile: 'default' })
    const woken = makeEnv({ id: 'c-1', world_id: 'w-1', state: 'running', profile: 'default' })
    const upgraded = makeEnv({ id: 'c-2', world_id: 'w-1', state: 'running', profile: 'heavy' })
    api.wakeEnvironment.mockResolvedValue(woken)
    api.upgradeEnvironmentSpec.mockResolvedValue(upgraded)
    api.deleteEnvironment.mockResolvedValue(undefined)

    const store = useContainerInspectorStore()
    store.containers = [stopped]

    await store.wake(stopped)
    expect(api.wakeEnvironment).toHaveBeenCalledWith('w-1')
    expect(store.containers[0]?.state).toBe('running')

    await store.upgradeSpec(woken, { profile: 'heavy', startup_cmd: '~/.mochy/on-start.sh' })
    expect(api.upgradeEnvironmentSpec).toHaveBeenCalledWith('w-1', {
      profile: 'heavy',
      startup_cmd: '~/.mochy/on-start.sh',
    })
    expect(store.containers[0]?.profile).toBe('heavy')

    const removed = await store.remove(upgraded)
    expect(removed).toBe(true)
    expect(api.deleteEnvironment).toHaveBeenCalledWith('w-1')
    expect(store.containers).toEqual([])
  })

  it('loads, creates, opens via open-ticket, and revokes previews', async () => {
    const grant = makePreview()
    api.fetchEnvironmentPreviews.mockResolvedValue([grant])
    api.createEnvironmentPreview.mockResolvedValue(makePreview({ id: 'pv-new', port: 3000 }))
    api.mintPreviewOpenTicket.mockResolvedValue({
      url: 'https://pv1234567890.preview.example/_mochy_preview_auth?ticket=abc',
      expires_at: new Date(Date.now() + 60_000).toISOString(),
    })
    api.revokePreview.mockResolvedValue(undefined)

    const store = useContainerInspectorStore()
    await store.loadPreviews('w-primary')
    expect(store.previewsByEnv['w-primary']).toHaveLength(1)

    await store.createPreview('w-primary', { port: 3000, initial_path: '/app' })
    expect(store.previewsByEnv['w-primary']?.map((p) => p.id)).toEqual(['pv-new', 'pv1234567890'])

    const openRes = await store.openPreview('pv1234567890')
    expect(openRes.ok).toBe(true)
    expect(external.prepareExternalWindow).toHaveBeenCalledTimes(1)
    expect(api.mintPreviewOpenTicket).toHaveBeenCalledWith('pv1234567890')
    expect(external.navigate).toHaveBeenCalledWith(
      'https://pv1234567890.preview.example/_mochy_preview_auth?ticket=abc'
    )
    expect(external.close).not.toHaveBeenCalled()

    api.mintPreviewOpenTicket.mockRejectedValueOnce(new Error('expired'))
    const failedRes = await store.openPreview('pv1234567890')
    expect(failedRes.ok).toBe(false)
    expect(external.close).toHaveBeenCalledTimes(1)

    const revokeRes = await store.revokePreviewById('pv1234567890', 'w-primary')
    expect(revokeRes.ok).toBe(true)
    expect(store.revokedPreviewIds['pv1234567890']).toBe(true)
    expect(store.previewsByEnv['w-primary']?.map((p) => p.id)).toEqual(['pv-new'])
  })

  it('discards stale polling results that started before wake/sleep completed', async () => {
    const stopped = makeEnv({ id: 'c-1', world_id: 'w-1', state: 'paused' })
    const woken = makeEnv({ id: 'c-1', world_id: 'w-1', state: 'running' })
    let resolvePoll!: (list: ContainerDetail[]) => void
    api.fetchContainers.mockImplementationOnce(
      () => new Promise<ContainerDetail[]>((resolve) => (resolvePoll = resolve))
    )
    api.wakeEnvironment.mockResolvedValueOnce(woken)

    const store = useContainerInspectorStore()
    store.containers = [stopped]

    const pollPromise = store.loadContainers()
    await store.wake(stopped)
    expect(store.containers[0]?.state).toBe('running')

    // Stale poll returns the pre-wake paused state; must be ignored.
    resolvePoll([stopped])
    await pollPromise
    expect(store.containers[0]?.state).toBe('running')
  })

  it('keeps an agent-closed preview out of both current and refreshed lists', async () => {
    const store = useContainerInspectorStore()
    const active = makePreview({ id: 'pv-remains' })
    api.fetchEnvironmentPreviews.mockResolvedValue([makePreview({ id: 'pv-closed' }), active])
    await store.loadPreviews('w-primary')
    expect(store.previewsByEnv['w-primary']).toHaveLength(2)
    usePreviewRevocations().markInactive('pv-closed')
    expect(store.previewsByEnv['w-primary']).toEqual([active])
    expect(await store.loadPreviews('w-primary')).toEqual([active])
    expect(api.revokePreview).not.toHaveBeenCalled()
  })

  it('drops stale preview list responses after a revoke so revoked previews never reappear', async () => {
    const active = makePreview({ id: 'pv-1' })
    const store = useContainerInspectorStore()
    api.fetchEnvironmentPreviews.mockResolvedValueOnce([active])
    await store.loadPreviews('w-primary')
    expect(store.previewsByEnv['w-primary']).toEqual([active])

    let resolveList!: (list: PreviewGrant[]) => void
    api.fetchEnvironmentPreviews.mockImplementationOnce(
      () => new Promise<PreviewGrant[]>((resolve) => (resolveList = resolve))
    )
    api.revokePreview.mockResolvedValueOnce(undefined)

    const listPromise = store.loadPreviews('w-primary')
    await store.revokePreviewById('pv-1', 'w-primary')
    expect(store.previewsByEnv['w-primary']).toEqual([])

    resolveList([active])
    await listPromise
    expect(store.previewsByEnv['w-primary']).toEqual([])
  })

  it('tracks containersPrimed, coalesces mid-flight reloads, and refreshes on machine changes only when active or primed', async () => {
    const store = useContainerInspectorStore()
    expect(store.containersPrimed).toBe(false)

    // Cold store: machine notifications do 0 HTTP calls.
    notifyMachinesChanged({ resync: false })
    notifyMachinesChanged({ resync: true })
    expect(api.fetchContainers).not.toHaveBeenCalled()

    // Failed load leaves containersPrimed false.
    api.fetchContainers.mockRejectedValueOnce(new Error('down'))
    await store.loadContainers()
    expect(store.containersPrimed).toBe(false)
    notifyMachinesChanged({ resync: false })
    expect(api.fetchContainers).toHaveBeenCalledTimes(1)

    // Retaining an environment view refreshes even when initial load failed.
    const releaseView = store.retainEnvironmentView()
    let resolveFirst!: (list: ContainerDetail[]) => void
    let resolveSecond!: (list: ContainerDetail[]) => void
    api.fetchContainers
      .mockReturnValueOnce(new Promise<ContainerDetail[]>((r) => (resolveFirst = r)))
      .mockReturnValueOnce(new Promise<ContainerDetail[]>((r) => (resolveSecond = r)))

    notifyMachinesChanged({ resync: false })
    expect(api.fetchContainers).toHaveBeenCalledTimes(2)
    // Additional mid-flight notifications coalesce into a single follow-up fetch.
    notifyMachinesChanged({ resync: false })
    notifyMachinesChanged({ resync: true })
    expect(api.fetchContainers).toHaveBeenCalledTimes(2)

    resolveFirst([])
    await vi.waitFor(() => expect(api.fetchContainers).toHaveBeenCalledTimes(3))
    expect(store.containersPrimed).toBe(true)

    resolveSecond([makeEnv({ id: 'm-1', world_id: undefined, kind: 'user_machine' })])
    await vi.waitFor(() => expect(store.isLoading).toBe(false))
    expect(store.userMachines.map((m) => m.id)).toEqual(['m-1'])

    // Reset clears primed; after releasing view, cold notifications do 0 calls again.
    store.reset()
    expect(store.containersPrimed).toBe(false)
    releaseView()
    api.fetchContainers.mockClear()
    notifyMachinesChanged({ resync: false })
    expect(api.fetchContainers).not.toHaveBeenCalled()
  })

  it('reconciles containers in place so unchanged background polls keep object references', async () => {
    const store = useContainerInspectorStore()
    api.fetchContainers.mockResolvedValueOnce([
      makeEnv({ id: 'm-1', world_id: undefined, kind: 'user_machine', state: 'offline' }),
      makeEnv({ id: 'w-1', world_id: 'w-1', kind: 'container', state: 'running' }),
    ])
    await store.loadContainers()
    const prevArr = store.containers
    const prevMachine = store.containers[0]
    const prevWorkspace = store.containers[1]

    // Identical poll preserves array and element references.
    api.fetchContainers.mockResolvedValueOnce([
      makeEnv({ id: 'm-1', world_id: undefined, kind: 'user_machine', state: 'offline' }),
      makeEnv({ id: 'w-1', world_id: 'w-1', kind: 'container', state: 'running' }),
    ])
    await store.loadContainers()
    expect(store.containers).toBe(prevArr)
    expect(store.containers[0]).toBe(prevMachine)
    expect(store.containers[1]).toBe(prevWorkspace)

    // State update patches only the affected environment in place.
    api.fetchContainers.mockResolvedValueOnce([
      makeEnv({ id: 'm-1', world_id: undefined, kind: 'user_machine', state: 'running' }),
      makeEnv({ id: 'w-1', world_id: 'w-1', kind: 'container', state: 'running' }),
    ])
    await store.loadContainers()
    expect(store.containers).toBe(prevArr)
    expect(store.containers[0]).toBe(prevMachine)
    expect(store.containers[1]).toBe(prevWorkspace)
    expect(prevMachine?.state).toBe('running')
  })

  it('preserves all loaded pages when refreshing the same container directory in place', async () => {
    const makeFile = (idx: number, size = 10) => ({
      name: `file-${idx}.txt`,
      path: `/work/file-${idx}.txt`,
      is_dir: false,
      size,
      mod_time: 1700000000,
      mode: '-rw-r--r--',
    })
    const page1 = Array.from({ length: 100 }, (_, i) => makeFile(i))
    const page2 = Array.from({ length: 50 }, (_, i) => makeFile(100 + i))

    api.fetchContainerFiles
      .mockResolvedValueOnce({
        current_path: '/work',
        parent_path: '/',
        entries: page1,
        next_cursor: 'cursor-page-2',
        truncated: false,
      })
      .mockResolvedValueOnce({
        current_path: '/work',
        parent_path: '/',
        entries: page2,
        next_cursor: '',
        truncated: false,
      })

    const { store, loadFiles, loadMoreFiles } = useContainerInspector()
    await loadFiles('m-1', '/work')
    await loadMoreFiles()
    expect(store.entries).toHaveLength(150)
    const prevFirst = store.entries[0]
    const prevLast = store.entries[149]

    // Same-directory refresh fetches both pages and reconciles all 150 entries in place.
    api.fetchContainerFiles
      .mockResolvedValueOnce({
        current_path: '/work',
        parent_path: '/',
        entries: page1.map((e, i) => (i === 0 ? { ...e, size: 99 } : { ...e })),
        next_cursor: 'cursor-page-2',
        truncated: false,
      })
      .mockResolvedValueOnce({
        current_path: '/work',
        parent_path: '/',
        entries: page2.map((e) => ({ ...e })),
        next_cursor: '',
        truncated: false,
      })

    await loadFiles('m-1', '/work')
    expect(api.fetchContainerFiles).toHaveBeenCalledTimes(4)
    expect(store.entries).toHaveLength(150)
    expect(store.entries[0]).toBe(prevFirst)
    expect(store.entries[149]).toBe(prevLast)
    expect(prevFirst?.size).toBe(99)
  })
})
