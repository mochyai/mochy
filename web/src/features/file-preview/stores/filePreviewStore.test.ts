import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  useFilePreviewStore,
  MAX_BINARY_PREVIEW_BYTES,
  MAX_TEXT_BYTES,
  TEXT_CHUNK_BYTES,
} from './filePreviewStore'
import type { PreviewFile } from '../types'
import {
  fetchCloudDownloadTarget,
  fetchCloudEntryMeta,
  fetchPreviewBlob,
  fetchPreviewRange,
  invalidateCloudPreviewUrl,
  loadPdfPreview,
  saveCloudPreviewContent,
} from '../api/filePreviewApi'
import { hostUi } from '@/shared/services/hostUi'
import { ApiClientError } from '@/shared/api/errors'

const hostApi = vi.hoisted(() => ({ saveOnHost: vi.fn(), openOnHost: vi.fn(), getHostUi: vi.fn() }))
vi.mock('@/shared/api/hostUiApi', () => hostApi)

vi.mock('../api/filePreviewApi', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api/filePreviewApi')>()
  return {
    ...actual,
    fetchPreviewRange: vi.fn(),
    fetchPreviewBlob: vi.fn(),
    fetchCloudDownloadTarget: vi.fn(),
    fetchCloudEntryMeta: vi.fn(),
    invalidateCloudPreviewUrl: vi.fn(),
    loadPdfPreview: vi.fn(),
    saveCloudPreviewContent: vi.fn(),
  }
})

const textFile = (size: number): PreviewFile => ({
  source: 'cloud-space',
  id: 'file-1',
  name: 'notes.txt',
  path: 'notes.txt',
  size,
  contentType: 'text/plain',
  previewKind: 'text',
  previewable: true,
})

describe('file preview store', () => {
  beforeEach(() => {
    vi.mocked(fetchPreviewRange).mockReset()
    vi.mocked(fetchPreviewBlob).mockReset()
    vi.mocked(fetchCloudDownloadTarget).mockReset()
    vi.mocked(fetchCloudEntryMeta).mockReset()
    vi.mocked(invalidateCloudPreviewUrl).mockReset()
    vi.mocked(loadPdfPreview).mockReset()
    vi.mocked(saveCloudPreviewContent).mockReset()
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      value: vi.fn(() => 'blob:test'),
    })
    Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() })
  })

  it('opens an empty text file without sending an invalid Range request', async () => {
    const store = useFilePreviewStore()
    await store.open(textFile(0))

    expect(invalidateCloudPreviewUrl).toHaveBeenCalledWith('file-1')
    expect(fetchPreviewRange).not.toHaveBeenCalled()
    expect(store.text).toBe('')
    expect(store.encoding).toBe('utf-8')
    expect(store.errorMessage).toBe('')
  })

  it('loads text in 256 KiB ranges and stops at the 2 MiB preview limit', async () => {
    vi.mocked(fetchPreviewRange).mockImplementation(async (_file, start, end) => ({
      bytes: new Uint8Array(end - start + 1).fill(97),
      contentType: 'text/plain',
      start,
      end,
      total: MAX_TEXT_BYTES + TEXT_CHUNK_BYTES,
    }))
    const store = useFilePreviewStore()
    await store.open(textFile(MAX_TEXT_BYTES + TEXT_CHUNK_BYTES))
    expect(fetchPreviewRange).toHaveBeenCalledWith(
      expect.anything(),
      0,
      TEXT_CHUNK_BYTES - 1,
      expect.any(AbortSignal)
    )

    while (store.hasMore) await store.loadMore()

    expect(store.loadedBytes).toBe(MAX_TEXT_BYTES)
    expect(store.isTruncated).toBe(true)
    expect(fetchPreviewRange).toHaveBeenCalledTimes(MAX_TEXT_BYTES / TEXT_CHUNK_BYTES)
  })

  it('keeps UTF-8 decoding intact when a large Chinese text file is truncated mid-rune at the 2 MiB preview cap', async () => {
    const pattern = new TextEncoder().encode('中文测试')
    const total = MAX_TEXT_BYTES + 100
    vi.mocked(fetchPreviewRange).mockImplementation(async (_file, start, end) => {
      const length = end - start + 1
      const chunk = new Uint8Array(length)
      for (let i = 0; i < length; i++) {
        chunk[i] = pattern[(start + i) % pattern.byteLength] as number
      }
      return {
        bytes: chunk,
        contentType: 'text/plain; charset=utf-8',
        start,
        end,
        total,
      }
    })
    const store = useFilePreviewStore()
    await store.open(textFile(total))
    while (store.hasMore) await store.loadMore()

    expect(store.loadedBytes).toBe(MAX_TEXT_BYTES)
    expect(store.isTruncated).toBe(true)
    expect(store.errorCode).toBe('')
    expect(store.encoding).toBe('utf-8')
    expect(store.text.startsWith('中文测试')).toBe(true)
  })

  it('names text in an encoding it cannot decode, keeping nothing of it', async () => {
    vi.mocked(fetchPreviewRange).mockResolvedValue({
      bytes: new Uint8Array([0xff]),
      contentType: 'text/plain',
      start: 0,
      end: 0,
      total: 1,
    })
    const store = useFilePreviewStore()
    await store.open(textFile(1))

    expect(store.errorCode).toBe('unsupported_text_encoding')
    expect(store.errorMessage).toBe('This text encoding is not supported.')
    expect(store.text).toBe('')
    expect(store.loadedBytes).toBe(0)
  })

  it('releases an image Blob URL when switching files or closing', async () => {
    vi.mocked(fetchPreviewBlob).mockResolvedValue(new Blob(['image'], { type: 'image/png' }))
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(5),
      name: 'image.png',
      contentType: 'image/png',
      previewKind: 'image',
    })
    expect(store.blobUrl).toBe('blob:test')

    await store.open(textFile(0))
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:test')
    store.close()
    expect(store.currentFile).toBeNull()
  })

  it('uses the stream URL when loadPdfPreview returns a Range-capable stream', async () => {
    vi.mocked(loadPdfPreview).mockResolvedValue({
      kind: 'stream',
      total: 1024,
      url: '/protected.pdf',
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(1024),
      name: 'report.pdf',
      contentType: 'application/pdf',
      previewKind: 'pdf',
    })

    expect(loadPdfPreview).toHaveBeenCalledWith(
      expect.objectContaining({ previewKind: 'pdf' }),
      MAX_BINARY_PREVIEW_BYTES,
      expect.any(AbortSignal)
    )
    expect(store.contentUrl).toBe('/protected.pdf')
    expect(store.blobUrl).toBe('')
    store.close()
    expect(store.contentUrl).toBe('')
  })

  it('creates and revokes a blob URL when loadPdfPreview returns a direct Blob', async () => {
    vi.mocked(loadPdfPreview).mockResolvedValue({
      kind: 'blob',
      blob: new Blob(['%PDF-1.7'], { type: 'application/pdf' }),
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(1024),
      name: 'report.pdf',
      contentType: 'application/pdf',
      previewKind: 'pdf',
    })

    expect(store.blobUrl).toBe('blob:test')
    expect(store.contentUrl).toBe('blob:test')
    expect(store.loadedBytes).toBe(8)
    expect(store.totalBytes).toBe(8)

    store.close()
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:test')
    expect(store.blobUrl).toBe('')
    expect(store.contentUrl).toBe('')
  })

  it('refuses a container binary over the preview limit without fetching it', async () => {
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(MAX_BINARY_PREVIEW_BYTES + 1),
      source: 'container',
      containerId: 'c-1',
      name: 'big.png',
      contentType: 'image/png',
      previewKind: 'image',
    })

    expect(fetchPreviewBlob).not.toHaveBeenCalled()
    expect(store.errorCode).toBe('preview_too_large')
    expect(store.errorMessage).toBe('This file is too large to preview.')
  })

  it('does not expose a PDF URL when PDF preview loading fails', async () => {
    vi.mocked(loadPdfPreview).mockRejectedValue(
      new ApiClientError({
        kind: 'forbidden',
        status: 403,
        code: 'forbidden',
        message: 'access denied',
      })
    )
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(1024),
      name: 'private.pdf',
      contentType: 'application/pdf',
      previewKind: 'pdf',
    })

    expect(store.contentUrl).toBe('')
    expect(store.errorCode).toBe('forbidden')
    expect(store.errorMessage).toBe('access denied')
  })

  it("has the server keep a downloaded file in its host's downloads folder", async () => {
    const blob = new Blob(['data'], { type: 'text/plain' })
    vi.mocked(fetchPreviewBlob).mockResolvedValue(blob)
    hostApi.saveOnHost.mockReset().mockResolvedValue(undefined)
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const store = useFilePreviewStore()
    store.currentFile = { ...textFile(4), source: 'container', containerId: 'c-1' }
    hostUi.available = true
    try {
      await store.download()
      expect(hostApi.saveOnHost).toHaveBeenCalledWith('notes.txt', blob)
      expect(click).not.toHaveBeenCalled()
      hostApi.saveOnHost.mockRejectedValueOnce(new Error('disk full'))
      await expect(store.download()).rejects.toThrow('disk full')
    } finally {
      hostUi.available = false
    }
    await store.download()
    expect(click).toHaveBeenCalledOnce()
    expect(hostApi.saveOnHost).toHaveBeenCalledTimes(2)
    click.mockRestore()
  })

  it('downloads a cloud file directly when signed URL is direct and falls back to content stream on proxy', async () => {
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const store = useFilePreviewStore()
    store.currentFile = { ...textFile(100_000_000), id: 'file/1' }
    try {
      vi.mocked(fetchCloudDownloadTarget).mockResolvedValueOnce({
        url: 'https://storage.example.test/bucket/file-1?sig=1',
        mode: 'direct',
        expiresIn: 300,
      })
      await store.download()
      expect(fetchPreviewBlob).not.toHaveBeenCalled()
      expect(fetchCloudDownloadTarget).toHaveBeenCalledTimes(1)
      expect(click).toHaveBeenCalledTimes(1)
      const directLink = click.mock.instances[0] as unknown as HTMLAnchorElement
      expect(directLink.href).toBe('https://storage.example.test/bucket/file-1?sig=1')
      expect(directLink.download).toBe('notes.txt')

      vi.mocked(fetchCloudDownloadTarget).mockResolvedValueOnce({
        url: 'http://localhost/api/blob/file-1?sig=1',
        mode: 'proxy',
        expiresIn: 300,
      })
      await store.download()
      expect(click).toHaveBeenCalledTimes(2)
      const fallbackLink = click.mock.instances[1] as unknown as HTMLAnchorElement
      expect(fallbackLink.href).toContain('/api/cloud-space/files/file%2F1/content?download=1')
    } finally {
      click.mockRestore()
    }
  })

  it("hands a cloud-space file's signed URL to the host's browser", async () => {
    vi.mocked(fetchCloudDownloadTarget).mockResolvedValue({
      url: 'http://127.0.0.1:2000/blob/f?sig=1',
      mode: 'proxy',
      expiresIn: 60,
    })
    hostApi.openOnHost.mockReset().mockResolvedValue(undefined)
    hostApi.saveOnHost.mockReset()
    const store = useFilePreviewStore()
    store.currentFile = textFile(4)
    hostUi.available = true
    try {
      await store.download()
    } finally {
      hostUi.available = false
    }
    expect(hostApi.openOnHost).toHaveBeenCalledWith('http://127.0.0.1:2000/blob/f?sig=1')
    expect(fetchPreviewBlob).not.toHaveBeenCalled()
    expect(hostApi.saveOnHost).not.toHaveBeenCalled()
  })

  it('fetches real bytes instead of opening an empty editor when file size is unknown', async () => {
    const content = new TextEncoder().encode('real body')
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: content,
      contentType: 'text/plain',
      start: 0,
      end: content.byteLength - 1,
      total: content.byteLength,
      entryToken: 'tok-real',
    })
    const store = useFilePreviewStore()
    await store.open(textFile(-1))

    expect(fetchPreviewRange).toHaveBeenCalledTimes(1)
    expect(store.text).toBe('real body')
    expect(store.currentFile?.size).toBe(content.byteLength)
    expect(store.canEdit).toBe(true)
  })

  it('confirms genuine 0-byte cloud file on 416 when size was unknown and reloads if stale size 0 grew', async () => {
    vi.mocked(fetchPreviewRange).mockRejectedValueOnce(
      new ApiClientError({
        kind: 'http',
        status: 416,
        code: 'range_not_satisfiable',
        message: 'range not satisfiable',
      })
    )
    vi.mocked(fetchCloudEntryMeta).mockResolvedValueOnce({ size: 0, entryToken: 'tok-empty' })
    const store = useFilePreviewStore()
    await store.open(textFile(-1))
    expect(store.text).toBe('')
    expect(store.currentFile?.size).toBe(0)
    expect(store.canEdit).toBe(true)

    // Stale size 0 where server actually holds non-empty content must fetch bytes instead of editing blank.
    const grown = new TextEncoder().encode('non-empty')
    vi.mocked(fetchCloudEntryMeta).mockResolvedValueOnce({
      size: grown.byteLength,
      entryToken: 'tok-grown',
    })
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: grown,
      contentType: 'text/plain',
      start: 0,
      end: grown.byteLength - 1,
      total: grown.byteLength,
      entryToken: 'tok-grown',
    })
    await store.open(textFile(0))
    expect(fetchPreviewRange).toHaveBeenCalledTimes(2)
    expect(store.text).toBe('non-empty')
  })

  it('supports online CAS editing (start, cancel, save, 409 conflict, error), reload, and blocks protected .agents paths', async () => {
    const initial = new TextEncoder().encode('hello')
    vi.mocked(fetchPreviewRange).mockResolvedValue({
      bytes: initial,
      contentType: 'text/markdown',
      start: 0,
      end: initial.byteLength - 1,
      total: initial.byteLength,
      entryToken: 'tok-1',
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(initial.byteLength),
      name: 'doc.md',
      path: 'Documents/doc.md',
      previewKind: 'markdown',
    })
    expect(store.canEdit).toBe(true)

    store.startEdit()
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('hello')
    store.draftText = 'draft canceled'
    store.cancelEdit()
    expect(store.isEditing).toBe(false)
    expect(store.draftText).toBe('')

    store.startEdit()
    store.draftText = 'saved v2'
    vi.mocked(saveCloudPreviewContent).mockResolvedValueOnce({
      id: 'file-1',
      entry_token: 'tok-2',
      version: 2,
      size: 8,
      content_type: 'text/markdown',
    })
    await expect(store.saveEdit()).resolves.toBe(true)
    expect(store.isEditing).toBe(false)
    expect(store.text).toBe('saved v2')
    expect(store.entryToken).toBe('tok-2')
    expect(store.currentFile?.version).toBe(2)

    // 409 version conflict preserves draftText and flags conflictDetected.
    store.startEdit()
    store.draftText = 'local edit'
    vi.mocked(saveCloudPreviewContent).mockRejectedValueOnce(
      new ApiClientError({
        kind: 'http',
        status: 409,
        code: 'version_conflict',
        message: 'conflict',
      })
    )
    await expect(store.saveEdit()).resolves.toBe(false)
    expect(store.conflictDetected).toBe(true)
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('local edit')

    // Generic save error surfaces message and keeps editing open.
    vi.mocked(saveCloudPreviewContent).mockRejectedValueOnce(new Error('disk full'))
    await expect(store.saveEdit()).resolves.toBe(false)
    expect(store.conflictDetected).toBe(false)
    expect(store.saveError).toBe('disk full')

    // Reload after 409 conflict when latest file on server was truncated to 0 bytes recovers cleanly.
    vi.mocked(fetchPreviewRange).mockRejectedValueOnce(
      new ApiClientError({
        kind: 'http',
        status: 416,
        code: 'range_not_satisfiable',
        message: 'range not satisfiable',
      })
    )
    vi.mocked(fetchCloudEntryMeta).mockResolvedValueOnce({ size: 0, entryToken: 'tok-zero' })
    await store.reload()
    expect(invalidateCloudPreviewUrl).toHaveBeenCalledWith('file-1')
    expect(store.isEditing).toBe(false)
    expect(store.text).toBe('')
    expect(store.currentFile?.size).toBe(0)
    expect(store.entryToken).toBe('tok-zero')
    expect(store.canEdit).toBe(true)

    // Protected .agents path is strictly read-only.
    await store.open({
      ...textFile(initial.byteLength),
      path: '.agents/memory.md',
      previewKind: 'markdown',
    })
    expect(store.canEdit).toBe(false)
  })

  it('prefers fresh content X-Entry-Token over stale list entryToken on initial load while still catching mid-load drift', async () => {
    const chunkBytes = new TextEncoder().encode('fresh content')
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: chunkBytes,
      contentType: 'text/plain',
      start: 0,
      end: chunkBytes.byteLength - 1,
      total: chunkBytes.byteLength,
      entryToken: 'tok-fresh-content',
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(chunkBytes.byteLength),
      entryToken: 'tok-stale-list',
    })

    expect(store.entryToken).toBe('tok-fresh-content')
    expect(store.currentFile?.entryToken).toBe('tok-fresh-content')

    store.startEdit()
    store.draftText = 'edited content'
    vi.mocked(saveCloudPreviewContent).mockResolvedValueOnce({
      id: 'file-1',
      entry_token: 'tok-saved',
      version: 3,
      size: 14,
      content_type: 'text/plain',
    })
    await expect(store.saveEdit()).resolves.toBe(true)
    expect(saveCloudPreviewContent).toHaveBeenCalledWith(
      'file-1',
      'edited content',
      'tok-fresh-content'
    )

    // Multi-chunk load still rejects if a subsequent chunk (start > 0) returns a different token.
    vi.mocked(fetchPreviewRange)
      .mockResolvedValueOnce({
        bytes: new Uint8Array(TEXT_CHUNK_BYTES).fill(97),
        contentType: 'text/plain',
        start: 0,
        end: TEXT_CHUNK_BYTES - 1,
        total: TEXT_CHUNK_BYTES * 2,
        entryToken: 'tok-chunk-1',
      })
      .mockResolvedValueOnce({
        bytes: new Uint8Array(TEXT_CHUNK_BYTES).fill(98),
        contentType: 'text/plain',
        start: TEXT_CHUNK_BYTES,
        end: TEXT_CHUNK_BYTES * 2 - 1,
        total: TEXT_CHUNK_BYTES * 2,
        entryToken: 'tok-chunk-2',
      })
    await store.open({
      ...textFile(TEXT_CHUNK_BYTES * 2),
      entryToken: 'tok-stale-list-2',
    })
    expect(store.entryToken).toBe('tok-chunk-1')
    await store.loadMore()
    expect(store.errorCode).toBe('file_changed_during_load')
  })
})
