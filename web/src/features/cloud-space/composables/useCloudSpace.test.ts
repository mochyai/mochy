import axios from 'axios'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { chatApiClient } from '@/shared/api/base'
import { createHttpStatusError } from '@/shared/api/errors'
import { sha256Hex } from '@/shared/lib/sha256'
import { onCloudEntryDeleted, useCloudSpace, type CloudEntryDeletedEvent } from './useCloudSpace'

afterEach(() => vi.restoreAllMocks())

describe('useCloudSpace', () => {
  it('uploads directly via upload-plan, bare PUT, and commit when direct mode is available', async () => {
    setActivePinia(createPinia())
    const post = vi
      .spyOn(chatApiClient, 'post')
      .mockResolvedValueOnce({
        data: {
          expires_in: 300,
          files: [
            {
              rel: 'note.txt',
              status: 'upload',
              mode: 'direct',
              object_id: 'obj-1',
              upload_url: 'https://storage.example.test/put/obj-1',
              headers: { 'x-amz-checksum-sha256': 'sum' },
              content_type: 'text/plain',
            },
          ],
        },
      } as never)
      .mockResolvedValueOnce({ data: { files: [{ id: 'f1' }] } } as never)
    const put = vi.spyOn(axios, 'put').mockResolvedValue({ status: 200, data: '' } as never)
    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: { files: [], total: 0, limit: 20, offset: 0, current_path: 'docs' },
    } as never)

    const { store, upload } = useCloudSpace()
    store.currentPath = 'docs'
    await upload(new File(['hello'], 'note.txt', { type: 'text/plain' }))

    expect(post.mock.calls[0]?.[0]).toBe('/api/cloud-space/upload-plan')
    expect(post.mock.calls[0]?.[1]).toEqual({
      path: 'docs',
      files: [
        {
          rel: 'note.txt',
          size: 5,
          sha256: sha256Hex('hello'),
          content_type: 'text/plain',
        },
      ],
    })
    expect(put).toHaveBeenCalledWith(
      'https://storage.example.test/put/obj-1',
      expect.any(File),
      expect.objectContaining({
        headers: expect.objectContaining({
          'Content-Type': 'text/plain',
          'x-amz-checksum-sha256': 'sum',
        }),
      })
    )
    expect(post.mock.calls[1]?.[0]).toBe('/api/cloud-space/commit')
    expect(post.mock.calls[1]?.[1]).toEqual({ object_ids: ['obj-1'] })
    expect(get).toHaveBeenCalledWith('/api/cloud-space/files', expect.any(Object))
  })

  it('skips PUT and commit when upload-plan reports unchanged', async () => {
    setActivePinia(createPinia())
    const post = vi.spyOn(chatApiClient, 'post').mockResolvedValueOnce({
      data: { expires_in: 300, files: [{ rel: 'note.txt', status: 'unchanged' }] },
    } as never)
    const put = vi.spyOn(axios, 'put')
    vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: { files: [], total: 0, limit: 20, offset: 0, current_path: 'docs' },
    } as never)

    const { store, upload } = useCloudSpace()
    store.currentPath = 'docs'
    await upload(new File(['hello'], 'note.txt', { type: 'text/plain' }))

    expect(post).toHaveBeenCalledTimes(1)
    expect(put).not.toHaveBeenCalled()
  })

  it('falls back to multipart uploadCloudFile when upload-plan returns proxy mode', async () => {
    setActivePinia(createPinia())
    const post = vi
      .spyOn(chatApiClient, 'post')
      .mockResolvedValueOnce({
        data: {
          expires_in: 300,
          files: [
            { rel: 'note.txt', status: 'upload', mode: 'proxy', upload_url: '/api/signed/put/g' },
          ],
        },
      } as never)
      .mockResolvedValueOnce({ data: { id: 'f1' } } as never)
    vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: { files: [], total: 0, limit: 20, offset: 0, current_path: 'docs' },
    } as never)

    const { store, upload } = useCloudSpace()
    store.currentPath = 'docs'
    await upload(new File(['hello'], 'note.txt', { type: 'text/plain' }))

    expect(post.mock.calls.map(([url]) => url)).toEqual([
      '/api/cloud-space/upload-plan',
      '/api/cloud-space/files',
    ])
    const form = post.mock.calls[1]?.[1] as FormData
    expect(form.get('path')).toBe('docs')
    expect((form.get('file') as File).name).toBe('note.txt')
  })

  it('does not fall back to proxy when commit fails after a successful direct PUT', async () => {
    setActivePinia(createPinia())
    const post = vi
      .spyOn(chatApiClient, 'post')
      .mockResolvedValueOnce({
        data: {
          expires_in: 300,
          files: [
            {
              rel: 'note.txt',
              status: 'upload',
              mode: 'direct',
              object_id: 'obj-1',
              upload_url: 'https://storage.example.test/put/obj-1',
              content_type: 'text/plain',
            },
          ],
        },
      } as never)
      .mockRejectedValueOnce(createHttpStatusError(500, 'Commit failed'))
    vi.spyOn(axios, 'put').mockResolvedValue({ status: 200, data: '' } as never)

    const { store, upload } = useCloudSpace()
    store.currentPath = 'docs'
    await expect(
      upload(new File(['hello'], 'note.txt', { type: 'text/plain' }))
    ).rejects.toMatchObject({
      status: 500,
    })
    expect(post.mock.calls.map(([url]) => url)).toEqual([
      '/api/cloud-space/upload-plan',
      '/api/cloud-space/commit',
    ])
  })

  it('does not resubmit a single cloud file after the upload proxy loses its response', async () => {
    setActivePinia(createPinia())
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    const post = vi
      .spyOn(chatApiClient, 'post')
      .mockRejectedValueOnce(createHttpStatusError(404, 'No upload plan'))
      .mockRejectedValue(new TypeError('Connection lost'))
    const { store, upload } = useCloudSpace()
    store.currentPath = 'docs'
    await expect(upload(new File(['hello'], 'note.txt'))).rejects.toThrow('Connection lost')
    expect(post.mock.calls.map(([url]) => url)).toEqual([
      '/api/cloud-space/upload-plan',
      '/api/cloud-space/files',
    ])
    const form = post.mock.calls[1]?.[1] as FormData
    expect(form.get('path')).toBe('docs')
    expect((form.get('file') as File).name).toBe('note.txt')
  })

  it('does not fall back to proxy when upload-plan rejects the entry', async () => {
    setActivePinia(createPinia())
    const post = vi.spyOn(chatApiClient, 'post').mockResolvedValueOnce({
      data: {
        expires_in: 300,
        files: [{ rel: 'a.txt', status: 'rejected', error: 'access denied' }],
      },
    } as never)
    const { store, upload } = useCloudSpace()
    store.currentPath = '.memory'
    await expect(upload(new File(['x'], 'a.txt'))).rejects.toMatchObject({
      status: 403,
      message: 'access denied',
    })
    expect(post).toHaveBeenCalledTimes(1)
  })

  it('notifies onCloudEntryDeleted with resolved path/fileId before reload for remove, removeFolder, and deleteWithImpact', async () => {
    setActivePinia(createPinia())
    const del = vi.spyOn(chatApiClient, 'delete').mockResolvedValue({ data: undefined } as never)
    vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: { files: [], total: 0, limit: 20, offset: 0, current_path: '' },
    } as never)

    const events: CloudEntryDeletedEvent[] = []
    const unsubscribe = onCloudEntryDeleted((ev) => events.push(ev))
    try {
      const { store, remove, removeFolder, deleteWithImpact } = useCloudSpace()

      store.setFiles([
        {
          id: 'enc-1',
          file_id: 'f-1',
          name: 'report.pdf',
          path: 'Downloads/report.pdf',
          is_dir: false,
          size: 100,
          content_type: 'application/pdf',
          created_at: '',
        },
        {
          id: 'dir-dl',
          name: 'Downloads',
          path: 'Downloads/',
          is_dir: true,
          size: 0,
          content_type: '',
          created_at: '',
        },
      ])

      await remove('enc-1')
      expect(events).toEqual([
        { id: 'enc-1', isDir: false, path: 'Downloads/report.pdf', fileId: 'f-1' },
      ])

      store.setFiles([
        {
          id: 'dir-dl',
          name: 'Downloads',
          path: 'Downloads/',
          is_dir: true,
          size: 0,
          content_type: '',
          created_at: '',
        },
      ])
      await removeFolder('dir-dl')
      expect(events[1]).toEqual({ id: 'dir-dl', isDir: true, path: 'Downloads/' })

      store.setFiles([
        {
          id: 'enc-2',
          file_id: 'f-2',
          name: 'notes.md',
          path: 'Downloads/notes.md',
          is_dir: false,
          size: 50,
          content_type: 'text/markdown',
          created_at: '',
        },
      ])
      del.mockRejectedValueOnce(
        createHttpStatusError(409, 'Conflict', {
          error: 'delete_impact_changed',
          impact: {
            affected_files: 1,
            session_count: 1,
            total_refs: 1,
            sibling_copies: 0,
            impact_token: 'tok-1',
          },
        })
      )
      const conflictRes = await deleteWithImpact('f-2', false)
      expect(conflictRes.ok).toBe(false)
      expect(events).toHaveLength(2)

      const okRes = await deleteWithImpact('f-2', false, { force: true, impactToken: 'tok-1' })
      expect(okRes).toEqual({ ok: true })
      expect(events[2]).toEqual({
        id: 'f-2',
        isDir: false,
        path: 'Downloads/notes.md',
        fileId: 'f-2',
      })

      // Deleting a folder from the sidebar tree outside the current page still emits its path hint.
      store.setFiles([])
      const offPageRes = await deleteWithImpact('dir-offpage', true, {
        path: 'Downloads/OffPage',
      })
      expect(offPageRes).toEqual({ ok: true })
      expect(events[3]).toEqual({
        id: 'dir-offpage',
        isDir: true,
        path: 'Downloads/OffPage',
      })
    } finally {
      unsubscribe()
    }
  })

  it('reloads silently without flipping isLoading or clearing existing state on transient failure', async () => {
    setActivePinia(createPinia())
    const { store, reload } = useCloudSpace()
    const existing = [
      {
        id: 'e-1',
        file_id: 'f-1',
        name: 'keep.txt',
        path: 'Documents/keep.txt',
        is_dir: false,
        size: 12,
        content_type: 'text/plain',
        created_at: '',
      },
    ]
    store.currentPath = 'Documents'
    store.searchQuery = 'keep'
    store.page = 2
    store.setFiles(existing)
    store.setTotal(25)
    store.setLoadError('existing error')

    let resolveFetch!: (value: unknown) => void
    const get = vi.spyOn(chatApiClient, 'get').mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveFetch = resolve
        }) as never
    )

    const pending = reload({ silent: true })
    expect(store.isLoading).toBe(false)
    expect(store.loadError).toBe('existing error')
    expect(store.currentPath).toBe('Documents')
    expect(store.searchQuery).toBe('keep')
    expect(store.page).toBe(2)

    resolveFetch({
      data: { files: existing, total: 25, limit: 20, offset: 20, current_path: 'Documents' },
    })
    await pending
    expect(store.isLoading).toBe(false)
    expect(store.loadError).toBe('')
    expect(store.files).toEqual(existing)

    // Transient failure during silent reload keeps files, total, and loadError intact.
    get.mockRejectedValueOnce(new Error('offline'))
    await reload({ silent: true })
    expect(store.isLoading).toBe(false)
    expect(store.files).toEqual(existing)
    expect(store.total).toBe(25)
    expect(store.loadError).toBe('')
  })

  it('clamps out-of-bounds page during silent reload and fetches the clamped page', async () => {
    setActivePinia(createPinia())
    const { store, reload } = useCloudSpace()
    store.currentPath = 'Documents'
    store.pageSize = 20
    store.page = 3

    const clampedFile = {
      id: 'e-page2',
      file_id: 'f-page2',
      name: 'page2.txt',
      path: 'Documents/page2.txt',
      is_dir: false,
      size: 10,
      content_type: 'text/plain',
      created_at: '',
    }

    const get = vi
      .spyOn(chatApiClient, 'get')
      .mockResolvedValueOnce({
        data: { files: [], total: 25, limit: 20, offset: 40, current_path: 'Documents' },
      } as never)
      .mockResolvedValueOnce({
        data: {
          files: [clampedFile],
          total: 25,
          limit: 20,
          offset: 20,
          current_path: 'Documents',
        },
      } as never)

    await reload({ silent: true })

    expect(store.page).toBe(2)
    expect(store.files).toEqual([clampedFile])
    expect(store.total).toBe(25)
    expect(get).toHaveBeenCalledTimes(2)
    expect(get.mock.calls[0]?.[1]).toMatchObject({ params: { limit: 20, offset: 40 } })
    expect(get.mock.calls[1]?.[1]).toMatchObject({ params: { limit: 20, offset: 20 } })
  })

  it('keeps page and files consistent when clamped fallback fetch fails during silent reload', async () => {
    setActivePinia(createPinia())
    const { store, reload } = useCloudSpace()
    const existing = [
      {
        id: 'e-old',
        file_id: 'f-old',
        name: 'old.txt',
        path: 'Documents/old.txt',
        is_dir: false,
        size: 10,
        content_type: 'text/plain',
        created_at: '',
      },
    ]
    store.currentPath = 'Documents'
    store.pageSize = 20
    store.page = 3
    store.setFiles(existing)
    store.setTotal(50)

    vi.spyOn(chatApiClient, 'get')
      .mockResolvedValueOnce({
        data: { files: [], total: 25, limit: 20, offset: 40, current_path: 'Documents' },
      } as never)
      .mockRejectedValueOnce(new Error('network blip'))

    await reload({ silent: true })

    expect(store.page).toBe(3)
    expect(store.files).toEqual(existing)
    expect(store.total).toBe(50)
  })

  it('resets page to 1 without a second fetch when a directory becomes empty during reload', async () => {
    setActivePinia(createPinia())
    const { store, reload } = useCloudSpace()
    store.currentPath = 'Documents'
    store.pageSize = 20
    store.page = 3

    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValueOnce({
      data: { files: [], total: 0, limit: 20, offset: 40, current_path: 'Documents' },
    } as never)

    await reload({ silent: true })

    expect(store.page).toBe(1)
    expect(store.files).toEqual([])
    expect(store.total).toBe(0)
    expect(get).toHaveBeenCalledTimes(1)
  })
})
