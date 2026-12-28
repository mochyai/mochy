import type { InitialTreeEnvironment, ServerEnvironmentFocus } from '@/shared/types/environment'

export type ServerEnvironmentFocusHook = ServerEnvironmentFocus

// How runs carry and learn a conversation's machine mount. The machines feature
// provides the implementation and the application shell registers it, so chat
// does not depend on machines (which itself depends on chat's neighbours).
export interface MachineMountHooks {
  // Ensures the owner's default machine read has settled before a new
  // conversation's first send reads pendingMount(..., true). Returns undefined
  // when already settled so synchronous callers pay no microtask.
  ensureDefaultLoaded?: () => Promise<void> | undefined
  // Refresh current access on a new denial, never on replaying a historical card.
  sandboxDenied?: () => void
  // machineId for the next run; undefined = keep the server-side mount. isNew
  // is a conversation the server does not know yet, which starts on the
  // owner's default machine.
  pendingMount: (conversationId: string, isNew?: boolean) => string | undefined
  // Initial multi-mount + focus configuration staged for a new conversation tree.
  pendingInitialEnvironment?: (
    draftId: string,
    locked: boolean
  ) => InitialTreeEnvironment | undefined
  // Seed branch environment cache and clear draft staging after POST /api/trees succeeds.
  commitInitialEnvironment?: (
    draftId: string,
    branchId: string,
    locked: boolean,
    env?: InitialTreeEnvironment
  ) => void
  // Clear staged draft multi-mount overrides when a draft is discarded or reset.
  resetDraftEnv?: (draftId?: string | null) => void
  // The backend accepted a run carrying machineId.
  markSynced: (conversationId: string, machineId: string) => void
  // The server changed the mount during a run (machine_mount event).
  applyServerMount: (conversationId: string, machineId: string) => void
  // The AI switched focus to a machine or sandbox/workspace during a run.
  applyServerFocus?: (conversationId: string, focus: ServerEnvironmentFocusHook) => void
  // The server created a branch locked to an isolated environment boundary.
  markIsolated?: (conversationId: string) => void
}

let registered: MachineMountHooks | undefined

// Returns an unregister function; a later registration replaces an earlier one.
export function registerMachineMountHooks(hooks: MachineMountHooks): () => void {
  registered = hooks
  return () => {
    if (registered === hooks) registered = undefined
  }
}

export const machineMountHooks = (): MachineMountHooks | undefined => registered
