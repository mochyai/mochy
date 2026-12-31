import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { createHttpStatusError } from '@/shared/api/errors'
import type { UserMachine } from '../types'

const api = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  renameMachine: vi.fn(),
  revokeMachine: vi.fn(),
  fetchPairPreview: vi.fn(),
  confirmPair: vi.fn(),
  fetchPairPreviewByToken: vi.fn(),
  confirmPairByToken: vi.fn(),
  fetchSessionMachine: vi.fn(),
  lastBranchEnvironment: vi.fn(),
  putSessionMachine: vi.fn(),
  mountBranchEnvironment: vi.fn(),
  unmountBranchMachine: vi.fn(),
  putBranchFocus: vi.fn(),
  fetchDefaultMachine: vi.fn(),
  putDefaultMachine: vi.fn(),
  fetchHostMachine: vi.fn(),
}))

vi.mock('../api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../api/machineApi')>()),
  ...api,
}))

import { createMachineMountHooks, useMachineStore } from './machineStore'
import { DEMO_CONVERSATION_ID } from '@/shared/utils/conversationId'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { notifyMachinesChanged, onMachinesChanged } from '@/shared/lib/machineEvents'

const machine = (overrides: Partial<UserMachine> = {}): UserMachine => ({
  id: 'm-1',
  name: 'Laptop',
  os: 'darwin',
  arch: 'arm64',
  hostname: 'mbp',
  fingerprint: 'SHA256:abc',
  client_version: '0.1.0',
  online: true,
  created_at: '2026-09-01T00:00:00Z',
  last_seen_at: null,
  ...overrides,
})

// A choice of a conversation's mount whose PUT is still out.
const chooseWhilePut = (
  store: ReturnType<typeof useMachineStore>,
  id: string,
  machineId: string
) => {
  api.putSessionMachine.mockReturnValueOnce(new Promise(() => {}))
  void store.commitMount(id, machineId)
}

const preview = {
  code: 'ABCD-EFGH',
  hostname: 'mbp',
  os: 'darwin',
  arch: 'arm64',
  fingerprint: 'SHA256:abc',
  client_version: '0.1.0',
  expires_at: '2026-09-30T00:10:00Z',
}

type DisposablePinia = ReturnType<typeof createPinia> & { _e?: { stop: () => void } }
let activePinia: DisposablePinia | undefined
const resetPinia = () => {
  activePinia?._e?.stop()
  activePinia = createPinia() as DisposablePinia
  setActivePinia(activePinia)
  return activePinia
}

describe('useMachineStore', () => {
  beforeEach(() => {
    resetPinia()
    vi.clearAllMocks()
    api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '' })
    api.fetchHostMachine.mockResolvedValue({ pairing: false, host: null })
    api.putDefaultMachine.mockImplementation(async (machineId: string) => machineId)
  })

  afterEach(() => {
    activePinia?._e?.stop()
    activePinia = undefined
  })

  describe('device list', () => {
    it('loads machines and derives online ones', async () => {
      api.fetchMachines.mockResolvedValue([machine(), machine({ id: 'm-2', online: false })])
      const store = useMachineStore()
      await store.load()
      expect(store.machines).toHaveLength(2)
      expect(store.onlineMachines.map((m) => m.id)).toEqual(['m-1'])
      expect(store.loaded).toBe(true)
      expect(store.error).toBe('')
    })

    it('surfaces a load failure and keeps the previous list', async () => {
      const store = useMachineStore()
      store.machines = [machine()]
      api.fetchMachines.mockRejectedValue(new Error('down'))
      await store.load()
      expect(store.error).toContain('设备列表加载失败')
      expect(store.machines).toHaveLength(1)
      expect(store.loading).toBe(false)
    })

    it('renames in place with a trimmed name', async () => {
      const store = useMachineStore()
      store.machines = [machine()]
      api.renameMachine.mockResolvedValue(machine({ name: 'Work' }))
      await expect(store.rename('m-1', '  Work ')).resolves.toBe(true)
      expect(api.renameMachine).toHaveBeenCalledWith('m-1', 'Work')
      expect(store.machines[0]?.name).toBe('Work')
    })

    it('rejects a blank rename without calling the API', async () => {
      const store = useMachineStore()
      await expect(store.rename('m-1', '   ')).resolves.toBe(false)
      expect(api.renameMachine).not.toHaveBeenCalled()
    })

    it('reports a rename failure', async () => {
      const store = useMachineStore()
      store.machines = [machine()]
      api.renameMachine.mockRejectedValue(createHttpStatusError(500, 'err'))
      await expect(store.rename('m-1', 'x')).resolves.toBe(false)
      expect(store.error).toContain('重命名失败')
      expect(store.machines[0]?.name).toBe('Laptop')
    })

    it('removes a revoked machine; keeps it on failure', async () => {
      const store = useMachineStore()
      store.machines = [machine(), machine({ id: 'm-2' })]
      api.revokeMachine.mockResolvedValueOnce(undefined)
      await expect(store.revoke('m-1')).resolves.toBe(true)
      expect(store.machines.map((m) => m.id)).toEqual(['m-2'])

      api.revokeMachine.mockRejectedValueOnce(createHttpStatusError(403, 'no'))
      await expect(store.revoke('m-2')).resolves.toBe(false)
      expect(store.machines).toHaveLength(1)
      expect(store.error).toContain('撤销失败')
    })

    it('keeps a failed host read reported until the host is read again', async () => {
      const store = useMachineStore()
      store.machines = [machine(), machine({ id: 'm-2' })]
      api.fetchHostMachine.mockRejectedValueOnce(createHttpStatusError(503, 'down'))
      await store.loadHost()
      expect(store.hostError).toContain('本机信息加载失败')
      expect(store.pairing).toBeNull()

      api.fetchMachines.mockResolvedValueOnce([machine(), machine({ id: 'm-2' })])
      api.renameMachine.mockResolvedValueOnce(machine({ name: 'Work' }))
      api.revokeMachine.mockResolvedValueOnce(undefined)
      await store.load()
      await store.rename('m-1', 'Work')
      await store.revoke('m-2')
      expect(store.error).toBe('')
      expect(store.hostError).toContain('本机信息加载失败')

      api.fetchHostMachine.mockResolvedValueOnce({ pairing: true, host: null })
      await store.loadHost()
      expect(store.hostError).toBe('')
      expect(store.pairing).toBe(true)
    })

    it('ignores stale overlapping loadHost responses and rejections', async () => {
      const store = useMachineStore()
      let rejectFirst!: (error: unknown) => void
      let resolveSecond!: (value: { pairing: boolean; host: UserMachine | null }) => void
      api.fetchHostMachine
        .mockReturnValueOnce(new Promise((_, reject) => (rejectFirst = reject)))
        .mockReturnValueOnce(new Promise((resolve) => (resolveSecond = resolve)))

      const first = store.loadHost()
      const second = store.loadHost()
      resolveSecond({ pairing: true, host: null })
      await second
      expect(store.pairing).toBe(true)
      expect(store.hostError).toBe('')

      rejectFirst(createHttpStatusError(503, 'stale down'))
      await first
      expect(store.pairing).toBe(true)
      expect(store.hostError).toBe('')

      let resolveThird!: (value: { pairing: boolean; host: UserMachine | null }) => void
      const hostMachine = machine({ id: 'm-host' })
      api.fetchHostMachine
        .mockReturnValueOnce(new Promise((resolve) => (resolveThird = resolve)))
        .mockResolvedValueOnce({ pairing: false, host: hostMachine })

      const third = store.loadHost()
      await store.loadHost()
      resolveThird({ pairing: true, host: null })
      await third
      expect(store.pairing).toBe(false)
      expect(store.host).toEqual(hostMachine)
    })
  })

  describe('pairing', () => {
    it('rejects malformed codes locally', async () => {
      const store = useMachineStore()
      await expect(store.previewPair('abc')).resolves.toBe(false)
      expect(store.pairError).toContain('XXXX-XXXX')
      expect(api.fetchPairPreview).not.toHaveBeenCalled()
    })

    it('previews with the normalized code', async () => {
      api.fetchPairPreview.mockResolvedValue(preview)
      const store = useMachineStore()
      await expect(store.previewPair('abcdefgh')).resolves.toBe(true)
      expect(api.fetchPairPreview).toHaveBeenCalledWith('ABCD-EFGH')
      expect(store.pairPreview).toEqual(preview)
      expect(store.pairBusy).toBe(false)
    })

    it('maps 404 to an expired-code message', async () => {
      api.fetchPairPreview.mockRejectedValue(createHttpStatusError(404, 'Not Found'))
      const store = useMachineStore()
      await expect(store.previewPair('ABCD-EFGH')).resolves.toBe(false)
      expect(store.pairError).toContain('无效或已过期')
      expect(store.pairPreview).toBeNull()
    })

    it('maps 429 to a rate-limit message', async () => {
      api.fetchPairPreview.mockRejectedValue(createHttpStatusError(429, 'Too Many'))
      const store = useMachineStore()
      await store.previewPair('ABCD-EFGH')
      expect(store.pairError).toContain('过于频繁')
    })

    it('confirms with the given name, falling back to the hostname', async () => {
      api.fetchPairPreview.mockResolvedValue(preview)
      api.confirmPair.mockResolvedValue({ status: 'confirmed' })
      const store = useMachineStore()
      await store.previewPair('ABCD-EFGH')
      await expect(store.confirmPair(' Home ')).resolves.toBe(true)
      expect(api.confirmPair).toHaveBeenLastCalledWith('ABCD-EFGH', 'Home')
      await store.confirmPair('')
      expect(api.confirmPair).toHaveBeenLastCalledWith('ABCD-EFGH', 'mbp')
    })

    it('does not confirm without a preview, and reports confirm errors', async () => {
      const store = useMachineStore()
      await expect(store.confirmPair('x')).resolves.toBe(false)
      expect(api.confirmPair).not.toHaveBeenCalled()

      api.fetchPairPreview.mockResolvedValue(preview)
      api.confirmPair.mockRejectedValue(createHttpStatusError(404, 'gone'))
      await store.previewPair('ABCD-EFGH')
      await expect(store.confirmPair('x')).resolves.toBe(false)
      expect(store.pairError).toContain('无效或已过期')
    })

    it('resetPair clears preview and error', async () => {
      const store = useMachineStore()
      await store.previewPair('bad')
      store.resetPair()
      expect(store.pairError).toBe('')
      expect(store.pairPreview).toBeNull()
    })

    it('previews and confirms a link by its token, never by the code', async () => {
      api.fetchPairPreviewByToken.mockResolvedValue(preview)
      api.confirmPairByToken.mockResolvedValue({ status: 'confirmed' })
      const store = useMachineStore()
      await expect(store.previewPairLink('tok')).resolves.toBe(true)
      expect(api.fetchPairPreviewByToken).toHaveBeenCalledWith('tok')
      expect(store.pairViaLink).toBe(true)
      await expect(store.confirmPair('')).resolves.toBe(true)
      expect(api.confirmPairByToken).toHaveBeenCalledWith('tok', 'mbp')
      expect(api.confirmPair).not.toHaveBeenCalled()
    })

    it('maps a used or expired link to its own message', async () => {
      api.fetchPairPreviewByToken.mockRejectedValue(createHttpStatusError(404, 'nf'))
      const store = useMachineStore()
      await expect(store.previewPairLink('tok')).resolves.toBe(false)
      expect(store.pairError).toContain('确认链接已失效')
      expect(store.pairViaLink).toBe(false)

      api.fetchPairPreviewByToken.mockResolvedValue(preview)
      api.confirmPairByToken.mockRejectedValue(createHttpStatusError(404, 'nf'))
      await store.previewPairLink('tok')
      await expect(store.confirmPair('x')).resolves.toBe(false)
      expect(store.pairError).toContain('确认链接已失效')
    })

    it('forgets the token once the user types a code or resets', async () => {
      api.fetchPairPreviewByToken.mockResolvedValue(preview)
      api.fetchPairPreview.mockResolvedValue(preview)
      api.confirmPair.mockResolvedValue({ status: 'confirmed' })
      const store = useMachineStore()
      await store.previewPairLink('tok')
      store.resetPair()
      expect(store.pairViaLink).toBe(false)

      await store.previewPairLink('tok')
      await store.previewPair('ABCD-EFGH')
      expect(store.pairViaLink).toBe(false)
      await store.confirmPair('')
      expect(api.confirmPair).toHaveBeenCalledWith('ABCD-EFGH', 'mbp')
      expect(api.confirmPairByToken).not.toHaveBeenCalled()
    })
  })

  describe('conversation mount', () => {
    it('has nothing pending for an untouched conversation', () => {
      const store = useMachineStore()
      expect(store.mountOf('c1')).toBe('')
      expect(store.pendingMount('c1')).toBeUndefined()
    })

    it('preserves focus environment_id and never substitutes mountedMachineIds[0] when focus is sandbox or none', async () => {
      api.fetchSessionMachine.mockResolvedValueOnce('')
      api.lastBranchEnvironment.mockReturnValueOnce({
        branch_id: 'b-1',
        tree_id: 't-1',
        trust: 'personal',
        env_locked: false,
        focus: {
          kind: 'sandbox',
          environment_id: 'env-short-1',
          world_id: 'world-1',
          name: 'Workspace',
        },
        mounts: [{ machine_id: 'm-1', attached_at: '2026-10-01T00:00:00Z' }],
      })
      const store = useMachineStore()
      await store.loadMount('b-1')

      expect(store.mountOf('b-1')).toBe('')
      expect(store.branchEnvOf('b-1')).toMatchObject({
        focusKind: 'sandbox',
        focusMachineId: '',
        focusEnvironmentId: 'env-short-1',
        focusWorldId: 'world-1',
        focusName: 'Workspace',
        mountedMachineIds: ['m-1'],
      })
    })

    it('reads the server mount without marking it pending', async () => {
      api.fetchSessionMachine.mockResolvedValue('m-1')
      const store = useMachineStore()
      await store.loadMount('t1')
      expect(store.mountOf('t1')).toBe('m-1')
      expect(store.pendingMount('t1')).toBeUndefined()
    })

    it('marks a choice pending while its PUT is out: id to mount, "" to unmount', async () => {
      api.fetchSessionMachine.mockResolvedValue('m-1')
      const store = useMachineStore()
      await store.loadMount('t1')
      chooseWhilePut(store, 't1', '')
      expect(store.pendingMount('t1')).toBe('')
      chooseWhilePut(store, 't1', 'm-2')
      expect(store.pendingMount('t1')).toBe('m-2')
      chooseWhilePut(store, 't1', 'm-1')
      expect(store.pendingMount('t1')).toBeUndefined()
    })

    it('marks a run-accepted mount as synced', () => {
      const store = useMachineStore()
      chooseWhilePut(store, 't1', 'm-1')
      store.markMountSynced('t1', 'm-1')
      expect(store.pendingMount('t1')).toBeUndefined()
      expect(store.mountOf('t1')).toBe('m-1')
    })

    it('does not let a late server read overwrite a pending local change', async () => {
      let resolve!: (v: string) => void
      api.fetchSessionMachine.mockReturnValue(new Promise((r) => (resolve = r)))
      const store = useMachineStore()
      const loading = store.loadMount('t1')
      chooseWhilePut(store, 't1', 'm-2')
      resolve('m-1')
      await loading
      expect(store.mountOf('t1')).toBe('m-2')
    })

    it('shows a failed mount read as an error and keeps the last mount', async () => {
      api.fetchSessionMachine.mockResolvedValueOnce('m-1')
      const store = useMachineStore()
      await store.loadMount('t1')
      api.fetchSessionMachine.mockRejectedValueOnce(createHttpStatusError(500, 'boom'))
      await store.loadMount('t1')
      expect(store.mountOf('t1')).toBe('m-1')
      expect(store.mountError('t1')).toContain('挂载状态读取失败')
    })

    it('clears the read error on the next successful read', async () => {
      api.fetchSessionMachine.mockRejectedValueOnce(createHttpStatusError(500, 'boom'))
      const store = useMachineStore()
      await store.loadMount('t1')
      expect(store.mountError('t1')).not.toBe('')
      api.fetchSessionMachine.mockResolvedValueOnce('m-2')
      await store.loadMount('t1')
      expect(store.mountError('t1')).toBe('')
      expect(store.mountOf('t1')).toBe('m-2')
    })

    describe('stale reads (epoch guard)', () => {
      const deferred = <T>() => {
        let resolve!: (v: T) => void
        let reject!: (e: unknown) => void
        const promise = new Promise<T>((res, rej) => {
          resolve = res
          reject = rej
        })
        return { promise, resolve, reject }
      }

      it('drops a read that finishes after a newer read', async () => {
        const first = deferred<string>()
        const second = deferred<string>()
        api.fetchSessionMachine
          .mockReturnValueOnce(first.promise)
          .mockReturnValueOnce(second.promise)
        const store = useMachineStore()
        const a = store.loadMount('t1')
        const b = store.loadMount('t1')
        second.resolve('m-2')
        await b
        first.resolve('m-1')
        await a
        expect(store.mountOf('t1')).toBe('m-2')
      })

      it('drops a read that finishes after a commit', async () => {
        const read = deferred<string>()
        api.fetchSessionMachine.mockReturnValueOnce(read.promise)
        api.putSessionMachine.mockResolvedValueOnce('m-2')
        const store = useMachineStore()
        const loading = store.loadMount('t1')
        await store.commitMount('t1', 'm-2')
        read.resolve('m-1')
        await loading
        expect(store.mountOf('t1')).toBe('m-2')
        expect(store.pendingMount('t1')).toBeUndefined()
      })

      it('drops a read that finishes after a server mount event', async () => {
        const read = deferred<string>()
        api.fetchSessionMachine.mockReturnValueOnce(read.promise)
        const store = useMachineStore()
        const loading = store.loadMount('t1')
        store.applyServerMount('t1', 'm-3')
        read.resolve('')
        await loading
        expect(store.mountOf('t1')).toBe('m-3')
      })

      it('drops a stale read failure instead of showing an error', async () => {
        const read = deferred<string>()
        api.fetchSessionMachine.mockReturnValueOnce(read.promise)
        const store = useMachineStore()
        const loading = store.loadMount('t1')
        store.applyServerMount('t1', 'm-1')
        read.reject(createHttpStatusError(500, 'boom'))
        await loading
        expect(store.mountError('t1')).toBe('')
        expect(store.mountOf('t1')).toBe('m-1')
      })

      it('keeps conversations independent', async () => {
        const read = deferred<string>()
        api.fetchSessionMachine.mockReturnValueOnce(read.promise)
        const store = useMachineStore()
        const loading = store.loadMount('t1')
        store.applyServerMount('t2', 'm-9')
        read.resolve('m-1')
        await loading
        expect(store.mountOf('t1')).toBe('m-1')
      })
    })

    describe('commitMount', () => {
      it('PUTs the choice and shows the machine the server returned', async () => {
        api.putSessionMachine.mockResolvedValueOnce('m-server')
        const store = useMachineStore()
        await expect(store.commitMount('t1', 'm-1')).resolves.toBe(true)
        expect(api.putSessionMachine).toHaveBeenCalledWith('t1', 'm-1')
        expect(store.mountOf('t1')).toBe('m-server')
        expect(store.pendingMount('t1')).toBeUndefined()
        expect(store.mountError('t1')).toBe('')
      })

      it('unmounts with an empty id', async () => {
        api.fetchSessionMachine.mockResolvedValueOnce('m-1')
        api.putSessionMachine.mockResolvedValueOnce('')
        const store = useMachineStore()
        await store.loadMount('t1')
        await expect(store.commitMount('t1', '')).resolves.toBe(true)
        expect(api.putSessionMachine).toHaveBeenCalledWith('t1', '')
        expect(store.mountOf('t1')).toBe('')
      })

      it('shows the choice optimistically while the PUT is in flight', async () => {
        let resolve!: (v: string) => void
        api.putSessionMachine.mockReturnValueOnce(new Promise((r) => (resolve = r)))
        const store = useMachineStore()
        const committing = store.commitMount('t1', 'm-1')
        expect(store.mountOf('t1')).toBe('m-1')
        resolve('m-1')
        await committing
      })

      it('reverts and explains a 403 or 404', async () => {
        api.fetchSessionMachine.mockResolvedValueOnce('m-1')
        api.putSessionMachine.mockRejectedValueOnce(createHttpStatusError(403, 'Forbidden'))
        const store = useMachineStore()
        await store.loadMount('t1')
        await expect(store.commitMount('t1', 'm-2')).resolves.toBe(false)
        expect(store.mountOf('t1')).toBe('m-1')
        expect(store.mountError('t1')).toBe('无权在本会话使用该设备')

        api.putSessionMachine.mockRejectedValueOnce(
          createHttpStatusError(404, 'Not Found', {
            error: 'not_found',
            message: 'branch or machine not found',
          })
        )
        await expect(store.commitMount('t1', 'm-2')).resolves.toBe(false)
        expect(store.mountOf('t1')).toBe('m-1')
        expect(store.mountError('t1')).toBe('无权在本会话使用该设备')
      })

      it('reverts and explains a 409 machine_revoked conflict', async () => {
        api.fetchSessionMachine.mockResolvedValueOnce('m-1')
        api.putSessionMachine.mockRejectedValueOnce(
          createHttpStatusError(409, 'Conflict', {
            error: 'machine_revoked',
            message: 'machine was revoked',
          })
        )
        const store = useMachineStore()
        await store.loadMount('t1')
        await expect(store.commitMount('t1', 'm-old')).resolves.toBe(false)
        expect(store.mountOf('t1')).toBe('m-1')
        expect(store.mountError('t1')).toBe('该设备已撤销，无法使用')
      })

      it('reverts and reports other failures', async () => {
        api.putSessionMachine.mockRejectedValueOnce(createHttpStatusError(500, 'boom'))
        const store = useMachineStore()
        await expect(store.commitMount('t1', 'm-2')).resolves.toBe(false)
        expect(store.mountOf('t1')).toBe('')
        expect(store.mountError('t1')).toContain('挂载失败')
      })

      it('clears a previous error when a new commit starts', async () => {
        api.putSessionMachine.mockRejectedValueOnce(createHttpStatusError(500, 'boom'))
        const store = useMachineStore()
        await store.commitMount('t1', 'm-2')
        api.putSessionMachine.mockResolvedValueOnce('m-3')
        await store.commitMount('t1', 'm-3')
        expect(store.mountError('t1')).toBe('')
        expect(store.mountOf('t1')).toBe('m-3')
      })

      it('drops the result of an older PUT once a newer one started', async () => {
        let resolveFirst!: (v: string) => void
        api.putSessionMachine
          .mockReturnValueOnce(new Promise((r) => (resolveFirst = r)))
          .mockResolvedValueOnce('m-2')
        const store = useMachineStore()
        const first = store.commitMount('t1', 'm-1')
        await store.commitMount('t1', 'm-2')
        resolveFirst('m-1')
        await first
        expect(store.mountOf('t1')).toBe('m-2')
      })

      it('drops an older PUT failure once a newer one succeeded', async () => {
        let rejectFirst!: (e: unknown) => void
        api.putSessionMachine
          .mockReturnValueOnce(new Promise((_, rej) => (rejectFirst = rej)))
          .mockResolvedValueOnce('m-2')
        const store = useMachineStore()
        const first = store.commitMount('t1', 'm-1')
        await store.commitMount('t1', 'm-2')
        rejectFirst(createHttpStatusError(403, 'no'))
        await first
        expect(store.mountOf('t1')).toBe('m-2')
        expect(store.mountError('t1')).toBe('')
      })
    })

    it('takes a mount the server made during a run as synced', () => {
      const store = useMachineStore()
      store.applyServerMount('t1', 'm-1')
      expect(store.mountOf('t1')).toBe('m-1')
      expect(store.pendingMount('t1')).toBeUndefined()
      store.applyServerMount('t1', '')
      expect(store.mountOf('t1')).toBe('')
    })

    it('keeps an unsent local choice over a server mount', () => {
      const store = useMachineStore()
      chooseWhilePut(store, 't1', 'm-2')
      store.applyServerMount('t1', 'm-1')
      expect(store.mountOf('t1')).toBe('m-2')
      expect(store.pendingMount('t1')).toBe('m-2')
    })
  })

  describe('createMachineMountHooks', () => {
    it('discards a pre-denial response and merges only reads started after the rejection', async () => {
      const store = useMachineStore()
      const hooks = createMachineMountHooks()
      let resolveStale!: (value: { machineId: string; hostId: string; sandbox: boolean }) => void
      api.fetchDefaultMachine
        .mockReturnValueOnce(new Promise((resolve) => (resolveStale = resolve)))
        .mockResolvedValueOnce({ machineId: '', hostId: '', sandbox: false, sandboxLocked: true })
      const original = store.loadDefault()
      hooks.sandboxDenied()
      hooks.sandboxDenied()
      const current = store.ensureDefaultLoaded()
      resolveStale({ machineId: 'old', hostId: '', sandbox: true })
      await Promise.all([original, current])
      expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(2)
      expect(store.sandboxLocked).toBe(true)
      expect(store.sandbox).toBe(false)
      expect(store.defaultMachineId).toBe('')
    })

    it('shares access and host reads across simultaneous denials and account restoration', async () => {
      const capabilities = useCapabilitiesStore()
      capabilities.machinesEnabled = true
      capabilities.loaded = true
      const store = useMachineStore()
      const hooks = createMachineMountHooks()
      api.fetchMachines.mockResolvedValueOnce([machine()])
      api.fetchHostMachine.mockResolvedValueOnce({ pairing: true, host: null })
      api.fetchDefaultMachine.mockResolvedValueOnce({
        machineId: '',
        hostId: '',
        sandbox: false,
        sandboxLocked: true,
      })
      hooks.sandboxDenied()
      hooks.sandboxDenied()
      await Promise.all([store.ensureDefaultLoaded(), store.ensureHostLoaded(), store.load()])
      await store.ensureHostLoaded()
      expect(store.sandboxLocked).toBe(true)
      expect(store.pairing).toBe(true)
      expect(store.choosesMount).toBe(false)
      hooks.sandboxDenied()
      expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(1)
      expect(api.fetchHostMachine).toHaveBeenCalledTimes(1)
      notifyAccountReset()
      await store.ensureDefaultLoaded()
      expect(store.sandboxLocked).toBe(false)
      expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(2)
    })

    it('delegates the chat run-loop callbacks to the store', () => {
      const hooks = createMachineMountHooks()
      const store = useMachineStore()
      chooseWhilePut(store, 't1', 'm-1')
      expect(hooks.pendingMount('t1')).toBe('m-1')
      // The run carried it and the server took it.
      hooks.markSynced('t1', 'm-1')
      expect(store.mountOf('t1')).toBe('m-1')
      expect(store.pendingMount('t1')).toBeUndefined()
      hooks.applyServerMount('t1', 'm-2')
      expect(store.mountOf('t1')).toBe('m-2')
    })
  })

  describe('mount controls', () => {
    it('reads the devices once, and the mount only of a conversation the server knows', async () => {
      api.fetchMachines.mockResolvedValue([machine()])
      api.fetchSessionMachine.mockResolvedValue('m-1')
      const store = useMachineStore()
      store.showMount('t1')
      await vi.waitFor(() => expect(store.mountOf('t1')).toBe('m-1'))
      store.showMount(DEMO_CONVERSATION_ID)
      store.showMount(null)
      await vi.waitFor(() => expect(store.loaded).toBe(true))
      store.showMount('t1')
      expect(api.fetchMachines).toHaveBeenCalledTimes(1)
      expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(1)
      expect(api.fetchSessionMachine.mock.calls.map((c) => c[0])).toEqual(['t1', 't1'])
    })
  })

  describe('choice of where to work', () => {
    // The places a conversation can work: the host, the paired devices and,
    // where a sandbox runs, no machine.
    const read = async (machines: UserMachine[], hostId: string, sandbox: boolean) => {
      api.fetchMachines.mockResolvedValueOnce(machines)
      api.fetchDefaultMachine.mockResolvedValueOnce({ machineId: '', hostId, sandbox })
      const store = useMachineStore()
      await Promise.all([store.load(), store.loadDefault()])
      return store
    }

    it('is none where one place is all there is', async () => {
      expect((await read([], 'm-host', false)).choosesMount).toBe(false)
      resetPinia()
      expect((await read([machine()], '', false)).choosesMount).toBe(false)
    })

    it('is a choice with two places, a sandbox counting as one', async () => {
      expect((await read([machine()], '', true)).choosesMount).toBe(true)
      resetPinia()
      expect((await read([machine(), machine({ id: 'm-2' })], '', false)).choosesMount).toBe(true)
      resetPinia()
      expect((await read([machine()], 'm-host', false)).choosesMount).toBe(true)
    })

    it('shows nothing until both the devices and the server are read', async () => {
      api.fetchMachines.mockResolvedValueOnce([machine(), machine({ id: 'm-2' })])
      const store = useMachineStore()
      await store.load()
      expect(store.choosesMount).toBe(false)
      expect(store.sandbox).toBeNull()
    })
  })

  describe('owner default machine', () => {
    const loadDefault = async (machineId: string, hostId = '') => {
      api.fetchDefaultMachine.mockResolvedValueOnce({ machineId, hostId })
      const store = useMachineStore()
      await store.loadDefault()
      return store
    }

    it('reads the default and this server’s host, and a new conversation’s run carries the default', async () => {
      const store = await loadDefault('m-host', 'm-host')
      expect(store.defaultMachineId).toBe('m-host')
      expect(store.hostId).toBe('m-host')
      expect(store.pendingMount('', true)).toBe('m-host')
      // Any other conversation keeps its own mount.
      expect(store.pendingMount('t1')).toBeUndefined()
    })

    it('carries nothing on a new conversation’s run while there is no default', async () => {
      const store = await loadDefault('', 'm-host')
      expect(store.pendingMount('', true)).toBeUndefined()
    })

    it('names the host and paired devices, offline ones included', async () => {
      api.fetchHostMachine.mockResolvedValueOnce({
        pairing: false,
        host: machine({ id: 'm-host', name: '', hostname: '', online: true }),
      })
      const store = await loadDefault('', 'm-host')
      store.machines = [machine({ id: 'm-1', name: '', hostname: 'mbp', online: false })]
      await vi.waitFor(() =>
        expect(store.machineView('m-host')).toEqual({ name: '本机', online: true })
      )
      expect(store.machineView('m-1')).toEqual({ name: 'mbp', online: false })
      expect(store.machineView('m-gone')).toBeUndefined()
      expect(store.machineView('')).toBeUndefined()
    })

    it('saves a choice right away, the host and none included', async () => {
      const store = await loadDefault('m-host', 'm-host')
      await store.chooseDefault('m-1')
      expect(api.putDefaultMachine).toHaveBeenLastCalledWith('m-1')
      expect(store.defaultMachineId).toBe('m-1')
      await store.chooseDefault('')
      expect(api.putDefaultMachine).toHaveBeenLastCalledWith('')
      expect(store.defaultMachineId).toBe('')
      expect(store.pendingMount('', true)).toBeUndefined()
      await store.chooseDefault('m-host')
      expect(api.putDefaultMachine).toHaveBeenLastCalledWith('m-host')
      expect(store.defaultMachineId).toBe('m-host')
      expect(api.putSessionMachine).not.toHaveBeenCalled()
    })

    it('falls back to the last saved default with an error when a save fails', async () => {
      const store = await loadDefault('m-1')
      api.putDefaultMachine.mockRejectedValueOnce(createHttpStatusError(403, 'forbidden'))
      await store.chooseDefault('m-2')
      expect(store.defaultMachineId).toBe('m-1')
      expect(store.defaultError).toBe('无权在本会话使用该设备')

      api.putDefaultMachine.mockRejectedValueOnce(
        createHttpStatusError(404, 'Not Found', { error: 'not_found' })
      )
      await store.chooseDefault('m-2')
      expect(store.defaultMachineId).toBe('m-1')
      expect(store.defaultError).toBe('无权在本会话使用该设备')

      api.putDefaultMachine.mockRejectedValueOnce(
        createHttpStatusError(409, 'Conflict', { error: 'machine_revoked' })
      )
      await store.chooseDefault('m-old')
      expect(store.defaultMachineId).toBe('m-1')
      expect(store.defaultError).toBe('该设备已撤销，无法使用')

      await store.chooseDefault('m-2')
      expect(store.defaultMachineId).toBe('m-2')
      expect(store.defaultError).toBe('')
    })

    it('lets only the latest of overlapping saves decide what is shown', async () => {
      const store = await loadDefault('m-1')
      let rejectFirst!: (e: unknown) => void
      let rejectSecond!: (e: unknown) => void
      api.putDefaultMachine
        .mockReturnValueOnce(new Promise((_, reject) => (rejectFirst = reject)))
        .mockReturnValueOnce(new Promise((_, reject) => (rejectSecond = reject)))
      const first = store.chooseDefault('m-2')
      const second = store.chooseDefault('m-3')
      rejectFirst(createHttpStatusError(500, 'boom'))
      await first
      expect(store.defaultMachineId).toBe('m-3')
      rejectSecond(createHttpStatusError(500, 'boom'))
      await second
      expect(store.defaultMachineId).toBe('m-1')
    })

    it('shows a failed read as an error', async () => {
      api.fetchDefaultMachine.mockRejectedValueOnce(createHttpStatusError(500, 'boom'))
      const store = useMachineStore()
      await store.loadDefault()
      expect(store.defaultError).toContain('默认电脑读取失败')
      expect(store.defaultMachineId).toBe('')
    })

    it('reads the default again after a device is revoked', async () => {
      const store = await loadDefault('m-1', 'm-host')
      store.machines = [machine({ id: 'm-1' })]
      api.revokeMachine.mockResolvedValueOnce(undefined)
      api.fetchDefaultMachine.mockResolvedValueOnce({ machineId: 'm-host', hostId: 'm-host' })
      await store.revoke('m-1')
      await vi.waitFor(() => expect(store.defaultMachineId).toBe('m-host'))
    })
  })

  describe('a change of account', () => {
    it('waits for the new account sandbox access before predicting the first pairing', async () => {
      api.fetchDefaultMachine.mockResolvedValueOnce({
        machineId: '',
        hostId: '',
        sandbox: false,
        sandboxLocked: true,
      })
      const store = useMachineStore()
      await store.loadDefault()
      expect(store.sandboxLocked).toBe(true)

      notifyAccountReset()
      api.fetchMachines.mockResolvedValueOnce([])
      await store.load()
      expect(store.sandboxLocked).toBe(false)
      expect(store.firstPairBecomesDefault).toBe(false)
      expect(store.sandbox).toBeNull()

      api.fetchDefaultMachine.mockResolvedValueOnce({ machineId: '', hostId: '', sandbox: false })
      await store.loadDefault()
      expect(store.firstPairBecomesDefault).toBe(true)
    })

    it('ignores a list received after the account changed', async () => {
      api.fetchMachines.mockResolvedValueOnce([machine()])
      const store = useMachineStore()
      const pending = store.load()
      notifyAccountReset()
      await pending
      expect(store.machines).toEqual([])
    })
    it("drops the previous account's computers, mounts and default; this server's host stays", async () => {
      api.fetchMachines.mockResolvedValue([machine()])
      api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-1', hostId: 'host-1' })
      api.fetchSessionMachine.mockResolvedValue('m-1')
      const store = useMachineStore()
      await store.load()
      await store.loadDefault()
      await store.loadMount('conversation-1')
      expect(store.mountOf('conversation-1')).toBe('m-1')

      notifyAccountReset()

      expect(store.machines).toEqual([])
      expect(store.loaded).toBe(false)
      expect(store.mountOf('conversation-1')).toBe('')
      expect(store.defaultMachineId).toBe('')
      expect(store.hostId).toBe('host-1')
      // The next account's default is read again.
      api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-2', hostId: 'host-1' })
      await store.ensureDefaultLoaded()
      expect(store.defaultMachineId).toBe('m-2')
    })
  })

  describe('multi-mount focus preservation & live server focus sync', () => {
    it('keeps active focus when mounting a second computer and auto-focuses only when unfocused and online', async () => {
      api.fetchMachines.mockResolvedValue([
        machine({ id: 'm-1', name: 'MacBook', online: true }),
        machine({ id: 'm-2', name: 'Desktop', online: true }),
        machine({ id: 'm-off', name: 'OfflineBox', online: false }),
      ])
      api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: false })
      api.fetchSessionMachine.mockResolvedValue('')
      api.mountBranchEnvironment.mockResolvedValue(undefined)
      api.putBranchFocus.mockResolvedValue(undefined)

      const store = useMachineStore()
      await store.load()
      await store.loadDefault()
      await store.loadMount('b-1')

      // No sandbox and no focus: mounting an offline computer authorizes it without taking focus.
      await expect(store.mountMachine('b-1', 'm-off')).resolves.toBe(true)
      expect(api.mountBranchEnvironment).toHaveBeenCalledWith('b-1', { machine_id: 'm-off' })
      expect(api.putBranchFocus).not.toHaveBeenCalled()
      expect(store.branchEnvOf('b-1').focusMachineId).toBe('')
      expect(store.branchEnvOf('b-1').mountedMachineIds).toEqual(['m-off'])

      // Still unfocused: mounting an online computer auto-focuses it.
      await expect(store.mountMachine('b-1', 'm-1')).resolves.toBe(true)
      expect(api.putBranchFocus).toHaveBeenCalledWith('b-1', { kind: 'machine', machine_id: 'm-1' })
      expect(store.branchEnvOf('b-1').focusMachineId).toBe('m-1')

      // Already focused on m-1: mounting m-2 preserves focus on m-1.
      api.putBranchFocus.mockClear()
      await expect(store.mountMachine('b-1', 'm-2')).resolves.toBe(true)
      expect(api.putBranchFocus).not.toHaveBeenCalled()
      expect(store.branchEnvOf('b-1').focusMachineId).toBe('m-1')
      expect(store.branchEnvOf('b-1').mountedMachineIds).toEqual(['m-off', 'm-1', 'm-2'])
    })

    it('never leaks an empty pendingMount while switchFocus to sandbox is in flight', async () => {
      let resolveFocus!: () => void
      api.fetchSessionMachine.mockResolvedValue('m-1')
      api.putBranchFocus.mockReturnValueOnce(
        new Promise<void>((r) => {
          resolveFocus = r
        })
      )
      const store = useMachineStore()
      await store.loadMount('b-focus')
      const switching = store.switchFocus('b-focus', { kind: 'sandbox' })
      expect(store.pendingMount('b-focus')).toBeUndefined()
      resolveFocus()
      await switching
      expect(store.pendingMount('b-focus')).toBeUndefined()
    })

    it('updates live focus immediately on applyServerFocus for machine and workspace hops', async () => {
      api.fetchSessionMachine.mockResolvedValue('m-1')
      const store = useMachineStore()
      await store.loadMount('b-live')

      store.applyServerFocus('b-live', { kind: 'machine', machineId: 'm-2' })
      expect(store.branchEnvOf('b-live').focusMachineId).toBe('m-2')
      expect(store.branchEnvOf('b-live').mountedMachineIds).toContain('m-2')

      store.applyServerFocus('b-live', { kind: 'sandbox', worldId: 'w-1', name: '工作区' })
      expect(store.branchEnvOf('b-live').focusMachineId).toBe('')
      expect(store.branchEnvOf('b-live').focusWorldId).toBe('w-1')
      expect(store.branchEnvOf('b-live').focusName).toBe('工作区')
    })

    it('skips offline computers on draft unmount fallback and auto-focuses first workspace replacing base sandbox', async () => {
      api.fetchMachines.mockResolvedValue([
        machine({ id: 'm-1', name: 'MacBook', online: true }),
        machine({ id: 'm-off', name: 'OfflineBox', online: false }),
        machine({ id: 'm-2', name: 'Desktop', online: true }),
      ])
      api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-1', hostId: '', sandbox: true })

      const store = useMachineStore()
      await store.load()
      await store.loadDefault()

      // Draft A: default m-1 focused; mount offline m-off then online m-2; unmount m-1 -> skips m-off, focuses m-2.
      store.mountDraftMachine('draft-a', 'm-off')
      store.mountDraftMachine('draft-a', 'm-2')
      store.unmountDraftMachine('draft-a', 'm-1')
      expect(store.draftEnvOf('draft-a').focusMachineId).toBe('m-2')
      expect(store.draftEnvOf('draft-a').mountedMachineIds).toEqual(['m-off', 'm-2'])

      // Draft B stays isolated from Draft A: unmount m-1 so implicit base_sandbox is active, then mount workspace -> auto-focuses workspace.
      store.unmountDraftMachine('draft-b', 'm-1')
      expect(store.draftEnvOf('draft-b').focusMachineId).toBe('')
      expect(store.draftEnvOf('draft-b').focusWorldId).toBe('')
      store.mountDraftWorld('draft-b', { world_id: 'w-1', name: 'Proj' })
      expect(store.draftEnvOf('draft-b').focusWorldId).toBe('w-1')
      expect(store.draftEnvOf('draft-b').focusName).toBe('Proj')
      expect(store.draftEnvOf('draft-a').focusMachineId).toBe('m-2')

      // Resetting Draft A does not affect Draft B.
      store.resetDraftEnv('draft-a')
      expect(store.draftEnvOf('draft-a').focusMachineId).toBe('m-1')
      expect(store.draftEnvOf('draft-b').focusWorldId).toBe('w-1')
    })

    it('keeps offline default mounted without focusing it and clears stale focusName on switchFocus', async () => {
      api.fetchMachines.mockResolvedValue([
        machine({ id: 'm-off', name: 'OfflineBox', online: false }),
        machine({ id: 'm-on', name: 'OnlineBox', online: true }),
      ])
      api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-off', hostId: '', sandbox: false })
      api.fetchSessionMachine.mockResolvedValue('')
      api.putBranchFocus.mockResolvedValue(undefined)

      const store = useMachineStore()
      await store.load()
      await store.loadDefault()

      // Offline default stays pre-authorized but unfocused so mounting an online computer takes focus.
      expect(store.draftEnvOf('draft-off').mountedMachineIds).toEqual(['m-off'])
      expect(store.draftEnvOf('draft-off').focusMachineId).toBe('')
      expect(store.pendingInitialEnvironment('draft-off', false)).toEqual({
        machine_ids: ['m-off'],
        focus: { kind: 'none' },
      })
      store.mountDraftMachine('draft-off', 'm-on')
      expect(store.draftEnvOf('draft-off').focusMachineId).toBe('m-on')

      // Manual workspace switch replaces stale focusName.
      await store.loadMount('b-name')
      store.branchEnvs['b-name'] = {
        envLocked: false,
        focusKind: 'sandbox',
        focusMachineId: '',
        focusEnvironmentId: '',
        focusWorldId: 'w-1',
        focusName: 'Workspace A',
        mountedMachineIds: [],
        mountedWorlds: [
          { world_id: 'w-1', name: 'Workspace A' },
          { world_id: 'w-2', name: 'Workspace B' },
        ],
      }
      await store.switchFocus('b-name', { kind: 'sandbox', world_id: 'w-2' })
      expect(store.branchEnvOf('b-name').focusWorldId).toBe('w-2')
      expect(store.branchEnvOf('b-name').focusName).toBe('Workspace B')
    })
  })

  describe('live machine change notifications and concurrency', () => {
    it('coalesces overlapping load() calls and runs a single follow-up fetch for latest state', async () => {
      let resolveFirst!: (list: UserMachine[]) => void
      let resolveSecond!: (list: UserMachine[]) => void
      api.fetchMachines
        .mockReturnValueOnce(new Promise<UserMachine[]>((r) => (resolveFirst = r)))
        .mockReturnValueOnce(new Promise<UserMachine[]>((r) => (resolveSecond = r)))

      const store = useMachineStore()
      const first = store.load()
      const second = store.load()
      const third = store.load()
      expect(api.fetchMachines).toHaveBeenCalledTimes(1)

      resolveFirst([machine({ id: 'm-1', online: false })])
      await vi.waitFor(() => expect(api.fetchMachines).toHaveBeenCalledTimes(2))
      expect(store.machines[0]?.online).toBe(false)

      resolveSecond([machine({ id: 'm-1', online: true })])
      await Promise.all([first, second, third])
      expect(store.machines[0]?.online).toBe(true)
      expect(store.loading).toBe(false)
      expect(api.fetchMachines).toHaveBeenCalledTimes(2)
    })

    it('defers background loadDefault() while chooseDefault() is in flight so pushes never clobber optimistic choice', async () => {
      api.fetchDefaultMachine.mockResolvedValueOnce({ machineId: 'm-1', hostId: '', sandbox: true })
      const store = useMachineStore()
      await store.loadDefault()

      let resolvePut!: (id: string) => void
      api.putDefaultMachine.mockReturnValueOnce(new Promise<string>((r) => (resolvePut = r)))
      api.fetchDefaultMachine.mockResolvedValueOnce({ machineId: 'm-2', hostId: '', sandbox: true })

      const save = store.chooseDefault('m-2')
      expect(store.defaultMachineId).toBe('m-2')

      // Background push arrives mid-PUT: must not fire GET or overwrite optimistic 'm-2'.
      const deferredReload = store.loadDefault()
      expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(1)
      expect(store.defaultMachineId).toBe('m-2')

      resolvePut('m-2')
      await save
      await deferredReload
      expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(2)
      expect(store.defaultMachineId).toBe('m-2')
    })

    it('does not assume unloaded host is online, auto-loads host for hostId, and refreshes host on machine pushes', async () => {
      let resolveHost!: (value: { pairing: boolean; host: UserMachine | null }) => void
      api.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: 'm-host' })
      api.fetchHostMachine.mockImplementationOnce(
        () =>
          new Promise<{ pairing: boolean; host: UserMachine | null }>((resolve) => {
            resolveHost = resolve
          })
      )
      const store = useMachineStore()
      await store.loadDefault()
      // Unloaded host never defaults to online.
      expect(store.machineView('m-host')).toEqual({ name: '本机', online: false })
      await vi.waitFor(() => expect(api.fetchHostMachine).toHaveBeenCalledTimes(1))

      resolveHost({
        pairing: false,
        host: machine({ id: 'm-host', name: 'Studio', hostname: 'studio', online: false }),
      })
      await vi.waitFor(() =>
        expect(store.machineView('m-host')).toEqual({ name: 'Studio', online: false })
      )

      // Push refreshes host even if only hostId was known.
      api.fetchMachines.mockResolvedValue([])
      api.fetchHostMachine.mockResolvedValueOnce({
        pairing: false,
        host: machine({ id: 'm-host', name: 'Studio', hostname: 'studio', online: true }),
      })
      notifyMachinesChanged({ resync: false })
      await vi.waitFor(() =>
        expect(store.machineView('m-host')).toEqual({ name: 'Studio', online: true })
      )
    })

    it('pollMachines fans out to other subscribers without double-fetching /api/machines and skips duplicate fan-out when push arrives mid-poll', async () => {
      const store = useMachineStore()
      api.fetchMachines.mockResolvedValueOnce([])
      await store.load()

      const events: Array<{ resync: boolean }> = []
      const off = onMachinesChanged((ev) => events.push(ev))
      try {
        api.fetchMachines.mockClear()
        api.fetchDefaultMachine.mockClear()
        api.fetchMachines.mockResolvedValueOnce([machine({ id: 'm-polled', name: 'Polled' })])
        await store.pollMachines()

        expect(api.fetchMachines).toHaveBeenCalledTimes(1)
        expect(events).toEqual([{ resync: false }])
        await vi.waitFor(() => expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(1))

        // When a push arrives while pollMachines() is in flight, pollMachines does not emit a second event.
        events.length = 0
        let resolvePoll!: (list: UserMachine[]) => void
        api.fetchMachines
          .mockReturnValueOnce(new Promise<UserMachine[]>((r) => (resolvePoll = r)))
          .mockResolvedValueOnce([
            machine({ id: 'm-polled', name: 'Polled' }),
            machine({ id: 'm-pushed', name: 'Pushed' }),
          ])
        const pollTask = store.pollMachines()
        notifyMachinesChanged({ resync: false })
        resolvePoll([
          machine({ id: 'm-polled', name: 'Polled' }),
          machine({ id: 'm-pushed', name: 'Pushed' }),
        ])
        await pollTask
        expect(events).toEqual([{ resync: false }])
      } finally {
        off()
      }
    })

    it('skips unloaded slices on resync and refreshes active slices on push and resync', async () => {
      api.fetchMachines.mockResolvedValue([machine({ id: 'm-1', online: true })])
      api.fetchDefaultMachine.mockResolvedValue({ machineId: 'm-1', hostId: 'm-host' })
      api.fetchHostMachine.mockResolvedValue({
        pairing: true,
        host: machine({ id: 'm-host', name: 'Studio', online: true }),
      })
      const store = useMachineStore()

      // Cold start resync does zero HTTP requests.
      notifyMachinesChanged({ resync: true })
      expect(api.fetchMachines).not.toHaveBeenCalled()
      expect(api.fetchDefaultMachine).not.toHaveBeenCalled()
      expect(api.fetchHostMachine).not.toHaveBeenCalled()

      // Once loaded, resync calibrates only loaded slices.
      await store.load()
      api.fetchMachines.mockClear()
      notifyMachinesChanged({ resync: true })
      await vi.waitFor(() => expect(api.fetchMachines).toHaveBeenCalledTimes(1))
      expect(api.fetchDefaultMachine).not.toHaveBeenCalled()
      expect(api.fetchHostMachine).not.toHaveBeenCalled()

      // Explicit push refreshes list, default, and loaded host.
      await store.loadHost()
      api.fetchMachines.mockClear()
      api.fetchDefaultMachine.mockClear()
      api.fetchHostMachine.mockClear()
      notifyMachinesChanged({ resync: false })
      await vi.waitFor(() => {
        expect(api.fetchMachines).toHaveBeenCalledTimes(1)
        expect(api.fetchDefaultMachine).toHaveBeenCalledTimes(1)
        expect(api.fetchHostMachine).toHaveBeenCalledTimes(1)
      })
    })

    it('bridges window mochy:machines-changed events to all onMachinesChanged subscribers', async () => {
      api.fetchMachines.mockResolvedValue([machine()])
      const externalListener = vi.fn()
      const off = onMachinesChanged(externalListener)
      const store = useMachineStore()

      window.dispatchEvent(new Event('mochy:machines-changed'))
      expect(externalListener).toHaveBeenCalledExactlyOnceWith({ resync: false })
      await vi.waitFor(() => expect(api.fetchMachines).toHaveBeenCalledTimes(1))
      expect(store.machines).toHaveLength(1)
      off()
    })

    it('reconciles machine list and host in place so unchanged reloads preserve references', async () => {
      api.fetchMachines.mockResolvedValueOnce([
        machine({ id: 'm-1', name: 'Alpha', online: false }),
        machine({ id: 'm-2', name: 'Beta', online: true }),
      ])
      api.fetchHostMachine.mockResolvedValueOnce({
        pairing: true,
        host: machine({ id: 'm-host', name: 'Studio', online: true }),
      })
      const store = useMachineStore()
      await store.load()
      await store.loadHost()
      const prevArr = store.machines
      const prevFirst = store.machines[0]
      const prevSecond = store.machines[1]
      const prevHost = store.host

      // Identical reload keeps array, item, and host references intact.
      api.fetchMachines.mockResolvedValueOnce([
        machine({ id: 'm-1', name: 'Alpha', online: false }),
        machine({ id: 'm-2', name: 'Beta', online: true }),
      ])
      api.fetchHostMachine.mockResolvedValueOnce({
        pairing: true,
        host: machine({ id: 'm-host', name: 'Studio', online: true }),
      })
      await store.load()
      await store.loadHost()
      expect(store.machines).toBe(prevArr)
      expect(store.machines[0]).toBe(prevFirst)
      expect(store.machines[1]).toBe(prevSecond)
      expect(store.host).toBe(prevHost)

      // Online flip mutates only the changed machine in place.
      api.fetchMachines.mockResolvedValueOnce([
        machine({ id: 'm-1', name: 'Alpha', online: true }),
        machine({ id: 'm-2', name: 'Beta', online: true }),
      ])
      await store.load()
      expect(store.machines).toBe(prevArr)
      expect(store.machines[0]).toBe(prevFirst)
      expect(store.machines[1]).toBe(prevSecond)
      expect(prevFirst?.online).toBe(true)
    })
  })
})
