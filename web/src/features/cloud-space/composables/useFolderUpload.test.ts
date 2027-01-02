// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createHttpStatusError } from '@/shared/api/errors'
import { sha256Hex } from '@/shared/lib/sha256'
import type { UploadCloudFileOptions } from '../api/cloudSpaceApi'
import type { CloudSpaceCommitRequest, UploadPlanFile, UploadPlanResponse } from '../types'

const requestUploadPlan =
  vi.fn<(path: string, files: UploadPlanFile[]) => Promise<UploadPlanResponse>>()
const commitCloudSpaceUploads = vi.fn<(payload: CloudSpaceCommitRequest) => Promise<unknown>>()
const uploadCloudFile =
  vi.fn<(file: File, path?: string, options?: UploadCloudFileOptions) => Promise<unknown>>()
vi.mock('../api/cloudSpaceApi', () => ({
  UPLOAD_PLAN_BATCH: 3,
  requestUploadPlan: (path: string, files: UploadPlanFile[]) => requestUploadPlan(path, files),
  commitCloudSpaceUploads: (payload: CloudSpaceCommitRequest) => commitCloudSpaceUploads(payload),
  uploadCloudFile: (file: File, path?: string, options?: UploadCloudFileOptions) =>
    uploadCloudFile(file, path, options),
}))

type PutMockOptions = {
  headers?: Record<string, string>
  staged?: boolean
  onProgress?: (loaded: number, total?: number) => void
}

const uploadToPresignedUrl =
  vi.fn<(url: string, file: Blob, ct: string, options?: PutMockOptions) => Promise<void>>()
vi.mock('@/shared/api/fileUploadApi', () => ({
  uploadToPresignedUrl: (url: string, file: Blob, ct: string, options?: PutMockOptions) =>
    uploadToPresignedUrl(url, file, ct, options),
}))

import { useFolderUpload, UPLOAD_CONCURRENCY } from './useFolderUpload'
import { useCloudSpaceStore } from '../stores/cloudSpaceStore'
import { hashFile } from '../lib/hashFile'

const item = (rel: string, content = rel, type = 'text/plain') => ({
  rel,
  file: new File([content], rel.split('/').pop() as string, { type }),
})

/** Plan that asks to upload everything, with a URL per rel. */
const planAll = async (_path: string, files: UploadPlanFile[]): Promise<UploadPlanResponse> => ({
  expires_in: 3600,
  files: files.map((f) => ({
    rel: f.rel,
    status: 'upload',
    s3_key: `u/1/${f.rel}`,
    upload_url: `https://put/${f.rel}`,
    content_type: f.content_type || 'application/octet-stream',
  })),
})

describe('useFolderUpload', () => {
  const reload = vi.fn(async () => undefined)

  beforeEach(() => {
    setActivePinia(createPinia())
    requestUploadPlan.mockReset().mockImplementation(planAll)
    commitCloudSpaceUploads.mockReset().mockResolvedValue({ files: [] })
    uploadCloudFile.mockReset().mockResolvedValue({})
    uploadToPresignedUrl.mockReset().mockResolvedValue(undefined)
    reload.mockClear()
  })

  it('sends hashed files (md5 and sha256) relative to the current directory and PUTs each one', async () => {
    useCloudSpaceStore().currentPath = 'docs'
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([
      item('proj/a.txt', 'hello'),
      item('proj/src/中文 b.md', 'x', ''),
    ])

    expect(requestUploadPlan).toHaveBeenCalledTimes(1)
    const [path, files] = requestUploadPlan.mock.calls[0] ?? []
    expect(path).toBe('docs')
    expect(files).toEqual([
      {
        rel: 'proj/a.txt',
        size: 5,
        md5: '5d41402abc4b2a76b9719d911017c592',
        sha256: sha256Hex('hello'),
        content_type: 'text/plain',
      },
      {
        rel: 'proj/src/中文 b.md',
        size: 1,
        md5: (await hashFile(new Blob(['x']))).md5,
        sha256: sha256Hex('x'),
        content_type: undefined,
      },
    ])
    expect(uploadToPresignedUrl.mock.calls.map((c) => [c[0], c[2]])).toEqual([
      ['https://put/proj/a.txt', 'text/plain'],
      ['https://put/proj/src/中文 b.md', 'application/octet-stream'],
    ])
    expect(commitCloudSpaceUploads).not.toHaveBeenCalled()
    expect(result).toMatchObject({ total: 2, uploaded: 2, skipped: 0, failed: 0 })
  })

  it('PUTs staged direct entries with headers and batch-commits object_ids', async () => {
    requestUploadPlan.mockImplementation(async (_p, files) => ({
      expires_in: 600,
      files: files.map((f, idx) => ({
        rel: f.rel,
        status: 'upload',
        mode: 'direct',
        object_id: `obj-${idx + 1}`,
        upload_url: `https://s3.example.test/${f.rel}`,
        headers: { 'x-amz-checksum-sha256': `sum-${idx + 1}` },
        content_type: f.content_type || 'application/octet-stream',
      })),
    }))
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([item('a.txt', 'a'), item('b.txt', 'b')])

    expect(uploadToPresignedUrl).toHaveBeenCalledWith(
      'https://s3.example.test/a.txt',
      expect.any(File),
      'text/plain',
      {
        headers: { 'x-amz-checksum-sha256': 'sum-1' },
        staged: true,
        onProgress: expect.any(Function),
      }
    )
    expect(commitCloudSpaceUploads).toHaveBeenCalledTimes(1)
    expect(commitCloudSpaceUploads).toHaveBeenCalledWith({
      object_ids: expect.arrayContaining(['obj-1', 'obj-2']),
    })
    expect(result).toMatchObject({ total: 2, uploaded: 2, skipped: 0, failed: 0 })
  })

  it('does not fall back to proxy on non-retryable direct PUT errors or commit failures', async () => {
    requestUploadPlan.mockImplementation(async (_p, files) => ({
      expires_in: 600,
      files: files.map((f, idx) => ({
        rel: f.rel,
        status: 'upload',
        mode: 'direct',
        object_id: `obj-${idx + 1}`,
        upload_url: `https://s3.example.test/${f.rel}`,
        content_type: 'text/plain',
      })),
    }))
    uploadToPresignedUrl
      .mockRejectedValueOnce(createHttpStatusError(403, 'Forbidden'))
      .mockResolvedValueOnce(undefined)
    commitCloudSpaceUploads.mockRejectedValueOnce(createHttpStatusError(500, 'Commit failed'))

    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([item('denied.txt', 'a'), item('commit-fail.txt', 'b')])

    expect(uploadCloudFile).not.toHaveBeenCalled()
    expect(commitCloudSpaceUploads).toHaveBeenCalledWith({ object_ids: ['obj-2'] })
    expect(result).toMatchObject({ total: 2, uploaded: 0, skipped: 0, failed: 2 })
  })

  it('skips unchanged files and does not reload when nothing was uploaded', async () => {
    requestUploadPlan.mockImplementation(async (_p, files) => ({
      expires_in: 1,
      files: files.map((f) => ({ rel: f.rel, status: 'unchanged' as const })),
    }))
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([item('a'), item('b')])
    expect(uploadToPresignedUrl).not.toHaveBeenCalled()
    expect(result).toMatchObject({ uploaded: 0, skipped: 2, failed: 0 })
    expect(reload).not.toHaveBeenCalled()
  })

  it('splits large selections into plan batches and reloads exactly once', async () => {
    const items = Array.from({ length: 7 }, (_, i) => item(`f${i}.txt`))
    const store = useCloudSpaceStore()
    store.page = 3
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems(items)
    expect(requestUploadPlan.mock.calls.map((c) => c[1].length)).toEqual([3, 3, 1])
    expect(result.uploaded).toBe(7)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(store.page).toBe(1)
  })

  it('never exceeds the PUT concurrency limit', async () => {
    let inFlight = 0
    let peak = 0
    uploadToPresignedUrl.mockImplementation(async () => {
      inFlight++
      peak = Math.max(peak, inFlight)
      await new Promise((r) => setTimeout(r, 5))
      inFlight--
    })
    const { uploadItems } = useFolderUpload(reload)
    await uploadItems(Array.from({ length: 3 }, (_, i) => item(`f${i}`)))
    expect(peak).toBeLessThanOrEqual(UPLOAD_CONCURRENCY)
    expect(peak).toBeGreaterThan(1)
  })

  it('retries a failed PUT once before giving up on direct upload', async () => {
    uploadToPresignedUrl.mockRejectedValueOnce(new Error('503')).mockResolvedValue(undefined)
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([item('a.txt')])
    expect(uploadToPresignedUrl).toHaveBeenCalledTimes(2)
    expect(uploadCloudFile).not.toHaveBeenCalled()
    expect(result.uploaded).toBe(1)
  })

  it('falls back to File Space upload for Chinese folders and filenames without renaming', async () => {
    uploadToPresignedUrl.mockRejectedValue(new Error('cors'))
    useCloudSpaceStore().currentPath = '文档'
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([item('proj/ok-file.txt'), item('proj/名字 with space.txt')])
    expect(uploadCloudFile).toHaveBeenCalledTimes(2)
    expect(uploadCloudFile.mock.calls.map((c) => [c[1], c[2]])).toEqual([
      ['文档/proj', { filename: 'ok-file.txt', onProgress: expect.any(Function) }],
      ['文档/proj', { filename: '名字 with space.txt', onProgress: expect.any(Function) }],
    ])
    expect(result).toMatchObject({ uploaded: 2, failed: 0 })
  })

  it('refuses the File Space fallback when the filename would be renamed or targets .agents', async () => {
    uploadToPresignedUrl.mockRejectedValue(new Error('cors'))
    useCloudSpaceStore().currentPath = ''
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([
      item('proj/..'),
      item('proj/ leading.txt'),
      item('proj/bad\u0000.txt'),
      item('proj/sub\\bad.txt'),
      item('proj/资料".txt'),
      item('.agents/memories/card.md'),
    ])
    expect(uploadCloudFile).not.toHaveBeenCalled()
    expect(result).toMatchObject({ uploaded: 0, failed: 6 })
  })

  it('counts rejected entries as failures', async () => {
    requestUploadPlan.mockImplementation(async (_p, files) => ({
      expires_in: 1,
      files: files.map((f) => ({ rel: f.rel, status: 'rejected' as const, error: 'invalid path' })),
    }))
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([item('x')])
    expect(result).toMatchObject({ uploaded: 0, failed: 1 })
    expect(uploadToPresignedUrl).not.toHaveBeenCalled()
  })

  it('uses File Space upload per file when upload-plan is unavailable', async () => {
    requestUploadPlan.mockRejectedValue(new Error('404'))
    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([item('a.txt'), item('dir/b.txt')])
    expect(uploadCloudFile.mock.calls.map((c) => [c[1], c[2]])).toEqual([
      [undefined, { filename: 'a.txt', onProgress: expect.any(Function) }],
      ['dir', { filename: 'b.txt', onProgress: expect.any(Function) }],
    ])
    expect(result.uploaded).toBe(2)
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('tracks isUploading and ignores empty or overlapping calls', async () => {
    let release!: () => void
    uploadToPresignedUrl.mockImplementation(() => new Promise<void>((r) => (release = r)))
    const { uploadItems, isUploading } = useFolderUpload(reload)
    await uploadItems([])
    expect(requestUploadPlan).not.toHaveBeenCalled()

    const first = uploadItems([item('a')])
    await vi.waitFor(() => expect(uploadToPresignedUrl).toHaveBeenCalled())
    expect(isUploading.value).toBe(true)
    await uploadItems([item('b')])
    expect(requestUploadPlan).toHaveBeenCalledTimes(1)
    release()
    await first
    expect(isUploading.value).toBe(false)
  })

  it('tracks live byte progress during a single large file upload on both direct and granted PUT routes', async () => {
    const sized = (rel: string, bytes: number) => ({
      rel,
      file: new File([new Uint8Array(bytes)], rel, { type: 'application/octet-stream' }),
    })

    for (const mode of ['direct', 'granted'] as const) {
      requestUploadPlan.mockReset().mockImplementation(async (_p, files) => ({
        expires_in: 600,
        files: files.map((f) => ({
          rel: f.rel,
          status: 'upload',
          mode: mode === 'direct' ? 'direct' : 'proxy',
          ...(mode === 'direct' ? { object_id: 'obj-big' } : {}),
          upload_url: `https://storage.test/${f.rel}`,
          content_type: f.content_type || 'application/octet-stream',
        })),
      }))
      let emitBytes!: (loaded: number, total?: number) => void
      let finishPut!: () => void
      uploadToPresignedUrl.mockReset().mockImplementation(async (_url, _file, _ct, options) => {
        emitBytes = (loaded, total) => options?.onProgress?.(loaded, total)
        await new Promise<void>((resolve) => {
          finishPut = resolve
        })
      })

      const { progress, isUploading, uploadItems } = useFolderUpload(reload)
      const total = 10 * 1024 * 1024
      const pending = uploadItems([sized('movie.bin', total)])

      await vi.waitFor(() => expect(uploadToPresignedUrl).toHaveBeenCalled())
      expect(isUploading.value).toBe(true)
      expect(progress).toMatchObject({
        total: 1,
        uploaded: 0,
        loadedBytes: 0,
        totalBytes: total,
      })

      emitBytes(4 * 1024 * 1024, total)
      expect(progress).toMatchObject({
        total: 1,
        uploaded: 0,
        loadedBytes: 4 * 1024 * 1024,
        totalBytes: total,
      })

      finishPut()
      const result = await pending
      expect(result).toMatchObject({
        total: 1,
        uploaded: 1,
        loadedBytes: total,
        totalBytes: total,
      })
    }
  })

  it('tracks multi-file progress by byte size across concurrent uploads', async () => {
    let emitLarge!: (loaded: number, total?: number) => void
    let finishLarge!: () => void
    uploadToPresignedUrl.mockImplementation(async (url, _file, _ct, options) => {
      if (url.endsWith('/large.bin')) {
        emitLarge = (loaded, total) => options?.onProgress?.(loaded, total)
        await new Promise<void>((resolve) => {
          finishLarge = resolve
        })
      }
    })

    const { progress, uploadItems } = useFolderUpload(reload)
    const small = {
      rel: 'small.txt',
      file: new File([new Uint8Array(1024)], 'small.txt', { type: 'text/plain' }),
    }
    const large = {
      rel: 'large.bin',
      file: new File([new Uint8Array(99 * 1024)], 'large.bin', {
        type: 'application/octet-stream',
      }),
    }

    const pending = uploadItems([small, large])
    await vi.waitFor(() => expect(progress.uploaded).toBe(1))
    await vi.waitFor(() => expect(emitLarge).toBeTypeOf('function'))

    expect(progress).toMatchObject({
      total: 2,
      uploaded: 1,
      loadedBytes: 1024,
      totalBytes: 100 * 1024,
    })

    emitLarge(49 * 1024, 99 * 1024)
    expect(progress).toMatchObject({
      total: 2,
      uploaded: 1,
      loadedBytes: 50 * 1024,
      totalBytes: 100 * 1024,
    })

    finishLarge()
    const result = await pending
    expect(result).toMatchObject({
      total: 2,
      uploaded: 2,
      loadedBytes: 100 * 1024,
      totalBytes: 100 * 1024,
    })
  })

  it('resets partial bytes on retry and File Space fallback and scales multipart wire bytes to file size', async () => {
    const fileSize = 1000
    let observedAfterRetryStart = -1
    let observedAfterFallbackStart = -1
    let observedMidFallback = -1
    const { progress, uploadItems } = useFolderUpload(reload)

    uploadToPresignedUrl
      .mockImplementationOnce(async (_url, _file, _ct, options) => {
        options?.onProgress?.(600, fileSize)
        throw new Error('transient network error')
      })
      .mockImplementationOnce(async (_url, _file, _ct, options) => {
        // Record retry start bytes outside catch so assertions cannot be swallowed by fallback.
        observedAfterRetryStart = progress.loadedBytes
        options?.onProgress?.(400, fileSize)
        throw new Error('cors failure')
      })
    uploadCloudFile.mockImplementationOnce(async (_file, _path, options) => {
      observedAfterFallbackStart = progress.loadedBytes
      // Multipart wire total includes ~200B framing overhead.
      options?.onProgress?.(600, 1200)
      observedMidFallback = progress.loadedBytes
      return {}
    })

    const result = await uploadItems([
      { rel: 'plain.bin', file: new File([new Uint8Array(fileSize)], 'plain.bin') },
    ])
    expect(observedAfterRetryStart).toBe(0)
    expect(observedAfterFallbackStart).toBe(0)
    expect(observedMidFallback).toBe(500)
    expect(result).toMatchObject({
      uploaded: 1,
      failed: 0,
      loadedBytes: fileSize,
      totalBytes: fileSize,
    })
  })

  it('counts unchanged bytes as done and excludes rejected or commit-failed bytes from totals', async () => {
    requestUploadPlan.mockImplementationOnce(async () => ({
      expires_in: 600,
      files: [
        { rel: 'same.bin', status: 'unchanged' },
        { rel: 'too-big.bin', status: 'rejected', error: 'file too large' },
        {
          rel: 'bad-commit.bin',
          status: 'upload',
          mode: 'direct',
          object_id: 'obj-bad',
          upload_url: 'https://storage.test/bad-commit.bin',
          content_type: 'application/octet-stream',
        },
        {
          rel: 'good.bin',
          status: 'upload',
          mode: 'direct',
          object_id: 'obj-good',
          upload_url: 'https://storage.test/good.bin',
          content_type: 'application/octet-stream',
        },
      ],
    }))
    commitCloudSpaceUploads.mockImplementation(async ({ object_ids }) => {
      if (object_ids.includes('obj-bad')) throw createHttpStatusError(500, 'commit failed')
      return { files: [] }
    })

    const { uploadItems } = useFolderUpload(reload)
    const result = await uploadItems([
      { rel: 'same.bin', file: new File([new Uint8Array(200)], 'same.bin') },
      { rel: 'too-big.bin', file: new File([new Uint8Array(900)], 'too-big.bin') },
      { rel: 'bad-commit.bin', file: new File([new Uint8Array(500)], 'bad-commit.bin') },
      { rel: 'good.bin', file: new File([new Uint8Array(300)], 'good.bin') },
    ])

    expect(result).toEqual({
      total: 4,
      uploaded: 1,
      skipped: 1,
      failed: 2,
      loadedBytes: 500,
      totalBytes: 500,
    })
  })
})
