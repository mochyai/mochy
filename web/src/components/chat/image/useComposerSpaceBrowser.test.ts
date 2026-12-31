import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { CloudFile, CloudFileListResponse, fetchCloudFiles } from '@/features/cloud-space'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { notifySpaceChanged } from '@/shared/lib/spaceEvents'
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

const mountedWrappers = new Set<ReturnType<typeof mount>>()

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
  mountedWrappers.add(wrapper)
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
    for (const wrapper of [...mountedWrappers]) {
      wrapper.unmount()
      mountedWrappers.delete(wrapper)
    }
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

  it('paginates incrementally past 100 folders and files with .agents filtered using raw offset', async () => {
    // Page 1 returns 100 raw items: 1 .agents folder (filtered out) + 60 folders + 39 files.
    const page1: CloudFile[] = [
      makeEntry({ id: 'dir-agents', name: '.agents', path: '.agents', is_dir: true }),
      ...Array.from({ length: 60 }, (_, i) =>
        makeEntry({
          id: `dir-${i}`,
          name: `Folder-${String(i).padStart(3, '0')}`,
          path: `Folder-${String(i).padStart(3, '0')}`,
          is_dir: true,
        })
      ),
      ...Array.from({ length: 39 }, (_, i) =>
        makeEntry({
          id: `file-${i}`,
          file_id: `fid-${i}`,
          name: `doc-${String(i).padStart(3, '0')}.txt`,
          path: `doc-${String(i).padStart(3, '0')}.txt`,
          content_type: 'text/plain',
        })
      ),
    ]
    // Page 2 returns 25 raw items (including 1 duplicate key and 1 .agents entry) -> total 125.
    const page2: CloudFile[] = [
      makeEntry({
        id: 'file-38',
        file_id: 'fid-38',
        name: 'doc-038.txt',
        path: 'doc-038.txt',
        content_type: 'text/plain',
      }),
      makeEntry({
        id: 'agents-sub',
        name: '.agents/config.json',
        path: '.agents/config.json',
        content_type: 'application/json',
      }),
      ...Array.from({ length: 5 }, (_, i) =>
        makeEntry({
          id: `dir-${60 + i}`,
          name: `Folder-${String(60 + i).padStart(3, '0')}`,
          path: `Folder-${String(60 + i).padStart(3, '0')}`,
          is_dir: true,
        })
      ),
      ...Array.from({ length: 18 }, (_, i) =>
        makeEntry({
          id: `file-${39 + i}`,
          file_id: `fid-${39 + i}`,
          name: `doc-${String(39 + i).padStart(3, '0')}.txt`,
          path: `doc-${String(39 + i).padStart(3, '0')}.txt`,
          content_type: 'text/plain',
        })
      ),
    ]

    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(page1, { total: 125, offset: 0 }))
    const { wrapper, browser } = mountBrowser({ open: true })
    await flushPromises()

    expect(browser.folderEntries.value).toHaveLength(60)
    expect(browser.fileEntries.value).toHaveLength(39)
    expect(browser.hasMore.value).toBe(true)
    expect(browser.isLoadingMore.value).toBe(false)

    // In-flight loadMore deduplicates concurrent calls and requests raw offset 100 (not 99).
    let resolvePage2!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolvePage2 = resolve
        })
    )
    const p1 = browser.loadMore()
    const p2 = browser.loadMore()
    expect(browser.isLoadingMore.value).toBe(true)
    expect(fetchCloudFilesMock).toHaveBeenLastCalledWith(undefined, 100, 100, '')
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(2)

    resolvePage2(makeListResponse(page2, { total: 125, offset: 100 }))
    await Promise.all([p1, p2])

    expect(browser.isLoadingMore.value).toBe(false)
    expect(browser.hasMore.value).toBe(false)
    expect(browser.folderEntries.value).toHaveLength(65)
    expect(browser.fileEntries.value).toHaveLength(57)

    // No-op once hasMore is false.
    await browser.loadMore()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('does not falsely report hasMore when 100 raw items include a filtered .agents entry and total is 100', async () => {
    const exact100: CloudFile[] = [
      makeEntry({ id: 'dir-agents', name: '.agents', path: '.agents', is_dir: true }),
      ...Array.from({ length: 99 }, (_, i) =>
        makeEntry({
          id: `f-${i}`,
          file_id: `fid-${i}`,
          name: `f-${i}.txt`,
          path: `f-${i}.txt`,
          content_type: 'text/plain',
        })
      ),
    ]
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(exact100, { total: 100, offset: 0 }))
    const { wrapper, browser } = mountBrowser({ open: true })
    await flushPromises()

    expect(browser.fileEntries.value).toHaveLength(99)
    expect(browser.hasMore.value).toBe(false)
    wrapper.unmount()
  })

  it('supports search pagination, stops on empty page, recovers from loadMore error, and ignores stale pages', async () => {
    vi.useFakeTimers()
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse([], { total: 0 }))
    const { wrapper, open, browser } = mountBrowser({ open: true })
    await flushPromises()

    // Search returning first page with total > 100
    const searchPage1 = Array.from({ length: 100 }, (_, i) =>
      makeEntry({
        id: `s-${i}`,
        file_id: `sf-${i}`,
        name: `match-${i}.txt`,
        path: `sub/match-${i}.txt`,
        content_type: 'text/plain',
      })
    )
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse(searchPage1, { total: 150, offset: 0 })
    )
    browser.searchQuery.value = 'match'
    await nextTick()
    await vi.advanceTimersByTimeAsync(180)
    await flushPromises()
    expect(browser.hasMore.value).toBe(true)

    // Network error during loadMore keeps loaded items and allows retry
    fetchCloudFilesMock.mockRejectedValueOnce(new Error('temporary failure'))
    await browser.loadMore()
    expect(browser.isLoadingMore.value).toBe(false)
    expect(browser.errorMessage.value).toBe('')
    expect(browser.fileEntries.value).toHaveLength(100)
    expect(browser.hasMore.value).toBe(true)

    // Empty page from server stops hasMore cleanly
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse([], { total: 150, offset: 100 }))
    await browser.loadMore()
    expect(fetchCloudFilesMock).toHaveBeenLastCalledWith('match', 100, 100, undefined)
    expect(browser.hasMore.value).toBe(false)

    // Navigating into a folder while loadMore is in flight ignores the stale page response
    const folderPage1 = Array.from({ length: 100 }, (_, i) =>
      makeEntry({
        id: `d1-${i}`,
        file_id: `d1f-${i}`,
        name: `item-${i}.txt`,
        path: `DirA/item-${i}.txt`,
        content_type: 'text/plain',
      })
    )
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse(folderPage1, { total: 140, offset: 0 })
    )
    browser.enterFolder('DirA')
    await flushPromises()
    expect(browser.hasMore.value).toBe(true)

    let resolveStaleMore!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveStaleMore = resolve
        })
    )
    const staleMore = browser.loadMore()
    expect(browser.isLoadingMore.value).toBe(true)

    // Switch folder while loadMore is pending
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse([makeEntry({ id: 'b-1', name: 'b.txt', path: 'DirB/b.txt' })], { total: 1 })
    )
    browser.enterFolder('DirB')
    await flushPromises()
    expect(browser.isLoadingMore.value).toBe(false)

    resolveStaleMore(
      makeListResponse([makeEntry({ id: 'stale-1', name: 'stale.txt', path: 'DirA/stale.txt' })], {
        total: 140,
        offset: 100,
      })
    )
    await staleMore
    expect(browser.committedPath.value).toBe('DirB')
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['b.txt'])

    // Empty page in directory mode also stops hasMore and updates dirCache
    const dirWithEmptySecondPage = Array.from({ length: 100 }, (_, i) =>
      makeEntry({
        id: `empty-dir-${i}`,
        file_id: `ed-${i}`,
        name: `e-${i}.txt`,
        path: `DirC/e-${i}.txt`,
        content_type: 'text/plain',
      })
    )
    fetchCloudFilesMock
      .mockResolvedValueOnce(makeListResponse(dirWithEmptySecondPage, { total: 120, offset: 0 }))
      .mockResolvedValueOnce(makeListResponse([], { total: 120, offset: 100 }))
    browser.enterFolder('DirC')
    await flushPromises()
    expect(browser.hasMore.value).toBe(true)
    await browser.loadMore()
    expect(browser.hasMore.value).toBe(false)

    // Closing resets isLoadingMore cleanly
    open.value = false
    await nextTick()
    expect(browser.isLoadingMore.value).toBe(false)
    wrapper.unmount()
  })

  it('blocks loadMore during background refresh of a cached multi-page directory so pages are never skipped', async () => {
    const makePage = (start: number, count: number) =>
      Array.from({ length: count }, (_, i) =>
        makeEntry({
          id: `p-${start + i}`,
          file_id: `pf-${start + i}`,
          name: `item-${String(start + i).padStart(3, '0')}.txt`,
          path: `Big/item-${String(start + i).padStart(3, '0')}.txt`,
          content_type: 'text/plain',
        })
      )
    const page1 = makePage(0, 100)
    const page2 = makePage(100, 100)
    const page3 = makePage(200, 100)

    fetchCloudFilesMock
      .mockResolvedValueOnce(makeListResponse([], { total: 0 }))
      .mockResolvedValueOnce(makeListResponse(page1, { total: 300, offset: 0 }))
      .mockResolvedValueOnce(makeListResponse(page2, { total: 300, offset: 100 }))

    const { wrapper, open, browser } = mountBrowser({ open: true })
    await flushPromises()
    browser.enterFolder('Big')
    await flushPromises()
    await browser.loadMore()
    expect(browser.fileEntries.value).toHaveLength(200)
    expect(browser.hasMore.value).toBe(true)

    // Re-open cached directory: hydrates 200 items while background page-0 refresh is in flight.
    let resolveRefresh!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveRefresh = resolve
        })
    )
    open.value = false
    await nextTick()
    open.value = true
    await nextTick()

    const callsBeforeBlockedLoadMore = fetchCloudFilesMock.mock.calls.length
    await browser.loadMore()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(callsBeforeBlockedLoadMore)

    resolveRefresh(makeListResponse(page1, { total: 300, offset: 0 }))
    await flushPromises()
    expect(browser.fileEntries.value).toHaveLength(100)

    fetchCloudFilesMock
      .mockResolvedValueOnce(makeListResponse(page2, { total: 300, offset: 100 }))
      .mockResolvedValueOnce(makeListResponse(page3, { total: 300, offset: 200 }))
    await browser.loadMore()
    await browser.loadMore()
    expect(browser.fileEntries.value).toHaveLength(300)
    expect(browser.hasMore.value).toBe(false)
    wrapper.unmount()
  })

  it('handles space-changed by clearing cache when closed and coalescing active silent refresh when open', async () => {
    vi.useFakeTimers()
    const rootV1 = [makeEntry({ name: 'Documents', path: 'Documents', is_dir: true })]
    const docsV1 = [makeEntry({ name: 'a.txt', path: 'Documents/a.txt', version: 1 })]
    const docsV2 = [
      makeEntry({ name: 'a.txt', path: 'Documents/a.txt', version: 1 }),
      makeEntry({ name: 'b.txt', path: 'Documents/b.txt', version: 1 }),
    ]
    const rootV2 = [
      makeEntry({ name: 'Documents', path: 'Documents', is_dir: true }),
      makeEntry({ name: 'Projects', path: 'Projects', is_dir: true }),
    ]

    fetchCloudFilesMock
      .mockResolvedValueOnce(makeListResponse(rootV1))
      .mockResolvedValueOnce(makeListResponse(docsV1))

    const { wrapper, open, browser } = mountBrowser({ open: true })
    await flushPromises()
    browser.enterFolder('Documents')
    await flushPromises()
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['a.txt'])

    // While open, a burst of space-changed events coalesces into one silent refresh of Documents
    // and evicts cached directories.
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(docsV2))
    notifySpaceChanged()
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(299)
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(2)

    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(3)
    expect(fetchCloudFilesMock).toHaveBeenLastCalledWith(undefined, 100, 0, 'Documents')
    expect(browser.isLoading.value).toBe(false)
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['a.txt', 'b.txt'])

    // Transient error during silent space-changed refresh keeps existing list and errorMessage empty.
    fetchCloudFilesMock.mockRejectedValueOnce(new Error('transient'))
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(browser.errorMessage.value).toBe('')
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['a.txt', 'b.txt'])

    // Navigating back to root sees no stale cached root (evicted when Documents refreshed).
    let resolveRoot!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveRoot = resolve
        })
    )
    browser.enterFolder('')
    expect(browser.folderEntries.value.map((e) => e.name)).toEqual([])
    resolveRoot(makeListResponse(rootV2))
    await flushPromises()
    expect(browser.folderEntries.value.map((e) => e.name)).toEqual(['Documents', 'Projects'])

    // While closed, space-changed clears cache with 0 network requests.
    open.value = false
    await nextTick()
    const callsWhileClosed = fetchCloudFilesMock.mock.calls.length
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(callsWhileClosed)

    // Unmount disposes the subscription so future events do not trigger requests.
    open.value = true
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse(rootV2))
    await flushPromises()
    const callsBeforeUnmount = fetchCloudFilesMock.mock.calls.length
    wrapper.unmount()
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(callsBeforeUnmount)
  })

  it('drops stale in-flight primeComposerSpaceRoot results when space-changed arrives mid-flight', async () => {
    let resolveStalePrefetch!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveStalePrefetch = resolve
        })
    )
    const { primeComposerSpaceRoot } = await import('./useComposerSpaceBrowser')
    primeComposerSpaceRoot()

    const { wrapper, open, browser } = mountBrowser({ open: false })
    notifySpaceChanged()
    resolveStalePrefetch(makeListResponse([makeEntry({ name: 'stale.txt', path: 'stale.txt' })]))
    await flushPromises()

    // Opening the browser must fetch fresh root rather than showing stale prefetched entries.
    let resolveFresh!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveFresh = resolve
        })
    )
    open.value = true
    await nextTick()
    expect(browser.fileEntries.value).toEqual([])
    resolveFresh(makeListResponse([makeEntry({ name: 'fresh.txt', path: 'fresh.txt' })]))
    await flushPromises()
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['fresh.txt'])
    wrapper.unmount()
  })

  it('invalidates module-level dirCache even when space-changed arrives while the picker component is unmounted', async () => {
    vi.useFakeTimers()
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse([makeEntry({ name: 'old.txt', path: 'old.txt' })])
    )
    const first = mountBrowser({ open: true })
    await flushPromises()
    expect(first.browser.fileEntries.value.map((e) => e.name)).toEqual(['old.txt'])
    first.wrapper.unmount()

    // Picker is unmounted (v-if closed); server push still invalidates module-level dirCache.
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(500)
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)

    // Re-mounting the picker sees an empty cache and fetches fresh entries.
    let resolveFresh!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveFresh = resolve
        })
    )
    const second = mountBrowser({ open: true })
    expect(second.browser.fileEntries.value).toEqual([])
    resolveFresh(makeListResponse([makeEntry({ name: 'new.txt', path: 'new.txt' })]))
    await flushPromises()
    expect(second.browser.fileEntries.value.map((e) => e.name)).toEqual(['new.txt'])
    second.wrapper.unmount()
  })

  it('preserves already-loaded pagination pages (>100 items) during silent space-changed refresh', async () => {
    vi.useFakeTimers()
    const page1 = Array.from({ length: 100 }, (_, i) =>
      makeEntry({
        id: `f-${i}`,
        name: `file-${String(i).padStart(3, '0')}.txt`,
        path: `file-${i}.txt`,
      })
    )
    const page2 = Array.from({ length: 20 }, (_, i) =>
      makeEntry({
        id: `f-${100 + i}`,
        name: `file-${String(100 + i).padStart(3, '0')}.txt`,
        path: `file-${100 + i}.txt`,
      })
    )
    const page2Updated = [
      ...page2,
      makeEntry({ id: 'f-120', name: 'file-120.txt', path: 'file-120.txt' }),
    ]

    fetchCloudFilesMock
      .mockResolvedValueOnce(makeListResponse(page1, { total: 120, limit: 100, offset: 0 }))
      .mockResolvedValueOnce(makeListResponse(page2, { total: 120, limit: 100, offset: 100 }))
    const { wrapper, browser } = mountBrowser({ open: true })
    await flushPromises()
    await browser.loadMore()
    await flushPromises()
    expect(browser.fileEntries.value).toHaveLength(120)

    fetchCloudFilesMock.mockClear()
    fetchCloudFilesMock
      .mockResolvedValueOnce(makeListResponse(page1, { total: 121, limit: 100, offset: 0 }))
      .mockResolvedValueOnce(
        makeListResponse(page2Updated, { total: 121, limit: 100, offset: 100 })
      )

    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(2)
    expect(fetchCloudFilesMock.mock.calls[0]).toEqual([undefined, 100, 0, ''])
    expect(fetchCloudFilesMock.mock.calls[1]).toEqual([undefined, 100, 100, ''])
    expect(browser.fileEntries.value).toHaveLength(121)
    expect(browser.fileEntries.value.some((e) => e.name === 'file-120.txt')).toBe(true)
    wrapper.unmount()
  })

  it('ignores .agents scoped hints without evicting dirCache or refetching', async () => {
    vi.useFakeTimers()
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse([
        makeEntry({ name: 'Documents', path: 'Documents/', is_dir: true }),
        makeEntry({ name: 'note.txt', path: 'note.txt' }),
      ])
    )
    const { wrapper, browser } = mountBrowser({ open: true })
    await flushPromises()
    const prevNoteRef = browser.fileEntries.value[0]
    fetchCloudFilesMock.mockClear()

    notifySpaceChanged({ paths: ['.agents/memories', '.agents/skills'] })
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()
    expect(browser.fileEntries.value[0]).toBe(prevNoteRef)

    // Unrelated subfolder upsert while Documents is already in root also issues 0 requests.
    notifySpaceChanged({ paths: ['Documents/sub'] })
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    // Mixed .agents + already-known subfolder upsert must strip .agents first and NOT falsely refresh root.
    notifySpaceChanged({ paths: ['.agents/memories', 'Documents/sub'] })
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    // Global search entered while inside a subfolder still refreshes when another non-.agents dir changes.
    fetchCloudFilesMock.mockResolvedValueOnce(makeListResponse([]))
    browser.enterFolder('Documents')
    await flushPromises()
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse([makeEntry({ name: 'hit1.md', path: 'Projects/hit1.md' })])
    )
    browser.searchQuery.value = 'hit'
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    fetchCloudFilesMock.mockClear()

    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse([
        makeEntry({ name: 'hit1.md', path: 'Projects/hit1.md' }),
        makeEntry({ name: 'hit2.md', path: 'Projects/hit2.md' }),
      ])
    )
    notifySpaceChanged({ paths: ['Projects'] })
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(browser.fileEntries.value.map((e) => e.name)).toEqual(['hit1.md', 'hit2.md'])

    // Navigating to another folder within 300ms cancels the pending debounced refresh for the old view.
    fetchCloudFilesMock.mockClear()
    notifySpaceChanged({ paths: ['Projects'] })
    await vi.advanceTimersByTimeAsync(100)
    fetchCloudFilesMock.mockResolvedValueOnce(
      makeListResponse([makeEntry({ name: 'doc.md', path: 'Documents/doc.md' })])
    )
    browser.enterFolder('Documents')
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)

    // Scoped local bump for an unrelated directory does 0 requests for Documents.
    bumpFileSpaceTree({ detailSynced: true, paths: ['Projects'] })
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })
})
