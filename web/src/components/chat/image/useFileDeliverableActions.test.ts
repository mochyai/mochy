import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, nextTick, ref, type Ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiClientError } from '@/shared/api/errors'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { hostUi } from '@/shared/services/hostUi'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useAuthStore } from '@/features/auth'
import type { ImageAttachment, Message } from '@/features/chat/types'
import { useContainerInspectorStore, type ContainerDetail } from '@/features/container-inspector'
import { useFilePreviewStore } from '@/features/file-preview'
import { useMachineStore } from '@/features/machines'
import { fileSpaceTreeRevision } from '@/components/cloud-space/fileSpaceState'
import { COMPOSER_FILE_QUOTE_KEY, type ComposerFileQuoteHost } from './composerFileQuote'
import {
  provideMenuTargetRegistry,
  type MenuTargetRegistry,
} from '../messageMenu/menuTargetActions'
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
import {
  deliverableItemKey,
  useFileDeliverableActions,
  useInlineFileDeliverables,
} from './useFileDeliverableActions'

const mocks = vi.hoisted(() => ({
  saveOnHost: vi.fn(),
  downloadCloudContent: vi.fn(),
  fetchAttachmentBlob: vi.fn(),
  saveAttachmentToCloudSpace: vi.fn(),
  uploadCloudFile: vi.fn(),
  fetchCloudDownloadTarget: vi.fn(),
  fetchPreviewBlob: vi.fn(),
  probeEnvFileSize: vi.fn(),
  openPreview: vi.fn(),
}))

vi.mock('@/shared/api/hostUiApi', () => ({ saveOnHost: mocks.saveOnHost }))
vi.mock('@/shared/utils/downloadCloudContent', () => ({
  downloadCloudContent: mocks.downloadCloudContent,
}))
vi.mock('@/features/chat/api/branchFilesApi', () => ({
  fetchAttachmentBlob: mocks.fetchAttachmentBlob,
}))
vi.mock('@/features/cloud-space', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/cloud-space')>()
  return {
    ...actual,
    saveAttachmentToCloudSpace: mocks.saveAttachmentToCloudSpace,
    uploadCloudFile: mocks.uploadCloudFile,
  }
})
vi.mock('@/features/file-preview', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/file-preview')>()
  return {
    ...actual,
    fetchCloudDownloadTarget: mocks.fetchCloudDownloadTarget,
    fetchPreviewBlob: mocks.fetchPreviewBlob,
    probeEnvFileSize: mocks.probeEnvFileSize,
  }
})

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

function setupActions(
  options: {
    conversationId?: string | null
    quoteHost?: Partial<ComposerFileQuoteHost>
    pinia?: ReturnType<typeof createPinia>
  } = {}
) {
  const pinia = options.pinia ?? createPinia()
  setActivePinia(pinia)
  const previewStore = useFilePreviewStore()
  const openSpy = vi.spyOn(previewStore, 'open').mockImplementation(mocks.openPreview)
  const containerStore = useContainerInspectorStore()
  const loadContainersSpy = vi.spyOn(containerStore, 'loadContainers').mockResolvedValue(undefined)
  const quoteSpaceFile = vi.fn()
  const notify = vi.fn()
  const cid = ref<string | null | undefined>(
    options.conversationId === undefined ? 'branch-1' : options.conversationId
  )
  let actions!: ReturnType<typeof useFileDeliverableActions>
  const wrapper = mount(
    defineComponent({
      setup() {
        actions = useFileDeliverableActions({ conversationId: () => cid.value })
        return () => h('div')
      },
    }),
    {
      global: {
        plugins: [pinia],
        provide: {
          [COMPOSER_FILE_QUOTE_KEY as symbol]: {
            canQuote: () => true,
            quoteSpaceFile,
            notify,
            ...options.quoteHost,
          },
        },
      },
    }
  )
  return {
    pinia,
    actions,
    cid,
    wrapper,
    openSpy,
    loadContainersSpy,
    quoteSpaceFile,
    notify,
    capabilities: useCapabilitiesStore(),
    authStore: useAuthStore(),
    machineStore: useMachineStore(),
    containerStore,
  }
}

describe('deliverableEnvHelpers', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    notifyAccountReset()
  })

  it('exposes 100 MiB save cap, status labels, and item keys', () => {
    expect(MAX_ENV_SAVE_BYTES).toBe(100 * 1024 * 1024)
    expect(envStatusLabel('loading')).toBe('正在检查环境状态…')
    expect(envStatusLabel('offline')).toBe('所在设备已离线')
    expect(envStatusLabel('sleeping')).toBe('所在环境已休眠')
    expect(envStatusLabel('unavailable')).toBe('所在环境不可用')
    expect(
      deliverableItemKey({
        kind: 'file',
        mimeType: 'text/plain',
        data: '',
        envId: 'e1',
        envPath: '/a.txt',
      })
    ).toBe('env:e1:/a.txt')
    expect(
      deliverableItemKey({
        kind: 'file',
        mimeType: 'text/plain',
        data: '',
        ref: 'attachment:/n1/0',
      })
    ).toBe('attachment:/n1/0')
    expect(
      deliverableItemKey({ kind: 'file', mimeType: 'text/plain', data: '', spaceEntryId: 'enc-1' })
    ).toBe('enc-1')
    expect(
      deliverableItemKey({ kind: 'file', mimeType: 'text/plain', data: '', name: 'x.bin' }, 3)
    ).toBe('x.bin-3')
  })

  it('differentiates environment HTTP error statuses and codes', () => {
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 404, message: 'nf' }), 'x')
    ).toBe('文件不存在')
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
    ).toBe('文件在读取期间已变化，请重试')
    expect(
      formatEnvFileError(
        new ApiClientError({ kind: 'http', status: 409, code: 'machine_offline', message: 'off' }),
        'x'
      )
    ).toBe('所在设备已离线')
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
    ).toBe('所在环境已休眠')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 413, message: 'big' }), 'x')
    ).toBe('文件超过预览限制')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 415, message: 'no' }), 'x')
    ).toBe('不支持预览')
    expect(
      formatEnvFileError(new ApiClientError({ kind: 'http', status: 501, message: 'no fs' }), 'x')
    ).toBe('当前环境不支持文件浏览')
    expect(formatEnvFileError(new Error('network blip'), '回退')).toBe('network blip')
  })

  it('distinguishes loading vs sleeping on cold chat open and loads containers on demand once', async () => {
    setActivePinia(createPinia())
    const machineStore = useMachineStore()
    const containerStore = useContainerInspectorStore()

    let releaseLoad!: () => void
    const loadSpy = vi.spyOn(containerStore, 'loadContainers').mockImplementation(
      () =>
        new Promise<void>((resolve) => {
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
    expect(loadSpy).toHaveBeenCalledTimes(1)

    releaseLoad()
    await flushPromises()
    expect(isEnvContainersLoaded(containerStore)).toBe(true)
    // After load completes and sandbox still absent -> genuinely 'sleeping'.
    expect(resolveActiveFocusEnv('b-cold', machineStore, containerStore)?.status).toBe('sleeping')
  })

  it('does not mark env containers primed when loadContainers fails via globalError or rejection, and retries cleanly', async () => {
    setActivePinia(createPinia())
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

    // Store catches error internally and sets globalError: must NOT prime or report sleeping/offline.
    const loadSpy = vi
      .spyOn(containerStore, 'loadContainers')
      .mockImplementationOnce(async () => {
        containerStore.globalError = '环境列表加载失败'
      })
      .mockRejectedValueOnce(new Error('network blip'))
      .mockImplementationOnce(async () => {
        containerStore.globalError = ''
        containerStore.containers = [
          makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running' }),
        ]
      })

    ensureEnvContainersLoaded(containerStore)
    await flushPromises()
    expect(isEnvContainersLoaded(containerStore)).toBe(false)
    expect(resolveActiveFocusEnv('b-err', machineStore, containerStore)?.status).toBe('unavailable')
    expect(resolveActiveFocusEnv('b-mach-err', machineStore, containerStore)?.status).toBe(
      'unavailable'
    )

    // Rejected promise also leaves primed=false so a subsequent attempt can recover.
    containerStore.globalError = ''
    ensureEnvContainersLoaded(containerStore)
    await flushPromises()
    expect(isEnvContainersLoaded(containerStore)).toBe(false)
    expect(resolveActiveFocusEnv('b-err', machineStore, containerStore)?.status).toBe('loading')

    // Subsequent successful load recovers cleanly to 'online'.
    ensureEnvContainersLoaded(containerStore)
    await flushPromises()
    expect(loadSpy).toHaveBeenCalledTimes(3)
    expect(isEnvContainersLoaded(containerStore)).toBe(true)
    expect(resolveActiveFocusEnv('b-err', machineStore, containerStore)?.status).toBe('online')
  })

  it('gates lazy loadContainers watcher in useActiveFocusEnv behind enabled()', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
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
    setActivePinia(createPinia())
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

    // Desktop single-host fallback (both with and without a container entry).
    machineStore.hostId = 'm-win'
    machineStore.sandbox = false
    machineStore.machines = []
    expect(resolveActiveFocusEnv('b-desktop', machineStore, containerStore)).toMatchObject({
      envId: 'm-win',
      isMachine: true,
      status: 'online',
    })

    containerStore.containers = []
    expect(resolveActiveFocusEnv('b-desktop-bare', machineStore, containerStore)).toEqual({
      envId: 'm-win',
      name: '本机',
      workDir: '/',
      isMachine: true,
      status: 'online',
    })
  })
})

describe('useFileDeliverableActions', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    notifyAccountReset()
    hostUi.available = false
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      value: vi.fn(() => 'blob:dl'),
    })
    Object.defineProperty(URL, 'revokeObjectURL', {
      configurable: true,
      value: vi.fn(),
    })
  })

  afterEach(() => {
    hostUi.available = false
    vi.unstubAllGlobals()
  })

  it('uses path-encoded spaceEntryId for space:/ preview & download, invokes download target callback, and maps space 404/errors', async () => {
    const { actions, capabilities, openSpy, quoteSpaceFile, notify, wrapper } = setupActions()
    capabilities.cloudSpace = true
    const item: ImageAttachment = {
      kind: 'file',
      mimeType: 'text/markdown',
      data: '',
      name: 'spec.md',
      spacePath: 'Documents/spec.md',
      spaceEntryId: 'encoded-path-id',
      fileId: 'f_logical_1',
    }
    const key = deliverableItemKey(item)
    expect(actions.canPreview(item, key)).toBe(true)
    expect(actions.canDownload(item, key)).toBe(true)
    expect(actions.canQuote(item, key)).toBe(true)
    expect(actions.canSaveToSpace(item, key)).toBe(false)

    actions.preview(item, key)
    expect(openSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        source: 'cloud-space',
        id: 'encoded-path-id',
        path: 'Documents/spec.md',
        size: -1,
      })
    )

    actions.quote(item, key)
    expect(quoteSpaceFile).toHaveBeenCalledWith(
      expect.objectContaining({
        fileId: 'f_logical_1',
        spacePath: 'Documents/spec.md',
      })
    )

    mocks.fetchCloudDownloadTarget.mockResolvedValueOnce({
      url: 'https://cdn.test/spec.md',
      mode: 'direct',
      expiresIn: 60,
    })
    mocks.downloadCloudContent.mockImplementationOnce(
      async (_id: string, _name: string, fetchTarget: () => Promise<unknown>) => {
        await fetchTarget()
      }
    )
    await actions.download(item, key)
    expect(mocks.fetchCloudDownloadTarget).toHaveBeenCalledWith(
      expect.objectContaining({ source: 'cloud-space', id: 'encoded-path-id', size: -1 })
    )

    mocks.downloadCloudContent.mockRejectedValueOnce(
      new ApiClientError({
        kind: 'http',
        status: 404,
        code: 'file_not_found',
        message: 'not found',
      })
    )
    await actions.download(item, key)
    expect(actions.errorByKey.get(key)).toBe('文件不存在')
    expect(notify).toHaveBeenLastCalledWith('文件不存在', 'error')

    mocks.downloadCloudContent.mockRejectedValueOnce(new Error('storage offline'))
    await actions.download(item, key)
    expect(actions.errorByKey.get(key)).toBe('storage offline')
    wrapper.unmount()
  })

  it('preserves immutable attachment:/ addressing, supports URL fallback (200/410/500), host save, and busyAction guard', async () => {
    const { actions, capabilities, openSpy, wrapper } = setupActions()
    capabilities.cloudSpace = true
    const item: ImageAttachment = {
      kind: 'file',
      mimeType: 'text/plain',
      data: '',
      name: 'note.txt',
      ref: 'attachment:/n1/0',
      fileId: 'f_should_not_override',
      size: 0,
    }
    const key = deliverableItemKey(item)
    actions.preview(item, key)
    expect(openSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        source: 'attachment',
        branchId: 'branch-1',
        ref: 'attachment:/n1/0',
        size: 0,
      })
    )

    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    let releaseDownload!: (blob: Blob) => void
    mocks.fetchAttachmentBlob.mockReturnValueOnce(
      new Promise<Blob>((resolve) => {
        releaseDownload = resolve
      })
    )
    const firstDl = actions.download(item, key)
    await actions.download(item, key)
    releaseDownload(new Blob(['ok'], { type: 'text/plain' }))
    await firstDl
    expect(mocks.fetchAttachmentBlob).toHaveBeenCalledTimes(1)
    expect(clickSpy).toHaveBeenCalledOnce()

    hostUi.available = true
    const hostBlob = new Blob(['desktop'], { type: 'text/plain' })
    mocks.fetchAttachmentBlob.mockResolvedValueOnce(hostBlob)
    await actions.download(item, key)
    expect(mocks.saveOnHost).toHaveBeenCalledWith('note.txt', hostBlob)
    hostUi.available = false

    const urlItem: ImageAttachment = {
      kind: 'file',
      mimeType: 'application/octet-stream',
      data: '',
      name: 'raw.bin',
      url: 'https://cdn.test/raw.bin',
    }
    const urlKey = deliverableItemKey(urlItem)
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce({ ok: true, status: 200, blob: async () => new Blob(['x']) })
      .mockResolvedValueOnce({ ok: false, status: 500 })
      .mockResolvedValueOnce({ ok: false, status: 410 })
    vi.stubGlobal('fetch', fetchMock)

    await actions.download(urlItem, urlKey)
    expect(clickSpy).toHaveBeenCalledTimes(2)
    await actions.download(urlItem, urlKey)
    expect(actions.errorByKey.get(urlKey)).toContain('500')
    await actions.download(urlItem, urlKey)
    expect(actions.isDeleted(urlItem, urlKey)).toBe(true)

    clickSpy.mockRestore()
    wrapper.unmount()
  })

  it('handles attachment saveToSpace success, 410 deleted, and generic error', async () => {
    const { actions, capabilities, notify, wrapper } = setupActions()
    capabilities.cloudSpace = true
    const item: ImageAttachment = {
      kind: 'file',
      mimeType: 'application/pdf',
      data: '',
      name: 'report.pdf',
      ref: 'attachment:/n2/0',
    }
    const key = deliverableItemKey(item)
    expect(actions.canSaveToSpace(item, key)).toBe(true)

    mocks.saveAttachmentToCloudSpace.mockResolvedValueOnce({
      id: 'enc-dl',
      file_id: 'f-dl',
      name: 'report.pdf',
      path: 'Downloads/report.pdf',
      is_dir: false,
      size: 10,
      content_type: 'application/pdf',
      created_at: '2026-10-01T00:00:00Z',
    })
    const beforeRev = fileSpaceTreeRevision.value
    await actions.saveToSpace(item, key)
    expect(fileSpaceTreeRevision.value).toBe(beforeRev + 1)
    expect(actions.effectiveFileId(item, key)).toBe('f-dl')
    expect(actions.effectiveSpacePath(item, key)).toBe('Downloads/report.pdf')
    expect(actions.canSaveToSpace(item, key)).toBe(false)
    expect(notify).toHaveBeenCalledWith('已保存「report.pdf」到文件空间', 'success')

    const errItem: ImageAttachment = {
      kind: 'file',
      mimeType: 'application/pdf',
      data: '',
      name: 'err.pdf',
      ref: 'attachment:/n4/0',
    }
    const errKey = deliverableItemKey(errItem)
    mocks.saveAttachmentToCloudSpace.mockRejectedValueOnce(new Error('quota exceeded'))
    await actions.saveToSpace(errItem, errKey)
    expect(actions.errorByKey.get(errKey)).toBe('quota exceeded')

    mocks.saveAttachmentToCloudSpace.mockRejectedValueOnce(
      new ApiClientError({ kind: 'http', status: 410, code: 'attachment_deleted', message: 'gone' })
    )
    await actions.saveToSpace(errItem, errKey)
    expect(actions.isDeleted(errItem, errKey)).toBe(true)
    wrapper.unmount()
  })

  it('does not abort in-flight env download on unchanged-status container refresh, and aborts on real status change', async () => {
    const { actions, capabilities, machineStore, containerStore, wrapper } = setupActions()
    capabilities.cloudSpace = true
    containerStore.containers = [makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running' })]
    machineStore.branchEnvs['branch-1'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '研发工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    await nextTick()

    const envFile: ImageAttachment = {
      kind: 'file',
      mimeType: 'application/octet-stream',
      data: '',
      name: 'archive.tar',
      envId: 'w-1',
      envPath: '/workspace/archive.tar',
      envName: '研发工作区',
      envStatus: 'online',
    }
    const key = deliverableItemKey(envFile)

    let capturedSignal: AbortSignal | undefined
    let finishBlob!: (b: Blob) => void
    mocks.fetchPreviewBlob.mockImplementationOnce((_f, _dl, signal?: AbortSignal) => {
      capturedSignal = signal
      return new Promise<Blob>((resolve) => {
        finishBlob = resolve
      })
    })

    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const dlPromise = actions.download(envFile, key)

    containerStore.containers = [
      makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running', status: 'Up 2m' }),
    ]
    await nextTick()
    expect(capturedSignal?.aborted).toBe(false)

    finishBlob(new Blob(['ok']))
    await dlPromise
    expect(clickSpy).toHaveBeenCalledOnce()

    let secondSignal: AbortSignal | undefined
    mocks.fetchPreviewBlob.mockImplementationOnce((_f, _dl, signal?: AbortSignal) => {
      secondSignal = signal
      return new Promise<Blob>(() => {})
    })
    void actions.download(envFile, key)
    containerStore.containers = [makeContainer({ id: 'c-1', world_id: 'w-1', state: 'stopped' })]
    await nextTick()
    expect(secondSignal?.aborted).toBe(true)

    // Focus-env status transition also aborts an in-flight env save cleanly.
    containerStore.containers = [makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running' })]
    await nextTick()
    let saveSignal: AbortSignal | undefined
    let resolveProbe!: (v: { total: number; empty: boolean }) => void
    mocks.probeEnvFileSize.mockImplementationOnce((_e, _p, signal?: AbortSignal) => {
      saveSignal = signal
      return new Promise((resolve) => {
        resolveProbe = resolve
      })
    })
    const saveFile: ImageAttachment = {
      ...envFile,
      name: 'abort-save.txt',
      envPath: '/workspace/abort-save.txt',
    }
    const savePromise = actions.saveToSpace(saveFile, deliverableItemKey(saveFile))
    expect(saveSignal?.aborted).toBe(false)
    containerStore.containers = [makeContainer({ id: 'c-1', world_id: 'w-1', state: 'stopped' })]
    await nextTick()
    expect(saveSignal?.aborted).toBe(true)
    resolveProbe({ total: 10, empty: false })
    await savePromise

    clickSpy.mockRestore()
    wrapper.unmount()
  })

  it('keeps inFlightEnvSaves safe when Caller A unmounts or fails, isolates machines by envId, and refuses stale item snapshots on unmount/lock', async () => {
    const first = setupActions()
    const second = setupActions({ pinia: first.pinia })
    first.capabilities.cloudSpace = true
    first.containerStore.containers = [
      makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running' }),
    ]
    first.machineStore.branchEnvs['branch-1'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '研发工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    await nextTick()

    const envFile: ImageAttachment = {
      kind: 'file',
      mimeType: 'text/markdown',
      data: '',
      name: 'report.md',
      envId: 'w-1',
      envPath: '/workspace/report.md',
      envName: '研发工作区',
      envStatus: 'online',
    }
    const key = deliverableItemKey(envFile)

    // Caller A unmounts while Caller B is joined on the same save -> save still completes cleanly!
    let releaseUpload!: (file: unknown) => void
    mocks.probeEnvFileSize.mockResolvedValueOnce({ total: 12, empty: false })
    mocks.fetchPreviewBlob.mockResolvedValueOnce(
      new Blob(['hello world!'], { type: 'text/markdown' })
    )
    mocks.uploadCloudFile.mockReturnValueOnce(
      new Promise((resolve) => {
        releaseUpload = resolve
      })
    )

    const saveA = first.actions.saveToSpace(envFile, key)
    const saveB = second.actions.saveToSpace(envFile, `${key}-joiner`)
    await flushPromises()
    first.wrapper.unmount()
    releaseUpload({
      id: 'saved-1',
      file_id: 'f-saved-1',
      name: 'report (1).md',
      path: 'Downloads/report (1).md',
      is_dir: false,
      size: 12,
      content_type: 'text/markdown',
      created_at: '',
    })
    await Promise.all([saveA, saveB])
    expect(mocks.uploadCloudFile).toHaveBeenCalledWith(expect.any(File), 'Downloads', {
      conflict: 'rename',
    })
    expect(second.actions.canQuote(envFile, key)).toBe(true)

    // Same path on a different machine (`w-2`) is NOT falsely marked saved or quotable!
    const otherMachineFile: ImageAttachment = { ...envFile, envId: 'w-2' }
    expect(second.actions.canQuote(otherMachineFile, deliverableItemKey(otherMachineFile))).toBe(
      false
    )

    // Joiner on a failing save gets error cleanly without unhandled rejection.
    const failFile: ImageAttachment = { ...envFile, name: 'fail.md', envPath: '/workspace/fail.md' }
    const failKey = deliverableItemKey(failFile)
    let rejectProbe!: (err: unknown) => void
    mocks.probeEnvFileSize.mockReturnValueOnce(
      new Promise((_, reject) => {
        rejectProbe = reject
      })
    )
    const failA = second.actions.saveToSpace(failFile, failKey)
    const failB = second.actions.saveToSpace(failFile, `${failKey}-b`)
    await flushPromises()
    rejectProbe(
      new ApiClientError({ kind: 'http', status: 404, code: 'file_not_found', message: '' })
    )
    await Promise.all([failA, failB])
    expect(second.actions.errorByKey.get(failKey)).toBe('文件不存在')
    expect(second.actions.errorByKey.get(`${failKey}-b`)).toBe('文件不存在')

    // Branch focus cleared/unmounted -> recheckLiveEnv MUST reject even if item snapshot said 'online'!
    first.machineStore.branchEnvs['branch-1'] = {
      envLocked: true,
      focusKind: 'none',
      focusMachineId: '',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    await nextTick()
    second.openSpy.mockClear()
    second.actions.preview(envFile, key)
    expect(second.openSpy).not.toHaveBeenCalled()
    expect(second.actions.errorByKey.get(key)).toBe('所在环境不可用')
    second.wrapper.unmount()
  })

  it('handles 416 empty save, size limits, env download errors, sleep recheck, desktop host save, and full menuHandlerOf', async () => {
    const { actions, capabilities, authStore, machineStore, containerStore, openSpy, wrapper } =
      setupActions()
    capabilities.cloudSpace = true
    containerStore.containers = [makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running' })]
    machineStore.branchEnvs['branch-1'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '研发工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    await nextTick()

    const envFile: ImageAttachment = {
      kind: 'file',
      mimeType: 'text/markdown',
      data: '',
      name: 'empty.txt',
      envId: 'w-1',
      envPath: '/workspace/empty.txt',
      envName: '研发工作区',
      envStatus: 'online',
    }
    const emptyKey = deliverableItemKey(envFile)
    mocks.probeEnvFileSize.mockResolvedValueOnce({ total: 0, empty: true })
    mocks.uploadCloudFile.mockResolvedValueOnce({
      id: 'saved-empty',
      file_id: 'f-empty',
      name: 'empty.txt',
      path: 'Downloads/empty.txt',
      is_dir: false,
      size: 0,
      content_type: 'text/plain',
      created_at: '',
    })
    await actions.saveToSpace(envFile, emptyKey)
    expect(mocks.fetchPreviewBlob).not.toHaveBeenCalled()
    expect(mocks.uploadCloudFile).toHaveBeenCalledTimes(1)

    const hugeByMeta: ImageAttachment = {
      ...envFile,
      name: 'meta-huge.bin',
      envPath: '/workspace/meta-huge.bin',
      size: MAX_ENV_SAVE_BYTES + 1,
    }
    await actions.saveToSpace(hugeByMeta, deliverableItemKey(hugeByMeta))
    expect(actions.errorByKey.get(deliverableItemKey(hugeByMeta))).toBe('文件超过保存大小限制')

    const hugeByProbe: ImageAttachment = {
      ...envFile,
      name: 'probe-huge.bin',
      mimeType: 'application/octet-stream',
      envPath: '/workspace/probe-huge.bin',
    }
    const probeKey = deliverableItemKey(hugeByProbe)
    mocks.probeEnvFileSize.mockResolvedValueOnce({ total: MAX_ENV_SAVE_BYTES + 1, empty: false })
    await actions.saveToSpace(hugeByProbe, probeKey)
    expect(actions.errorByKey.get(probeKey)).toBe('文件超过保存大小限制')

    const hugeByBlob: ImageAttachment = {
      ...envFile,
      name: 'grew.bin',
      envPath: '/workspace/grew.bin',
    }
    const grewKey = deliverableItemKey(hugeByBlob)
    mocks.probeEnvFileSize.mockResolvedValueOnce({ total: 10, empty: false })
    const fakeBigBlob = new Blob(['x'])
    Object.defineProperty(fakeBigBlob, 'size', { value: MAX_ENV_SAVE_BYTES + 1 })
    mocks.fetchPreviewBlob.mockResolvedValueOnce(fakeBigBlob)
    await actions.saveToSpace(hugeByBlob, grewKey)
    expect(actions.errorByKey.get(grewKey)).toBe('文件超过保存大小限制')

    mocks.fetchPreviewBlob.mockRejectedValueOnce(
      new ApiClientError({
        kind: 'http',
        status: 501,
        code: 'file_browser_unavailable',
        message: '',
      })
    )
    await actions.download(hugeByProbe, probeKey)
    expect(actions.errorByKey.get(probeKey)).toBe('当前环境不支持文件浏览')

    containerStore.containers = [makeContainer({ id: 'c-1', world_id: 'w-1', state: 'stopped' })]
    await nextTick()
    openSpy.mockClear()
    actions.preview(envFile, emptyKey)
    expect(openSpy).not.toHaveBeenCalled()
    expect(actions.errorByKey.get(emptyKey)).toBe('所在环境已休眠')
    await actions.download(hugeByProbe, probeKey)
    expect(actions.errorByKey.get(probeKey)).toBe('所在环境已休眠')
    await actions.saveToSpace(hugeByProbe, probeKey)
    expect(actions.errorByKey.get(probeKey)).toBe('所在环境已休眠')

    containerStore.containers = [makeContainer({ id: 'c-1', world_id: 'w-1', state: 'running' })]
    await nextTick()
    hostUi.available = true
    const binBlob = new Blob([new Uint8Array([1, 2, 3])], { type: 'application/octet-stream' })
    mocks.fetchPreviewBlob.mockResolvedValueOnce(binBlob)
    actions.activate(hugeByProbe, probeKey)
    await flushPromises()
    expect(mocks.saveOnHost).toHaveBeenCalledWith('probe-huge.bin', binBlob)

    const emptyHandler = actions.menuHandlerOf(() => undefined)
    expect(emptyHandler.canPreview?.()).toBe(false)
    expect(emptyHandler.canQuote?.()).toBe(false)
    expect(emptyHandler.canDownload?.()).toBe(false)
    expect(emptyHandler.canSaveSpace?.()).toBe(false)

    const handler = actions.menuHandlerOf(() => envFile)
    expect(handler.canPreview?.()).toBe(true)
    expect(handler.canQuote?.()).toBe(true)
    expect(handler.canDownload?.()).toBe(true)
    expect(handler.canSaveSpace?.()).toBe(false)
    handler.preview?.()
    handler.quote?.()
    expect(openSpy).toHaveBeenCalledTimes(1)

    const unsavedEnvHandler = actions.menuHandlerOf(() => hugeByProbe)
    expect(unsavedEnvHandler.canSaveSpace?.()).toBe(true)
    mocks.fetchPreviewBlob.mockResolvedValueOnce(binBlob)
    unsavedEnvHandler.download?.()
    await flushPromises()
    mocks.probeEnvFileSize.mockRejectedValueOnce(
      new ApiClientError({ kind: 'http', status: 404, code: 'file_not_found', message: '' })
    )
    unsavedEnvHandler.saveSpace?.()
    await flushPromises()
    expect(actions.errorByKey.get(probeKey)).toBe('文件不存在')

    authStore.isLoading = false
    authStore.isAuthenticated = false
    await nextTick()
    expect(actions.canPreview(envFile, emptyKey)).toBe(false)
    expect(actions.canDownload(envFile, emptyKey)).toBe(false)
    expect(actions.canSaveToSpace(hugeByProbe, probeKey)).toBe(false)
    wrapper.unmount()
  })

  it('wires useInlineFileDeliverables click activation, unavailable click feedback, and canonical menu target key', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    useCapabilitiesStore().cloudSpace = true
    const previewStore = useFilePreviewStore()
    const openSpy = vi.spyOn(previewStore, 'open').mockImplementation(mocks.openPreview)
    const notify = vi.fn()

    const message: Ref<Message> = ref({
      id: 'm-inline',
      conversationId: 'branch-1',
      role: 'assistant',
      content: '',
      timestamp: 0,
    })
    const deliverable: ImageAttachment = {
      kind: 'file',
      mimeType: 'application/json',
      data: '',
      name: 'config.json',
      spacePath: 'config.json',
      spaceEntryId: 'enc-cfg',
      fileId: 'f-cfg',
      size: 42,
    }
    const sleepingEnv: ImageAttachment = {
      kind: 'file',
      mimeType: 'application/pdf',
      data: '',
      name: 'report.pdf',
      envId: 'w-1',
      envPath: '/workspace/report.pdf',
      envStatus: 'sleeping',
    }
    const missingSpace: ImageAttachment = {
      kind: 'file',
      mimeType: 'text/plain',
      data: '',
      name: 'gone.txt',
      spacePath: 'gone.txt',
      missing: true,
    }
    let registry!: MenuTargetRegistry
    let onMarkdownClick!: (event: MouseEvent) => void

    const Child = defineComponent({
      setup() {
        const inline = useInlineFileDeliverables({
          message,
          deliverableOf: (refStr) => {
            if (refStr === 'space:/config.json') return deliverable
            if (refStr === '/workspace/report.pdf') return sleepingEnv
            if (refStr === 'space:/gone.txt') return missingSpace
            return undefined
          },
        })
        onMarkdownClick = inline.onMarkdownClick
        return () =>
          h('div', { onClick: onMarkdownClick }, [
            h('a', { href: '#', 'data-deliverable-ref': 'space:/config.json' }, [
              h('span', { 'data-deliverable-label': '' }, 'config.json'),
            ]),
            h('a', { href: '#', 'data-deliverable-ref': '/workspace/report.pdf' }, 'report.pdf'),
            h('a', { href: '#', 'data-deliverable-ref': 'space:/gone.txt' }, 'gone.txt'),
            h('a', { href: '#', 'data-deliverable-ref': 'space:/unknown.json' }, 'unknown'),
            h('span', { 'data-testid': 'plain-text' }, 'plain'),
          ])
      },
    })

    const wrapper = mount(
      defineComponent({
        setup() {
          registry = provideMenuTargetRegistry()
          return () => h(Child)
        },
      }),
      {
        global: {
          plugins: [pinia],
          provide: {
            [COMPOSER_FILE_QUOTE_KEY as symbol]: {
              canQuote: () => true,
              quoteSpaceFile: vi.fn(),
              notify,
            },
          },
        },
      }
    )

    await wrapper.get('[data-testid="plain-text"]').trigger('click')
    await wrapper.get('a[data-deliverable-ref="space:/unknown.json"]').trigger('click')
    expect(openSpy).not.toHaveBeenCalled()

    await wrapper.get('a[data-deliverable-ref="/workspace/report.pdf"]').trigger('click')
    expect(notify).toHaveBeenLastCalledWith('所在环境已休眠', 'error')

    await wrapper.get('a[data-deliverable-ref="space:/gone.txt"]').trigger('click')
    expect(notify).toHaveBeenLastCalledWith('文件不存在', 'error')

    await wrapper.get('a[data-deliverable-ref="space:/config.json"]').trigger('click')
    expect(openSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        source: 'cloud-space',
        id: 'enc-cfg',
        size: 42,
      })
    )

    expect(registry.get('deliverable:m-inline:space%3A%2Funknown.json:unknown')).toBeUndefined()
    const target = registry.get('deliverable:m-inline:space%3A%2Fconfig.json:config.json')
    expect(target?.canPreview?.()).toBe(true)
    expect(target?.canDownload?.()).toBe(true)

    wrapper.unmount()
    expect(registry.get('deliverable:m-inline:space%3A%2Fconfig.json:config.json')).toBeUndefined()
  })
})
