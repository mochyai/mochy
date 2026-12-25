import { ref } from 'vue'
import { encodeAgentSelection } from '@/shared/lib/agentSelection'
import type { NativeAgentSelection, WireAgentSelection } from '@/shared/types'
import { getBranchAgentSelection, type BranchSelectionResponse } from '../api/branchSelectionApi'
import { branchAgentDraft } from '../branchDraftStorage'

export interface BranchSelectionSyncDeps {
  getSessionVersion: () => number
  isTouched: () => boolean
  isReady: () => boolean
  readSettings: () => NativeAgentSelection
  readInactiveAgentWire: () => WireAgentSelection | undefined
  applyServerWire: (wire: WireAgentSelection, inactiveWire?: WireAgentSelection) => void
  onLegacyFallback: () => void
}

export interface BindBranchOptions {
  /** Set false when transitioning an active unsaved draft to its newly created server branch. */
  hydrate?: boolean
}

interface InFlightCommit {
  inactive?: WireAgentSelection
  dirtyAfter: boolean
}

interface AcceptedBind {
  branch: string
  runId: string
  dirtyAfter: boolean
}

/**
 * Coordinates per-branch composer hydration and client-local unsent draft persistence:
 * - Hydrates committed run selection (+ `inactive_agent`) from `GET /api/branches/{id}/agent-selection`.
 * - Anchors unsent local drafts directly to the branch's latest committed `run_id`, never calling
 *   `PUT /api/branches/{id}/agent-selection`, so unsent clicks never alter background wakes.
 * - Advances the committed `run_id` only after the server accepts a non-queued run (`202`).
 */
export function useBranchSelectionSync(deps: BranchSelectionSyncDeps) {
  const branchId = ref<string | undefined>(undefined)

  let hydrating = false
  let hydratedBranch: string | undefined
  let pendingLocalSave = false
  let lastServerRunId = ''
  let inFlight: InFlightCommit | undefined
  let acceptedBind: AcceptedBind | undefined

  function isCurrent(targetBranch: string, sessionVer: number) {
    return branchId.value === targetBranch && deps.getSessionVersion() === sessionVer
  }

  function resetState() {
    branchId.value = undefined
    hydrating = false
    hydratedBranch = undefined
    pendingLocalSave = false
    lastServerRunId = ''
    inFlight = undefined
    acceptedBind = undefined
  }

  function writeDraftFor(targetBranch: string, baseRunId: string) {
    const selection = deps.isTouched()
      ? encodeAgentSelection(deps.readSettings(), false)
      : undefined
    const inactiveWire = deps.readInactiveAgentWire()
    branchAgentDraft(targetBranch).write(
      selection || inactiveWire
        ? {
            baseRunId,
            ...(selection ? { selection } : {}),
            ...(inactiveWire ? { inactiveAgent: inactiveWire } : {}),
          }
        : undefined
    )
  }

  function applyResponse(targetBranch: string, res: BranchSelectionResponse): void {
    lastServerRunId = res.selection ? (res.run_id ?? '') : ''
    const localDraft = branchAgentDraft(targetBranch).read()

    if (deps.isTouched()) {
      pendingLocalSave = false
      writeDraftFor(targetBranch, lastServerRunId)
      return
    }

    if (res.selection) {
      if (localDraft && localDraft.baseRunId === lastServerRunId) {
        deps.applyServerWire(
          localDraft.selection ?? res.selection,
          localDraft.inactiveAgent ?? res.inactive_agent
        )
        return
      }
      if (localDraft) branchAgentDraft(targetBranch).clear()
      deps.applyServerWire(res.selection, res.inactive_agent)
      return
    }

    if (localDraft && localDraft.baseRunId === '' && localDraft.selection) {
      deps.applyServerWire(localDraft.selection, localDraft.inactiveAgent)
      return
    }
    if (res.from === 'legacy') {
      deps.onLegacyFallback()
    }
  }

  async function hydrate(targetBranch: string, sessionVer: number): Promise<void> {
    hydrating = true
    try {
      const res = await getBranchAgentSelection(targetBranch)
      if (!isCurrent(targetBranch, sessionVer)) return
      hydratedBranch = targetBranch
      applyResponse(targetBranch, res)
    } catch {
      if (!isCurrent(targetBranch, sessionVer)) return
      if (!deps.isTouched()) {
        const localDraft = branchAgentDraft(targetBranch).read()
        if (localDraft?.selection) {
          deps.applyServerWire(localDraft.selection, localDraft.inactiveAgent)
        } else {
          deps.onLegacyFallback()
        }
      }
    } finally {
      if (isCurrent(targetBranch, sessionVer)) {
        hydrating = false
        if (pendingLocalSave) {
          pendingLocalSave = false
          writeDraftFor(targetBranch, lastServerRunId)
        }
      }
    }
  }

  function saveDraft() {
    if (inFlight) inFlight.dirtyAfter = true
    if (acceptedBind) acceptedBind.dirtyAfter = true
    const target = branchId.value
    if (!target || !deps.isReady()) return
    if (hydrating) {
      pendingLocalSave = true
      return
    }
    writeDraftFor(target, lastServerRunId)
  }

  function beginCommit() {
    inFlight = { inactive: deps.readInactiveAgentWire(), dirtyAfter: false }
  }

  function commitAccepted(acceptedBranch: string, acceptedRunId: string) {
    if (!acceptedBranch || (!inFlight && branchId.value !== acceptedBranch)) return
    const wasDirty = inFlight?.dirtyAfter ?? false
    const inactive = wasDirty
      ? deps.readInactiveAgentWire()
      : (inFlight?.inactive ?? deps.readInactiveAgentWire())
    inFlight = undefined
    pendingLocalSave = false
    const selection = wasDirty ? encodeAgentSelection(deps.readSettings(), false) : undefined
    branchAgentDraft(acceptedBranch).write(
      selection || inactive
        ? {
            baseRunId: acceptedRunId,
            ...(selection ? { selection } : {}),
            ...(inactive ? { inactiveAgent: inactive } : {}),
          }
        : undefined
    )
    if (branchId.value === acceptedBranch) {
      lastServerRunId = acceptedRunId
      acceptedBind = undefined
    } else {
      acceptedBind = { branch: acceptedBranch, runId: acceptedRunId, dirtyAfter: false }
    }
  }

  function bind(nextBranchId: string | undefined, opts: BindBranchOptions = {}) {
    if (!nextBranchId) {
      resetState()
      return
    }
    const shouldHydrate = opts.hydrate !== false
    const sameBranch = branchId.value === nextBranchId
    if (sameBranch && (!shouldHydrate || hydratedBranch === nextBranchId || hydrating)) {
      return
    }
    const matchedAccept =
      !shouldHydrate && acceptedBind?.branch === nextBranchId ? acceptedBind : undefined
    const carriedInFlight = !shouldHydrate ? inFlight : undefined
    if (!sameBranch) {
      resetState()
      branchId.value = nextBranchId
      if (carriedInFlight) inFlight = carriedInFlight
    }
    if (shouldHydrate) {
      void hydrate(nextBranchId, deps.getSessionVersion())
    } else {
      hydratedBranch = nextBranchId
      if (matchedAccept) {
        lastServerRunId = matchedAccept.runId
        if (matchedAccept.dirtyAfter) {
          writeDraftFor(nextBranchId, lastServerRunId)
        }
      } else {
        const inactive = deps.readInactiveAgentWire()
        if (inactive) {
          branchAgentDraft(nextBranchId).write({
            baseRunId: lastServerRunId,
            inactiveAgent: inactive,
          })
        }
      }
    }
  }

  return {
    branchId,
    bind,
    reset: resetState,
    saveDraft,
    beginCommit,
    commitAccepted,
    isBound: () => !!branchId.value,
  }
}
