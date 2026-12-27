import type { AguiEvent } from '@/shared/types'
import { ApiClientError } from '@/shared/api/errors'
import { t } from '@/shared/i18n'
import type { SseMessage } from '@/shared/api/sse/types'
import { parseAgUiEventPayload } from '@/shared/api/sse/guards'
import { createWireReader, mochyName } from '@/shared/api/sse/mochyProfile'

export const CHAT_STREAM_RESET_CODE = 'STREAM_RESET'
export const CHAT_STREAM_INCOMPLETE_CODE = 'STREAM_INCOMPLETE'
export const CHAT_STREAM_INTERRUPTED_MESSAGE = '流式连接中断，请重新发送。' // i18n-match

interface AgUiStreamCallbacks {
  /** One AG-UI 1.0 event; `id` is the SSE event id (the server stream offset), when present. */
  onEvent?: (event: AguiEvent, id?: string) => void
  onDone?: () => void
}

// One adapter reads one connection: its RUN_STARTED says which profile it is
// (mochyProfile), and every event goes on in its AG-UI 1.0 form.
export const createAgUiStreamAdapter = (callbacks: AgUiStreamCallbacks) => {
  const read = createWireReader()
  let doneNotified = false
  let streamReset = false
  let invalidPayloadWarned = false

  const notifyDone = () => {
    if (doneNotified) return
    doneNotified = true
    callbacks.onDone?.()
  }

  const warnInvalidPayloadOnce = (kind: string, payload: string): void => {
    if (invalidPayloadWarned) return
    invalidPayloadWarned = true

    // 只在开发环境提醒一次，避免线上刷屏/影响性能。
    if (!import.meta.env.DEV || import.meta.env.MODE === 'test') return

    const sample = payload.length > 200 ? `${payload.slice(0, 200)}...` : payload
    console.warn('[AG-UI SSE] Ignore invalid payload:', kind, sample)
  }

  const handleMessage = (message: SseMessage): void => {
    const payload = message.data.trim()
    if (!payload) return

    const parsed = parseAgUiEventPayload(payload, (info) => {
      warnInvalidPayloadOnce(info.kind, info.payload)
    })
    // 非预期 payload：忽略即可（避免流式过程中 UI 被异常数据打断）
    if (!parsed) return
    const event = read(parsed)
    if (!event) {
      warnInvalidPayloadOnce('schema_mismatch', payload)
      return
    }

    if (event.type === 'CUSTOM' && mochyName(event) === 'stream_reset') {
      streamReset = true
      return
    }

    callbacks.onEvent?.(event, message.id)
    if (event.type === 'RUN_FINISHED' || event.type === 'RUN_ERROR') {
      notifyDone()
    }
  }

  const ensureCompleted = (): void => {
    if (doneNotified) return
    throw new ApiClientError({
      kind: 'network',
      code: streamReset ? CHAT_STREAM_RESET_CODE : CHAT_STREAM_INCOMPLETE_CODE,
      message: t('chat.error.streamInterrupted'),
      retryable: true,
    })
  }

  return {
    handleMessage,
    ensureCompleted,
  }
}
