import { localizeApiErrorCode } from '@/shared/api/errorMessage'
import { normalizeApiError } from '@/shared/api/errors'
import { t } from '@/shared/i18n'

/** What a failed save says: translates structured backend error codes first, falling back to message. */
export const errorText = (what: string, err: unknown) => {
  const e = normalizeApiError(err)
  if (e.kind === 'network' || e.kind === 'timeout') {
    return t('common.networkErrorRetry', { action: what })
  }
  const localized = localizeApiErrorCode(e.code, e.message)
  if (localized) {
    return t('common.errorWithReason', { action: what, reason: localized })
  }
  return e.message && e.kind !== 'unknown'
    ? t('common.errorWithReason', { action: what, reason: e.message })
    : what
}
