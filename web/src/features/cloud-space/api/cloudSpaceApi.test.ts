import { beforeEach, describe, expect, it, vi } from 'vitest'
import { chatApiClient } from '@/shared/api/base'
import {
  commitCloudSpaceUploads,
  createCloudFolder,
  deleteCloudFile,
  deleteCloudFolder,
  deleteCloudWithImpact,
  extractDeleteConflictImpact,
  fetchCloudEntryReferences,
  fetchCloudFiles,
  getCloudDeleteImpact,
  getCloudFileDownloadUrl,
  moveCloudEntry,
  moveCloudFolder,
  requestUploadPlan,
  RESOLVE_CLOUD_SPACE_PATHS_BATCH,
  resolveCloudSpacePaths,
  saveAttachmentToCloudSpace,
  uploadCloudFile,
} from './cloudSpaceApi'
import { createHttpStatusError } from '@/shared/api/errors'

describe('cloudSpaceApi', () => {
  beforeEach(() => vi.restoreAllMocks())

  it('calls native /api/cloud-space/files for list, upload, delete, and download-url', async () => {
    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: { files: [], total: 0, limit: 20, offset: 0, current_path: 'docs' },
    } as never)
    const post = vi.spyOn(chatApiClient, 'post').mockResolvedValue({
      data: {
        id: 'f1',
        name: 'a.txt',
        path: 'docs/a.txt',
        is_dir: false,
        size: 1,
        content_type: 'text/plain',
        created_at: '',
      },
    } as never)
    const del = vi.spyOn(chatApiClient, 'delete').mockResolvedValue({ data: undefined } as never)

    await fetchCloudFiles('notes', 20, 40, 'docs')
    expect(get).toHaveBeenCalledWith(
      '/api/cloud-space/files',
      expect.objectContaining({ params: { q: 'notes', limit: 20, offset: 40, path: 'docs' } })
    )

    const file = new File(['x'], 'a.txt', { type: 'text/plain' })
    const progressEvents: Array<[number, number | undefined]> = []
    await uploadCloudFile(file, 'docs', {
      conflict: 'rename',
      filename: '中文报告.txt',
      onProgress: (loaded, total) => progressEvents.push([loaded, total]),
    })
    expect(post).toHaveBeenCalledWith(
      '/api/cloud-space/files',
      expect.any(FormData),
      expect.objectContaining({
        headers: { 'Content-Type': 'multipart/form-data' },
        onUploadProgress: expect.any(Function),
      })
    )
    const uploadedForm = post.mock.calls[0]?.[1] as FormData
    expect(uploadedForm.get('conflict')).toBe('rename')
    expect((uploadedForm.get('file') as File).name).toBe('中文报告.txt')
    const uploadConfig = post.mock.calls[0]?.[2] as {
      onUploadProgress?: (event: { loaded: number; total?: number }) => void
    }
    uploadConfig.onUploadProgress?.({ loaded: 128, total: 512 })
    uploadConfig.onUploadProgress?.({ loaded: 512 })
    expect(progressEvents).toEqual([
      [128, 512],
      [512, undefined],
    ])

    await deleteCloudFile('file-id')
    expect(del).toHaveBeenCalledWith('/api/cloud-space/files/file-id', expect.any(Object))

    get.mockResolvedValueOnce({ data: { url: '/api/blob/x?sig=1', expires_in: 300 } } as never)
    await expect(getCloudFileDownloadUrl('file-id')).resolves.toEqual({
      url: '/api/blob/x?sig=1',
      expires_in: 300,
    })
    expect(get).toHaveBeenLastCalledWith(
      '/api/cloud-space/files/file-id/download-url',
      expect.any(Object)
    )

    post.mockResolvedValueOnce({ data: { files: [] } } as never)
    await commitCloudSpaceUploads({ object_ids: ['obj-1', 'obj-2'] })
    expect(post).toHaveBeenLastCalledWith(
      '/api/cloud-space/commit',
      { object_ids: ['obj-1', 'obj-2'] },
      expect.any(Object)
    )
  })

  it('calls native /api/cloud-space/folders and /api/cloud-space/upload-plan', async () => {
    const post = vi.spyOn(chatApiClient, 'post').mockResolvedValue({
      data: {
        id: 'd1',
        name: 'docs',
        path: 'docs/',
        is_dir: true,
        size: 0,
        content_type: '',
        created_at: '',
      },
    } as never)
    const del = vi.spyOn(chatApiClient, 'delete').mockResolvedValue({ data: undefined } as never)

    await createCloudFolder('docs')
    expect(post).toHaveBeenCalledWith(
      '/api/cloud-space/folders',
      { path: 'docs' },
      expect.any(Object)
    )

    await deleteCloudFolder('dir-id')
    expect(del).toHaveBeenCalledWith('/api/cloud-space/folders/dir-id', expect.any(Object))

    const files = [{ rel: 'a.txt', size: 1, md5: '0'.repeat(32) }]
    post.mockResolvedValueOnce({ data: { files: [], expires_in: 600 } } as never)
    await requestUploadPlan('docs', files)
    expect(post).toHaveBeenLastCalledWith(
      '/api/cloud-space/upload-plan',
      { path: 'docs', files },
      expect.any(Object)
    )
  })

  it('calls move, delete-impact, force delete, references, and save-attachment endpoints', async () => {
    const post = vi.spyOn(chatApiClient, 'post').mockResolvedValue({
      data: {
        id: 'f_01',
        file_id: 'f_01',
        name: 'renamed.md',
        path: 'Documents/renamed.md',
        is_dir: false,
        size: 12,
        content_type: 'text/markdown',
        created_at: '',
      },
    } as never)
    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: {
        affected_files: 1,
        session_count: 2,
        total_refs: 3,
        sibling_copies: 1,
        impact_token: 'tok-1',
      },
    } as never)
    const del = vi.spyOn(chatApiClient, 'delete').mockResolvedValue({ data: undefined } as never)

    await moveCloudEntry('f_01', 'Documents/renamed.md')
    expect(post).toHaveBeenCalledWith(
      '/api/cloud-space/entries/f_01/move',
      { dest_path: 'Documents/renamed.md' },
      expect.any(Object)
    )

    await moveCloudFolder('dir-1', 'Projects/dir-1')
    expect(post).toHaveBeenCalledWith(
      '/api/cloud-space/folders/dir-1/move',
      { dest_path: 'Projects/dir-1' },
      expect.any(Object)
    )

    await expect(getCloudDeleteImpact('f_01', false)).resolves.toMatchObject({
      session_count: 2,
      total_refs: 3,
      impact_token: 'tok-1',
    })
    expect(get).toHaveBeenCalledWith(
      '/api/cloud-space/entries/f_01/delete-impact',
      expect.any(Object)
    )

    await deleteCloudWithImpact('f_01', false, { force: true, impactToken: 'tok-1' })
    expect(del).toHaveBeenCalledWith(
      '/api/cloud-space/entries/f_01',
      expect.objectContaining({ params: { force: 'true', impact_token: 'tok-1' } })
    )

    const conflict = createHttpStatusError(409, 'Conflict', {
      error: 'delete_impact_changed',
      message: 'impact changed',
      impact: {
        affected_files: 2,
        session_count: 3,
        total_refs: 4,
        sibling_copies: 0,
        impact_token: 'tok-2',
      },
    })
    expect(extractDeleteConflictImpact(conflict)).toEqual({
      drifted: true,
      impact: {
        affected_files: 2,
        session_count: 3,
        total_refs: 4,
        sibling_copies: 0,
        impact_token: 'tok-2',
      },
    })

    get.mockResolvedValueOnce({
      data: {
        references: [
          {
            tree_id: 't-1',
            branch_id: 'b-1',
            title: '部署讨论',
            node_id: 'n-1',
            created_at: '2026-12-18T00:00:00Z',
          },
        ],
      },
    } as never)
    await expect(fetchCloudEntryReferences('f_01')).resolves.toHaveLength(1)
    expect(get).toHaveBeenLastCalledWith(
      '/api/cloud-space/entries/f_01/references',
      expect.any(Object)
    )

    await saveAttachmentToCloudSpace({
      branch_id: 'b-1',
      ref: 'attachment:/n-1/0',
      dest_path: 'Downloads/spec.pdf',
      conflict: 'rename',
    })
    expect(post).toHaveBeenLastCalledWith(
      '/api/cloud-space/save-attachment',
      {
        branch_id: 'b-1',
        ref: 'attachment:/n-1/0',
        dest_path: 'Downloads/spec.pdf',
        conflict: 'rename',
      },
      expect.any(Object)
    )
  })

  it('percent-encodes file and folder ids in delete paths', async () => {
    const del = vi.spyOn(chatApiClient, 'delete').mockResolvedValue({ data: undefined } as never)

    await deleteCloudFile('dir/a b?c#1')
    expect(del).toHaveBeenCalledWith(
      '/api/cloud-space/files/dir%2Fa%20b%3Fc%231',
      expect.any(Object)
    )

    await deleteCloudFolder('folder/x y?z')
    expect(del).toHaveBeenLastCalledWith(
      '/api/cloud-space/folders/folder%2Fx%20y%3Fz',
      expect.any(Object)
    )
  })

  it('batch-resolves File Space paths with empty short-circuit, dedupe, and 64-path chunking', async () => {
    const post = vi.spyOn(chatApiClient, 'post')
    await expect(resolveCloudSpacePaths([])).resolves.toEqual({})
    expect(post).not.toHaveBeenCalled()

    const totalPaths = RESOLVE_CLOUD_SPACE_PATHS_BATCH + 2
    const input = [
      '',
      'Documents/p0.txt',
      ...Array.from({ length: totalPaths }, (_, i) => `Documents/p${i}.txt`),
    ]
    post
      .mockResolvedValueOnce({
        data: {
          files: {
            'Documents/p0.txt': {
              id: 'enc-0',
              name: 'p0.txt',
              path: 'Documents/p0.txt',
              is_dir: false,
              size: 10,
              content_type: 'text/plain',
              created_at: '',
            },
          },
        },
      } as never)
      .mockResolvedValueOnce({
        data: {
          files: {
            [`Documents/p${totalPaths - 1}.txt`]: {
              id: 'enc-last',
              name: `p${totalPaths - 1}.txt`,
              path: `Documents/p${totalPaths - 1}.txt`,
              is_dir: false,
              size: 20,
              content_type: 'text/plain',
              created_at: '',
            },
          },
        },
      } as never)

    const resolved = await resolveCloudSpacePaths(input)
    expect(post).toHaveBeenCalledTimes(2)
    expect(post).toHaveBeenNthCalledWith(
      1,
      '/api/cloud-space/resolve-paths',
      { paths: expect.arrayContaining(['Documents/p0.txt']) },
      expect.any(Object)
    )
    expect((post.mock.calls[0]?.[1] as { paths: string[] }).paths).toHaveLength(
      RESOLVE_CLOUD_SPACE_PATHS_BATCH
    )
    expect((post.mock.calls[1]?.[1] as { paths: string[] }).paths).toHaveLength(2)
    expect(resolved['Documents/p0.txt']?.id).toBe('enc-0')
    expect(resolved[`Documents/p${totalPaths - 1}.txt`]?.id).toBe('enc-last')
  })
})
