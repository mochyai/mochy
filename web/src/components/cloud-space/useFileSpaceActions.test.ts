import { afterEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import type { CloudFile, DeleteImpact } from '@/features/cloud-space'
import { chatApiClient } from '@/shared/api/base'
import {
  invalidateCloudPreviewUrl,
  useFilePreviewStore,
  useInspectorPreviewStore,
  type PreviewFile,
} from '@/features/file-preview'
import { fileSpaceLastBumpEvent, fileSpaceTreeRevision } from './fileSpaceState'
import { useFileSpaceActions } from './useFileSpaceActions'

const spaceApi = {
  store: { currentPath: '' },
  moveEntry: vi.fn(),
  moveFolder: vi.fn(),
  getDeleteImpact: vi.fn(),
  deleteWithImpact: vi.fn(),
  createFolder: vi.fn(),
  download: vi.fn(),
}

const resolveCloudSpacePathsMock = vi.fn()

vi.mock('@/features/cloud-space', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/cloud-space')>()
  return {
    ...actual,
    useCloudSpace: () => spaceApi,
    resolveCloudSpacePaths: (...args: unknown[]) => resolveCloudSpacePathsMock(...args),
  }
})

const makeFile = (overrides: Partial<CloudFile> = {}): CloudFile => ({
  id: 'entry-1',
  file_id: 'f_file_1',
  name: 'notes.md',
  path: 'Documents/notes.md',
  is_dir: false,
  size: 256,
  content_type: 'text/markdown',
  created_at: '2026-01-01T00:00:00Z',
  ...overrides,
})

const makeFolder = (overrides: Partial<CloudFile> = {}): CloudFile => ({
  id: 'dir-1',
  name: 'Drafts',
  path: 'Documents/Drafts',
  is_dir: true,
  size: 0,
  content_type: 'inode/directory',
  created_at: '2026-01-01T00:00:00Z',
  ...overrides,
})

const makePreviewFile = (overrides: Partial<PreviewFile> = {}): PreviewFile => ({
  source: 'cloud-space',
  id: 'f_file_1',
  fileId: 'f_file_1',
  name: 'notes.md',
  path: 'Documents/notes.md',
  size: 256,
  contentType: 'text/markdown',
  previewKind: 'markdown',
  previewable: true,
  ...overrides,
})

const makeImpact = (overrides: Partial<DeleteImpact> = {}): DeleteImpact => ({
  affected_files: 1,
  session_count: 1,
  total_refs: 2,
  sibling_copies: 0,
  impact_token: 'tok-1',
  ...overrides,
})

const createHarness = (opts?: {
  activeFileId?: string | null
  inspectorFile?: PreviewFile | null
  chatFile?: PreviewFile | null
  menuEntryId?: string | null
}) => {
  const activeFileId = ref<string | null>(opts?.activeFileId ?? null)
  const menuEntryId = ref<string | null>(opts?.menuEntryId ?? 'menu-entry')
  const inspectorPreview = useInspectorPreviewStore()
  const chatPreview = useFilePreviewStore()
  if (opts?.inspectorFile !== undefined) inspectorPreview.currentFile = opts.inspectorFile
  if (opts?.chatFile !== undefined) chatPreview.currentFile = opts.chatFile
  const actions = useFileSpaceActions({
    activeFileId,
    menuEntryId,
  })
  return {
    activeFileId,
    menuEntryId,
    inspectorPreview,
    chatPreview,
    actions,
  }
}

describe('useFileSpaceActions', () => {
  afterEach(() => {
    spaceApi.store.currentPath = ''
    fileSpaceTreeRevision.value = 0
    fileSpaceLastBumpEvent.value = {}
    invalidateCloudPreviewUrl()
    vi.restoreAllMocks()
  })

  it('creates a new folder, bumps tree revision, closes modal, and surfaces errors', async () => {
    let resolveCreate!: () => void
    spaceApi.createFolder.mockImplementationOnce(
      () =>
        new Promise<void>((resolve) => {
          resolveCreate = resolve
        })
    )

    const { actions } = createHarness()
    actions.newFolderOpen.value = true
    actions.actionError.value = 'stale error'

    const pending = actions.confirmNewFolder('Archive')
    expect(actions.creatingFolder.value).toBe(true)
    expect(actions.actionError.value).toBe('')

    resolveCreate()
    await pending
    expect(spaceApi.createFolder).toHaveBeenCalledWith('Archive')
    expect(actions.creatingFolder.value).toBe(false)
    expect(actions.newFolderOpen.value).toBe(false)
    expect(fileSpaceTreeRevision.value).toBe(1)
    expect(fileSpaceLastBumpEvent.value).toEqual({ paths: ['.'] })

    spaceApi.createFolder.mockRejectedValueOnce(new Error('目录已存在'))
    actions.newFolderOpen.value = true
    await actions.confirmNewFolder('Archive')
    expect(actions.actionError.value).toBe('目录已存在')
    expect(actions.newFolderOpen.value).toBe(true)
    expect(actions.creatingFolder.value).toBe(false)

    spaceApi.createFolder.mockRejectedValueOnce('unknown failure')
    await actions.confirmNewFolder('Archive')
    expect(actions.actionError.value).toBe('新建文件夹失败')
  })

  it('opens the move modal and moves folders and files while keeping both preview stores synced', async () => {
    const file = makeFile()
    const folder = makeFolder()
    const inspectorFile = makePreviewFile()
    const chatFile = makePreviewFile({ id: 'entry-1', fileId: 'f_file_1' })
    const { actions, menuEntryId, inspectorPreview, chatPreview, activeFileId } = createHarness({
      activeFileId: 'entry-1',
      inspectorFile,
      chatFile,
      menuEntryId: 'entry-1',
    })
    inspectorPreview.isEditing = true
    inspectorPreview.draftText = 'live edit'

    actions.moveError.value = 'previous error'
    actions.openMoveModal(file, 'rename')
    expect(menuEntryId.value).toBeNull()
    expect(actions.moveError.value).toBe('')
    expect(actions.moveMode.value).toBe('rename')
    expect(actions.moveTarget.value).toEqual(file)

    const movedFile = makeFile({
      id: 'entry-2',
      file_id: 'f_file_1',
      name: 'renamed.md',
      path: 'Documents/renamed.md',
      entry_token: 'obj_1:2',
      version: 2,
    })
    spaceApi.moveEntry.mockResolvedValueOnce(movedFile)
    await actions.confirmMove({ entry: file, destPath: 'Documents/renamed.md' })
    expect(spaceApi.moveEntry).toHaveBeenCalledWith('f_file_1', 'Documents/renamed.md')
    expect(activeFileId.value).toBe('entry-2')
    expect(inspectorPreview.currentFile).toMatchObject({
      id: 'f_file_1',
      fileId: 'f_file_1',
      name: 'renamed.md',
      path: 'Documents/renamed.md',
      entryToken: 'obj_1:2',
      version: 2,
    })
    expect(inspectorPreview.entryToken).toBe('obj_1:2')
    expect(inspectorPreview.isEditing).toBe(true)
    expect(inspectorPreview.draftText).toBe('live edit')
    expect(chatPreview.currentFile).toMatchObject({
      id: 'entry-2',
      fileId: 'f_file_1',
      name: 'renamed.md',
      path: 'Documents/renamed.md',
      entryToken: 'obj_1:2',
      version: 2,
    })
    expect(actions.moveTarget.value).toBeNull()
    expect(actions.moving.value).toBe(false)
    expect(fileSpaceTreeRevision.value).toBe(1)

    // Non-cloud-space preview stays untouched
    inspectorPreview.currentFile = makePreviewFile({
      source: 'container',
      name: 'remote.txt',
      path: '/a.txt',
    })
    spaceApi.moveEntry.mockResolvedValueOnce(movedFile)
    await actions.confirmMove({ entry: file, destPath: 'Projects/notes.md' })
    expect(inspectorPreview.currentFile.name).toBe('remote.txt')

    // Moving a folder invokes moveFolder and syncs open previews in both stores
    inspectorPreview.entryToken = 'obj_nested:2'
    inspectorPreview.entryFileId = 'f_nested_1'
    inspectorPreview.currentFile = makePreviewFile({
      id: 'f_nested_1',
      fileId: 'f_nested_1',
      name: 'nested.md',
      path: 'Documents/Drafts/nested.md',
    })
    chatPreview.entryToken = 'obj_nested:2'
    chatPreview.entryFileId = ''
    chatPreview.currentFile = makePreviewFile({
      id: 'b64_nested',
      fileId: undefined,
      name: 'nested.md',
      path: 'Documents/Drafts/nested.md',
    })
    const getSpy = vi.spyOn(chatApiClient, 'get').mockResolvedValueOnce({
      data: {
        url: '/api/cloud-space/files/f_nested_1/content',
        expires_in: 300,
        mode: 'proxy',
        file_id: 'f_nested_1',
        entry_token: 'obj_nested:3',
        version: 3,
      },
    } as never)
    resolveCloudSpacePathsMock.mockResolvedValueOnce({
      'Projects/Drafts/nested.md': makeFile({
        id: 'b64_nested_new',
        file_id: 'f_nested_1',
        name: 'nested.md',
        path: 'Projects/Drafts/nested.md',
        entry_token: 'obj_nested:3',
        version: 3,
      }),
    })

    actions.openMoveModal(folder, 'move')
    expect(actions.moveMode.value).toBe('move')
    spaceApi.moveFolder.mockResolvedValueOnce({ path: 'Projects/Drafts', moved_count: 1, folder })
    await actions.confirmMove({ entry: folder, destPath: 'Projects/Drafts' })
    expect(spaceApi.moveFolder).toHaveBeenCalledWith('dir-1', 'Projects/Drafts')
    expect(actions.moveTarget.value).toBeNull()

    await vi.waitFor(() => {
      expect(inspectorPreview.currentFile?.path).toBe('Projects/Drafts/nested.md')
      expect(inspectorPreview.entryToken).toBe('obj_nested:3')
      expect(chatPreview.currentFile?.id).toBe('b64_nested_new')
      expect(chatPreview.entryToken).toBe('obj_nested:3')
    })
    getSpy.mockRestore()

    // Error handling keeps moveTarget open and surfaces error message
    actions.openMoveModal(file, 'move')
    spaceApi.moveEntry.mockRejectedValueOnce(new Error('目标路径冲突'))
    await actions.confirmMove({ entry: file, destPath: 'Projects/conflict.md' })
    expect(actions.moveError.value).toBe('目标路径冲突')
    expect(actions.moveTarget.value).toEqual(file)
    expect(actions.moving.value).toBe(false)

    spaceApi.moveEntry.mockRejectedValueOnce(null)
    await actions.confirmMove({ entry: file, destPath: 'Projects/conflict.md' })
    expect(actions.moveError.value).toBe('移动失败')
  })

  it('loads delete impact, handles errors, and discards stale in-flight impact responses', async () => {
    const fileA = makeFile({ id: 'a', file_id: 'fa' })
    const fileB = makeFile({ id: 'b', file_id: 'fb' })
    const impactA = makeImpact({ impact_token: 'tok-a' })
    const impactB = makeImpact({ impact_token: 'tok-b', total_refs: 0 })

    const { actions, menuEntryId } = createHarness({ menuEntryId: 'a' })

    let resolveA!: (value: DeleteImpact) => void
    spaceApi.getDeleteImpact.mockImplementationOnce(
      () =>
        new Promise<DeleteImpact>((resolve) => {
          resolveA = resolve
        })
    )
    const pendingA = actions.openDeleteModal(fileA)
    expect(menuEntryId.value).toBeNull()
    expect(actions.deleteTarget.value).toEqual(fileA)
    expect(actions.impactLoading.value).toBe(true)

    // Switch target to fileB while fileA is still loading
    spaceApi.getDeleteImpact.mockResolvedValueOnce(impactB)
    await actions.openDeleteModal(fileB)
    expect(actions.deleteTarget.value).toEqual(fileB)
    expect(actions.deleteImpact.value).toEqual(impactB)
    expect(actions.impactLoading.value).toBe(false)

    // Late resolution for fileA must be ignored
    resolveA(impactA)
    await pendingA
    expect(actions.deleteImpact.value).toEqual(impactB)

    // Rejecting after modal is closed must not populate impactError
    let rejectStale!: (reason?: unknown) => void
    spaceApi.getDeleteImpact.mockImplementationOnce(
      () =>
        new Promise<DeleteImpact>((_resolve, reject) => {
          rejectStale = reject
        })
    )
    const staleOpen = actions.openDeleteModal(fileA)
    actions.closeDeleteModal()
    expect(actions.deleteTarget.value).toBeNull()
    expect(actions.deleteImpact.value).toBeNull()
    expect(actions.impactError.value).toBe('')
    expect(actions.impactDrifted.value).toBe(false)

    rejectStale(new Error('stale error'))
    await staleOpen
    expect(actions.impactError.value).toBe('')

    // Active error sets impactError (and fallback message for non-Error)
    spaceApi.getDeleteImpact.mockRejectedValueOnce(new Error('引用查询超时'))
    await actions.openDeleteModal(fileA)
    expect(actions.impactError.value).toBe('引用查询超时')
    expect(actions.impactLoading.value).toBe(false)

    spaceApi.getDeleteImpact.mockRejectedValueOnce(42)
    await actions.openDeleteModal(fileA)
    expect(actions.impactError.value).toBe('无法读取引用信息')
  })

  it('confirms deletion across success, active-preview close, conflict drift, and error branches', async () => {
    const file = makeFile({ id: 'entry-1', file_id: 'file-1' })
    const folder = makeFolder({ id: 'dir-1' })
    const { actions, inspectorPreview, chatPreview } = createHarness({
      activeFileId: 'file-1',
      inspectorFile: makePreviewFile({ id: 'file-1', fileId: 'file-1' }),
      chatFile: makePreviewFile({ id: 'entry-1', fileId: 'file-1' }),
    })

    // 1. Conflict with drifted=true updates impact and flags drift without closing modal
    const conflictImpact = makeImpact({ total_refs: 0, impact_token: 'tok-conflict' })
    actions.deleteTarget.value = file
    actions.deleteImpact.value = makeImpact({ total_refs: 0, impact_token: 'tok-old' })
    spaceApi.deleteWithImpact.mockResolvedValueOnce({
      ok: false,
      impact: conflictImpact,
      drifted: true,
    })
    await actions.confirmDelete(file)
    expect(spaceApi.deleteWithImpact).toHaveBeenCalledWith('file-1', false, {
      force: false,
      impactToken: 'tok-old',
      path: 'Documents/notes.md',
      fileId: 'file-1',
    })
    expect(actions.deleteImpact.value).toEqual(conflictImpact)
    expect(actions.impactDrifted.value).toBe(true)
    expect(actions.deleteTarget.value).toEqual(file)
    expect(inspectorPreview.currentFile).not.toBeNull()
    expect(chatPreview.currentFile).not.toBeNull()
    expect(fileSpaceTreeRevision.value).toBe(0)

    // 2. Conflict with drifted=false and total_refs>0 also flags impactDrifted
    const refsImpact = makeImpact({ total_refs: 3, impact_token: 'tok-refs' })
    spaceApi.deleteWithImpact.mockResolvedValueOnce({
      ok: false,
      impact: refsImpact,
      drifted: false,
    })
    await actions.confirmDelete(file)
    expect(actions.impactDrifted.value).toBe(true)

    // 3. Subsequent confirm passes force: true and closes matching previews across both stores
    spaceApi.deleteWithImpact.mockResolvedValueOnce({ ok: true })
    await actions.confirmDelete(file)
    expect(spaceApi.deleteWithImpact).toHaveBeenCalledWith('file-1', false, {
      force: true,
      impactToken: 'tok-refs',
      path: 'Documents/notes.md',
      fileId: 'file-1',
    })
    expect(fileSpaceTreeRevision.value).toBe(1)
    expect(inspectorPreview.currentFile).toBeNull()
    expect(chatPreview.currentFile).toBeNull()
    expect(actions.deleteTarget.value).toBeNull()
    expect(actions.deleting.value).toBe(false)

    // 4. Deleting a folder closes descendant previews in both stores while leaving unrelated files open
    inspectorPreview.currentFile = makePreviewFile({
      id: 'f_nested',
      fileId: 'f_nested',
      path: 'Documents/Drafts/child.md',
    })
    chatPreview.currentFile = makePreviewFile({
      id: 'f_outside',
      fileId: 'f_outside',
      path: 'Documents/keep.md',
    })
    actions.deleteTarget.value = folder
    spaceApi.deleteWithImpact.mockResolvedValueOnce({ ok: true })
    await actions.confirmDelete(folder)
    expect(spaceApi.deleteWithImpact).toHaveBeenCalledWith('dir-1', true, {
      force: false,
      impactToken: undefined,
      path: 'Documents/Drafts',
    })
    expect(inspectorPreview.currentFile).toBeNull()
    expect(chatPreview.currentFile?.id).toBe('f_outside')
    expect(fileSpaceTreeRevision.value).toBe(2)

    // 5. Deleting a recreated file with a different file_id at the same path does not close the open draft
    inspectorPreview.currentFile = makePreviewFile({
      id: 'entry-1',
      fileId: 'f_original',
      path: 'Documents/notes.md',
    })
    spaceApi.deleteWithImpact.mockResolvedValueOnce({ ok: true })
    await actions.confirmDelete(file)
    expect(inspectorPreview.currentFile?.fileId).toBe('f_original')

    // 6. Error branch sets impactError and fallback message
    spaceApi.deleteWithImpact.mockRejectedValueOnce(new Error('权限不足'))
    await actions.confirmDelete(file)
    expect(actions.impactError.value).toBe('权限不足')
    expect(actions.deleting.value).toBe(false)

    spaceApi.deleteWithImpact.mockRejectedValueOnce({})
    await actions.confirmDelete(file)
    expect(actions.impactError.value).toBe('删除失败')
  })

  it('downloads an entry using cloudEntryKey and records download failures', async () => {
    const file = makeFile({ id: 'entry-9', file_id: 'file-9' })
    const { actions, menuEntryId } = createHarness({ menuEntryId: 'entry-9' })

    spaceApi.download.mockResolvedValueOnce(undefined)
    actions.actionError.value = 'stale'
    await actions.downloadEntry(file)
    expect(menuEntryId.value).toBeNull()
    expect(actions.actionError.value).toBe('')
    expect(spaceApi.download).toHaveBeenCalledWith('file-9')

    spaceApi.download.mockRejectedValueOnce(new Error('下载链接已过期'))
    await actions.downloadEntry(file)
    expect(actions.actionError.value).toBe('下载链接已过期')

    spaceApi.download.mockRejectedValueOnce(undefined)
    await actions.downloadEntry(file)
    expect(actions.actionError.value).toBe('下载失败')
  })
})
