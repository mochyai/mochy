import axios, { AxiosError, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { uploadFileToS3 } from '@/shared/composables/useFileUpload'
import { chatApiClient, getRuntimeApiOrigin, setBaseUrl } from './base'
import { UPLOAD_IDLE_MS, uploadToPresignedUrl, uploadViaBackendProxy } from './fileUploadApi'
import { nativeTransport, setTransport } from './transport'

const reply = (config: InternalAxiosRequestConfig, data: unknown = {}): AxiosResponse => ({
  config,
  data,
  status: 200,
  statusText: 'OK',
  headers: {},
})
const presign = { upload_url: 'https://storage.test/photo.jpg', s3_key: 'photo.jpg' }
const file = () => new File(['image bytes'], 'photo.jpg', { type: 'image/jpeg' })
const progress = (config: InternalAxiosRequestConfig, loaded: number, total?: number) =>
  config.onUploadProgress?.({ loaded, total, bytes: loaded, lengthComputable: total !== undefined })

afterEach(() => {
  setTransport()
  delete chatApiClient.defaults.headers.common.Authorization
})

describe('image upload transport', () => {
  it('reports real direct-upload progress without sending API credentials to object storage', async () => {
    chatApiClient.defaults.headers.common.Authorization = 'Bearer test-api-only'
    const updates = vi.fn()
    let confirm!: () => void
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/files/presign-upload') {
          expect(config.headers.get('Authorization')).toBe('Bearer test-api-only')
          return reply(config, presign)
        }
        expect(config.url).toBe(presign.upload_url)
        expect(config.headers.get('Authorization')).toBeUndefined()
        expect(config.headers.get('Content-Type')).toBe('image/jpeg')
        progress(config, 4, 16)
        progress(config, 16, 16)
        await new Promise<void>((resolve) => (confirm = resolve))
        return reply(config)
      },
    })
    let finished = false
    const result = uploadFileToS3(file(), undefined, undefined, { onProgress: updates }).then(
      (r) => {
        finished = true
        return r
      }
    )
    await vi.waitFor(() => expect(updates.mock.calls.map(([p]) => p)).toEqual([0, 25, 100]))
    expect(finished).toBe(false)
    confirm()
    await expect(result).resolves.toEqual({ s3Key: 'photo.jpg', method: 'direct' })
  })

  it('resets progress on proxy fallback and reports unknown lengths without a fake percentage', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    const updates = vi.fn()
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/files/presign-upload') return reply(config, presign)
        if (config.url === presign.upload_url) {
          progress(config, 75, 100)
          throw new Error('CORS failure')
        }
        expect(config.url).toBe('/api/files/upload')
        progress(config, 30)
        progress(config, 50, 100)
        return reply(config, { s3_key: 'proxy.jpg' })
      },
    })
    await expect(
      uploadFileToS3(file(), undefined, undefined, { onProgress: updates })
    ).resolves.toEqual({
      s3Key: 'proxy.jpg',
      method: 'proxy',
    })
    expect(updates.mock.calls.map(([p]) => p)).toEqual([0, 75, 0, null, 50])
  })

  it('does not start a proxy upload after the user removes an in-flight image', async () => {
    const controller = new AbortController()
    const urls: string[] = []
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        urls.push(config.url!)
        if (config.url === '/api/files/presign-upload') return reply(config, presign)
        return new Promise((_resolve, reject) => {
          config.signal?.addEventListener?.('abort', () => reject(new axios.CanceledError()))
        })
      },
    })
    const result = uploadFileToS3(file(), undefined, undefined, { signal: controller.signal })
    const rejected = expect(result).rejects.toBeInstanceOf(Error)
    await vi.waitFor(() => expect(urls).toContain(presign.upload_url))
    controller.abort()
    await rejected
    expect(urls.some((url) => url.includes('/api/files/upload'))).toBe(false)
  })

  it('preserves the backend rejection reason after both upload routes fail', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/files/presign-upload') return reply(config, presign)
        if (config.url === presign.upload_url) throw new Error('Network failure')
        throw new AxiosError(
          'Request failed with status code 413',
          'ERR_BAD_REQUEST',
          config,
          undefined,
          {
            ...reply(config, { error: 'file too large: max 104857600 bytes' }),
            status: 413,
          }
        )
      },
    })
    await expect(uploadFileToS3(file())).rejects.toThrow('file too large: max 104857600 bytes')
  })
})

describe('staged attachment fallback', () => {
  const signUrl = '/api/files/presign-upload'
  const proxyUrl = '/api/files/upload'
  const urls: Array<string | undefined> = []
  let put: InternalAxiosRequestConfig
  let confirm: () => void

  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    urls.length = 0
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        urls.push(config.url)
        if (config.url === signUrl) return reply(config, presign)
        if (config.url === proxyUrl) {
          progress(config, 40, 100)
          return reply(config, { s3_key: 'proxy.jpg' })
        }
        put = config
        await new Promise<void>((resolve, reject) => {
          confirm = resolve
          config.signal?.addEventListener?.('abort', () => reject(new axios.CanceledError()))
        })
        return reply(config)
      },
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('switches after 12 seconds without bytes and ignores delayed PUT progress', async () => {
    const updates = vi.fn()
    const result = uploadFileToS3(file(), undefined, undefined, { onProgress: updates })
    await vi.advanceTimersByTimeAsync(11_999)
    progress(put, 0, 100)
    expect(urls).toEqual([signUrl, presign.upload_url])
    await vi.advanceTimersByTimeAsync(1)
    expect(put.signal?.aborted).toBe(true)
    await expect(result).resolves.toEqual({ method: 'proxy', s3Key: 'proxy.jpg' })
    progress(put, 100, 100)
    expect(updates.mock.calls.flat()).toEqual([0, 0, 0, 40])
    expect(urls).toEqual([signUrl, presign.upload_url, proxyUrl])
    expect(vi.getTimerCount()).toBe(0)
  })

  it('switches after 25 seconds without new bytes even without a progress callback', async () => {
    const result = uploadFileToS3(file())
    await vi.advanceTimersByTimeAsync(11_000)
    progress(put, 1)
    await vi.advanceTimersByTimeAsync(24_999)
    progress(put, 1)
    expect(put.signal?.aborted).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    expect(put.signal?.aborted).toBe(true)
    await expect(result).resolves.toEqual({ method: 'proxy', s3Key: 'proxy.jpg' })
    expect(urls).toEqual([signUrl, presign.upload_url, proxyUrl])
  })

  it('keeps a slow direct transfer alive and waits for confirmation after the final byte', async () => {
    const result = uploadFileToS3(file())
    await vi.advanceTimersByTimeAsync(10_000)
    for (let sent = 1; sent < 10; sent++) {
      progress(put, sent, 10)
      await vi.advanceTimersByTimeAsync(24_000)
    }
    progress(put, 10, 10)
    await vi.advanceTimersByTimeAsync(119_999)
    expect(put.signal?.aborted).toBe(false)
    confirm()
    await expect(result).resolves.toEqual({ method: 'direct', s3Key: presign.s3_key })
    expect(urls).toEqual([signUrl, presign.upload_url])
    expect(vi.getTimerCount()).toBe(0)
  })

  it.each(['known', 'unknown', 'empty'])(
    'uses only the proxy key when confirmation is lost (%s size)',
    async (size) => {
      const body = size === 'empty' ? new File([], 'empty.txt') : file()
      const result = uploadFileToS3(body)
      await vi.advanceTimersByTimeAsync(0)
      if (body.size) progress(put, body.size, size === 'known' ? body.size : undefined)
      await vi.advanceTimersByTimeAsync(119_999)
      expect(put.signal?.aborted).toBe(false)
      await vi.advanceTimersByTimeAsync(1)
      expect(put.signal?.aborted).toBe(true)
      await expect(result).resolves.toEqual({ method: 'proxy', s3Key: 'proxy.jpg' })
      expect(urls).toEqual([signUrl, presign.upload_url, proxyUrl])
    }
  )

  it('does not start a proxy when removal races the timeout', async () => {
    const controller = new AbortController()
    const result = uploadFileToS3(file(), undefined, undefined, { signal: controller.signal })
    const rejected = expect(result).rejects.toBeInstanceOf(Error)
    await vi.advanceTimersByTimeAsync(0)
    put.signal?.addEventListener?.('abort', () => controller.abort())
    await vi.advanceTimersByTimeAsync(12_000)
    await rejected
    expect(urls).toEqual([signUrl, presign.upload_url])
  })

  it('never sends a request for a pre-cancelled upload', async () => {
    const controller = new AbortController()
    controller.abort()
    await expect(
      uploadFileToS3(file(), undefined, undefined, { signal: controller.signal })
    ).rejects.toMatchObject({ kind: 'abort' })
    expect(urls).toEqual([])
  })

  function failAt(
    stage: 'presign' | 'put',
    status: number,
    body: unknown = { error: 'refused', message: 'original reason' }
  ) {
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        urls.push(config.url)
        if (config.url === proxyUrl) return reply(config, { s3_key: 'proxy.jpg' })
        if (stage === 'put' && config.url === signUrl) return reply(config, presign)
        throw new AxiosError('failed', undefined, config, undefined, {
          ...reply(config, body),
          status,
        })
      },
    })
  }

  for (const stage of ['presign', 'put'] as const) {
    it.each([401, 402, 403, 413, 429, 507])(`stops on ${stage} rejection %i`, async (status) => {
      failAt(stage, status)
      await expect(uploadFileToS3(file())).rejects.toMatchObject({
        status,
        message: 'original reason',
      })
      expect(urls).toEqual(stage === 'presign' ? [signUrl] : [signUrl, presign.upload_url])
    })
  }

  it.each(['quota_exceeded', 'file_too_large'])(
    'respects explicit %s even on a server error',
    async (code) => {
      failAt('presign', 500, { error: code, message: 'original reason' })
      await expect(uploadFileToS3(file())).rejects.toMatchObject({ code })
      expect(urls).toEqual([signUrl])
    }
  )

  it('preserves input validation errors from presign', async () => {
    failAt('presign', 400, { error: 'invalid_input', message: 'original reason' })
    await expect(uploadFileToS3(file())).rejects.toMatchObject({ code: 'invalid_input' })
    expect(urls).toEqual([signUrl])
  })

  it.each([404, 405, 501, 503])(
    'uses the proxy for unavailable presigning (%i)',
    async (status) => {
      failAt('presign', status)
      await expect(uploadFileToS3(file())).resolves.toEqual({ method: 'proxy', s3Key: 'proxy.jpg' })
      expect(urls).toEqual([signUrl, proxyUrl])
    }
  )

  it('does not resend a PUT rejected as too large in a storage XML response', async () => {
    const body = `<?xml version="1.0" encoding="UTF-8"?>
      <Error><Code>EntityTooLarge</Code><Message>Your proposed upload exceeds the maximum allowed size.</Message></Error>`
    failAt('put', 400, body)
    await expect(uploadFileToS3(file())).rejects.toMatchObject({ status: 400, cause: body })
    expect(urls).toEqual([signUrl, presign.upload_url])
  })

  it('falls back when storage cannot accept the signed request', async () => {
    failAt('put', 400, '<Error><Code>InvalidRequest</Code></Error>')
    await expect(uploadFileToS3(file())).resolves.toEqual({ method: 'proxy', s3Key: 'proxy.jpg' })
    expect(urls).toEqual([signUrl, presign.upload_url, proxyUrl])
  })
})

describe('uploads without a progress callback', () => {
  afterEach(() => vi.useRealTimers())

  // Both routes a folder upload takes, called without onProgress.
  for (const [route, upload] of [
    ['direct', () => uploadToPresignedUrl(presign.upload_url, file(), 'image/jpeg')],
    ['proxy', () => uploadViaBackendProxy(file(), 'docs')],
  ] as const) {
    it(`a ${route} upload runs as long as bytes keep going out, and ends ${UPLOAD_IDLE_MS / 1000}s after they stop`, async () => {
      vi.useFakeTimers()
      let sent: InternalAxiosRequestConfig | undefined
      setTransport({
        ...nativeTransport,
        adapter: (config) => {
          sent = config
          return new Promise((_, reject) =>
            (config.signal as AbortSignal).addEventListener('abort', () =>
              reject(new axios.CanceledError(undefined, undefined, config))
            )
          )
        },
      })
      const result = upload().then(
        () => 'resolved',
        (error: unknown) => error
      )
      await vi.advanceTimersByTimeAsync(0)
      // Ten minutes in all, a progress event every minute.
      for (let minute = 1; minute <= 10; minute++) {
        await vi.advanceTimersByTimeAsync(60_000)
        progress(sent!, minute * 1000, 10_000)
      }
      expect((sent!.signal as AbortSignal).aborted).toBe(false)
      await vi.advanceTimersByTimeAsync(UPLOAD_IDLE_MS - 1)
      expect((sent!.signal as AbortSignal).aborted).toBe(false)
      await vi.advanceTimersByTimeAsync(1)
      expect(await result).toMatchObject({ kind: 'timeout' })
    })
  }
})

describe('single-entity measured upload with commit and fallback', () => {
  it('declares size, sha256, and idem_key, sends presign headers, and commits the uploaded object', async () => {
    const calls: Array<{ url?: string; body?: unknown; headers?: Record<string, unknown> }> = []
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        calls.push({
          url: config.url,
          body: typeof config.data === 'string' ? JSON.parse(config.data) : config.data,
          headers: config.headers?.toJSON?.() as Record<string, unknown> | undefined,
        })
        if (config.url === '/api/files/presign-upload') {
          return reply(config, {
            signed_url: 'https://storage.test/u/1/o/obj_1',
            headers: { 'x-amz-checksum-sha256': 'abc123' },
            upload_id: 'up_1',
            object_id: 'obj_1',
            s3_key: 'u/1/o/obj_1',
            mode: 'direct',
          })
        }
        if (config.url === 'https://storage.test/u/1/o/obj_1') {
          expect(config.headers.get('x-amz-checksum-sha256')).toBe('abc123')
          return reply(config)
        }
        expect(config.url).toBe('/api/files/commit')
        return reply(config, {
          object_id: 'obj_1',
          s3_key: 'u/1/o/obj_1',
          name: 'report.pdf',
          mime: 'application/pdf',
          size: 5,
        })
      },
    })
    const doc = new File(['hello'], 'report.pdf', { type: 'application/pdf' })
    const result = await uploadFileToS3(doc, undefined, 'report.pdf', {
      measured: true,
      idemKey: 'idem-1',
    })
    expect(result).toEqual({ s3Key: 'u/1/o/obj_1', objectId: 'obj_1', method: 'direct' })
    expect(calls[0]?.body).toMatchObject({
      filename: 'report.pdf',
      mime: 'application/pdf',
      content_type: 'application/pdf',
      size: 5,
      idem_key: 'idem-1',
    })
    expect((calls[0]?.body as { sha256?: string }).sha256).toMatch(/^[a-f0-9]{64}$/)
    expect(calls[2]?.body).toEqual({ upload_id: 'up_1', object_id: 'obj_1' })
  })

  it('falls back to /api/files/upload relay with idem_key when direct PUT fails, but never bypasses 403', async () => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    let relayForm: FormData | undefined
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/files/presign-upload') {
          return reply(config, {
            upload_url: 'https://storage.test/u/1/o/obj_2',
            upload_id: 'up_2',
            object_id: 'obj_2',
            mode: 'direct',
          })
        }
        if (config.url === 'https://storage.test/u/1/o/obj_2') {
          throw new Error('Network unreachable')
        }
        relayForm = config.data as FormData
        return reply(config, { object_id: 'obj_2', s3_key: 'u/1/o/obj_2', name: 'data.csv' })
      },
    })
    const csv = new File(['a,b'], 'data.csv', { type: 'text/csv' })
    await expect(
      uploadFileToS3(csv, undefined, 'data.csv', { measured: true, idemKey: 'idem-2' })
    ).resolves.toEqual({ s3Key: 'u/1/o/obj_2', objectId: 'obj_2', method: 'proxy' })
    expect(relayForm?.get('idem_key')).toBe('idem-2')

    const urls: Array<string | undefined> = []
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        urls.push(config.url)
        if (config.url === '/api/files/presign-upload') {
          return reply(config, {
            upload_url: 'https://storage.test/u/1/o/obj_3',
            upload_id: 'up_3',
            object_id: 'obj_3',
          })
        }
        throw new AxiosError('Forbidden', undefined, config, undefined, {
          ...reply(config, { error: 'forbidden', message: 'denied' }),
          status: 403,
        })
      },
    })
    await expect(
      uploadFileToS3(csv, undefined, 'data.csv', { measured: true })
    ).rejects.toMatchObject({
      status: 403,
    })
    expect(urls).toEqual(['/api/files/presign-upload', 'https://storage.test/u/1/o/obj_3'])
  })

  it('resolves server-relative signed PUT URLs against runtime API origin without API auth headers', async () => {
    const prevOrigin = getRuntimeApiOrigin()
    chatApiClient.defaults.headers.common.Authorization = 'Bearer secret-token'
    setBaseUrl('https://api.example.test')
    const seen: Array<{ url?: string; auth?: unknown }> = []
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        seen.push({ url: config.url, auth: config.headers.get('Authorization') })
        return reply(config)
      },
    })
    try {
      await uploadToPresignedUrl('/api/signed/cloud-space/grant-1', file(), 'text/plain')
      await uploadToPresignedUrl('https://storage.example.test/obj-1', file(), 'text/plain')
    } finally {
      setBaseUrl(prevOrigin)
    }
    expect(seen).toEqual([
      { url: 'https://api.example.test/api/signed/cloud-space/grant-1', auth: undefined },
      { url: 'https://storage.example.test/obj-1', auth: undefined },
    ])
  })
})

describe('raw byte upload progress callback', () => {
  it('forwards loaded and optional total bytes for both direct PUT and proxy uploads', async () => {
    const directEvents: Array<[number, number | undefined]> = []
    const proxyEvents: Array<[number, number | undefined]> = []
    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === presign.upload_url) {
          progress(config, 256, 1024)
          progress(config, 1024)
          return reply(config)
        }
        progress(config, 512, 1200)
        progress(config, 900)
        return reply(config, { s3_key: 'proxy.jpg' })
      },
    })

    await uploadToPresignedUrl(presign.upload_url, file(), 'image/jpeg', {
      onProgress: (loaded, total) => directEvents.push([loaded, total]),
    })
    await uploadViaBackendProxy(file(), 'docs', 'photo.jpg', {
      onProgress: (loaded, total) => proxyEvents.push([loaded, total]),
    })

    expect(directEvents).toEqual([
      [256, 1024],
      [1024, undefined],
    ])
    expect(proxyEvents).toEqual([
      [512, 1200],
      [900, undefined],
    ])
  })
})
