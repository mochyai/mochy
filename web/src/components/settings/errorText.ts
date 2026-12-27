import { normalizeApiError } from '@/shared/api/errors'
import { t, type PlainMessageKey } from '@/shared/i18n'

const API_ERROR_CODE_KEYS: Record<string, PlainMessageKey> = {
  unauthenticated: 'settings.apiError.unauthenticated',
  unauthorized: 'settings.apiError.unauthorized',
  forbidden: 'settings.apiError.forbidden',
  bad_request: 'settings.apiError.bad_request',
  invalid: 'settings.apiError.invalid',
  not_found: 'settings.apiError.not_found',
  binding_not_found: 'settings.apiError.binding_not_found',
  preset_not_found: 'settings.apiError.preset_not_found',
  draft_not_found: 'settings.apiError.draft_not_found',
  tree_not_found: 'settings.apiError.tree_not_found',
  skill_not_found: 'settings.apiError.skill_not_found',
  version_conflict: 'settings.apiError.version_conflict',
  conflict: 'settings.apiError.conflict',
  base_changed: 'settings.apiError.base_changed',
  save_as_required: 'settings.apiError.save_as_required',
  reserved_key: 'settings.apiError.reserved_key',
  reserved_id: 'settings.apiError.reserved_id',
  channel_deleted: 'settings.apiError.channel_deleted',
  deploy_address_fixed: 'settings.apiError.deploy_address_fixed',
  duplicate_binding: 'settings.apiError.duplicate_binding',
  no_candidate: 'settings.apiError.no_candidate',
  no_ready_candidate: 'settings.apiError.no_ready_candidate',
  invalid_endpoints: 'settings.apiError.invalid_endpoints',
  client_executor_disabled: 'settings.apiError.client_executor_disabled',
  unsupported_format: 'settings.apiError.unsupported_format',
  invalid_format: 'settings.apiError.invalid_format',
  invalid_formats: 'settings.apiError.invalid_formats',
  invalid_binding_formats: 'settings.apiError.invalid_binding_formats',
  invalid_base_url: 'settings.apiError.invalid_base_url',
  machine_required: 'settings.apiError.machine_required',
  invalid_location: 'settings.apiError.invalid_location',
  system_location: 'settings.apiError.system_location',
  env_key_scope: 'settings.apiError.env_key_scope',
  invalid_scope: 'settings.apiError.invalid_scope',
  invalid_credential: 'settings.apiError.invalid_credential',
  scope_mismatch: 'settings.apiError.scope_mismatch',
  bad_order: 'settings.apiError.bad_order',
  invalid_order: 'settings.apiError.invalid_order',
  invalid_upstream: 'settings.apiError.invalid_upstream',
  invalid_capabilities: 'settings.apiError.invalid_capabilities',
  invalid_image_params: 'settings.apiError.invalid_image_params',
  invalid_context_window: 'settings.apiError.invalid_context_window',
  invalid_compaction_threshold: 'settings.apiError.invalid_compaction_threshold',
  name_required: 'settings.apiError.name_required',
  name_taken: 'settings.apiError.name_taken',
  invalid_id: 'settings.apiError.invalid_id',
  invalid_spec: 'settings.apiError.invalid_spec',
  mode_conflict: 'settings.apiError.mode_conflict',
  unknown_skill: 'settings.apiError.unknown_skill',
  builtin_read_only: 'settings.apiError.builtin_read_only',
  invalid_routing_policy: 'settings.apiError.invalid_routing_policy',
  invalid_balance_adapter: 'settings.apiError.invalid_balance_adapter',
  credit_conflict: 'settings.apiError.credit_conflict',
  balance_overflow: 'settings.apiError.balance_overflow',
  invalid_credit: 'settings.apiError.invalid_credit',
  internal: 'settings.apiError.internal',
}

/** What a failed save says: translates structured backend error codes first, falling back to message. */
export const errorText = (what: string, err: unknown) => {
  const e = normalizeApiError(err)
  if (e.kind === 'network' || e.kind === 'timeout') {
    return t('common.networkErrorRetry', { action: what })
  }
  const codeKey = e.code ? API_ERROR_CODE_KEYS[e.code] : undefined
  if (codeKey) {
    return t('common.errorWithReason', { action: what, reason: t(codeKey) })
  }
  return e.message && e.kind !== 'unknown'
    ? t('common.errorWithReason', { action: what, reason: e.message })
    : what
}
