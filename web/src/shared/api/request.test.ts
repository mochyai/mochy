import axios, { type AxiosAdapter, type InternalAxiosRequestConfig } from 'axios'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiClientError, normalizeApiError } from '@/shared/api/errors'
import { fetchWithPolicy, requestWithPolicy, touchRequestProgress } from '@/shared/api/request'
import {
  nativeTransport,
  setTransport,
  transportAdapter,
  transportFetch,
} from '@/shared/api/transport'

describe('api request policy', () => {
  afterEach(() => {
    setTransport()
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('keeps an idempotent submission through an outage with bounded delays', async () => {
    vi.useFakeTimers()
    const task = vi
      .fn()
      .mockRejectedValue(
        new ApiClientError({ kind: 'network', message: 'offline', retryable: true })
      )
    const result = requestWithPolicy(task, {
      retryCount: Infinity,
      retryDelayMs: 1000,
      retryMaxDelayMs: 5000,
    })
    for (const delay of [1000, 2000, 3000, 4000, 5000, 5000, 5000]) {
      const calls = task.mock.calls.length
      await vi.advanceTimersByTimeAsync(delay)
      expect(task).toHaveBeenCalledTimes(calls + 1)
    }
    task.mockResolvedValueOnce('accepted')
    await vi.advanceTimersByTimeAsync(5000)
    await expect(result).resolves.toBe('accepted')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('retries at once when the browser comes back online, not after the delay', async () => {
    vi.useFakeTimers()
    const task = vi
      .fn()
      .mockRejectedValueOnce(
        new ApiClientError({ kind: 'network', message: 'offline', retryable: true })
      )
      .mockResolvedValueOnce('accepted')
    const result = requestWithPolicy(task, { retryCount: 3, retryDelayMs: 5000 })
    await vi.advanceTimersByTimeAsync(0)
    expect(task).toHaveBeenCalledTimes(1)
    window.dispatchEvent(new Event('online'))
    await expect(result).resolves.toBe('accepted')
    expect(task).toHaveBeenCalledTimes(2)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('ends unlimited retries when the server explicitly closes the question', async () => {
    const task = vi
      .fn()
      .mockRejectedValue(
        new ApiClientError({ kind: 'http', status: 409, message: 'settled', retryable: false })
      )
    await expect(requestWithPolicy(task, { retryCount: Infinity })).rejects.toMatchObject({
      status: 409,
    })
    expect(task).toHaveBeenCalledTimes(1)
  })

  it('requestWithPolicy 会在网络错误时重试', async () => {
    const task = vi
      .fn()
      .mockRejectedValueOnce(
        new ApiClientError({
          kind: 'network',
          message: 'network down',
          retryable: true,
        })
      )
      .mockResolvedValueOnce('ok')

    const result = await requestWithPolicy(async (signal) => task(signal), {
      retryCount: 1,
      retryDelayMs: 1,
      timeoutMs: 1000,
    })

    expect(result).toBe('ok')
    expect(task).toHaveBeenCalledTimes(2)
  })

  it('requestWithPolicy 会在超时时返回 timeout 错误', async () => {
    vi.useFakeTimers()

    const pendingPromise = requestWithPolicy(
      async (signal) => {
        await new Promise((_, reject) => {
          signal.addEventListener(
            'abort',
            () => {
              const abortError = new Error('aborted')
              abortError.name = 'AbortError'
              reject(abortError)
            },
            { once: true }
          )
        })
        return 'done'
      },
      {
        retryCount: 0,
        timeoutMs: 10,
      }
    )

    const assertion = expect(pendingPromise).rejects.toMatchObject({
      kind: 'timeout',
    })

    await vi.advanceTimersByTimeAsync(20)
    await assertion
  })

  it('fetchWithPolicy 在 401 时触发 unauthorized 回调', async () => {
    const unauthorizedSpy = vi.fn()
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ msg: 'not logged in' }), {
        status: 401,
        headers: {
          'content-type': 'application/json',
        },
      })
    )

    await expect(
      fetchWithPolicy(
        'http://localhost/test',
        { method: 'GET' },
        {
          retryCount: 0,
          timeoutMs: 1000,
          onUnauthorized: unauthorizedSpy,
        }
      )
    ).rejects.toMatchObject({
      kind: 'unauthorized',
    })

    expect(fetchSpy).toHaveBeenCalledTimes(1)
    expect(unauthorizedSpy).toHaveBeenCalledTimes(1)
  })

  it('fetchWithPolicy 在 5xx 时重试并成功返回', async () => {
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(
        new Response('temporary unavailable', {
          status: 503,
          statusText: 'Service Unavailable',
        })
      )
      .mockResolvedValueOnce(
        new Response('ok', {
          status: 200,
        })
      )

    const response = await fetchWithPolicy(
      'http://localhost/test',
      { method: 'GET' },
      {
        retryCount: 1,
        retryDelayMs: 1,
        timeoutMs: 1000,
      }
    )

    expect(fetchSpy).toHaveBeenCalledTimes(2)
    await expect(response.text()).resolves.toBe('ok')
  })

  it('keeps an active request alive past timeoutMs when progress resets the idle timer', async () => {
    vi.useFakeTimers()
    let activeSignal: AbortSignal | undefined
    let finishTask: ((value: string) => void) | undefined

    const pending = requestWithPolicy(
      (signal) => {
        activeSignal = signal
        return new Promise<string>((resolve, reject) => {
          finishTask = resolve
          signal.addEventListener(
            'abort',
            () => reject(new DOMException('The operation was aborted.', 'AbortError')),
            { once: true }
          )
        })
      },
      { retryCount: 0, timeoutMs: 10000 }
    )

    // Total elapsed 12s exceeds the 10s idle timeout, but each chunk arrives within 4s.
    for (let i = 0; i < 3; i++) {
      await vi.advanceTimersByTimeAsync(4000)
      touchRequestProgress(activeSignal)
    }
    expect(activeSignal?.aborted).toBe(false)

    finishTask?.('done')
    await expect(pending).resolves.toBe('done')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('aborts with timeout after an idle gap following earlier progress', async () => {
    vi.useFakeTimers()
    let activeSignal: AbortSignal | undefined

    const pending = requestWithPolicy(
      (signal) => {
        activeSignal = signal
        return new Promise<string>((_, reject) => {
          signal.addEventListener(
            'abort',
            () => reject(new DOMException('The operation was aborted.', 'AbortError')),
            { once: true }
          )
        })
      },
      { retryCount: 0, timeoutMs: 10000 }
    )
    const assertion = expect(pending).rejects.toMatchObject({ kind: 'timeout' })

    await vi.advanceTimersByTimeAsync(6000)
    touchRequestProgress(activeSignal)
    await vi.advanceTimersByTimeAsync(9999)
    expect(activeSignal?.aborted).toBe(false)

    await vi.advanceTimersByTimeAsync(1)
    await assertion
    expect(vi.getTimerCount()).toBe(0)
  })

  it('transportAdapter chains onDownloadProgress to reset idle timeout and preserves caller callback', async () => {
    vi.useFakeTimers()
    let capturedConfig: InternalAxiosRequestConfig | undefined
    let resolveAdapter:
      | ((value: {
          data: string
          status: number
          statusText: string
          headers: Record<string, string>
          config: InternalAxiosRequestConfig
        }) => void)
      | undefined

    const mockAdapter: AxiosAdapter = (config) => {
      capturedConfig = config
      return new Promise((resolve, reject) => {
        resolveAdapter = resolve
        ;(config.signal as AbortSignal | undefined)?.addEventListener(
          'abort',
          () => reject(new DOMException('The operation was aborted.', 'AbortError')),
          { once: true }
        )
      })
    }
    setTransport({ fetch: nativeTransport.fetch, adapter: mockAdapter })

    const callerProgress = vi.fn()
    const pending = requestWithPolicy(
      async (signal) => {
        const res = await axios.get<string>('http://test/stream-json', {
          adapter: transportAdapter,
          signal,
          onDownloadProgress: callerProgress,
        })
        return res.data
      },
      { retryCount: 0, timeoutMs: 10000 }
    )

    await vi.advanceTimersByTimeAsync(5000)
    capturedConfig?.onDownloadProgress?.({ loaded: 100, bytes: 100, lengthComputable: false })
    await vi.advanceTimersByTimeAsync(5000)
    capturedConfig?.onDownloadProgress?.({ loaded: 200, bytes: 100, lengthComputable: false })
    await vi.advanceTimersByTimeAsync(5000)

    expect(callerProgress).toHaveBeenCalledTimes(2)
    expect((capturedConfig?.signal as AbortSignal | undefined)?.aborted).toBe(false)

    if (!capturedConfig) throw new Error('expected adapter config')
    resolveAdapter?.({
      data: 'payload',
      status: 200,
      statusText: 'OK',
      headers: {},
      config: capturedConfig,
    })
    await expect(pending).resolves.toBe('payload')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('transportFetch resets idle timeout when response headers resolve', async () => {
    vi.useFakeTimers()
    let resolveHeaders: ((response: Response) => void) | undefined
    let finishBody: (() => void) | undefined

    setTransport({
      fetch: (_input, init) =>
        new Promise<Response>((resolve, reject) => {
          resolveHeaders = resolve
          init?.signal?.addEventListener(
            'abort',
            () => reject(new DOMException('The operation was aborted.', 'AbortError')),
            { once: true }
          )
        }),
      adapter: nativeTransport.adapter,
    })

    const pending = requestWithPolicy(
      async (signal) => {
        const response = await transportFetch('http://test/data', { signal })
        await new Promise<void>((resolve, reject) => {
          finishBody = resolve
          signal.addEventListener(
            'abort',
            () => reject(new DOMException('The operation was aborted.', 'AbortError')),
            { once: true }
          )
        })
        return response.status
      },
      { retryCount: 0, timeoutMs: 10000 }
    )

    // Headers arrive at 7s, resetting the 10s idle timer so a 7s body read still succeeds (14s total).
    await vi.advanceTimersByTimeAsync(7000)
    resolveHeaders?.(new Response('ok', { status: 200 }))
    await vi.advanceTimersByTimeAsync(7000)
    finishBody?.()

    await expect(pending).resolves.toBe(200)
    expect(vi.getTimerCount()).toBe(0)
  })

  // An adapter that never answers until aborted; the test drives its progress.
  const hangingAdapter =
    (configs: InternalAxiosRequestConfig[]): AxiosAdapter =>
    (config) => {
      configs.push(config)
      return new Promise((_, reject) => {
        ;(config.signal as AbortSignal | undefined)?.addEventListener(
          'abort',
          () => reject(new axios.CanceledError(undefined, undefined, config)),
          { once: true }
        )
      })
    }

  it('upload progress resets the idle timeout of a body request without a caller callback', async () => {
    vi.useFakeTimers()
    const configs: InternalAxiosRequestConfig[] = []
    setTransport({ fetch: nativeTransport.fetch, adapter: hangingAdapter(configs) })
    const pending = requestWithPolicy(
      (signal) => axios.put('http://test/upload', 'bytes', { adapter: transportAdapter, signal }),
      { retryCount: 0, timeoutMs: 10000 }
    )
    const result = pending.then(
      () => 'resolved',
      (error: unknown) => error
    )
    await vi.advanceTimersByTimeAsync(0)
    const upload = configs[0]!.onUploadProgress
    expect(upload).toBeTypeOf('function')
    // 30s in all, each progress event within 5s: still running.
    for (let i = 0; i < 6; i++) {
      await vi.advanceTimersByTimeAsync(5000)
      upload!({ loaded: (i + 1) * 100, bytes: 100, lengthComputable: false })
    }
    expect((configs[0]!.signal as AbortSignal).aborted).toBe(false)
    await vi.advanceTimersByTimeAsync(9999)
    expect((configs[0]!.signal as AbortSignal).aborted).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    expect(await result).toMatchObject({ kind: 'timeout' })
  })

  it('upload progress still reaches the caller callback', async () => {
    vi.useFakeTimers()
    const configs: InternalAxiosRequestConfig[] = []
    setTransport({ fetch: nativeTransport.fetch, adapter: hangingAdapter(configs) })
    const callerProgress = vi.fn()
    const controller = new AbortController()
    const pending = requestWithPolicy(
      (signal) =>
        axios.post('http://test/upload', 'bytes', {
          adapter: transportAdapter,
          signal,
          onUploadProgress: callerProgress,
        }),
      { retryCount: 0, timeoutMs: 10000 },
      controller.signal
    ).catch(() => undefined)
    await vi.advanceTimersByTimeAsync(0)
    configs[0]!.onUploadProgress!({ loaded: 1, bytes: 1, lengthComputable: false })
    expect(callerProgress).toHaveBeenCalledOnce()
    controller.abort()
    await pending
  })

  it('a request without a body gets no upload listener', async () => {
    vi.useFakeTimers()
    const configs: InternalAxiosRequestConfig[] = []
    setTransport({ fetch: nativeTransport.fetch, adapter: hangingAdapter(configs) })
    const controller = new AbortController()
    const pending = requestWithPolicy(
      (signal) => axios.get('http://test/read', { adapter: transportAdapter, signal }),
      { retryCount: 0, timeoutMs: 10000 },
      controller.signal
    ).catch(() => undefined)
    await vi.advanceTimersByTimeAsync(0)
    expect(configs[0]!.onUploadProgress).toBeUndefined()
    expect(configs[0]!.onDownloadProgress).toBeTypeOf('function')
    controller.abort()
    await pending
  })

  it('a caller abort of an axios request is an abort and is never retried', async () => {
    vi.useFakeTimers()
    const configs: InternalAxiosRequestConfig[] = []
    setTransport({ fetch: nativeTransport.fetch, adapter: hangingAdapter(configs) })
    const controller = new AbortController()
    const onRetry = vi.fn()
    const result = requestWithPolicy(
      (signal) => axios.get('http://test/read', { adapter: transportAdapter, signal }),
      { retryCount: 3, retryDelayMs: 1, onRetry },
      controller.signal
    ).then(
      () => 'resolved',
      (error: unknown) => error
    )
    await vi.advanceTimersByTimeAsync(0)
    controller.abort()
    await vi.advanceTimersByTimeAsync(100)
    expect(await result).toMatchObject({ kind: 'abort', retryable: false })
    expect(configs).toHaveLength(1)
    expect(onRetry).not.toHaveBeenCalled()
  })

  it('an idle timeout of an axios request stays a retryable timeout', async () => {
    vi.useFakeTimers()
    const configs: InternalAxiosRequestConfig[] = []
    setTransport({ fetch: nativeTransport.fetch, adapter: hangingAdapter(configs) })
    const result = requestWithPolicy(
      (signal) => axios.get('http://test/read', { adapter: transportAdapter, signal }),
      { retryCount: 1, retryDelayMs: 1, timeoutMs: 1000 }
    ).then(
      () => 'resolved',
      (error: unknown) => error
    )
    await vi.advanceTimersByTimeAsync(1000)
    expect(configs).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1001)
    expect(await result).toMatchObject({ kind: 'timeout', retryable: true })
    expect(configs).toHaveLength(2)
  })

  it('normalizes a cancelled axios request to a non-retryable abort', () => {
    expect(normalizeApiError(new axios.CanceledError())).toMatchObject({
      kind: 'abort',
      retryable: false,
    })
  })

  it('normalizes an abort during retry sleep to a non-retryable ApiClientError', async () => {
    vi.useFakeTimers()
    const controller = new AbortController()
    const task = vi
      .fn()
      .mockRejectedValue(
        new ApiClientError({ kind: 'network', message: 'offline', retryable: true })
      )
    const pending = requestWithPolicy(
      task,
      { retryCount: Infinity, retryDelayMs: 5000 },
      controller.signal
    )
    const assertion = expect(pending).rejects.toMatchObject({
      name: 'ApiClientError',
      kind: 'abort',
      retryable: false,
    })

    await vi.advanceTimersByTimeAsync(0)
    expect(task).toHaveBeenCalledTimes(1)
    controller.abort()
    await assertion
    expect(vi.getTimerCount()).toBe(0)
  })

  it('rejects immediately with abort when the caller signal is already aborted or aborts during failure', async () => {
    const preAborted = new AbortController()
    preAborted.abort()
    const skippedTask = vi.fn()
    await expect(
      requestWithPolicy(skippedTask, { retryCount: Infinity }, preAborted.signal)
    ).rejects.toMatchObject({ kind: 'abort', retryable: false })
    expect(skippedTask).not.toHaveBeenCalled()

    const raceController = new AbortController()
    const onRetry = vi.fn()
    const racingTask = vi.fn(async () => {
      raceController.abort()
      throw new ApiClientError({ kind: 'http', status: 503, message: 'HTTP 503', retryable: true })
    })
    await expect(
      requestWithPolicy(racingTask, { retryCount: Infinity, onRetry }, raceController.signal)
    ).rejects.toMatchObject({ kind: 'abort', retryable: false })
    expect(onRetry).not.toHaveBeenCalled()
  })
})
