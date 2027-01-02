import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  useFilePreviewStore,
  DIRECT_PREVIEW_THRESHOLD_BYTES,
  MAX_BINARY_PREVIEW_BYTES,
  MAX_TEXT_BYTES,
  TEXT_CHUNK_BYTES,
} from './filePreviewStore'
import type { PreviewFile } from '../types'
import {
  buildPreviewContentUrl,
  fetchBoundedPreviewBlob,
  fetchCloudDownloadTarget,
  fetchCloudEntryMeta,
  fetchPreviewBlob,
  fetchPreviewRange,
  loadImagePreview,
  loadPdfPreview,
  saveCloudPreviewContent,
} from '../api/filePreviewApi'
import { hostUi } from '@/shared/services/hostUi'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { ApiClientError } from '@/shared/api/errors'

const hostApi = vi.hoisted(() => ({ saveOnHost: vi.fn(), openOnHost: vi.fn(), getHostUi: vi.fn() }))
vi.mock('@/shared/api/hostUiApi', () => hostApi)

vi.mock('../api/filePreviewApi', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api/filePreviewApi')>()
  return {
    ...actual,
    fetchPreviewRange: vi.fn(),
    fetchPreviewBlob: vi.fn(),
    fetchBoundedPreviewBlob: vi.fn(),
    fetchCloudDownloadTarget: vi.fn(),
    fetchCloudEntryMeta: vi.fn(),
    loadImagePreview: vi.fn(),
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
    vi.mocked(fetchBoundedPreviewBlob).mockReset()
    vi.mocked(fetchCloudDownloadTarget).mockReset()
    vi.mocked(fetchCloudEntryMeta).mockReset()
    vi.mocked(loadImagePreview).mockReset()
    vi.mocked(loadPdfPreview).mockReset()
    vi.mocked(saveCloudPreviewContent).mockReset()
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      value: vi.fn(() => 'blob:test'),
    })
    Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() })
  })

  afterEach(() => {
    for (const link of document.head.querySelectorAll('link[rel="preconnect"]')) {
      link.remove()
    }
  })

  it('opens an empty text file without sending an invalid Range request', async () => {
    const store = useFilePreviewStore()
    await store.open(textFile(0))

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
    expect(store.errorMessage).toBe('不支持该文本编码，无法在线预览。')
    expect(store.text).toBe('')
    expect(store.loadedBytes).toBe(0)
  })

  it('loads cloud images via loadImagePreview, preconnects blobPublicOrigin, and releases the Blob URL when switching files or closing', async () => {
    const capabilities = useCapabilitiesStore()
    capabilities.blobPublicOrigin = 'https://storage.example.com'
    capabilities.blobPublicUrl = true
    vi.mocked(loadImagePreview).mockResolvedValue({
      kind: 'blob',
      blob: new Blob(['image'], { type: 'image/png' }),
      total: 5,
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(5),
      name: 'image.png',
      contentType: 'image/png',
      previewKind: 'image',
    })
    expect(loadImagePreview).toHaveBeenCalledWith(
      expect.objectContaining({ previewKind: 'image' }),
      {
        allowDirect: true,
        maxBlobBytes: MAX_BINARY_PREVIEW_BYTES,
        signal: expect.any(AbortSignal),
      }
    )
    expect(fetchPreviewBlob).not.toHaveBeenCalled()
    expect(store.blobUrl).toBe('blob:test')
    expect(document.head.querySelector('link[rel="preconnect"]')?.getAttribute('href')).toBe(
      'https://storage.example.com'
    )

    await store.open(textFile(0))
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:test')
    store.close()
    expect(store.currentFile).toBeNull()
  })

  it('switches large direct image @error to /content stream after 1-byte probe without JS buffering and recovers small direct errors via bounded blob', async () => {
    const capabilities = useCapabilitiesStore()
    capabilities.blobPublicUrl = true
    const hugeTotal = DIRECT_PREVIEW_THRESHOLD_BYTES + 2048
    const staleFile: PreviewFile = {
      ...textFile(1024),
      id: 'img-stale',
      name: 'huge.png',
      contentType: 'image/png',
      previewKind: 'image',
    }
    vi.mocked(loadImagePreview).mockResolvedValueOnce({
      kind: 'direct',
      url: 'https://storage.example.com/bucket/huge.png?sig=1',
      total: hugeTotal,
    })

    const store = useFilePreviewStore()
    await store.open(staleFile)
    expect(store.currentFile?.size).toBe(hugeTotal)
    expect(store.totalBytes).toBe(hugeTotal)
    expect(store.contentUrl).toBe('https://storage.example.com/bucket/huge.png?sig=1')
    expect(store.blobUrl).toBe('')
    expect(store.isLoading).toBe(false)

    // Direct <img> @error probes 1 byte on /content: for >2 MiB cookie-auth images, switches to stream URL with 0 blob reads.
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: new Uint8Array([0x89]),
      contentType: 'image/png',
      start: 0,
      end: 0,
      total: hugeTotal,
    })
    await store.handleImageError()
    expect(fetchPreviewRange).toHaveBeenCalledWith(staleFile, 0, 0, expect.any(AbortSignal))
    expect(fetchBoundedPreviewBlob).not.toHaveBeenCalled()
    expect(fetchPreviewBlob).not.toHaveBeenCalled()
    expect(store.contentUrl).toBe(buildPreviewContentUrl(staleFile))
    expect(store.blobUrl).toBe('')

    // If the streamed URL also fails <img> decoding, fail cleanly without looping.
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: new Uint8Array([0x89]),
      contentType: 'image/png',
      start: 0,
      end: 0,
      total: hugeTotal,
    })
    await store.handleImageError()
    expect(store.contentUrl).toBe('')
    expect(store.errorCode).toBe('preview_failed')

    // Small direct image @error recovers via fetchBoundedPreviewBlob after 1-byte probe.
    vi.mocked(loadImagePreview).mockResolvedValueOnce({
      kind: 'direct',
      url: 'https://storage.example.com/bucket/small.png?sig=1',
    })
    await store.open({
      ...staleFile,
      id: 'img-small-direct',
      size: -1,
    })
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: new Uint8Array([0x89]),
      contentType: 'image/png',
      start: 0,
      end: 0,
      total: 1024,
    })
    vi.mocked(fetchBoundedPreviewBlob).mockResolvedValueOnce({
      blob: new Blob(['recovered'], { type: 'image/png' }),
      total: 1024,
      head: new Uint8Array([0x89]),
    })
    await store.handleImageError()
    expect(fetchBoundedPreviewBlob).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'img-small-direct' }),
      MAX_BINARY_PREVIEW_BYTES,
      expect.any(AbortSignal)
    )
    expect(store.blobUrl).toBe('blob:test')
    expect(store.contentUrl).toBe('')
  })

  it('passes allowDirect=false when blobPublicUrl is null or false, renders stream results, and surfaces 403 from 1-byte probe without buffering', async () => {
    const capabilities = useCapabilitiesStore()
    capabilities.blobPublicUrl = null
    const bigFile: PreviewFile = {
      ...textFile(DIRECT_PREVIEW_THRESHOLD_BYTES + 100),
      id: 'img-local-big',
      name: 'big.png',
      contentType: 'image/png',
      previewKind: 'image',
    }
    vi.mocked(loadImagePreview).mockResolvedValueOnce({
      kind: 'stream',
      url: buildPreviewContentUrl(bigFile),
    })
    const store = useFilePreviewStore()
    await store.open(bigFile)
    expect(loadImagePreview).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'img-local-big' }),
      {
        allowDirect: false,
        maxBlobBytes: MAX_BINARY_PREVIEW_BYTES,
        signal: expect.any(AbortSignal),
      }
    )
    expect(store.contentUrl).toBe(buildPreviewContentUrl(bigFile))
    expect(store.blobUrl).toBe('')

    // Unknown-size image with blobPublicUrl=true uses direct URL, then surfaces 403 from 1-byte probe with 0 blob buffering.
    capabilities.blobPublicUrl = true
    vi.mocked(loadImagePreview).mockResolvedValueOnce({
      kind: 'direct',
      url: 'https://storage.example.com/bucket/revoked.png?sig=1',
    })
    await store.open({
      ...textFile(-1),
      id: 'img-revoked',
      name: 'revoked.png',
      contentType: 'image/png',
      previewKind: 'image',
    })
    expect(store.contentUrl).toBe('https://storage.example.com/bucket/revoked.png?sig=1')

    vi.mocked(fetchPreviewRange).mockRejectedValueOnce(
      new ApiClientError({ kind: 'forbidden', status: 403, code: 'forbidden', message: 'denied' })
    )
    await store.handleImageError()
    expect(fetchBoundedPreviewBlob).not.toHaveBeenCalled()
    expect(fetchPreviewBlob).not.toHaveBeenCalled()
    expect(store.contentUrl).toBe('')
    expect(store.errorCode).toBe('forbidden')
    expect(store.errorMessage).toBe('没有权限执行此操作')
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
    expect(store.errorMessage).toBe('文件过大，无法在线预览。')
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
    expect(store.errorMessage).toBe('没有权限执行此操作')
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

  it('streams a cloud download in the browser without signing or building a Blob', async () => {
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const store = useFilePreviewStore()
    store.currentFile = { ...textFile(100_000_000), id: 'file/1' }
    try {
      const pending = store.download()
      expect(click).toHaveBeenCalledTimes(1)
      await pending
      expect(fetchPreviewBlob).not.toHaveBeenCalled()
      expect(fetchCloudDownloadTarget).not.toHaveBeenCalled()
      const link = click.mock.instances[0] as unknown as HTMLAnchorElement
      expect(link.href).toContain('/api/cloud-space/files/file%2F1/download')
      expect(link.download).toBe('notes.txt')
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

  it('tracks entryFileId from X-File-Id and metadata and passes expected_file_id on save', async () => {
    const body = new TextEncoder().encode('initial')
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'tok-1',
      fileId: 'f_from_header',
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(body.byteLength),
      id: 'path-b64-id',
      path: 'Documents/notes.txt',
    })

    expect(store.entryFileId).toBe('f_from_header')
    expect(store.currentFile?.fileId).toBe('f_from_header')

    store.startEdit()
    store.draftText = 'edited'
    vi.mocked(saveCloudPreviewContent).mockResolvedValueOnce({
      id: 'path-b64-id',
      file_id: 'f_from_header',
      entry_token: 'tok-2',
      version: 2,
      size: 6,
      content_type: 'text/plain',
    })
    await expect(store.saveEdit()).resolves.toBe(true)
    expect(saveCloudPreviewContent).toHaveBeenCalledWith(
      'path-b64-id',
      'edited',
      'tok-1',
      'f_from_header'
    )

    // Reload clears stale path-addressed fileId and picks up replaced file's fileId.
    const replaced = new TextEncoder().encode('replaced')
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: replaced,
      contentType: 'text/plain',
      start: 0,
      end: replaced.byteLength - 1,
      total: replaced.byteLength,
      entryToken: 'tok-3',
      fileId: 'f_replaced',
    })
    await store.reload()
    expect(store.entryFileId).toBe('f_replaced')
    expect(store.currentFile?.fileId).toBe('f_replaced')

    // Empty file metadata probe populates entryFileId as well.
    vi.mocked(fetchCloudEntryMeta).mockResolvedValueOnce({
      size: 0,
      entryToken: 'tok-empty',
      fileId: 'f_empty',
    })
    await store.open({ ...textFile(0), id: 'empty-path-id' })
    expect(store.entryFileId).toBe('f_empty')
    expect(store.currentFile?.fileId).toBe('f_empty')

    // f_-prefixed id seeds entryFileId directly and close clears it.
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'tok-direct',
    })
    await store.open({ ...textFile(body.byteLength), id: 'f_direct_1' })
    expect(store.entryFileId).toBe('f_direct_1')

    store.close()
    expect(store.entryFileId).toBe('')
  })

  it('syncs single-file move metadata without interrupting an active edit session', async () => {
    const body = new TextEncoder().encode('hello')
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: body,
      contentType: 'text/markdown',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'obj_100:1',
      fileId: 'f_100',
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(body.byteLength),
      id: 'f_100',
      fileId: 'f_100',
      name: 'notes.md',
      path: 'Documents/notes.md',
      previewKind: 'markdown',
    })
    store.startEdit()
    store.draftText = 'unsaved edits'

    store.syncMovedCloudEntry(
      { id: 'entry-old', fileId: 'f_100', path: 'Documents/notes.md' },
      {
        id: 'entry-new',
        fileId: 'f_100',
        entryToken: 'obj_100:2',
        version: 2,
        name: 'renamed.md',
        path: 'Archive/renamed.md',
      }
    )

    expect(store.currentFile).toMatchObject({
      id: 'f_100',
      fileId: 'f_100',
      name: 'renamed.md',
      path: 'Archive/renamed.md',
      entryToken: 'obj_100:2',
      version: 2,
    })
    expect(store.entryToken).toBe('obj_100:2')
    expect(store.entryFileId).toBe('f_100')
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('unsaved edits')

    // Path-addressed preview updates its id to moved.id while preserving active edit state.
    store.cancelEdit()
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'obj_200:1',
      fileId: 'f_200',
    })
    await store.open({
      ...textFile(body.byteLength),
      id: 'b64_old',
      name: 'old.txt',
      path: 'Docs/old.txt',
    })
    store.startEdit()
    store.draftText = 'path-addressed draft'

    store.syncMovedCloudEntry(
      { id: 'b64_old', fileId: 'f_200', path: 'Docs/old.txt' },
      {
        id: 'b64_new',
        fileId: 'f_200',
        entryToken: 'obj_200:3',
        version: 3,
        name: 'new.txt',
        path: 'Archive/new.txt',
      }
    )

    expect(store.currentFile).toMatchObject({
      id: 'b64_new',
      fileId: 'f_200',
      name: 'new.txt',
      path: 'Archive/new.txt',
      entryToken: 'obj_200:3',
      version: 3,
    })
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('path-addressed draft')
  })

  it('syncs folder moves asynchronously for f_-prefixed and path-addressed previews while ignoring stale responses', async () => {
    const body = new TextEncoder().encode('folder file')
    vi.mocked(fetchPreviewRange).mockResolvedValue({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'obj_folder:1',
      fileId: 'f_folder_1',
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(body.byteLength),
      id: 'f_folder_1',
      fileId: 'f_folder_1',
      name: 'inside.txt',
      path: 'Docs/Sub/inside.txt',
    })
    store.startEdit()
    store.draftText = 'editing inside moved folder'

    vi.mocked(fetchCloudEntryMeta).mockResolvedValueOnce({
      fileId: 'f_folder_1',
      entryToken: 'obj_folder:4',
      version: 4,
    })

    const syncPromise = store.syncMovedCloudFolder('Docs', 'Archive/Docs')
    expect(store.currentFile?.path).toBe('Archive/Docs/Sub/inside.txt')
    expect(store.entryToken).toBe('obj_folder:1')
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('editing inside moved folder')

    await syncPromise
    expect(fetchCloudEntryMeta).toHaveBeenCalledWith('f_folder_1')
    expect(store.entryToken).toBe('obj_folder:4')
    expect(store.currentFile?.version).toBe(4)
    expect(store.isEditing).toBe(true)

    // Path-addressed preview uses resolver callback and ignores stale responses after file switch.
    store.cancelEdit()
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'obj_inside:1',
    })
    await store.open({
      ...textFile(body.byteLength),
      id: 'b64_inside',
      name: 'inside.txt',
      path: 'Docs/inside.txt',
    })
    const resolvePath = vi.fn().mockResolvedValueOnce({
      id: 'b64_moved_inside',
      fileId: 'f_resolved_2',
      entryToken: 'obj_inside:5',
      version: 5,
      name: 'inside.txt',
      path: 'Projects/Docs/inside.txt',
    })
    await store.syncMovedCloudFolder('Docs', 'Projects/Docs', resolvePath)
    expect(resolvePath).toHaveBeenCalledWith('Projects/Docs/inside.txt')
    expect(store.currentFile).toMatchObject({
      id: 'b64_moved_inside',
      fileId: 'f_resolved_2',
      entryToken: 'obj_inside:5',
      version: 5,
    })

    // Stale async response arriving after switching to another file must be dropped.
    let releaseStale!: (meta: { entryToken: string; version: number; fileId?: string }) => void
    vi.mocked(fetchCloudEntryMeta).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          releaseStale = resolve
        })
    )
    vi.mocked(fetchPreviewRange)
      .mockResolvedValueOnce({
        bytes: body,
        contentType: 'text/plain',
        start: 0,
        end: body.byteLength - 1,
        total: body.byteLength,
        entryToken: 'obj_stale:1',
        fileId: 'f_stale_1',
      })
      .mockResolvedValueOnce({
        bytes: body,
        contentType: 'text/plain',
        start: 0,
        end: body.byteLength - 1,
        total: body.byteLength,
        entryToken: 'obj_other:1',
        fileId: 'f_other_2',
      })
    await store.open({
      ...textFile(body.byteLength),
      id: 'f_stale_1',
      fileId: 'f_stale_1',
      name: 'a.txt',
      path: 'Old/a.txt',
    })
    const staleSync = store.syncMovedCloudFolder('Old', 'New')
    await store.open({
      ...textFile(body.byteLength),
      id: 'f_other_2',
      fileId: 'f_other_2',
      name: 'other.txt',
      path: 'Other/other.txt',
    })
    releaseStale({ entryToken: 'obj_stale:99', version: 99, fileId: 'f_stale_1' })
    await staleSync
    expect(store.currentFile?.id).toBe('f_other_2')
    expect(store.entryFileId).toBe('f_other_2')
    expect(store.entryToken).toBe('obj_other:1')
  })

  it('prevents move sync from bypassing version conflict, hijacking recreated same-path files, or dropping in-flight initial loads', async () => {
    const body = new TextEncoder().encode('original content')
    vi.mocked(fetchPreviewRange).mockResolvedValueOnce({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'obj_orig:1',
      fileId: 'f_orig',
    })
    const store = useFilePreviewStore()
    await store.open({
      ...textFile(body.byteLength),
      id: 'f_orig',
      fileId: 'f_orig',
      name: 'doc.txt',
      path: 'Docs/doc.txt',
    })
    store.startEdit()
    store.draftText = 'user A edit'

    // 1. Concurrent edit changed object ID (obj_orig -> obj_other) before move: keep obj_orig:1 so save hits 409.
    store.syncMovedCloudEntry(
      { id: 'entry-1', fileId: 'f_orig', path: 'Docs/doc.txt' },
      {
        id: 'entry-2',
        fileId: 'f_orig',
        entryToken: 'obj_other:3',
        version: 3,
        name: 'doc-renamed.txt',
        path: 'Docs/doc-renamed.txt',
      }
    )
    expect(store.currentFile?.path).toBe('Docs/doc-renamed.txt')
    expect(store.entryToken).toBe('obj_orig:1')
    expect(store.currentFile?.entryToken).toBe('obj_orig:1')

    // 2. Different fileId at the same path must not match isSamePreviewTarget or syncMovedCloudEntry.
    expect(
      store.isSamePreviewTarget({
        ...textFile(body.byteLength),
        id: 'f_recreated',
        fileId: 'f_recreated',
        name: 'doc-renamed.txt',
        path: 'Docs/doc-renamed.txt',
      })
    ).toBe(false)
    store.syncMovedCloudEntry(
      { id: 'entry-new', fileId: 'f_recreated', path: 'Docs/doc-renamed.txt' },
      {
        id: 'entry-new-2',
        fileId: 'f_recreated',
        entryToken: 'obj_recreated:2',
        version: 2,
        name: 'hijacked.txt',
        path: 'Docs/hijacked.txt',
      }
    )
    expect(store.currentFile?.path).toBe('Docs/doc-renamed.txt')
    expect(store.entryFileId).toBe('f_orig')
    expect(store.entryToken).toBe('obj_orig:1')

    // 2b. syncDeletedCloudEntry ignores different fileId at same path, closes matching file and descendant folders.
    store.syncDeletedCloudEntry({
      id: 'entry-new',
      fileId: 'f_recreated',
      path: 'Docs/doc-renamed.txt',
      isDir: false,
    })
    expect(store.currentFile?.fileId).toBe('f_orig')
    store.syncDeletedCloudEntry({
      id: 'dir-docs',
      path: 'Docs',
      isDir: true,
    })
    expect(store.currentFile).toBeNull()

    // 3. Moving a file while initial chunk fetch is in flight still populates text instead of leaving it blank.
    store.close()
    let resolveChunk!: (chunk: {
      bytes: Uint8Array<ArrayBuffer>
      contentType: string
      start: number
      end: number
      total: number
      entryToken: string
      fileId: string
    }) => void
    vi.mocked(fetchPreviewRange).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveChunk = resolve
        })
    )
    const openPromise = store.open({
      ...textFile(body.byteLength),
      id: 'f_inflight',
      fileId: 'f_inflight',
      name: 'loading.txt',
      path: 'Docs/loading.txt',
    })
    store.syncMovedCloudEntry(
      { id: 'entry-load', fileId: 'f_inflight', path: 'Docs/loading.txt' },
      {
        id: 'entry-load-2',
        fileId: 'f_inflight',
        entryToken: 'obj_inflight:2',
        version: 2,
        name: 'moved-loading.txt',
        path: 'Archive/moved-loading.txt',
      }
    )
    resolveChunk({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'obj_inflight:1',
      fileId: 'f_inflight',
    })
    await openPromise
    expect(store.text).toBe('original content')
    expect(store.loadedBytes).toBe(body.byteLength)
    expect(store.currentFile?.path).toBe('Archive/moved-loading.txt')
    expect(store.entryToken).toBe('obj_inflight:2')

    // 4. Empty file moved during metadata probe keeps the fresher moved token (obj_empty:2) instead of downgrading to obj_empty:1.
    store.close()
    let resolveEmptyMeta!: (meta: { size: number; entryToken: string; fileId: string }) => void
    vi.mocked(fetchCloudEntryMeta).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveEmptyMeta = resolve
        })
    )
    const emptyOpen = store.open({
      ...textFile(0),
      id: 'f_empty_move',
      fileId: 'f_empty_move',
      name: 'empty.txt',
      path: 'Docs/empty.txt',
    })
    store.syncMovedCloudEntry(
      { id: 'entry-empty', fileId: 'f_empty_move', path: 'Docs/empty.txt' },
      {
        id: 'entry-empty-2',
        fileId: 'f_empty_move',
        entryToken: 'obj_empty:2',
        version: 2,
        name: 'empty-moved.txt',
        path: 'Archive/empty-moved.txt',
      }
    )
    resolveEmptyMeta({ size: 0, entryToken: 'obj_empty:1', fileId: 'f_empty_move' })
    await emptyOpen
    expect(store.entryToken).toBe('obj_empty:2')
    expect(store.currentFile?.path).toBe('Archive/empty-moved.txt')

    // 5. Folder move initiated before initial chunk finishes re-checks entryToken after await so concurrent edits (obj_B:3) cannot overwrite obj_A:1.
    store.close()
    let resolveChunk2!: (chunk: {
      bytes: Uint8Array<ArrayBuffer>
      contentType: string
      start: number
      end: number
      total: number
      entryToken: string
      fileId: string
    }) => void
    let resolveFolderMeta!: (meta: { entryToken: string; fileId: string; version: number }) => void
    vi.mocked(fetchPreviewRange).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveChunk2 = resolve
        })
    )
    vi.mocked(fetchCloudEntryMeta).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveFolderMeta = resolve
        })
    )
    const openRace = store.open({
      ...textFile(body.byteLength),
      id: 'f_race_folder',
      fileId: 'f_race_folder',
      name: 'race.txt',
      path: 'OldDir/race.txt',
    })
    const folderRace = store.syncMovedCloudFolder('OldDir', 'NewDir')
    resolveChunk2({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'obj_A:1',
      fileId: 'f_race_folder',
    })
    await openRace
    resolveFolderMeta({ entryToken: 'obj_B:3', fileId: 'f_race_folder', version: 3 })
    await folderRace
    expect(store.entryToken).toBe('obj_A:1')
  })

  it('protects unsaved edits on re-click, file switch, and conflict via guardUnsaved and requestOpen', async () => {
    const body = new TextEncoder().encode('original')
    vi.mocked(fetchPreviewRange).mockResolvedValue({
      bytes: body,
      contentType: 'text/plain',
      start: 0,
      end: body.byteLength - 1,
      total: body.byteLength,
      entryToken: 'tok-1',
      fileId: 'f_edit_1',
    })
    const store = useFilePreviewStore()
    const fileA: PreviewFile = {
      ...textFile(body.byteLength),
      id: 'f_edit_1',
      fileId: 'f_edit_1',
      name: 'a.txt',
      path: 'Docs/a.txt',
    }
    const fileB: PreviewFile = {
      ...textFile(body.byteLength),
      id: 'f_edit_2',
      fileId: 'f_edit_2',
      name: 'b.txt',
      path: 'Docs/b.txt',
    }

    await store.open(fileA)
    expect(store.hasUnsavedChanges).toBe(false)
    expect(store.isSamePreviewTarget({ ...fileA, id: 'other-id', path: '/Docs/a.txt' })).toBe(true)

    store.startEdit()
    expect(store.hasUnsavedChanges).toBe(false)
    store.draftText = 'changed draft'
    expect(store.hasUnsavedChanges).toBe(true)

    // Redundant open or requestOpen on the same target must not wipe active edit.
    const callsBefore = vi.mocked(fetchPreviewRange).mock.calls.length
    await store.open({ ...fileA, path: '/Docs/a.txt' })
    store.requestOpen({ ...fileA, id: 'alias-id', path: '/Docs/a.txt' })
    expect(vi.mocked(fetchPreviewRange).mock.calls.length).toBe(callsBefore)
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('changed draft')
    expect(store.discardConfirmOpen).toBe(false)

    // Switching to another file opens discard confirmation; cancel preserves draft.
    store.requestOpen(fileB)
    expect(store.discardConfirmOpen).toBe(true)
    expect(store.currentFile?.id).toBe('f_edit_1')

    store.cancelDiscard()
    expect(store.discardConfirmOpen).toBe(false)
    expect(store.isEditing).toBe(true)
    expect(store.draftText).toBe('changed draft')

    // Confirming discard clears edit state and executes the queued file switch.
    store.requestOpen(fileB)
    expect(store.discardConfirmOpen).toBe(true)
    store.confirmDiscard()
    expect(store.discardConfirmOpen).toBe(false)
    expect(store.isEditing).toBe(false)
    await vi.waitFor(() => expect(store.currentFile?.id).toBe('f_edit_2'))

    // Conflict flag also marks unsaved changes even if draftText matches loaded text, and close clears pending prompt.
    store.startEdit()
    store.conflictDetected = true
    expect(store.hasUnsavedChanges).toBe(true)
    const guarded = vi.fn()
    store.guardUnsaved(guarded)
    expect(guarded).not.toHaveBeenCalled()
    expect(store.discardConfirmOpen).toBe(true)

    store.close()
    expect(store.discardConfirmOpen).toBe(false)
    expect(store.currentFile).toBeNull()
  })
})
