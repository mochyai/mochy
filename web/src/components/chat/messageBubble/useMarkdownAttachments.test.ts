import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { computed, defineComponent, h, nextTick, ref, type Ref } from 'vue'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { useAuthStore } from '@/features/auth'
import type { Message } from '@/features/chat/types'
import type { ResolvedAttachment } from '@/features/chat/wire'
import type { CloudFile } from '@/features/cloud-space'
import { useContainerInspectorStore } from '@/features/container-inspector'
import { useMachineStore } from '@/features/machines'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import {
  createSessionImageRefresh,
  SESSION_IMAGE_REFRESH_KEY,
  type SessionImageRefreshHost,
} from '@/features/chat/composables/imageRefreshContext'
import { bumpFileSpaceTree } from '@/components/cloud-space/fileSpaceState'
import { BRANCH_ATTACHMENTS_KEY } from '../image/branchAttachments'
import { RESOLVE_DEBOUNCE_MS, useMarkdownAttachments } from './useMarkdownAttachments'

const spaceApi = vi.hoisted(() => ({
  resolveCloudSpacePaths: vi.fn<() => Promise<Record<string, CloudFile>>>(),
}))

vi.mock('@/features/cloud-space', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/cloud-space')>()
  return {
    ...actual,
    resolveCloudSpacePaths: spaceApi.resolveCloudSpacePaths,
  }
})

const resolved = (url: string, extra: Partial<ResolvedAttachment> = {}): ResolvedAttachment => ({
  key: `k-${url}`,
  mime: 'image/png',
  url,
  origin_key: `o-${url}`,
  ...extra,
})

function setup(options: {
  markdown: string
  own?: Record<string, ResolvedAttachment>
  branch?: Record<string, MessageImageItem>
  host?: Partial<SessionImageRefreshHost> | null
}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const markdown = ref(options.markdown)
  const message: Ref<Message> = ref({
    id: 'm-1',
    conversationId: 'c-1',
    role: 'assistant',
    content: options.markdown,
    timestamp: 0,
    ...(options.own ? { resolvedAttachments: options.own } : {}),
  })
  const resolveAttachments =
    options.host?.resolveAttachments ??
    vi.fn(async () => ({}) as Record<string, ResolvedAttachment>)
  const host =
    options.host === null
      ? undefined
      : createSessionImageRefresh((id) => id ?? undefined, resolveAttachments, vi.fn())
  let api!: ReturnType<typeof useMarkdownAttachments>
  const wrapper = mount(
    defineComponent({
      setup() {
        api = useMarkdownAttachments({ markdown, message })
        return () => h('div')
      },
    }),
    {
      global: {
        plugins: [pinia],
        provide: {
          [BRANCH_ATTACHMENTS_KEY as symbol]: computed(
            () => new Map(Object.entries(options.branch ?? {}))
          ),
          ...(host ? { [SESSION_IMAGE_REFRESH_KEY as symbol]: host } : {}),
        },
      },
    }
  )
  const pile = () => {
    const segment = api.segments.value.find((s) => s.kind === 'images')
    return segment?.kind === 'images' ? api.imagesOf(segment.images) : []
  }
  return {
    api,
    markdown,
    message,
    wrapper,
    pile,
    resolveAttachments,
    host,
  }
}

const settle = async () => {
  await vi.advanceTimersByTimeAsync(RESOLVE_DEBOUNCE_MS)
  await vi.runAllTimersAsync()
}

describe('useMarkdownAttachments', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it("shows a picture from the reply's own resolved attachments first", async () => {
    const { pile, resolveAttachments } = setup({
      markdown: '![猫](attachment:/n1/0)',
      own: { 'attachment:/n1/0': resolved('https://own.test/a.png') },
      branch: { 'attachment:/n1/0': { src: 'https://branch.test/a.png', ref: 'attachment:/n1/0' } },
    })
    expect(pile()).toEqual([
      {
        src: 'https://own.test/a.png',
        mimeType: 'image/png',
        s3Key: 'k-https://own.test/a.png',
        ref: 'attachment:/n1/0',
        originKey: 'o-https://own.test/a.png',
        alt: '猫',
      },
    ])
    await settle()
    expect(resolveAttachments).not.toHaveBeenCalled()
  })

  it("falls back to the branch's images on the page, without asking", async () => {
    const item = { src: 'https://branch.test/a.png', ref: 'attachment:/n1/0' }
    const { pile, resolveAttachments } = setup({
      markdown: '![](attachment:/n1/0)',
      branch: { 'attachment:/n1/0': item },
    })
    expect(pile()).toEqual([item])
    await settle()
    expect(resolveAttachments).not.toHaveBeenCalled()
  })

  it('asks the server once, in one batch, for the references it cannot show yet', async () => {
    const resolveAttachments = vi.fn(async () => ({
      'attachment:/n1/0': resolved('https://srv.test/a.png', {
        source_ref: 'attachment:/n0/1',
      }),
      'attachment:/n2/0': resolved('https://srv.test/b.png'),
    }))
    const { pile, api } = setup({
      markdown: '![](attachment:/n1/0)\n\n> ![](attachment:/n2/0)',
      host: { resolveAttachments },
    })
    // Still being asked: left out of the pile, not shown as unavailable.
    expect(pile()).toEqual([])
    await settle()
    expect(resolveAttachments).toHaveBeenCalledTimes(1)
    expect(resolveAttachments).toHaveBeenCalledWith('c-1', ['attachment:/n2/0', 'attachment:/n1/0'])
    expect(pile()).toMatchObject([
      { src: 'https://srv.test/a.png', ref: 'attachment:/n1/0', sourceRef: 'attachment:/n0/1' },
    ])
    expect(api.sanitize.resolveAttachmentSrc?.('attachment:/n2/0')).toBe('https://srv.test/b.png')
  })

  it('shows a desktop picture from its inline bytes', async () => {
    const { pile } = setup({
      markdown: '![](attachment:/n1/0)',
      own: {
        'attachment:/n1/0': { key: 'k', mime: 'image/webp', data: 'AAAA', origin_key: 'o' },
      },
    })
    expect(pile()[0]?.src).toBe('data:image/webp;base64,AAAA')
  })

  it('shows a reference the server has nothing for as unavailable, and asks no more', async () => {
    const { pile, resolveAttachments, markdown } = setup({ markdown: '![x](attachment:/n9/0)' })
    await settle()
    expect(pile()).toEqual([{ src: '', ref: 'attachment:/n9/0', alt: 'x' }])
    markdown.value = '![x](attachment:/n9/0)\n\n更多文字'
    await settle()
    expect(resolveAttachments).toHaveBeenCalledTimes(1)
  })

  it('shows references as unavailable when asking fails, and says so', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { pile } = setup({
      markdown: '![](attachment:/n1/0)',
      host: { resolveAttachments: vi.fn(async () => Promise.reject(new Error('offline'))) },
    })
    await settle()
    expect(pile()).toEqual([{ src: '', ref: 'attachment:/n1/0' }])
    expect(warn).toHaveBeenCalled()
    warn.mockRestore()
  })

  it('asks again at a refresh for what failed, while a stream keeps the history unread', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const resolveAttachments = vi
      .fn()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ 'attachment:/n1/0': resolved('https://srv.test/a.png') })
    const { pile, host } = setup({
      markdown: '![](attachment:/n1/0)',
      host: { resolveAttachments },
    })
    await settle()
    expect(pile()).toEqual([{ src: '', ref: 'attachment:/n1/0' }])

    if (!host) throw new Error('Missing attachment host')
    await host.renew('c-1', 'attachment:/n1/0', '', true)
    await settle()
    expect(resolveAttachments).toHaveBeenCalledTimes(2)
    expect(pile()).toMatchObject([{ src: 'https://srv.test/a.png', ref: 'attachment:/n1/0' }])
    warn.mockRestore()
  })

  it('asks again at a refresh only for what the page does not hold', async () => {
    const resolveAttachments = vi.fn(async (_id: unknown, _refs: readonly string[]) => ({
      'attachment:/n2/0': resolved('https://srv.test/b.png'),
    }))
    const { host } = setup({
      markdown: '![](attachment:/n1/0)\n\n![](attachment:/n2/0)',
      own: { 'attachment:/n1/0': resolved('https://own.test/a.png') },
      host: { resolveAttachments },
    })
    await settle()
    if (!host) throw new Error('Missing attachment host')
    await host.renew('c-1', 'attachment:/n2/0', 'https://srv.test/b.png', true)
    await settle()
    expect(resolveAttachments.mock.calls.map((call) => call[1])).toEqual([
      ['attachment:/n2/0'],
      ['attachment:/n2/0'],
    ])
  })

  it('keeps the piles of a reply watched as it streamed live once it ends', async () => {
    const { api, message } = setup({ markdown: '![](attachment:/n1/0)' })
    expect(api.live.value).toBe(false)
    message.value = { ...message.value, status: 'streaming' }
    await nextTick()
    expect(api.live.value).toBe(true)
    message.value = { ...message.value, status: 'sent' }
    await nextTick()
    // A picture resolved after the end still arrives as the stream's would.
    expect(api.live.value).toBe(true)
  })

  it('with nowhere to ask, shows what it cannot resolve as unavailable at once', () => {
    const { pile } = setup({ markdown: '![](attachment:/n1/0)', host: null })
    expect(pile()).toEqual([{ src: '', ref: 'attachment:/n1/0' }])
  })

  it('asks only for new references as a streamed reply names them', async () => {
    const resolveAttachments = vi.fn(async (_id: unknown, refs: readonly string[]) =>
      Object.fromEntries(refs.map((ref) => [ref, resolved(`https://srv.test/${ref.slice(-4)}`)]))
    )
    const { markdown } = setup({ markdown: '![](attachment:/n1/0)', host: { resolveAttachments } })
    await settle()
    markdown.value = '![](attachment:/n1/0)\n\n再看 ![](attachment:/n1/1)'
    await settle()
    expect(resolveAttachments.mock.calls.map((call) => call[1])).toEqual([
      ['attachment:/n1/0'],
      ['attachment:/n1/1'],
    ])
  })

  it('versions the text by what its inner pictures show from, not by its piles', async () => {
    const own: Record<string, ResolvedAttachment> = {}
    const { api, message } = setup({
      markdown: '> ![](attachment:/n1/0)\n\n![](attachment:/n1/1)',
      own,
    })
    const before = api.textVersion.value
    message.value = {
      ...message.value,
      resolvedAttachments: { 'attachment:/n1/1': resolved('https://srv.test/pile.png') },
    }
    expect(api.textVersion.value).toBe(before)
    message.value = {
      ...message.value,
      resolvedAttachments: { 'attachment:/n1/0': resolved('https://srv.test/quote.png') },
    }
    expect(api.textVersion.value).not.toBe(before)
  })
})

describe('useMarkdownAttachments: space:/ and env paths', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.clearAllMocks()
    notifyAccountReset()
    spaceApi.resolveCloudSpacePaths.mockResolvedValue({})
  })

  afterEach(() => {
    notifyAccountReset()
    vi.useRealTimers()
  })

  function setupWithStores(markdownText: string, conversationId = 'branch-1') {
    const pinia = createPinia()
    setActivePinia(pinia)
    const markdown = ref(markdownText)
    const message: Ref<Message> = ref({
      id: 'm-space',
      conversationId,
      role: 'assistant',
      content: markdownText,
      timestamp: 0,
    })
    const resolveAttachments = vi.fn(async () => ({}) as Record<string, ResolvedAttachment>)
    const host = createSessionImageRefresh((id) => id ?? undefined, resolveAttachments, vi.fn())
    let api!: ReturnType<typeof useMarkdownAttachments>
    const wrapper = mount(
      defineComponent({
        setup() {
          api = useMarkdownAttachments({ markdown, message })
          return () => h('div')
        },
      }),
      {
        global: {
          plugins: [pinia],
          provide: {
            [BRANCH_ATTACHMENTS_KEY as symbol]: computed(() => new Map()),
            [SESSION_IMAGE_REFRESH_KEY as symbol]: host,
          },
        },
      }
    )
    return {
      api,
      markdown,
      message,
      wrapper,
      resolveAttachments,
      capabilities: useCapabilitiesStore(),
      authStore: useAuthStore(),
      machineStore: useMachineStore(),
      containerStore: useContainerInspectorStore(),
    }
  }

  it('batch-resolves space:/ via resolveCloudSpacePaths using path-encoded entry.id without calling conversation resolveAttachments', async () => {
    spaceApi.resolveCloudSpacePaths.mockResolvedValueOnce({
      'Documents/report.pdf': {
        id: 'encoded-report-id',
        file_id: 'f-report',
        name: 'report.pdf',
        path: 'Documents/report.pdf',
        is_dir: false,
        size: 2048,
        content_type: 'application/pdf',
        created_at: '2026-10-01T00:00:00Z',
      },
      'Pictures/chart.png': {
        id: 'encoded-chart-id',
        file_id: 'f-chart',
        name: 'chart.png',
        path: 'Pictures/chart.png',
        is_dir: false,
        size: 1024,
        content_type: 'image/png',
        created_at: '2026-10-01T00:00:00Z',
      },
    })

    const { api, capabilities, resolveAttachments, wrapper } = setupWithStores(
      '结果如下：\n[report.pdf](space:/Documents/report.pdf)\n![chart](space:/Pictures/chart.png)\n[gone.txt](space:/Documents/gone.txt)'
    )
    capabilities.cloudSpace = true
    capabilities.loaded = true
    await nextTick()
    await settle()

    expect(resolveAttachments).not.toHaveBeenCalled()
    expect(spaceApi.resolveCloudSpacePaths).toHaveBeenCalledTimes(1)

    const fileSeg = api.segments.value.find((s) => s.kind === 'files')
    const resolvedFiles = fileSeg?.kind === 'files' ? api.filesOf(fileSeg.files) : []
    expect(resolvedFiles[0]).toMatchObject({
      name: 'report.pdf',
      spacePath: 'Documents/report.pdf',
      spaceEntryId: 'encoded-report-id',
      fileId: 'f-report',
      size: 2048,
    })
    expect(api.renderedFileIds.value.has('encoded-report-id')).toBe(true)
    expect(api.renderedFileIds.value.has('f-report')).toBe(true)

    const imgSeg = api.segments.value.find((s) => s.kind === 'images')
    const resolvedImgs = imgSeg?.kind === 'images' ? api.imagesOf(imgSeg.images) : []
    expect(resolvedImgs[0]?.src).toContain('/api/cloud-space/files/encoded-chart-id/content')
    expect(resolvedImgs[0]?.fileId).toBe('f-chart')

    // Missing path renders missing=true after settle.
    expect(api.deliverableOf('space:/Documents/gone.txt', 'gone.txt')?.missing).toBe(true)

    // Tree version bump uses stale-while-revalidate: previous file & image stay visible during debounce/RTT.
    let releaseRefresh!: (res: Record<string, CloudFile>) => void
    spaceApi.resolveCloudSpacePaths.mockImplementationOnce(
      () =>
        new Promise<Record<string, CloudFile>>((resolve) => {
          releaseRefresh = resolve
        })
    )
    bumpFileSpaceTree()
    await nextTick()
    expect(api.deliverableOf('space:/Documents/report.pdf')).toMatchObject({
      spaceEntryId: 'encoded-report-id',
      fileId: 'f-report',
    })
    expect(api.deliverableOf('space:/Documents/report.pdf')?.missing).toBeUndefined()
    const midImgs = imgSeg?.kind === 'images' ? api.imagesOf(imgSeg.images) : []
    expect(midImgs[0]?.src).toContain('/api/cloud-space/files/encoded-chart-id/content')

    await vi.advanceTimersByTimeAsync(RESOLVE_DEBOUNCE_MS)
    expect(spaceApi.resolveCloudSpacePaths).toHaveBeenCalledTimes(2)
    releaseRefresh({})
    await vi.runAllTimersAsync()
    expect(api.deliverableOf('space:/Documents/report.pdf')?.missing).toBe(true)
    wrapper.unmount()
  })

  it('ignores stale resolvedAttachments entries for space:/ and resolves strictly via resolveCloudSpacePaths', async () => {
    spaceApi.resolveCloudSpacePaths.mockResolvedValueOnce({
      'docs/live.md': {
        id: 'enc-live',
        file_id: 'f-live',
        name: 'live.md',
        path: 'docs/live.md',
        is_dir: false,
        size: 64,
        content_type: 'text/markdown',
        created_at: '2026-10-01T00:00:00Z',
      },
    })
    const { api, capabilities, message, wrapper } = setupWithStores(
      '[live.md](space:/docs/live.md)'
    )
    message.value = {
      ...message.value,
      resolvedAttachments: {
        'space:/docs/live.md': {
          key: 'stale-k',
          origin_key: 'stale-o',
          mime: 'text/plain',
          kind: 'file',
          name: 'stale.md',
          file_id: 'f-stale',
          space_path: 'docs/live.md',
        },
      },
    }
    capabilities.cloudSpace = true
    capabilities.loaded = true
    await nextTick()
    await settle()

    expect(spaceApi.resolveCloudSpacePaths).toHaveBeenCalledWith(
      ['docs/live.md'],
      expect.any(AbortSignal)
    )
    expect(api.deliverableOf('space:/docs/live.md')).toMatchObject({
      name: 'live.md',
      spaceEntryId: 'enc-live',
      fileId: 'f-live',
      size: 64,
    })
    wrapper.unmount()
  })

  it('does not trigger containerStore.loadContainers for plain-text messages without env deliverables', async () => {
    const { machineStore, containerStore, wrapper } =
      setupWithStores('普通纯文本回复，没有环境路径')
    const loadSpy = vi.spyOn(containerStore, 'loadContainers').mockResolvedValue(undefined)
    machineStore.branchEnvs['branch-1'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    await nextTick()
    expect(loadSpy).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('marks space:/ missing when File Space is disabled without issuing API calls', async () => {
    const { api, capabilities, wrapper } = setupWithStores('[a.txt](space:/a.txt)')
    capabilities.cloudSpace = false
    capabilities.loaded = true
    await nextTick()
    await settle()

    expect(spaceApi.resolveCloudSpacePaths).not.toHaveBeenCalled()
    expect(api.deliverableOf('space:/a.txt', 'a.txt')?.missing).toBe(true)
    wrapper.unmount()
  })

  it('never auto-probes env paths on render, preserves actual filename over prose label, and reflects loading/online/sleeping/unauthenticated states', async () => {
    const { api, authStore, machineStore, containerStore, resolveAttachments, wrapper } =
      setupWithStores(
        '前文\n[查看报告](./docs/spec.md)\n![plot](/workspace/plot.png)\n> ![inline](./a.png)'
      )
    const loadSpy = vi.spyOn(containerStore, 'loadContainers').mockResolvedValue(undefined)

    // Cold open with unloaded containerStore -> 'loading' (NOT falsely 'sleeping') + read-only loadContainers.
    machineStore.branchEnvs['branch-1'] = {
      envLocked: false,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: 'c-1',
      focusWorldId: 'w-1',
      focusName: '工作区',
      mountedMachineIds: [],
      mountedWorlds: [],
    }
    await nextTick()
    expect(loadSpy).toHaveBeenCalledTimes(1)
    expect(api.deliverableOf('./docs/spec.md', '查看报告')).toMatchObject({
      name: 'spec.md',
      displayName: '查看报告',
      mimeType: 'text/markdown',
      envId: 'w-1',
      envPath: '/workspace/docs/spec.md',
      envName: '工作区',
    })

    // Sleeping sandbox -> no image src, honest unavailableReason, excluded from failedTextImages, zero file probes.
    containerStore.containers = [
      {
        id: 'c-1',
        world_id: 'w-1',
        kind: 'container',
        lifecycle: 'persistent_workspace',
        image: 'mochy/dev',
        state: 'stopped',
        status: 'Exited',
        created: 1,
        name: '工作区',
        work_dir: '/workspace',
        network_mode: 'bridge',
      },
    ]
    await nextTick()
    await settle()

    expect(resolveAttachments).not.toHaveBeenCalled()
    expect(spaceApi.resolveCloudSpacePaths).not.toHaveBeenCalled()
    expect(api.deliverableOf('./docs/spec.md', '查看报告')?.envStatus).toBe('sleeping')
    expect(api.sanitize.resolveAttachmentSrc?.('./a.png')).toBeUndefined()
    expect(api.failedTextImages.value).toHaveLength(0)
    expect(api.sanitize.resolveDeliverableLink?.('./docs/spec.md', '查看报告')).toMatchObject({
      unavailable: true,
      unavailableReason: '所在环境已休眠',
    })
    const imgSeg = api.segments.value.find((s) => s.kind === 'images')
    const sleepingImgs = imgSeg?.kind === 'images' ? api.imagesOf(imgSeg.images) : []
    expect(sleepingImgs[0]).toMatchObject({
      src: '',
      envStatus: 'sleeping',
      unavailableReason: '所在环境已休眠',
    })

    // Online sandbox -> resolves canonical abs path and image src.
    containerStore.containers = [{ ...containerStore.containers[0]!, state: 'running' }]
    await nextTick()
    expect(api.deliverableOf('./docs/spec.md', '查看报告')?.envStatus).toBe('online')
    expect(api.sanitize.resolveAttachmentSrc?.('./a.png')).toContain(
      '/api/environments/w-1/files/content?path=%2Fworkspace%2Fa.png'
    )
    expect(api.sanitize.resolveDeliverableLink?.('./docs/spec.md', '查看报告')).toMatchObject({
      title: '/workspace/docs/spec.md',
    })

    // Inline image load/error events, non-HTMLImageElement guard, and retry path.
    api.onTextImageEvent({
      type: 'load',
      target: document.createElement('div'),
    } as unknown as Event)
    const img = document.createElement('img')
    img.dataset.attachmentRef = './a.png'
    img.setAttribute('src', String(api.sanitize.resolveAttachmentSrc?.('./a.png') ?? ''))
    api.onTextImageEvent({ type: 'load', target: img } as unknown as Event)
    api.onTextImageEvent({ type: 'error', target: img } as unknown as Event)
    expect(api.failedTextImages.value.length).toBe(1)
    api.retryTextImages()

    // Unauthenticated view refuses env access and strips image src.
    authStore.isLoading = false
    authStore.isAuthenticated = false
    await nextTick()
    expect(api.deliverableOf('./docs/spec.md', '查看报告')?.envStatus).toBe('unavailable')
    expect(api.sanitize.resolveAttachmentSrc?.('./a.png')).toBeUndefined()
    wrapper.unmount()
  })

  it('handles resolveCloudSpacePaths errors, retries failed space:/ images via retryTextImages, and updates textVersion', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    spaceApi.resolveCloudSpacePaths
      .mockRejectedValueOnce(new Error('space down'))
      .mockResolvedValueOnce({
        'pic.png': {
          id: 'enc-pic',
          file_id: 'f-pic',
          name: 'pic.png',
          path: 'pic.png',
          is_dir: false,
          size: 128,
          content_type: 'image/png',
          created_at: '',
        },
      })

    const { api, capabilities, message, wrapper } = setupWithStores(
      '查看 [a.md](space:/a.md)、[b.md](./b.md) 和 [c.pdf](attachment:/n1/0)。\n\n> ![pic](space:/pic.png)'
    )
    capabilities.cloudSpace = true
    capabilities.loaded = true
    await nextTick()
    const beforeVer = api.textVersion.value
    await settle()

    expect(warn).toHaveBeenCalled()
    expect(api.textVersion.value).not.toBe(beforeVer)
    expect(api.failedTextImages.value.length).toBe(1)

    // Retrying clears the 'error' cache entry and re-fetches via resolveCloudSpacePaths.
    api.retryTextImages()
    await settle()
    expect(spaceApi.resolveCloudSpacePaths).toHaveBeenCalledTimes(2)
    expect(api.sanitize.resolveAttachmentSrc?.('space:/pic.png')).toContain(
      '/api/cloud-space/files/enc-pic/content'
    )

    const beforeAttVer = api.textVersion.value
    message.value = {
      ...message.value,
      resolvedAttachments: {
        'attachment:/n1/0': {
          key: 'k1',
          origin_key: 'o1',
          mime: 'application/pdf',
          kind: 'file',
          name: 'c.pdf',
        },
      },
    }
    expect(api.textVersion.value).not.toBe(beforeAttVer)
    warn.mockRestore()
    wrapper.unmount()
  })

  it('waits for /api/environments work_dir on cold start for an online personal machine before resolving relative env paths', async () => {
    const { api, machineStore, containerStore, wrapper } = setupWithStores(
      '产出：\n[report.pdf](./out/report.pdf)\n![chart](./out/chart.png)'
    )

    let releaseLoad!: () => void
    const loadSpy = vi.spyOn(containerStore, 'loadContainers').mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          releaseLoad = () => {
            containerStore.containers = [
              {
                id: 'm-1',
                kind: 'user_machine',
                image: '',
                state: 'running',
                status: 'online',
                created: 1,
                name: 'MacBook',
                work_dir: '/Users/alice',
                network_mode: '',
              },
            ]
            resolve()
          }
        })
    )

    machineStore.machines = [
      {
        id: 'm-1',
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
    machineStore.branchEnvs['branch-1'] = {
      envLocked: false,
      focusKind: 'machine',
      focusMachineId: 'm-1',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: 'MacBook',
      mountedMachineIds: ['m-1'],
      mountedWorlds: [],
    }
    await nextTick()

    expect(loadSpy).toHaveBeenCalledTimes(1)
    expect(api.deliverableOf('./out/report.pdf', 'report.pdf')?.envStatus).toBe('loading')
    const imgSeg = api.segments.value.find((s) => s.kind === 'images')
    const loadingImgs = imgSeg?.kind === 'images' ? api.imagesOf(imgSeg.images) : []
    expect(loadingImgs[0]).toMatchObject({ src: '', envStatus: 'loading' })

    releaseLoad()
    await Promise.resolve()
    await nextTick()

    expect(api.deliverableOf('./out/report.pdf', 'report.pdf')).toMatchObject({
      envStatus: 'online',
      envPath: '/Users/alice/out/report.pdf',
    })
    const onlineImgs = imgSeg?.kind === 'images' ? api.imagesOf(imgSeg.images) : []
    expect(onlineImgs[0]?.src).toContain(
      '/api/environments/m-1/files/content?path=%2FUsers%2Falice%2Fout%2Fchart.png'
    )
    wrapper.unmount()
  })
})
