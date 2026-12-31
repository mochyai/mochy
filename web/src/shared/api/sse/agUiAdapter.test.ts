import { describe, expect, it, vi } from 'vitest'
import { t } from '@/shared/i18n'
import {
  CHAT_STREAM_INCOMPLETE_CODE,
  CHAT_STREAM_RESET_CODE,
  createAgUiStreamAdapter,
} from '@/shared/api/sse/agUiAdapter'

describe('createAgUiStreamAdapter', () => {
  it('一条流只触发一次 onDone；[DONE] 不是 AG-UI 事件，不结束流', () => {
    const onDone = vi.fn()
    const adapter = createAgUiStreamAdapter({ onDone })
    const finished = JSON.stringify({ type: 'RUN_FINISHED', threadId: 't', runId: 'r' })

    adapter.handleMessage({ data: '[DONE]' })
    expect(onDone).not.toHaveBeenCalled()
    expect(() => adapter.ensureCompleted()).toThrow(t('chat.error.streamInterrupted'))
    adapter.handleMessage({ data: finished })
    adapter.handleMessage({ data: finished })

    expect(onDone).toHaveBeenCalledTimes(1)
  })

  it('把 SSE 事件 id（流 offset）随事件一并透传，缺省为 undefined', () => {
    const onEvent = vi.fn()
    const adapter = createAgUiStreamAdapter({ onEvent })
    const delta = { type: 'TEXT_MESSAGE_CONTENT', messageId: 'm', delta: 'x' }

    adapter.handleMessage({ data: JSON.stringify(delta), id: '7' })
    adapter.handleMessage({ data: JSON.stringify(delta) })

    expect(onEvent).toHaveBeenNthCalledWith(1, delta, '7')
    expect(onEvent).toHaveBeenNthCalledWith(2, delta, undefined)
  })

  it('收到 RUN_FINISHED 时触发 onEvent 和 onDone', () => {
    const onDone = vi.fn()
    const onEvent = vi.fn()
    const adapter = createAgUiStreamAdapter({ onDone, onEvent })

    adapter.handleMessage({
      data: JSON.stringify({
        type: 'RUN_FINISHED',
        threadId: 'thread_1',
        runId: 'run_1',
      }),
    })

    expect(onEvent).toHaveBeenCalledTimes(1)
    expect(onDone).toHaveBeenCalledTimes(1)
  })

  it('RUN_FINISHED 缺 runId 也会被接收（不影响结束信号）', () => {
    const onDone = vi.fn()
    const onEvent = vi.fn()
    const adapter = createAgUiStreamAdapter({ onDone, onEvent })

    adapter.handleMessage({
      data: JSON.stringify({
        type: 'RUN_FINISHED',
        threadId: 'thread_1',
        // runId 缺失
      }),
    })

    expect(onEvent).toHaveBeenCalledTimes(1)
    expect(onDone).toHaveBeenCalledTimes(1)
  })

  it('RUN_FINISHED 缺 threadId 也会被接收（优先保证流能结束）', () => {
    const onDone = vi.fn()
    const onEvent = vi.fn()
    const adapter = createAgUiStreamAdapter({ onDone, onEvent })

    adapter.handleMessage({
      data: JSON.stringify({
        type: 'RUN_FINISHED',
        // threadId 缺失
      }),
    })

    expect(onEvent).toHaveBeenCalledTimes(1)
    expect(onDone).toHaveBeenCalledTimes(1)
  })

  it('未结束时 ensureCompleted 抛出可重连的 STREAM_INCOMPLETE 错误', () => {
    const adapter = createAgUiStreamAdapter({})

    expect(() => adapter.ensureCompleted()).toThrowError(
      expect.objectContaining({
        kind: 'network',
        code: CHAT_STREAM_INCOMPLETE_CODE,
        message: t('chat.error.streamInterrupted'),
        retryable: true,
      })
    )
  })

  it('收到 mochy.stream_reset 时不透传事件，并在流结束时抛出 STREAM_RESET', () => {
    const onEvent = vi.fn()
    const onDone = vi.fn()
    const adapter = createAgUiStreamAdapter({ onEvent, onDone })

    adapter.handleMessage({
      data: JSON.stringify({ type: 'CUSTOM', name: 'stream_reset' }),
    })

    expect(onEvent).not.toHaveBeenCalled()
    expect(onDone).not.toHaveBeenCalled()
    expect(() => adapter.ensureCompleted()).toThrowError(
      expect.objectContaining({
        kind: 'network',
        code: CHAT_STREAM_RESET_CODE,
        retryable: true,
      })
    )
  })
})
