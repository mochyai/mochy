import { afterEach, describe, expect, it, vi } from 'vitest'
import { fetchWithPolicy } from '@/shared/api/request'
import { DEFAULT_SSE_IDLE_TIMEOUT_MS, streamSse } from '@/shared/api/sse/sseClient'

vi.mock('@/shared/api/request', () => ({
  fetchWithPolicy: vi.fn(),
}))

const createStreamResponse = (): Response => {
  const read = vi
    .fn()
    .mockResolvedValueOnce({ done: false, value: new Uint8Array([1]) })
    .mockResolvedValueOnce({ done: true, value: undefined })

  return {
    body: {
      getReader: () => ({ read }),
    },
  } as unknown as Response
}

describe('streamSse', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('aborts stream when signal fires during read', async () => {
    const controller = new AbortController()
    const cancel = vi.fn().mockResolvedValue(undefined)
    let reading!: () => void
    const started = new Promise<void>((resolve) => (reading = resolve))
    const read = vi.fn().mockImplementation(
      () =>
        new Promise((resolve) => {
          reading()
          controller.signal.addEventListener('abort', () => {
            resolve({ done: true, value: undefined })
          })
        })
    )

    vi.mocked(fetchWithPolicy).mockResolvedValue({
      body: { getReader: () => ({ read, cancel }) },
    } as unknown as Response)

    const onComplete = vi.fn()
    const promise = streamSse(
      'http://localhost/sse',
      {},
      {
        signal: controller.signal,
        onComplete,
      }
    )

    await started
    controller.abort()

    await expect(promise).rejects.toThrow('The operation was aborted.')
    expect(cancel).toHaveBeenCalled()
    expect(onComplete).not.toHaveBeenCalled()
  })

  it.each(['onResponse', 'onOpen', 'onChunk', 'onMessage'])(
    'closes the connection and preserves the error when %s throws',
    async (callback) => {
      const cancel = vi.fn()
      const stream = new ReadableStream({
        start(controller) {
          controller.enqueue(new TextEncoder().encode('data: hi\n\n'))
        },
        cancel,
      })
      vi.mocked(fetchWithPolicy).mockResolvedValue(new Response(stream))
      const failure = new Error('callback failed')
      await expect(
        streamSse(
          '/sse',
          {},
          {
            [callback]: () => {
              throw failure
            },
          }
        )
      ).rejects.toBe(failure)
      expect(cancel).toHaveBeenCalledOnce()
    }
  )

  it('throws immediately if signal is already aborted', async () => {
    const controller = new AbortController()
    controller.abort()

    const cancel = vi.fn().mockResolvedValue(undefined)
    const read = vi.fn()
    vi.mocked(fetchWithPolicy).mockResolvedValue({
      body: { getReader: () => ({ read, cancel }) },
    } as unknown as Response)

    await expect(
      streamSse('http://localhost/sse', {}, { signal: controller.signal })
    ).rejects.toThrow('The operation was aborted.')
    expect(cancel).toHaveBeenCalled()
    expect(read).not.toHaveBeenCalled()
  })

  it('calls onComplete and cleans up listener on normal completion', async () => {
    const controller = new AbortController()
    vi.mocked(fetchWithPolicy).mockResolvedValue(createStreamResponse())

    vi.spyOn(TextDecoder.prototype, 'decode').mockReturnValueOnce('').mockReturnValueOnce('')

    const onComplete = vi.fn()
    const removeSpy = vi.spyOn(controller.signal, 'removeEventListener')

    await streamSse(
      'http://localhost/sse',
      {},
      {
        signal: controller.signal,
        onComplete,
      }
    )

    expect(onComplete).toHaveBeenCalledOnce()
    expect(removeSpy).toHaveBeenCalledWith('abort', expect.any(Function))
    expect(controller.signal.aborted).toBe(false)
  })

  it('正常完成时调用 onOpen 回调', async () => {
    vi.mocked(fetchWithPolicy).mockResolvedValue(createStreamResponse())
    vi.spyOn(TextDecoder.prototype, 'decode').mockReturnValue('')

    const onOpen = vi.fn()
    await streamSse('http://localhost/sse', {}, { onOpen })
    expect(onOpen).toHaveBeenCalledOnce()
  })

  it('fetchWithPolicy 抛错时 onOpen 不触发', async () => {
    vi.mocked(fetchWithPolicy).mockRejectedValue(new Error('404 not found'))

    const onOpen = vi.fn()
    await expect(streamSse('http://localhost/sse', {}, { onOpen })).rejects.toThrow('404 not found')
    expect(onOpen).not.toHaveBeenCalled()
  })

  it('会在读取结束后 flush 解码器并交给解析器处理', async () => {
    vi.mocked(fetchWithPolicy).mockResolvedValue(createStreamResponse())

    const decodeSpy = vi
      .spyOn(TextDecoder.prototype, 'decode')
      .mockReturnValueOnce('data: hel')
      .mockReturnValueOnce('lo\n\n')

    const onMessage = vi.fn()
    await streamSse('http://localhost/sse', {}, { onMessage })

    expect(decodeSpy).toHaveBeenCalledTimes(2)
    expect(decodeSpy.mock.calls[1]).toEqual([])
    expect(onMessage).toHaveBeenCalledWith({
      data: 'hello',
      event: undefined,
      id: undefined,
      retry: undefined,
    })
  })

  it('aborts a silent half-open stream after idleTimeoutMs with a retryable timeout error', async () => {
    vi.useFakeTimers()
    try {
      const cancel = vi.fn().mockResolvedValue(undefined)
      const read = vi.fn().mockReturnValue(new Promise(() => {}))
      vi.mocked(fetchWithPolicy).mockResolvedValue({
        body: { getReader: () => ({ read, cancel }) },
      } as unknown as Response)

      const promise = streamSse('http://localhost/sse', {}, { idleTimeoutMs: 500 })
      const rejection = expect(promise).rejects.toMatchObject({
        name: 'ApiClientError',
        kind: 'timeout',
        retryable: true,
      })

      await vi.advanceTimersByTimeAsync(500)
      await rejection
      expect(cancel).toHaveBeenCalledOnce()
    } finally {
      vi.useRealTimers()
    }
  })

  it('resets the idle watchdog on every chunk including keepalive comments', async () => {
    vi.useFakeTimers()
    try {
      const cancel = vi.fn().mockResolvedValue(undefined)
      const keepalive = new TextEncoder().encode(': keepalive\n\n')
      let deliver!: (r: ReadableStreamReadResult<Uint8Array>) => void
      const read = vi.fn().mockImplementation(
        () =>
          new Promise<ReadableStreamReadResult<Uint8Array>>((resolve) => {
            deliver = resolve
          })
      )
      vi.mocked(fetchWithPolicy).mockResolvedValue({
        body: { getReader: () => ({ read, cancel }) },
      } as unknown as Response)

      const onComplete = vi.fn()
      const promise = streamSse('http://localhost/sse', {}, { idleTimeoutMs: 1000, onComplete })

      await vi.advanceTimersByTimeAsync(900)
      deliver({ done: false, value: keepalive })
      await Promise.resolve()

      await vi.advanceTimersByTimeAsync(900)
      expect(cancel).not.toHaveBeenCalled()

      deliver({ done: true, value: undefined })
      await promise
      expect(onComplete).toHaveBeenCalledOnce()
      expect(DEFAULT_SSE_IDLE_TIMEOUT_MS).toBe(45_000)
    } finally {
      vi.useRealTimers()
    }
  })

  it('preserves the original read error when reader.cancel is missing or throws', async () => {
    const readError = new TypeError('connection reset')
    vi.mocked(fetchWithPolicy).mockResolvedValueOnce({
      body: { getReader: () => ({ read: vi.fn().mockRejectedValue(readError) }) },
    } as unknown as Response)
    await expect(streamSse('http://localhost/sse', {})).rejects.toBe(readError)

    vi.mocked(fetchWithPolicy).mockResolvedValueOnce({
      body: {
        getReader: () => ({
          read: vi.fn().mockRejectedValue(readError),
          cancel: vi.fn(() => {
            throw new Error('cancel exploded')
          }),
        }),
      },
    } as unknown as Response)
    await expect(streamSse('http://localhost/sse', {})).rejects.toBe(readError)

    vi.mocked(fetchWithPolicy).mockResolvedValueOnce({
      body: {
        getReader: () => ({
          read: vi.fn().mockRejectedValue(readError),
          cancel: vi.fn().mockRejectedValue(new Error('cancel rejected')),
        }),
      },
    } as unknown as Response)
    await expect(streamSse('http://localhost/sse', {})).rejects.toBe(readError)
  })
})
