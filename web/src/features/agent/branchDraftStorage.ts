import { getRuntimeApiOrigin } from '@/shared/api/base'
import { onAccountReset } from '@/shared/lib/accountReset'
import { accountStorageKey, departingAccountForReset } from '@/shared/lib/storage/accountOwner'
import type { WireAgentSelection } from '@/shared/types'

export const BRANCH_AGENT_DRAFT_PREFIX = 'eino_flow_ui:v1:branch_agent_draft:'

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

export const clearBranchAgentDrafts = (): void => {
  try {
    if (typeof localStorage === 'undefined') return
    const onlyAccount = departingAccountForReset()
    if (onlyAccount === null) return
    const currentOrigin = getRuntimeApiOrigin()
    for (const key of Object.keys(localStorage)) {
      if (!key.startsWith(BRANCH_AGENT_DRAFT_PREFIX)) continue
      try {
        const parsed: unknown = JSON.parse(key.slice(BRANCH_AGENT_DRAFT_PREFIX.length))
        if (!Array.isArray(parsed) || parsed[0] !== currentOrigin) continue
        if (onlyAccount !== undefined && parsed[1] !== onlyAccount) continue
      } catch {
        continue
      }
      localStorage.removeItem(key)
    }
  } catch {
    return
  }
}

onAccountReset(() => {
  clearBranchAgentDrafts()
})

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
