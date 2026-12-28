import { chatApiClient } from '@/shared/api/base'
import type { WireAgentSelection } from '@/shared/types'

export type BranchSelectionSource = 'run' | 'legacy'

export interface BranchSelectionResponse {
  selection?: WireAgentSelection
  inactive_agent?: WireAgentSelection
  run_id?: string
  version: number
  from: BranchSelectionSource
}

export async function getBranchAgentSelection(branchId: string): Promise<BranchSelectionResponse> {
  const { data } = await chatApiClient.get<BranchSelectionResponse>(
    `/api/branches/${encodeURIComponent(branchId)}/agent-selection`
  )
  return data
}
