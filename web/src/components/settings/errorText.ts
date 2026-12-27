import { normalizeApiError } from '@/shared/api/errors'
import { t } from '@/shared/i18n'

/** What a failed save says: what failed, and the server's own words when it gave some. */
export const errorText = (what: string, err: unknown) => {
  const e = normalizeApiError(err)
  if (e.kind === 'network' || e.kind === 'timeout') {
    return t('common.networkErrorRetry', { action: what })
  }
  return e.message && e.kind !== 'unknown'
    ? t('common.errorWithReason', { action: what, reason: e.message })
    : what
}
