import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { CloudFile, CloudFileListResponse, fetchCloudFiles } from '@/features/cloud-space'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import {
  bumpFileSpaceTree,
  fileSpaceShowHidden,
  fileSpaceTreeRevision,
} from '@/components/cloud-space/fileSpaceState'
import {
  isSpaceEntryImage,
  primeComposerSpaceRoot,
  spaceEntryThumbUrl,
  toSpacePickedAttachment,
  useComposerSpaceBrowser,
} from './useComposerSpaceBrowser'

const fetchCloudFilesMock = vi.fn<typeof fetchCloudFiles>()

vi.mock('@/features/cloud-space', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/cloud-space')>()
  return {
    ...actual,
    fetchCloudFiles: (...args: Parameters<typeof fetchCloudFiles>) => fetchCloudFilesMock(...args),
  }
})

const makeEntry = (
  overrides: Partial<CloudFile> & Pick<CloudFile, 'name' | 'path'>
): CloudFile => ({
  id: overrides.id ?? overrides.path,
  is_dir: false,
  size: 100,
  content_type: 'application/octet-stream',
  created_at: '2026-01-01T00:00:00Z',
  ...overrides,
})

const makeListResponse = (
  files: CloudFile[],
  overrides: Partial<CloudFileListResponse> = {}
): CloudFileListResponse => ({
  files,
  total: overrides.total ?? files.length,
  limit: overrides.limit ?? 100,
  offset: overrides.offset ?? 0,
  current_path: overrides.current_path ?? '',
  ...overrides,
})

const mountBrowser = (init?: { open?: boolean; allowAnyFile?: boolean; maxImages?: number }) => {
  const open = ref(init?.open ?? true)
  const allowAnyFile = ref(init?.allowAnyFile ?? true)
  const maxImages = ref(init?.maxImages ?? 4)
  let captured: ReturnType<typeof useComposerSpaceBrowser> | undefined
  const Host = defineComponent({
    setup() {
      captured = useComposerSpaceBrowser({
        open: () => open.value,
        allowAnyFile: () => allowAnyFile.value,
        maxImages: () => maxImages.value,
      })
      return () => h('div')
    },
  })
  const wrapper = mount(Host)
  if (!captured) throw new Error('useComposerSpaceBrowser failed to initialize')
  return { wrapper, open, allowAnyFile, maxImages, browser: captured }
}

describe('useComposerSpaceBrowser', () => {
  beforeEach(() => {
    notifyAccountReset()
    fileSpaceShowHidden.value = false
    fileSpaceTreeRevision.value = 0
  })

  afterEach(() => {
    vi.useRealTimers()
    notifyAccountReset()
    fileSpaceShowHidden.value = false
    fileSpaceTreeRevision.value = 0
  })

  it('classifies space images, builds thumbnail URLs, and converts picked attachments', () => {
    const dirNamedPng = makeEntry({
      id: 'd1',
      name: 'photo.png',
      path: 'photo.png',
      is_dir: true,
      content_type: 'inode/directory',
    })
    const mimeImage = makeEntry({
      id: 'e1',
      file_id: 'f/1',
      name: 'diagram',
      path: 'Pictures/diagram',
      content_type: 'image/png',
      size: 512,
    })
    const extImage = makeEntry({
      id: 'e2',
      name: 'banner.webp',
      path: 'Pictures/banner.webp',
      content_type: '',
      size: 1024,
    })
    const pdfDoc = makeEntry({
      id: 'e3',
      file_id: 'f-pdf',
      name: 'report.pdf',
      path: 'Documents/report.pdf',
      content_type: 'application/pdf',
      size: 4096,
    })

    expect(isSpaceEntryImage(dirNamedPng)).toBe(false)
    expect(isSpaceEntryImage(mimeImage)).toBe(true)
    expect(isSpaceEntryImage(extImage)).toBe(true)
    expect(isSpaceEntryImage(pdfDoc)).toBe(false)

    expect(spaceEntryThumbUrl(mimeImage)).toContain('/api/cloud-space/files/f%2F1/content')
    expect(spaceEntryThumbUrl(extImage)).toContain('/api/cloud-space/files/e2/content')

    expect(toSpacePickedAttachment(mimeImage)).toEqual({
      fileId: 'f/1',
      name: 'diagram',
      mimeType: 'image/png',
      size: 512,
      kind: 'image',
      spacePath: 'Pictures/diagram',
    })
    expect(toSpacePickedAttachment(pdfDoc)).toEqual({
      fileId: 'f-pdf',
      name: 'report.pdf',
      mimeType: 'application/pdf',
      size: 4096,
      kind: 'file',
      spacePath: 'Documents/report.pdf',
    })
  })

  it('primes the root cache once, deduplicates concurrent prefetches, and survives errors or resets', async () => {
    const rootFiles = [
      makeEntry({ name: '.agents', path: '.agents', is_dir: true }),
      makeEntry({ name: 'Documents', path: 'Documents', is_dir: true }),
    ]

    // Failed prefetch fails silently and allows subsequent retry
    fetchCloudFilesMock.mockRejectedValueOnce(new Error('offline'))
    primeComposerSpaceRoot()
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)

    // In-flight prefetch deduplicates second call and ignores result if account resets mid-flight
    let resolveResetRace!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveResetRace = resolve
        })
    )
    primeComposerSpaceRoot()
    primeComposerSpaceRoot()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(2)
    notifyAccountReset()
    resolveResetRace(makeListResponse(rootFiles))
    await flushPromises()

    // Fresh prefetch populates cache and filters .agents; repeat call is a no-op
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(rootFiles))
    primeComposerSpaceRoot()
    await flushPromises()
    primeComposerSpaceRoot()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(3)

    // Opening browser uses primed root immediately without showing loading spinner
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(rootFiles))
    const { wrapper, browser } = mountBrowser({ open: true })
    expect(browser.isLoading.value).toBe(false)
    expect(browser.folderEntries.value.map((e) => e.name)).toEqual(['Documents'])
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(4)
    wrapper.unmount()
  })

  it('loads on open, filters by capability and hidden toggle, and categorizes entries', async () => {
    const sampleFiles = [
      makeEntry({ name: '.agents', path: '.agents', is_dir: true }),
      makeEntry({ name: '.agents/memories/m.md', path: '.agents/memories/m.md' }),
      makeEntry({ name: '.env', path: '.env', content_type: 'text/plain' }),
      makeEntry({ name: 'Uploads', path: 'Uploads', is_dir: true }),
      makeEntry({ name: 'Documents', path: 'Documents', is_dir: true }),
      makeEntry({
        id: 'img-1',
        name: 'shot.png',
        path: 'shot.png',
        content_type: 'image/png',
        version: 2,
        session_title: 'Design',
      }),
      makeEntry({
        id: 'doc-1',
        name: 'spec.md',
        path: 'spec.md',
        content_type: 'text/markdown',
      }),
    ]
    let resolveOpen!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveOpen = resolve
        })
    )

    const { wrapper, open, allowAnyFile, maxImages, browser } = mountBrowser({ open: false })
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    open.value = true
    await nextTick()
    expect(browser.isLoading.value).toBe(true)
    resolveOpen(makeListResponse(sampleFiles, { total: Number.NaN }))
    await flushPromises()

    expect(browser.isLoading.value).toBe(false)
    expect(browser.errorMessage.value).toBe('')
    // .agents and .agents/memories/m.md are filtered before totalCount fallback
    expect(browser.totalCount.value).toBe(5)
    expect(browser.folderEntries.value.map((e) => e.name)).toEqual(['Documents', 'Uploads'])
    expect(browser.imageEntries.value.map((e) => e.name)).toEqual(['shot.png'])
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['spec.md'])
    expect(browser.selectableEntries.value.map((e) => e.name)).toEqual(['shot.png', 'spec.md'])

    // Showing hidden reveals .env
    fileSpaceShowHidden.value = true
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['spec.md', '.env'])

    // Disabling images hides image entries; disabling arbitrary files hides non-image files
    maxImages.value = 0
    expect(browser.imageEntries.value).toEqual([])
    expect(browser.selectableEntries.value.map((e) => e.name)).toEqual(['spec.md', '.env'])

    allowAnyFile.value = false
    expect(browser.fileEntries.value).toEqual([])
    expect(browser.selectableEntries.value).toEqual([])
    wrapper.unmount()
  })

  it('navigates folders, updates breadcrumbs, reuses cache with signature checks, and evicts LRU entries', async () => {
    const rootFiles = [makeEntry({ name: 'Projects', path: 'Projects', is_dir: true })]
    const subFilesV1 = [
      makeEntry({ id: 'f1', name: 'a.txt', path: 'Projects/app/a.txt', size: 10, version: 1 }),
    ]
    const subFilesV2 = [
      makeEntry({
        id: 'f1',
        name: 'a.txt',
        path: 'Projects/app/a.txt',
        size: 20,
        version: 2,
        session_title: 'Updated',
      }),
    ]

    fetchCloudFilesMock
      .mockResolvedValueOnce(makeListResponse(rootFiles, { total: 1 }))
      .mockResolvedValueOnce(makeListResponse(subFilesV1, { total: 1 }))
      .mockResolvedValueOnce(makeListResponse(rootFiles, { total: 1 }))
      .mockResolvedValueOnce(makeListResponse(subFilesV2, { total: 1 }))

    const { wrapper, open, browser } = mountBrowser({ open: true })
    await flushPromises()
    expect(browser.breadcrumbs.value).toEqual([])

    browser.enterFolder('/Projects/app/')
    expect(browser.currentPath.value).toBe('Projects/app')
    expect(browser.breadcrumbs.value).toEqual([
      { name: 'Projects', path: 'Projects' },
      { name: 'app', path: 'Projects/app' },
    ])
    await flushPromises()
    expect(browser.fileEntries.value[0]?.size).toBe(10)

    // Back to root hits cache immediately and keeps entries when signature is unchanged
    browser.enterFolder('')
    expect(browser.isLoading.value).toBe(false)
    expect(browser.folderEntries.value.map((e) => e.name)).toEqual(['Projects'])
    await flushPromises()

    // Re-entering Projects/app hits cache first, then updates when signature changes
    browser.enterFolder('Projects/app')
    expect(browser.fileEntries.value[0]?.size).toBe(10)
    await flushPromises()
    expect(browser.fileEntries.value[0]?.size).toBe(20)

    // Entering a folder while closed updates currentPath without fetching
    open.value = false
    await nextTick()
    const callsBeforeClosedNav = fetchCloudFilesMock.mock.calls.length
    browser.enterFolder('/Archive/')
    expect(browser.currentPath.value).toBe('Archive')
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(callsBeforeClosedNav)

    // Fill cache past MAX_DIR_CACHE (64) to exercise LRU eviction
    open.value = true
    fetchCloudFilesMock.mockImplementation(async (_q, _limit, _offset, path) =>
      makeListResponse([makeEntry({ name: 'item.txt', path: `${path ?? ''}/item.txt` })])
    )
    await flushPromises()
    for (let i = 0; i < 66; i++) {
      browser.enterFolder(`dir-${i}`)
      await flushPromises()
    }
    expect(browser.currentPath.value).toBe('dir-65')
    wrapper.unmount()
  })

  it('debounces search queries, clears search immediately, and suppresses duplicate search watch on enterFolder', async () => {
    vi.useFakeTimers()
    fetchCloudFilesMock.mockResolvedValue(makeListResponse([]))

    const { wrapper, open, browser } = mountBrowser({ open: true })
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(browser.committedIsSearching.value).toBe(false)

    // Typing search query debounces by 180ms
    browser.searchQuery.value = '  report  '
    await nextTick()
    await vi.advanceTimersByTimeAsync(179)
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(1)
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(2)
    expect(fetchCloudFilesMock).toHaveBeenLastCalledWith('report', 100, 0, undefined)
    expect(browser.committedQuery.value).toBe('report')
    expect(browser.committedIsSearching.value).toBe(true)

    // Clearing search query loads currentPath immediately without debounce
    browser.searchQuery.value = '   '
    await nextTick()
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(3)
    expect(fetchCloudFilesMock).toHaveBeenLastCalledWith(undefined, 100, 0, '')
    expect(browser.committedIsSearching.value).toBe(false)

    // enterFolder clears searchQuery while suppressing the search watcher so only 1 load fires
    browser.searchQuery.value = 'draft'
    await nextTick()
    browser.enterFolder('Documents')
    await nextTick()
    await vi.advanceTimersByTimeAsync(250)
    expect(browser.searchQuery.value).toBe('')
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(4)
    expect(fetchCloudFilesMock).toHaveBeenLastCalledWith(undefined, 100, 0, 'Documents')

    // Changing searchQuery while closed does not schedule or fire any request
    open.value = false
    await nextTick()
    browser.searchQuery.value = 'ignored'
    await nextTick()
    await vi.advanceTimersByTimeAsync(250)
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(4)

    wrapper.unmount()
  })

  it('handles reload, errors, stale responses, tree revision bumps, and unmount cleanup', async () => {
    vi.useFakeTimers()
    const initial = [makeEntry({ name: 'a.txt', path: 'a.txt' })]
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(initial))

    const { wrapper, open, browser } = mountBrowser({ open: true })
    await flushPromises()
    expect(browser.isLoading.value).toBe(false)

    // reload() forces spinner even after initial commit and reports errors
    let rejectReload!: (reason?: unknown) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((_resolve, reject) => {
          rejectReload = reject
        })
    )
    browser.reload()
    expect(browser.isLoading.value).toBe(true)
    rejectReload(new Error('服务不可用'))
    await flushPromises()
    expect(browser.isLoading.value).toBe(false)
    expect(browser.errorMessage.value).toBe('服务不可用')

    // Fallback message when thrown value is not an Error
    fetchCloudFilesMock.mockRejectedValueOnce('boom')
    browser.reload()
    await flushPromises()
    expect(browser.errorMessage.value).toBe('加载文件空间失败')

    // Closing while a request is in flight ignores stale resolution and stale rejection
    let resolveStale!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveStale = resolve
        })
    )
    browser.reload()
    open.value = false
    await nextTick()
    resolveStale(makeListResponse([makeEntry({ name: 'stale.txt', path: 'stale.txt' })]))
    await flushPromises()
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['a.txt'])

    // Tree revision bump while closed clears cache without fetching
    const callsWhenClosed = fetchCloudFilesMock.mock.calls.length
    bumpFileSpaceTree()
    await nextTick()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(callsWhenClosed)

    // Reopen, then bump tree revision while open triggers reload
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(initial))
    open.value = true
    await flushPromises()
    const callsBeforeBump = fetchCloudFilesMock.mock.calls.length
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse([makeEntry({ name: 'fresh.txt', path: 'fresh.txt' })])
    )
    bumpFileSpaceTree()
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(callsBeforeBump + 1)
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['fresh.txt'])

    // Stale rejection after account reset is ignored
    let rejectReset!: (reason?: unknown) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((_resolve, reject) => {
          rejectReset = reject
        })
    )
    browser.reload()
    notifyAccountReset()
    rejectReset(new Error('should be ignored'))
    await flushPromises()
    expect(browser.errorMessage.value).toBe('')

    // Unmount clears pending search timer so no fetch occurs after unmount
    const callsBeforeUnmount = fetchCloudFilesMock.mock.calls.length
    browser.searchQuery.value = 'after-unmount'
    await nextTick()
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(250)
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(callsBeforeUnmount)
  })
})
