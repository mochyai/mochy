import { chatApiClient } from '@/shared/api/base'

// One (user, model) bucket — the finest aggregation grain.
export interface UsageCell {
  user_id: string
  user_name: string // display-name snapshot; falls back to user_id when blank
  model: string
  calls: number
  prompt_tokens: number
  completion_tokens: number
  cached_tokens: number
  total_tokens: number
  avg_latency_ms: number
  failures: number
}

export interface UsageSummaryParams {
  from?: string // RFC3339
  to?: string // RFC3339
}

// Fetch admin-only per-(user, model) usage cells. Backend returns 403 for
// non-admins. The caller rolls these up by user or by model for display.
export const getUsageSummary = async (params: UsageSummaryParams = {}): Promise<UsageCell[]> => {
  const response = await chatApiClient.get<UsageCell[]>('/api/admin/usage/summary', {
    params: {
      ...(params.from ? { from: params.from } : {}),
      ...(params.to ? { to: params.to } : {}),
    },
  })
  return response.data ?? []
}
