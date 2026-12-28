import { hasMessageKey, t, type PlainMessageKey } from '@/shared/i18n'
import { normalizeApiError } from './errors'

const localizePreviewsUnavailable = (message: string): string | undefined => {
  const lower = message.toLowerCase()
  if (lower.includes('device update required') || lower.includes('target unavailable')) {
    return t('apiError.preview_target_unsupported')
  }
  if (lower.includes('sandboxes are not available')) {
    return t('apiError.sandbox_unavailable')
  }
  if (!lower || lower.includes('previews are disabled')) {
    return t('apiError.previews_unavailable')
  }
  return undefined
}

/** Translates a structured backend API/WebSocket error code into the active UI locale. */
export const localizeApiErrorCode = (
  code: string | number | undefined,
  message = ''
): string | undefined => {
  if (typeof code !== 'string' || !code) return undefined
  if (code === 'previews_unavailable') {
    return localizePreviewsUnavailable(message)
  }
  const key = `apiError.${code}`
  return hasMessageKey(key) ? t(key as PlainMessageKey) : undefined
}

/** Resolves a user-facing localized error message from a backend API error or generic Error. */
export const localizeApiErrorMessage = (err: unknown, fallback = ''): string => {
  const e = normalizeApiError(err, fallback)
  if (e.kind === 'network' || e.kind === 'timeout') {
    return t('apiError.network')
  }
  const localized = localizeApiErrorCode(e.code, e.message)
  if (localized) return localized
  return e.message || fallback
}
