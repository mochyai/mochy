import { beforeEach, describe, expect, it, vi } from 'vitest'
import axios, { AxiosError, type AxiosResponse } from 'axios'
import { chatApiClient } from '@/shared/api/base'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import type { PreviewFile } from '../types'
import {
  buildPreviewContentUrl,
  envFileContentUrl,
  fetchCloudDownloadTarget,
  fetchCloudEntryMeta,
  fetchPreviewBlob,
  fetchPreviewRange,
  invalidateCloudPreviewUrl,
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
    invalidateCloudPreviewUrl()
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

  it('keeps Cloud and container identifiers in their own URL contracts', async () => {
    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: new TextEncoder().encode('hello').buffer,
      headers: { 'content-range': 'bytes 0-4/12', 'content-type': 'text/plain' },
    })

    const result = await fetchPreviewRange(cloudFile, 0, 4)
    expect(result).toMatchObject({ start: 0, end: 4, total: 12 })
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

  it('caches download-url metadata, fetches direct ranges via bare axios, and uses known size if Content-Range is hidden by CORS', async () => {
    const apiGet = vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: {
        url: 'https://storage.example.test/bucket/obj?sig=1',
        expires_in: 300,
        mode: 'direct',
        size: 512_000,
        content_type: 'text/plain',
      },
    } as never)
    const bareGet = vi.spyOn(axios, 'get').mockResolvedValue({
      status: 206,
      data: new TextEncoder().encode('hello').buffer,
      headers: { 'content-length': '5', 'content-type': 'text/plain' },
    } as never)

    const first = await fetchPreviewRange(cloudFile, 0, 4)
    const second = await fetchPreviewRange(cloudFile, 5, 9)

    expect(first).toMatchObject({ start: 0, end: 4, total: 512_000 })
    expect(second).toMatchObject({ start: 5, end: 9, total: 512_000 })
    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(apiGet).toHaveBeenCalledWith(
      '/api/cloud-space/files/opaque%2Fid/download-url',
      expect.any(Object)
    )
    expect(bareGet).toHaveBeenCalledTimes(2)

    invalidateCloudPreviewUrl(cloudFile.id)
    await fetchPreviewRange(cloudFile, 0, 4)
    expect(apiGet).toHaveBeenCalledTimes(2)
  })

  it('prefers declared PDF content_type when direct storage responds with application/octet-stream', async () => {
    const pdfFile: PreviewFile = {
      ...cloudFile,
      id: 'pdf-1',
      name: 'report.pdf',
      path: 'report.pdf',
      contentType: 'application/pdf',
      previewKind: 'pdf',
    }
    vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: {
        url: 'https://storage.example.test/bucket/pdf-1?sig=1',
        expires_in: 300,
        mode: 'direct',
        content_type: 'application/pdf',
      },
    } as never)
    vi.spyOn(axios, 'get').mockResolvedValue({
      status: 200,
      data: new TextEncoder().encode('%PDF-1.7').buffer,
      headers: { 'content-type': 'application/octet-stream' },
    } as never)

    const blob = await fetchPreviewBlob(pdfFile)
    expect(blob.type).toBe('application/pdf')
    expect(blob.size).toBe(8)

    const pdf = await loadPdfPreview(pdfFile, 50 * 1024 * 1024)
    expect(pdf.kind).toBe('blob')
    if (pdf.kind === 'blob') {
      expect(pdf.blob.type).toBe('application/pdf')
    }
  })

  it('falls back to /content stream for PDF when direct fetch fails or file exceeds blob limit', async () => {
    const pdfFile: PreviewFile = {
      ...cloudFile,
      id: 'pdf-2',
      name: 'report.pdf',
      path: 'report.pdf',
      size: 1024,
      contentType: 'application/pdf',
      previewKind: 'pdf',
    }
    const apiGet = vi.spyOn(chatApiClient, 'get').mockImplementation(async (url) => {
      if (String(url).includes('/download-url')) {
        return {
          data: {
            url: 'https://storage.example.test/bucket/pdf-2?sig=1',
            expires_in: 300,
            mode: 'direct',
            content_type: 'application/pdf',
          },
        } as never
      }
      return {
        status: 206,
        data: new Uint8Array([0x25]).buffer,
        headers: { 'content-range': 'bytes 0-0/1024', 'content-type': 'application/pdf' },
      } as never
    })
    vi.spyOn(axios, 'get').mockRejectedValueOnce(new TypeError('CORS failed'))

    const fallback = await loadPdfPreview(pdfFile, 50 * 1024 * 1024)
    expect(fallback.kind).toBe('stream')
    if (fallback.kind === 'stream') {
      expect(fallback.total).toBe(1024)
      expect(fallback.url).toContain('/api/cloud-space/files/pdf-2/content')
    }

    // Large PDF skips /download-url and probes /content directly.
    apiGet.mockClear()
    const bigPdf = await loadPdfPreview({ ...pdfFile, size: 60 * 1024 * 1024 }, 50 * 1024 * 1024)
    expect(bigPdf.kind).toBe('stream')
    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(apiGet.mock.calls[0]?.[0]).toBe('/api/cloud-space/files/pdf-2/content')
  })

  it('invalidates cache and falls back to /content on direct storage errors (including expired 403) while rethrowing API 403', async () => {
    const apiGet = vi.spyOn(chatApiClient, 'get').mockImplementation(async (url) => {
      if (String(url).includes('/download-url')) {
        return {
          data: {
            url: 'https://storage.example.test/bucket/obj?sig=1',
            expires_in: 300,
            mode: 'direct',
          },
        } as never
      }
      return {
        status: 206,
        data: new TextEncoder().encode('fallback').buffer,
        headers: { 'content-range': 'bytes 0-7/8', 'content-type': 'text/plain' },
      } as never
    })
    const bareGet = vi.spyOn(axios, 'get').mockRejectedValueOnce(new TypeError('CORS failed'))

    const range = await fetchPreviewRange(cloudFile, 0, 7)
    expect(range).toMatchObject({ total: 8 })

    // Expired presigned URL returns 403 from storage -> invalidate cache and fall back to /content.
    bareGet.mockRejectedValueOnce(
      new AxiosError('Forbidden', 'ERR_BAD_REQUEST', undefined, undefined, {
        status: 403,
        data: new TextEncoder().encode('<Error><Code>AccessDenied</Code></Error>').buffer,
      } as AxiosResponse)
    )
    const recovered = await fetchPreviewRange(cloudFile, 0, 7)
    expect(recovered).toMatchObject({ total: 8 })

    // Authoritative backend 403 on download-url is never swallowed.
    invalidateCloudPreviewUrl()
    apiGet.mockRejectedValueOnce(
      new AxiosError('Forbidden', 'ERR_BAD_REQUEST', undefined, undefined, {
        status: 403,
        data: { error: 'forbidden', message: 'denied' },
      } as AxiosResponse)
    )
    await expect(fetchPreviewRange(cloudFile, 0, 7)).rejects.toMatchObject({ status: 403 })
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

  it('clears cached cloud preview URLs on account reset', async () => {
    const apiGet = vi.spyOn(chatApiClient, 'get').mockResolvedValue({
      data: {
        url: 'https://storage.example.test/bucket/obj?sig=1',
        expires_in: 300,
        mode: 'direct',
      },
    } as never)
    vi.spyOn(axios, 'get').mockResolvedValue({
      status: 206,
      data: new TextEncoder().encode('hello').buffer,
      headers: { 'content-range': 'bytes 0-4/5', 'content-type': 'text/plain' },
    } as never)

    await fetchPreviewRange(cloudFile, 0, 4)
    expect(apiGet).toHaveBeenCalledTimes(1)

    await fetchPreviewRange(cloudFile, 0, 4)
    expect(apiGet).toHaveBeenCalledTimes(1)

    notifyAccountReset()

    await fetchPreviewRange(cloudFile, 0, 4)
    expect(apiGet).toHaveBeenCalledTimes(2)
  })

  it('fetches cloud entry metadata and saves edited content with CAS expected_token while invalidating cache', async () => {
    const apiGet = vi.spyOn(chatApiClient, 'get').mockResolvedValueOnce({
      data: {
        url: 'https://storage.example.test/bucket/obj?sig=1',
        expires_in: 300,
        mode: 'direct',
        size: 42,
        content_type: 'text/markdown',
        entry_token: 'tok-1',
        version: 3,
      },
    } as never)
    await expect(fetchCloudEntryMeta('opaque/id')).resolves.toEqual({
      entryToken: 'tok-1',
      version: 3,
      size: 42,
      contentType: 'text/markdown',
    })

    const apiPut = vi.spyOn(chatApiClient, 'put').mockResolvedValueOnce({
      data: {
        id: 'opaque/id',
        entry_token: 'tok-2',
        version: 4,
        size: 11,
        content_type: 'text/markdown',
      },
    } as never)
    await expect(
      saveCloudPreviewContent('opaque/id', 'updated txt', 'tok-1')
    ).resolves.toMatchObject({
      entry_token: 'tok-2',
      version: 4,
      size: 11,
    })
    expect(apiPut).toHaveBeenCalledWith(
      '/api/cloud-space/entries/opaque%2Fid/content',
      { content: 'updated txt', expected_token: 'tok-1' },
      expect.any(Object)
    )

    // Cache was invalidated by saveCloudPreviewContent, so next meta read hits backend again.
    apiGet.mockRejectedValueOnce(new Error('transient network error'))
    await expect(fetchCloudEntryMeta('opaque/id')).resolves.toBeNull()
    expect(apiGet).toHaveBeenCalledTimes(2)
  })

  it('captures fileId from X-File-Id and download-url metadata and sends expected_file_id on save', async () => {
    const apiGet = vi.spyOn(chatApiClient, 'get').mockImplementation(async (url) => {
      if (String(url).includes('/download-url')) {
        return {
          data: {
            url: '/api/cloud-space/files/opaque%2Fid/content',
            expires_in: 300,
            mode: 'proxy',
            size: 5,
            content_type: 'text/plain',
            file_id: 'f_meta_1',
            entry_token: 'tok-meta-1',
            version: 2,
          },
        } as never
      }
      return {
        status: 206,
        data: new TextEncoder().encode('hello').buffer,
        headers: {
          'content-range': 'bytes 0-4/5',
          'content-type': 'text/plain',
          'x-entry-token': 'tok-hdr-1',
          'x-file-id': 'f_hdr_1',
        },
      } as never
    })

    const chunk = await fetchPreviewRange(cloudFile, 0, 4)
    expect(chunk.entryToken).toBe('tok-hdr-1')
    expect(chunk.fileId).toBe('f_hdr_1')

    await expect(fetchCloudEntryMeta('opaque/id')).resolves.toEqual({
      fileId: 'f_meta_1',
      entryToken: 'tok-meta-1',
      version: 2,
      size: 5,
      contentType: 'text/plain',
    })

    const apiPut = vi.spyOn(chatApiClient, 'put').mockResolvedValueOnce({
      data: {
        id: 'opaque/id',
        file_id: 'f_hdr_1',
        entry_token: 'tok-saved-2',
        version: 3,
        size: 7,
        content_type: 'text/plain',
      },
    } as never)
    await expect(
      saveCloudPreviewContent('opaque/id', 'updated', 'tok-hdr-1', 'f_hdr_1')
    ).resolves.toMatchObject({
      file_id: 'f_hdr_1',
      entry_token: 'tok-saved-2',
      version: 3,
    })
    expect(apiPut).toHaveBeenCalledWith(
      '/api/cloud-space/entries/opaque%2Fid/content',
      { content: 'updated', expected_token: 'tok-hdr-1', expected_file_id: 'f_hdr_1' },
      expect.any(Object)
    )

    // Saving invalidates cache for the saved id so subsequent metadata fetches hit the backend.
    apiGet.mockClear()
    apiGet.mockResolvedValueOnce({
      data: {
        url: 'https://storage.example.test/bucket/obj?sig=2',
        expires_in: 300,
        mode: 'direct',
        size: 7,
        content_type: 'text/plain',
        file_id: 'f_hdr_1',
        entry_token: 'tok-saved-2',
        version: 3,
      },
    } as never)
    vi.spyOn(axios, 'get').mockResolvedValueOnce({
      status: 206,
      data: new TextEncoder().encode('updated').buffer,
      headers: { 'content-range': 'bytes 0-6/7', 'content-type': 'text/plain' },
    } as never)

    const directChunk = await fetchPreviewRange(cloudFile, 0, 6)
    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(directChunk.fileId).toBe('f_hdr_1')
    expect(directChunk.entryToken).toBe('tok-saved-2')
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
