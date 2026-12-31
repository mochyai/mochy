import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { CloudFile, CloudFileListResponse, fetchCloudFiles } from '@/features/cloud-space'
import { notifySpaceChanged } from '@/shared/lib/spaceEvents'
import {
  bumpFileSpaceTree,
  fileSpaceShowHidden,
  fileSpaceTreeRevision,
  fileSpaceUploading,
} from './fileSpaceState'
import FileSpaceMasterTree from './FileSpaceMasterTree.vue'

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
  content_type: 'text/plain',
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

let wrapper: ReturnType<typeof mount<typeof FileSpaceMasterTree>> | undefined

describe('FileSpaceMasterTree space-changed auto-refresh', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    fileSpaceShowHidden.value = false
    fileSpaceTreeRevision.value = 0
    fileSpaceUploading.value = false
  })

  afterEach(async () => {
    wrapper?.unmount()
    wrapper = undefined
    vi.useRealTimers()
    fileSpaceShowHidden.value = false
    fileSpaceTreeRevision.value = 0
    fileSpaceUploading.value = false
    await flushPromises()
  })

  it('silently refreshes root and expanded folders, evicts collapsed cache, and does not bump fileSpaceTreeRevision', async () => {
    const docsDir = makeEntry({ name: 'Documents', path: 'Documents', is_dir: true })
    const picsDir = makeEntry({ name: 'Pictures', path: 'Pictures', is_dir: true })
    let rootFiles = [docsDir, picsDir]
    let docsFiles = [makeEntry({ name: 'v1.md', path: 'Documents/v1.md' })]
    let picsFiles = [makeEntry({ name: 'old.png', path: 'Pictures/old.png' })]

    fetchCloudFilesMock.mockImplementation(async (_q, _limit, _offset, path) => {
      if (path === 'Documents') return makeListResponse(docsFiles, { current_path: 'Documents' })
      if (path === 'Pictures') return makeListResponse(picsFiles, { current_path: 'Pictures' })
      return makeListResponse(rootFiles, { current_path: '' })
    })

    wrapper = mount(FileSpaceMasterTree, { props: { activePath: '' } })
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)

    // Expand both Documents and Pictures, then collapse Pictures so it stays cached-but-closed.
    const expandButtons = wrapper.findAll('button[aria-label="展开子目录"]')
    expect(expandButtons).toHaveLength(2)
    await expandButtons[0]!.trigger('click')
    await expandButtons[1]!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('v1.md')
    expect(wrapper.text()).toContain('old.png')

    const collapseButtons = wrapper.findAll('button[aria-label="收起子目录"]')
    expect(collapseButtons).toHaveLength(2)
    await collapseButtons[1]!.trigger('click')
    await flushPromises()

    // Server updates root, expanded Documents, and collapsed Pictures.
    rootFiles = [docsDir, picsDir, makeEntry({ name: 'fresh.txt', path: 'fresh.txt' })]
    docsFiles = [makeEntry({ name: 'v2.md', path: 'Documents/v2.md' })]
    picsFiles = [makeEntry({ name: 'new.png', path: 'Pictures/new.png' })]
    fetchCloudFilesMock.mockClear()

    // Burst of space-changed events coalesces into one refresh of root + expanded Documents only.
    notifySpaceChanged()
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    expect(fileSpaceTreeRevision.value).toBe(0)
    expect(fetchCloudFilesMock.mock.calls.map((c) => c[3])).toEqual([undefined, 'Documents'])
    expect(wrapper.text()).toContain('fresh.txt')
    expect(wrapper.text()).toContain('v2.md')

    // Re-expanding collapsed Pictures fetches fresh children instead of stale cached entries.
    fetchCloudFilesMock.mockClear()
    await wrapper.get('button[aria-label="展开子目录"]').trigger('click')
    await flushPromises()
    expect(fetchCloudFilesMock.mock.calls.map((c) => c[3])).toEqual(['Pictures'])
    expect(wrapper.text()).toContain('new.png')
    expect(wrapper.text()).not.toContain('old.png')

    // Unmounting stops reacting to subsequent space-changed events.
    fetchCloudFilesMock.mockClear()
    wrapper.unmount()
    wrapper = undefined
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()
  })

  it('refreshes active search silently without showing a spinner or wiping results on transient error', async () => {
    let searchReply: CloudFile[] = [makeEntry({ name: 'report-v1.md', path: 'report-v1.md' })]
    let failSearch = false

    fetchCloudFilesMock.mockImplementation(async (query) => {
      if (query) {
        if (failSearch) throw new Error('temporary outage')
        return makeListResponse(searchReply)
      }
      return makeListResponse([])
    })

    wrapper = mount(FileSpaceMasterTree, { props: { activePath: '' } })
    await flushPromises()

    await wrapper.get('[data-testid="master-tree-search"]').setValue('report')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(wrapper.findAll('[data-testid="tree-search-file-row"]')).toHaveLength(1)
    expect(wrapper.text()).toContain('report-v1.md')

    // Silent refresh on transient search failure keeps existing search results and shows no alert.
    failSearch = true
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(wrapper.findAll('[data-testid="tree-search-file-row"]')).toHaveLength(1)
    expect(wrapper.text()).toContain('report-v1.md')
    expect(wrapper.find('[role="alert"]').exists()).toBe(false)

    // Subsequent silent refresh updates search results without showing the searching spinner.
    failSearch = false
    let resolveSilentSearch!: (res: CloudFileListResponse) => void
    fetchCloudFilesMock.mockImplementationOnce(async () => makeListResponse([]))
    fetchCloudFilesMock.mockImplementationOnce(
      () =>
        new Promise<CloudFileListResponse>((resolve) => {
          resolveSilentSearch = resolve
        })
    )
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(300)
    expect(wrapper.find('section[aria-label="搜索结果"] [role="status"]').exists()).toBe(false)

    searchReply = [
      makeEntry({ name: 'report-v1.md', path: 'report-v1.md' }),
      makeEntry({ name: 'report-v2.md', path: 'report-v2.md' }),
    ]
    resolveSilentSearch(makeListResponse(searchReply))
    await flushPromises()
    expect(wrapper.findAll('[data-testid="tree-search-file-row"]')).toHaveLength(2)
    expect(wrapper.text()).toContain('report-v2.md')
  })

  it('defers refreshes while collapsed, inactive, or uploading and flushes once visible and idle', async () => {
    let rootFiles = [makeEntry({ name: 'a.txt', path: 'a.txt' })]
    fetchCloudFilesMock.mockImplementation(async () => makeListResponse(rootFiles))

    // Mounting while inactive does 0 requests until visible.
    wrapper = mount(FileSpaceMasterTree, { props: { activePath: '', inactive: true } })
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    await wrapper.setProps({ inactive: false })
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)

    // Hidden via collapsed: pushes do 0 requests and flush on expand.
    fetchCloudFilesMock.mockClear()
    await wrapper.setProps({ collapsed: true })
    rootFiles = [
      makeEntry({ name: 'a.txt', path: 'a.txt' }),
      makeEntry({ name: 'b.txt', path: 'b.txt' }),
    ]
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    await wrapper.setProps({ collapsed: false })
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('b.txt')

    // Active upload pauses tree refreshes until upload settles.
    fetchCloudFilesMock.mockClear()
    fileSpaceUploading.value = true
    rootFiles = [...rootFiles, makeEntry({ name: 'c.txt', path: 'c.txt' })]
    notifySpaceChanged()
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    fileSpaceUploading.value = false
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('c.txt')
  })

  it('skips unrelated scoped hints and refreshes only affected expanded directories', async () => {
    const rootFiles = [
      makeEntry({ name: '.agents', path: '.agents/', is_dir: true }),
      makeEntry({ name: 'Documents', path: 'Documents/', is_dir: true }),
      makeEntry({ name: 'Projects', path: 'Projects/', is_dir: true }),
    ]
    let docsFiles = [makeEntry({ name: 'guide.md', path: 'Documents/guide.md' })]
    const projectsFiles = [makeEntry({ name: 'app.ts', path: 'Projects/app.ts' })]

    fetchCloudFilesMock.mockImplementation(async (_q, _limit, _offset, path) => {
      if (!path) return makeListResponse(rootFiles)
      if (path === 'Documents') return makeListResponse(docsFiles)
      if (path === 'Projects') return makeListResponse(projectsFiles)
      return makeListResponse([])
    })

    wrapper = mount(FileSpaceMasterTree, { props: { activePath: '' } })
    await flushPromises()

    // Expand both Documents and Projects.
    const chevrons = wrapper.findAll('button.tree-chevron-btn')
    await chevrons[0]!.trigger('click')
    await chevrons[1]!.trigger('click')
    await flushPromises()
    fetchCloudFilesMock.mockClear()

    // Background write inside .agents/memories while .agents already exists in root & is collapsed: 0 requests.
    notifySpaceChanged({ paths: ['.agents/memories'] })
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    // Scoped write in Documents refreshes ONLY Documents (not root and not Projects).
    docsFiles = [
      makeEntry({ name: 'guide.md', path: 'Documents/guide.md', size: 256 }),
      makeEntry({ name: 'new.md', path: 'Documents/new.md' }),
    ]
    notifySpaceChanged({ paths: ['Documents'] })
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(fetchCloudFilesMock.mock.calls[0]?.[3]).toBe('Documents')
    expect(wrapper.text()).toContain('new.md')

    // Collapsing a dirty folder before debounce fires must evict its stale cache so re-expanding refetches.
    fetchCloudFilesMock.mockClear()
    docsFiles = [
      makeEntry({ name: 'guide.md', path: 'Documents/guide.md', size: 256 }),
      makeEntry({ name: 'new.md', path: 'Documents/new.md' }),
      makeEntry({ name: 'after-collapse.md', path: 'Documents/after-collapse.md' }),
    ]
    notifySpaceChanged({ paths: ['Documents'] })
    await wrapper.findAll('button.tree-chevron-btn')[0]!.trigger('click')
    await vi.advanceTimersByTimeAsync(500)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    await wrapper.findAll('button.tree-chevron-btn')[0]!.trigger('click')
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(fetchCloudFilesMock.mock.calls[0]?.[3]).toBe('Documents')
    expect(wrapper.text()).toContain('after-collapse.md')

    // Scoped local bump refreshes only the targeted expanded folder (0 requests for Projects).
    fetchCloudFilesMock.mockClear()
    docsFiles = [...docsFiles, makeEntry({ name: 'local.md', path: 'Documents/local.md' })]
    bumpFileSpaceTree({ detailSynced: true, paths: ['Documents'] })
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(fetchCloudFilesMock.mock.calls[0]?.[3]).toBe('Documents')
    expect(wrapper.text()).toContain('local.md')
  })

  it('does not refetch hidden open descendants when their parent is collapsed, and refetches them on re-expand', async () => {
    vi.useFakeTimers()
    const rootFiles = [makeEntry({ name: 'Documents', path: 'Documents/', is_dir: true })]
    const docsFiles = [makeEntry({ name: 'sub', path: 'Documents/sub/', is_dir: true })]
    let subFiles = [makeEntry({ name: 'leaf1.md', path: 'Documents/sub/leaf1.md' })]

    fetchCloudFilesMock.mockImplementation(async (_q, _limit, _offset, path) => {
      if (!path) return makeListResponse(rootFiles)
      if (path === 'Documents') return makeListResponse(docsFiles)
      if (path === 'Documents/sub') return makeListResponse(subFiles)
      return makeListResponse([])
    })

    wrapper = mount(FileSpaceMasterTree, { props: { activePath: '' } })
    await flushPromises()

    // Expand Documents, then expand Documents/sub.
    await wrapper.findAll('button.tree-chevron-btn')[0]!.trigger('click')
    await flushPromises()
    await wrapper.findAll('button.tree-chevron-btn')[1]!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('leaf1.md')

    // Collapse parent Documents while leaving Documents/sub marked open underneath.
    await wrapper.findAll('button.tree-chevron-btn')[0]!.trigger('click')
    await flushPromises()
    fetchCloudFilesMock.mockClear()

    // Change inside hidden Documents/sub must issue 0 HTTP requests while Documents is collapsed.
    subFiles = [
      makeEntry({ name: 'leaf1.md', path: 'Documents/sub/leaf1.md' }),
      makeEntry({ name: 'leaf2.md', path: 'Documents/sub/leaf2.md' }),
    ]
    notifySpaceChanged({ paths: ['Documents/sub'] })
    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(fetchCloudFilesMock).not.toHaveBeenCalled()

    // Re-expanding Documents detects evicted visible descendant Documents/sub and refetches it.
    await wrapper.findAll('button.tree-chevron-btn')[0]!.trigger('click')
    await flushPromises()
    expect(fetchCloudFilesMock).toHaveBeenCalledTimes(1)
    expect(fetchCloudFilesMock.mock.calls[0]?.[3]).toBe('Documents/sub')
    expect(wrapper.text()).toContain('leaf2.md')
  })
})
