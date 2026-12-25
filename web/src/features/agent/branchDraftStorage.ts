import { getRuntimeApiOrigin } from '@/shared/api/base'
import {
  BRANCH_AGENT_DRAFT_PREFIX,
  accountStorageKey,
  clearAccountLocalDrafts,
} from '@/shared/lib/storage/accountOwner'
import type { WireAgentSelection } from '@/shared/types'

/**
 * Unsent per-branch composer draft persisted client-side only.
 * Keyed by [origin, account, branchId] and anchored to the committed server
 * run ID (`baseRunId`) so any newer committed run on the branch automatically
 * supersedes stale local edits without fingerprinting selections.
 */
export interface StoredBranchAgentDraft {
  baseRunId: string
  selection?: WireAgentSelection
  inactiveAgent?: WireAgentSelection
}

function isWireSelection(v: unknown): v is WireAgentSelection {
  return !!v && typeof v === 'object' && !Array.isArray(v)
}

export const clearBranchAgentDrafts = clearAccountLocalDrafts

export function branchAgentDraft(branchId: string) {
  const key =
    BRANCH_AGENT_DRAFT_PREFIX +
    JSON.stringify([getRuntimeApiOrigin(), accountStorageKey(), branchId])

  function read(): StoredBranchAgentDraft | undefined {
    try {
      const saved = JSON.parse(localStorage.getItem(key) ?? 'null')
      if (!saved || typeof saved !== 'object' || typeof saved.baseRunId !== 'string') return
      const selection = isWireSelection(saved.selection) ? saved.selection : undefined
      const inactiveAgent = isWireSelection(saved.inactiveAgent) ? saved.inactiveAgent : undefined
      if (!selection && !inactiveAgent) return
      return {
        baseRunId: saved.baseRunId,
        ...(selection ? { selection } : {}),
        ...(inactiveAgent ? { inactiveAgent } : {}),
      }
    } catch {
      return undefined
    }
  }

  function write(draft: StoredBranchAgentDraft | undefined) {
    try {
      if (!draft || (!draft.selection && !draft.inactiveAgent)) {
        localStorage.removeItem(key)
        return
      }
      localStorage.setItem(key, JSON.stringify(draft))
    } catch {
      // Storage may be unavailable; in-memory session edits still stay active.
    }
  }

  function clear() {
    try {
      localStorage.removeItem(key)
    } catch {
      // Ignore storage failures.
    }
  }

  return { read, write, clear }
}
