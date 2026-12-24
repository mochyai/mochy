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
  // The backend accepted a run carrying machineId.
  markSynced: (conversationId: string, machineId: string) => void
  // The server changed the mount during a run (machine_mount event).
  applyServerMount: (conversationId: string, machineId: string) => void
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
