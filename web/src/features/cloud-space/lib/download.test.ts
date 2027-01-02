import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const api = vi.hoisted(() => ({
  getCloudFileDownloadUrl: vi.fn(),
  openOnHost: vi.fn(),
  saveOnHost: vi.fn(),
}))
vi.mock('../api/cloudSpaceApi', () => ({ getCloudFileDownloadUrl: api.getCloudFileDownloadUrl }))
vi.mock('@/shared/api/hostUiApi', () => ({
  openOnHost: api.openOnHost,
  saveOnHost: api.saveOnHost,
}))

import { chatApiClient, getRuntimeApiUrl } from '@/shared/api/base'
import { ApiClientError } from '@/shared/api/errors'
import { hostUi } from '@/shared/services/hostUi'
import { downloadCloudFile } from './download'

beforeEach(() => {
  api.getCloudFileDownloadUrl
    .mockReset()
    .mockResolvedValue({ url: '/files/f1?sig=1', expires_in: 60 })
  api.openOnHost.mockReset().mockResolvedValue(undefined)
  api.saveOnHost.mockReset().mockResolvedValue(undefined)
})

afterEach(() => {
  hostUi.available = false
  delete chatApiClient.defaults.headers.common.Authorization
  vi.restoreAllMocks()
})

const contentPath = '/api/cloud-space/files/f%2F1/content?download=1'
const downloadPath = '/api/cloud-space/files/f%2F1/download'
const clickSpy = () => vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

describe('downloadCloudFile', () => {
  it("opens the signed URL in the host's browser when the server has a screen", async () => {
    hostUi.available = true
    await downloadCloudFile('f1', 'report.pdf')
    expect(api.openOnHost).toHaveBeenCalledWith(`${window.location.origin}/files/f1?sig=1`)
    expect(api.saveOnHost).not.toHaveBeenCalled()
  })

  it('triggers a synchronous browser navigation to /download without calling download-url', async () => {
    const click = clickSpy()
    const get = vi.spyOn(chatApiClient, 'get').mockRejectedValue(new Error('unnecessary read'))
    const promise = downloadCloudFile('f/1', 'report.pdf')
    // Click must fire synchronously before any microtask/await.
    expect(click).toHaveBeenCalledOnce()
    await promise
    expect(api.getCloudFileDownloadUrl).not.toHaveBeenCalled()
    expect(api.openOnHost).not.toHaveBeenCalled()
    expect(get).not.toHaveBeenCalled()
    const anchor = click.mock.instances[0] as unknown as HTMLAnchorElement
    expect(anchor.getAttribute('download')).toBe('report.pdf')
    expect(anchor.href).toBe(new URL(getRuntimeApiUrl(downloadPath), window.location.href).href)
    expect(anchor.rel).toBe('noopener noreferrer')
    expect(anchor.isConnected).toBe(false)
  })

  it.each(['offline', 'expired', 'invalid'])(
    'saves on the host when signing is %s',
    async (issue) => {
      hostUi.available = true
      if (issue === 'offline')
        api.getCloudFileDownloadUrl.mockRejectedValueOnce(new Error('offline'))
      else if (issue === 'expired') {
        api.getCloudFileDownloadUrl.mockResolvedValue({ url: '/files/f1?sig=1', expires_in: 0 })
      } else
        api.getCloudFileDownloadUrl.mockResolvedValue({ url: 'javascript:void(0)', expires_in: 60 })
      const blob = new Blob(['data'])
      const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({ data: blob })
      await downloadCloudFile('f/1', 'report.pdf')
      expect(api.openOnHost).not.toHaveBeenCalled()
      expect(get.mock.calls).toEqual([[contentPath, { responseType: 'blob' }]])
      expect(api.saveOnHost.mock.calls).toEqual([['report.pdf', blob]])
    }
  )

  it('stops on cancellation or denial when asking for a signed link on host', async () => {
    hostUi.available = true
    const get = vi.spyOn(chatApiClient, 'get').mockRejectedValue(new Error('unexpected read'))
    api.getCloudFileDownloadUrl.mockRejectedValueOnce(new DOMException('cancelled', 'AbortError'))
    await downloadCloudFile('f/1', 'report.pdf')
    api.getCloudFileDownloadUrl.mockRejectedValueOnce(
      new ApiClientError({ kind: 'forbidden', message: 'denied' })
    )
    await expect(downloadCloudFile('f/1', 'report.pdf')).rejects.toThrow('denied')
    expect(get).not.toHaveBeenCalled()
    expect(api.openOnHost).not.toHaveBeenCalled()
  })

  it('uses direct presigned anchor download for custom Authorization header clients when target is direct', async () => {
    chatApiClient.defaults.headers.common.Authorization = 'Bearer test-api-only'
    api.getCloudFileDownloadUrl.mockResolvedValueOnce({
      url: 'https://storage.example.com/bucket/report.pdf?sig=1',
      mode: 'direct',
      expires_in: 60,
    })
    const click = clickSpy()
    const get = vi.spyOn(chatApiClient, 'get').mockRejectedValue(new Error('unexpected blob read'))
    await downloadCloudFile('f/1', 'report.pdf')
    expect(api.getCloudFileDownloadUrl).toHaveBeenCalledWith('f/1')
    expect(get).not.toHaveBeenCalled()
    expect(click).toHaveBeenCalledOnce()
    const anchor = click.mock.instances[0] as unknown as HTMLAnchorElement
    expect(anchor.href).toBe('https://storage.example.com/bucket/report.pdf?sig=1')
    expect(anchor.getAttribute('download')).toBe('report.pdf')
  })

  it('falls back to authenticated blob download for custom Authorization header clients on proxy or transient sign failure, and never falls back on 401/403/404/410', async () => {
    chatApiClient.defaults.headers.common.Authorization = 'Bearer test-api-only'
    const blob = new Blob(['proxy-data'])
    const click = clickSpy()
    const prevCreate = Object.getOwnPropertyDescriptor(URL, 'createObjectURL')
    const prevRevoke = Object.getOwnPropertyDescriptor(URL, 'revokeObjectURL')
    Object.defineProperty(URL, 'createObjectURL', {
      configurable: true,
      writable: true,
      value: vi.fn(() => 'blob:custom-auth'),
    })
    Object.defineProperty(URL, 'revokeObjectURL', {
      configurable: true,
      writable: true,
      value: vi.fn(),
    })
    try {
      const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({ data: blob })

      // Proxy mode falls back to authenticated blob fetch.
      api.getCloudFileDownloadUrl.mockResolvedValueOnce({
        url: '/api/cloud-space/files/f%2F1/content',
        mode: 'proxy',
        expires_in: 60,
      })
      await downloadCloudFile('f/1', 'report.pdf')
      expect(get.mock.calls).toEqual([[contentPath, { responseType: 'blob' }]])
      expect(click).toHaveBeenCalledOnce()

      // 401/403/404/410 errors rethrow without falling back to /content.
      get.mockClear()
      for (const err of [
        new ApiClientError({ kind: 'unauthorized', status: 401, message: 'unauthorized' }),
        new ApiClientError({ kind: 'forbidden', status: 403, message: 'denied' }),
        new ApiClientError({ kind: 'http', status: 404, message: 'missing' }),
        new ApiClientError({ kind: 'http', status: 410, message: 'gone' }),
      ]) {
        api.getCloudFileDownloadUrl.mockRejectedValueOnce(err)
        await expect(downloadCloudFile('f/1', 'report.pdf')).rejects.toThrow(err.message)
      }
      expect(get).not.toHaveBeenCalled()
    } finally {
      if (prevCreate) Object.defineProperty(URL, 'createObjectURL', prevCreate)
      else Reflect.deleteProperty(URL, 'createObjectURL')
      if (prevRevoke) Object.defineProperty(URL, 'revokeObjectURL', prevRevoke)
      else Reflect.deleteProperty(URL, 'revokeObjectURL')
    }
  })

  it('keeps an authenticated download inside the app when opening the signed URL fails', async () => {
    hostUi.available = true
    api.openOnHost.mockRejectedValue(new Error('no browser'))
    const blob = new Blob(['data'])
    const get = vi.spyOn(chatApiClient, 'get').mockResolvedValue({ data: blob })
    api.saveOnHost.mockRejectedValue(new Error('disk full'))
    await expect(downloadCloudFile('f/1', 'notes.txt')).rejects.toThrow('disk full')
    expect(api.openOnHost.mock.calls).toEqual([[`${window.location.origin}/files/f1?sig=1`]])
    expect(get.mock.calls).toEqual([[contentPath, { responseType: 'blob' }]])
    expect(api.saveOnHost.mock.calls).toEqual([['notes.txt', blob]])
  })
})
