import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AxiosError, type AxiosResponse } from 'axios'
import { chatApiClient } from '@/shared/api/base'
import type { PreviewFile } from '../types'
import {
  buildPreviewContentUrl,
  DIRECT_PREVIEW_THRESHOLD_BYTES,
  envFileContentUrl,
  fetchCloudDownloadTarget,
  fetchCloudEntryMeta,
  fetchCloudInlineImageUrl,
  fetchPreviewBlob,
  fetchPreviewRange,
  fetchSmallPreviewBlob,
  loadImagePreview,
  loadPdfPreview,
  probeEnvFileSize,
  saveCloudPreviewContent,
} from './filePreviewApi'

const cloudFile: PreviewFile = {
  source: 'cloud-space',
  id: 'opaque/id',
  name: 'notes.txt',
  path: 'notes.txt',
  size: 12,
  contentType: 'text/plain',
  previewKind: 'text',
  previewable: true,
}

const containerFile: PreviewFile = {
  ...cloudFile,
  source: 'container',
  id: '/tmp/a b.txt',
  containerId: 'container/id',
  path: '/tmp/a b.txt',
}

describe('filePreviewApi', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
  })

  afterEach(() => {
    delete chatApiClient.defaults.headers.common.Authorization
  })

  it("reads a cloud-space file's signed download target", async () => {
    const get = vi
      .spyOn(chatApiClient, 'get')
      .mockResolvedValue({ data: { url: '/blob/f?sig=1', mode: 'proxy', expires_in: 60 } } as never)
    await expect(fetchCloudDownloadTarget(cloudFile)).resolves.toEqual({
      url: '/blob/f?sig=1',
      mode: 'proxy',
      expiresIn: 60,
    })
    expect(get).toHaveBeenCalledWith('/api/cloud-space/files/opaque%2Fid/download-url')
  })

  it('fetches cloud and container ranges directly from /content in 1 RTT without /download-url', async () => {
    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      status: 206,
      data: new TextEncoder().encode('hello').buffer,
      headers: {
        'content-range': 'bytes 0-4/12',
        'content-type': 'text/plain',
        'x-entry-token': 'tok-hdr-1',
        'x-file-id': 'f_hdr_1',
      },
    } as never)

    const result = await fetchPreviewRange(cloudFile, 0, 4)
    expect(result).toMatchObject({
      start: 0,
      end: 4,
      total: 12,
      entryToken: 'tok-hdr-1',
      fileId: 'f_hdr_1',
    })
    expect(get).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledWith(
      '/api/cloud-space/files/opaque%2Fid/content',
      expect.objectContaining({ params: {}, headers: { Range: 'bytes=0-4' } })
    )

    await fetchPreviewRange(containerFile, 5, 9)
    expect(get).toHaveBeenLastCalledWith(
      '/api/environments/container%2Fid/files/content',
      expect.objectContaining({
        params: { path: '/tmp/a b.txt' },
        headers: { Range: 'bytes=5-9' },
      })
    )
    expect(buildPreviewContentUrl(containerFile)).toContain(
      '/api/environments/container%2Fid/files/content?path=%2Ftmp%2Fa+b.txt'
    )
  })

  it('fetches small preview blobs in 1 RTT and signals too_large when stale size hides a larger file', async () => {
    const imageFile: PreviewFile = {
      ...cloudFile,
      id: 'img-1',
      name: 'photo.png',
      path: 'photo.png',
      size: 1024,
      contentType: 'image/png',
      previewKind: 'image',
    }
    const get = vi.spyOn(chatApiClient, 'get')

    get.mockResolvedValueOnce({
      status: 206,
      data: new Uint8Array([1, 2, 3, 4]).buffer,
      headers: {
        'content-range': 'bytes 0-3/4',
        'content-type': 'image/png',
      },
    } as never)
    const small = await fetchSmallPreviewBlob(imageFile)
    expect(small.kind).toBe('blob')
    if (small.kind === 'blob') {
      expect(small.total).toBe(4)
      expect(small.blob.type).toBe('image/png')
      expect(small.blob.size).toBe(4)
    }
    expect(get).toHaveBeenCalledWith(
      '/api/cloud-space/files/img-1/content',
      expect.objectContaining({
        headers: { Range: `bytes=0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}` },
      })
    )

    get.mockResolvedValueOnce({
      status: 206,
      data: new Uint8Array(16).buffer,
      headers: {
        'content-range': `bytes 0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}/${DIRECT_PREVIEW_THRESHOLD_BYTES + 1024}`,
        'content-type': 'image/png',
      },
    } as never)
    await expect(fetchSmallPreviewBlob(imageFile)).resolves.toEqual({
      kind: 'too_large',
      total: DIRECT_PREVIEW_THRESHOLD_BYTES + 1024,
    })

    // Status 200 without Content-Range still returns a Blob.
    get.mockResolvedValueOnce({
      status: 200,
      data: new Uint8Array([9, 8]).buffer,
      headers: { 'content-type': 'image/webp' },
    } as never)
    const full = await fetchSmallPreviewBlob(imageFile)
    expect(full.kind).toBe('blob')
    if (full.kind === 'blob') {
      expect(full.total).toBe(2)
      expect(full.blob.type).toBe('image/webp')
    }
  })

  it('requests /download-url?inline=1 for direct inline images and rethrows auth/not-found errors', async () => {
    const get = vi.spyOn(chatApiClient, 'get')

    get.mockResolvedValueOnce({
      data: {
        url: 'https://storage.example.com/bucket/img.png?sig=1',
        expires_in: 300,
        mode: 'direct',
      },
    } as never)
    await expect(fetchCloudInlineImageUrl('img/1')).resolves.toBe(
      'https://storage.example.com/bucket/img.png?sig=1'
    )
    expect(get).toHaveBeenCalledWith(
      '/api/cloud-space/files/img%2F1/download-url?inline=1',
      expect.any(Object)
    )

    get.mockResolvedValueOnce({
      data: {
        url: '/api/cloud-space/files/img%2F1/content',
        expires_in: 300,
        mode: 'proxy',
      },
    } as never)
    await expect(fetchCloudInlineImageUrl('img/1')).resolves.toBeNull()

    get.mockRejectedValueOnce(new Error('transient'))
    await expect(fetchCloudInlineImageUrl('img/1')).resolves.toBeNull()

    get.mockRejectedValueOnce(
      new AxiosError('Forbidden', 'ERR_BAD_REQUEST', undefined, undefined, {
        status: 403,
        data: { error: 'forbidden', message: 'denied' },
      } as AxiosResponse)
    )
    await expect(fetchCloudInlineImageUrl('img/1')).rejects.toMatchObject({ status: 403 })
  })

  it('routes cloud and attachment image previews by size: 1-RTT small Range, direct URL, progressive stream, and 0-byte fallback without invalid Range', async () => {
    const baseImage: PreviewFile = {
      ...cloudFile,
      id: 'img-route',
      name: 'photo.png',
      path: 'photo.png',
      size: 1024,
      contentType: 'image/png',
      previewKind: 'image',
    }
    const apiGet = vi.spyOn(chatApiClient, 'get')

    // Small cloud image (0 < size <= 2 MiB): 1-RTT bounded Range -> Blob.
    apiGet.mockResolvedValueOnce({
      status: 206,
      data: new Uint8Array([1, 2, 3]).buffer,
      headers: { 'content-range': 'bytes 0-2/3', 'content-type': 'image/png' },
    } as never)
    const small = await loadImagePreview(baseImage, { allowDirect: true })
    expect(small.kind).toBe('blob')
    if (small.kind === 'blob') expect(small.total).toBe(3)
    expect(apiGet).toHaveBeenCalledTimes(1)

    // Stale small size revealing total > 2 MiB falls through to /download-url?inline=1 when allowDirect=true.
    apiGet.mockClear()
    const bigTotal = DIRECT_PREVIEW_THRESHOLD_BYTES + 2048
    apiGet
      .mockResolvedValueOnce({
        status: 206,
        data: new Uint8Array(16).buffer,
        headers: {
          'content-range': `bytes 0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}/${bigTotal}`,
          'content-type': 'image/png',
        },
      } as never)
      .mockResolvedValueOnce({
        data: {
          url: 'https://storage.example.com/bucket/huge.png?sig=1',
          expires_in: 300,
          mode: 'direct',
        },
      } as never)
    await expect(loadImagePreview(baseImage, { allowDirect: true })).resolves.toEqual({
      kind: 'direct',
      url: 'https://storage.example.com/bucket/huge.png?sig=1',
      total: bigTotal,
    })

    // Large non-direct cloud image streams progressively via /content without buffering multi-MB blobs.
    apiGet.mockClear()
    await expect(
      loadImagePreview({ ...baseImage, size: bigTotal }, { allowDirect: false })
    ).resolves.toEqual({
      kind: 'stream',
      url: buildPreviewContentUrl({ ...baseImage, size: bigTotal }),
    })
    expect(apiGet).not.toHaveBeenCalled()

    // Large attachment image under cookie auth also streams progressively via /content.
    const bigAtt: PreviewFile = {
      source: 'attachment',
      id: 'att-1',
      branchId: 'b-1',
      ref: 'attachment:/n1/0',
      name: 'huge.png',
      path: 'huge.png',
      size: bigTotal,
      contentType: 'image/png',
      previewKind: 'image',
      previewable: true,
    }
    await expect(loadImagePreview(bigAtt, { allowDirect: false })).resolves.toEqual({
      kind: 'stream',
      url: buildPreviewContentUrl(bigAtt),
    })

    // True 0-byte image sends a bounded Range and maps 416 bytes */0 to an empty Blob.
    apiGet.mockClear()
    apiGet.mockRejectedValueOnce(
      new AxiosError('Range Not Satisfiable', 'ERR_BAD_REQUEST', undefined, undefined, {
        status: 416,
        headers: { 'content-range': 'bytes */0', 'content-type': 'image/png' },
        data: new TextEncoder().encode(JSON.stringify({ error: 'range_not_satisfiable' })).buffer,
      } as unknown as AxiosResponse)
    )
    const empty = await loadImagePreview({ ...baseImage, size: 0 }, { allowDirect: false })
    expect(empty.kind).toBe('blob')
    if (empty.kind === 'blob') {
      expect(empty.total).toBe(0)
      expect(empty.blob.size).toBe(0)
    }
    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(apiGet).toHaveBeenCalledWith(
      '/api/cloud-space/files/img-route/content',
      expect.objectContaining({
        headers: { Range: `bytes=0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}` },
      })
    )

    // Stale size: 0 cloud image grown to 10 MiB sends bounded Range and routes to direct/stream.
    apiGet.mockClear()
    const grownTotal = 10 * 1024 * 1024
    apiGet
      .mockResolvedValueOnce({
        status: 206,
        data: new Uint8Array(16).buffer,
        headers: {
          'content-range': `bytes 0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}/${grownTotal}`,
          'content-type': 'image/png',
        },
      } as never)
      .mockResolvedValueOnce({
        data: {
          url: 'https://storage.example.com/bucket/grown.png?sig=1',
          expires_in: 300,
          mode: 'direct',
        },
      } as never)
    await expect(
      loadImagePreview({ ...baseImage, size: 0 }, { allowDirect: true })
    ).resolves.toEqual({
      kind: 'direct',
      url: 'https://storage.example.com/bucket/grown.png?sig=1',
      total: grownTotal,
    })

    // Stale size: 0 under custom auth + maxBlobBytes rejects 413 with bounded Range: bytes=0-1023.
    chatApiClient.defaults.headers.common.Authorization = 'Bearer custom-token'
    apiGet.mockClear()
    apiGet
      .mockResolvedValueOnce({
        status: 206,
        data: new Uint8Array(16).buffer,
        headers: {
          'content-range': `bytes 0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}/${grownTotal}`,
          'content-type': 'image/png',
        },
      } as never)
      .mockResolvedValueOnce({
        status: 206,
        data: new Uint8Array(1024).buffer,
        headers: {
          'content-range': `bytes 0-1023/${grownTotal}`,
          'content-type': 'image/png',
        },
      } as never)
    await expect(
      loadImagePreview({ ...baseImage, size: 0 }, { allowDirect: false, maxBlobBytes: 1024 })
    ).rejects.toMatchObject({ status: 413, code: 'preview_too_large' })
    expect(apiGet).toHaveBeenLastCalledWith(
      '/api/cloud-space/files/img-route/content',
      expect.objectContaining({ headers: { Range: 'bytes=0-1023' } })
    )
    delete chatApiClient.defaults.headers.common.Authorization
  })

  it('loads small PDFs in 1 RTT with magic-byte or content-type validation and switches stale oversized PDFs to stream without re-probing', async () => {
    const pdfFile: PreviewFile = {
      ...cloudFile,
      id: 'pdf-1',
      name: 'report.pdf',
      path: 'report.pdf',
      size: 1024,
      contentType: 'application/pdf',
      previewKind: 'pdf',
    }
    const apiGet = vi.spyOn(chatApiClient, 'get')

    // Valid %PDF- bytes even when header is application/octet-stream -> inline Blob.
    apiGet.mockResolvedValueOnce({
      status: 206,
      data: new TextEncoder().encode('%PDF-1.7').buffer,
      headers: {
        'content-range': 'bytes 0-7/8',
        'content-type': 'application/octet-stream',
      },
    } as never)
    const smallPdf = await loadPdfPreview(pdfFile, 50 * 1024 * 1024)
    expect(smallPdf.kind).toBe('blob')
    if (smallPdf.kind === 'blob') {
      expect(smallPdf.blob.type).toBe('application/pdf')
      expect(smallPdf.blob.size).toBe(8)
    }
    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(apiGet).toHaveBeenCalledWith(
      '/api/cloud-space/files/pdf-1/content',
      expect.objectContaining({
        headers: { Range: `bytes=0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}` },
      })
    )

    // Non-PDF bytes are rejected with 415 even when Content-Type claims application/pdf.
    apiGet.mockResolvedValueOnce({
      status: 206,
      data: new TextEncoder().encode('<html>not pdf</html>').buffer,
      headers: {
        'content-range': 'bytes 0-19/20',
        'content-type': 'application/pdf',
      },
    } as never)
    await expect(loadPdfPreview(pdfFile, 50 * 1024 * 1024)).rejects.toMatchObject({
      status: 415,
      code: 'unsupported_preview_type',
    })

    // Stale small size revealing actual total > 2 MiB switches directly to stream with 0 extra probes.
    apiGet.mockClear()
    const bigTotal = DIRECT_PREVIEW_THRESHOLD_BYTES + 4096
    apiGet.mockResolvedValueOnce({
      status: 206,
      data: new Uint8Array(16).buffer,
      headers: {
        'content-range': `bytes 0-${DIRECT_PREVIEW_THRESHOLD_BYTES - 1}/${bigTotal}`,
        'content-type': 'application/pdf',
      },
    } as never)
    const upgraded = await loadPdfPreview(pdfFile, 50 * 1024 * 1024)
    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(upgraded).toEqual({
      kind: 'stream',
      total: bigTotal,
      url: buildPreviewContentUrl(pdfFile),
    })
  })

  it('probes large or unknown-size PDFs with 1 byte and streams via iframe unless custom Authorization header is set', async () => {
    const pdfFile: PreviewFile = {
      ...cloudFile,
      id: 'pdf-2',
      name: 'large.pdf',
      path: 'large.pdf',
      size: 10 * 1024 * 1024,
      contentType: 'application/pdf',
      previewKind: 'pdf',
    }
    const apiGet = vi.spyOn(chatApiClient, 'get')

    apiGet.mockResolvedValueOnce({
      status: 206,
      data: new Uint8Array([0x25]).buffer,
      headers: {
        'content-range': `bytes 0-0/${10 * 1024 * 1024}`,
        'content-type': 'application/pdf',
        'x-entry-token': 'tok-pdf-1',
      },
    } as never)
    const streamed = await loadPdfPreview(pdfFile, 50 * 1024 * 1024)
    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(apiGet).toHaveBeenCalledWith(
      '/api/cloud-space/files/pdf-2/content',
      expect.objectContaining({ headers: { Range: 'bytes=0-0' } })
    )
    expect(streamed).toEqual({
      kind: 'stream',
      total: 10 * 1024 * 1024,
      url: buildPreviewContentUrl(pdfFile, { entryToken: 'tok-pdf-1' }),
    })
    expect(streamed.kind === 'stream' && streamed.url).toContain('entry_token=tok-pdf-1')

    // Unknown size (-1) also uses the 1-byte probe and native Range streaming.
    apiGet.mockClear()
    apiGet.mockResolvedValueOnce({
      status: 206,
      data: new Uint8Array([0x25]).buffer,
      headers: { 'content-range': 'bytes 0-0/5000000', 'content-type': 'application/pdf' },
    } as never)
    const unknownSized = await loadPdfPreview({ ...pdfFile, size: -1 }, 50 * 1024 * 1024)
    expect(unknownSized).toEqual({
      kind: 'stream',
      total: 5000000,
      url: buildPreviewContentUrl(pdfFile),
    })

    // Custom Authorization header cannot ride on iframe Range requests: fetch bounded Blob within limit.
    chatApiClient.defaults.headers.common.Authorization = 'Bearer custom-token'
    apiGet.mockClear()
    apiGet
      .mockResolvedValueOnce({
        status: 206,
        data: new Uint8Array([0x25]).buffer,
        headers: { 'content-range': 'bytes 0-0/4000000', 'content-type': 'application/pdf' },
      } as never)
      .mockResolvedValueOnce({
        status: 206,
        data: new TextEncoder().encode('%PDF-1.7').buffer,
        headers: { 'content-range': 'bytes 0-7/8', 'content-type': 'application/pdf' },
      } as never)
    const headerBlob = await loadPdfPreview(pdfFile, 50 * 1024 * 1024)
    expect(headerBlob.kind).toBe('blob')
    if (headerBlob.kind === 'blob') {
      expect(headerBlob.blob.type).toBe('application/pdf')
    }
    expect(apiGet).toHaveBeenCalledTimes(2)
    expect(apiGet).toHaveBeenLastCalledWith(
      '/api/cloud-space/files/pdf-2/content',
      expect.objectContaining({ headers: { Range: `bytes=0-${50 * 1024 * 1024 - 1}` } })
    )

    // Custom Authorization header rejects with 413 if file grew past maxBlobBytes between probe and bounded fetch.
    apiGet.mockClear()
    apiGet
      .mockResolvedValueOnce({
        status: 206,
        data: new Uint8Array([0x25]).buffer,
        headers: { 'content-range': 'bytes 0-0/4000000', 'content-type': 'application/pdf' },
      } as never)
      .mockResolvedValueOnce({
        status: 206,
        data: new TextEncoder().encode('%PDF-1.7').buffer,
        headers: {
          'content-range': `bytes 0-${50 * 1024 * 1024 - 1}/${50 * 1024 * 1024 + 1}`,
          'content-type': 'application/pdf',
        },
      } as never)
    await expect(loadPdfPreview(pdfFile, 50 * 1024 * 1024)).rejects.toMatchObject({
      status: 413,
      code: 'preview_too_large',
    })
  })

  it('reads preview blobs directly from /content without calling /download-url', async () => {
    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValueOnce({
      status: 200,
      data: new Uint8Array([1, 2, 3]).buffer,
      headers: { 'content-type': 'image/png' },
    } as never)
    const blob = await fetchPreviewBlob({
      ...cloudFile,
      name: 'pic.png',
      contentType: 'image/png',
      previewKind: 'image',
    })
    expect(blob.type).toBe('image/png')
    expect(blob.size).toBe(3)
    expect(get).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledWith(
      '/api/cloud-space/files/opaque%2Fid/content',
      expect.objectContaining({ responseType: 'arraybuffer' })
    )
  })

  it.each([
    ['forbidden', 403],
    ['preview_too_large', 413],
    ['unsupported_file_node', 415],
  ])('decodes %s from an ArrayBuffer error body', async (code, status) => {
    const data = new TextEncoder().encode(
      JSON.stringify({ error: code, message: `detail ${code}` })
    ).buffer
    vi.spyOn(chatApiClient, 'get').mockRejectedValue(
      new AxiosError('Request failed', 'ERR_BAD_REQUEST', undefined, undefined, {
        status,
        data,
      } as AxiosResponse)
    )

    await expect(fetchPreviewRange(cloudFile, 0, 10)).rejects.toMatchObject({
      name: 'ApiClientError',
      status,
      code,
      message: `detail ${code}`,
    })
  })

  it('fetches cloud entry metadata via pure-DB GET /api/cloud-space/files/{id} JSON and saves with CAS token', async () => {
    const apiGet = vi.spyOn(chatApiClient, 'get').mockResolvedValueOnce({
      status: 200,
      data: {
        id: 'opaque/id',
        file_id: 'f_meta_1',
        entry_token: 'tok-1',
        version: 2,
        size: 42,
        content_type: 'text/markdown',
      },
    } as never)

    await expect(fetchCloudEntryMeta('opaque/id')).resolves.toEqual({
      fileId: 'f_meta_1',
      entryToken: 'tok-1',
      version: 2,
      size: 42,
      contentType: 'text/markdown',
    })
    expect(apiGet).toHaveBeenCalledWith(
      '/api/cloud-space/files/opaque%2Fid',
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )

    // Empty 0-byte and binary files return full metadata cleanly from the JSON endpoint.
    apiGet.mockResolvedValueOnce({
      status: 200,
      data: {
        id: 'opaque/id',
        file_id: 'f_empty_1',
        entry_token: 'tok-empty',
        version: 1,
        size: 0,
        content_type: 'application/octet-stream',
      },
    } as never)
    await expect(fetchCloudEntryMeta('opaque/id')).resolves.toEqual({
      fileId: 'f_empty_1',
      entryToken: 'tok-empty',
      version: 1,
      size: 0,
      contentType: 'application/octet-stream',
    })

    const apiPut = vi.spyOn(chatApiClient, 'put').mockResolvedValueOnce({
      data: {
        id: 'opaque/id',
        file_id: 'f_meta_1',
        entry_token: 'tok-2',
        version: 4,
        size: 11,
        content_type: 'text/markdown',
      },
    } as never)
    await expect(
      saveCloudPreviewContent('opaque/id', 'updated txt', 'tok-1', 'f_meta_1')
    ).resolves.toMatchObject({
      file_id: 'f_meta_1',
      entry_token: 'tok-2',
      version: 4,
      size: 11,
    })
    expect(apiPut).toHaveBeenCalledWith(
      '/api/cloud-space/entries/opaque%2Fid/content',
      { content: 'updated txt', expected_token: 'tok-1', expected_file_id: 'f_meta_1' },
      expect.any(Object)
    )

    apiGet.mockRejectedValueOnce(new Error('transient network error'))
    await expect(fetchCloudEntryMeta('opaque/id')).resolves.toBeNull()
  })

  it('builds environment file URLs and probes environment file sizes across 206, 200, 416 empty, and errors', async () => {
    expect(envFileContentUrl('env/1', '/workspace/a b.png')).toContain(
      '/api/environments/env%2F1/files/content?path=%2Fworkspace%2Fa+b.png'
    )

    const apiGet = vi.spyOn(chatApiClient, 'get')
    apiGet.mockResolvedValueOnce({
      data: new ArrayBuffer(1),
      headers: { 'content-range': 'bytes 0-0/1024' },
    } as never)
    await expect(probeEnvFileSize('e1', '/workspace/a.txt')).resolves.toEqual({
      total: 1024,
      empty: false,
    })

    apiGet.mockResolvedValueOnce({
      data: new ArrayBuffer(4),
      headers: { 'content-length': '256' },
    } as never)
    await expect(probeEnvFileSize('e1', '/workspace/b.txt')).resolves.toEqual({
      total: 256,
      empty: false,
    })

    apiGet.mockRejectedValueOnce(
      new AxiosError('Range Not Satisfiable', 'ERR_BAD_REQUEST', undefined, undefined, {
        status: 416,
        data: new TextEncoder().encode(JSON.stringify({ error: 'range_not_satisfiable' })).buffer,
      } as AxiosResponse)
    )
    await expect(probeEnvFileSize('e1', '/workspace/empty.txt')).resolves.toEqual({
      total: 0,
      empty: true,
    })

    apiGet.mockRejectedValueOnce(
      new AxiosError('Not Implemented', 'ERR_BAD_REQUEST', undefined, undefined, {
        status: 501,
        data: new TextEncoder().encode(JSON.stringify({ error: 'file_browser_unavailable' }))
          .buffer,
      } as AxiosResponse)
    )
    await expect(probeEnvFileSize('e1', '/workspace/no.txt')).rejects.toMatchObject({
      status: 501,
    })
  })
})
