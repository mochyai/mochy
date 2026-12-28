import { chatApiClient } from '@/shared/api/base'
import { encodeAgentSelection } from '@/shared/lib/agentSelection'
import type { NativeAgentSelection, WireAgentSelection } from '@/shared/types'

export type BranchSelectionSource = 'branch' | 'run' | 'legacy'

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

export async function putBranchAgentSelection(
  branchId: string,
  selection: NativeAgentSelection,
  expectedVersion: number
): Promise<BranchSelectionResponse> {
  const wire = encodeAgentSelection(selection, false)
  if (!wire) throw new Error('empty agent selection cannot be persisted')
  const { data } = await chatApiClient.put<BranchSelectionResponse>(
    `/api/branches/${encodeURIComponent(branchId)}/agent-selection`,
    {
      selection: wire,
      expected_version: expectedVersion,
    }
  )
  return data
}
