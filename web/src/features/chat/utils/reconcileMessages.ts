import type { Message } from '@/features/chat/types'

// Same JSON value; a key holding undefined counts as absent, as it does once cached.
export const sameValue = (a: unknown, b: unknown): boolean => {
  if (a === b) return true
  if (typeof a !== 'object' || typeof b !== 'object' || !a || !b) return false
  if (Array.isArray(a) !== Array.isArray(b)) return false
  const x = a as Record<string, unknown>
  const y = b as Record<string, unknown>
  const keys = new Set([...Object.keys(x), ...Object.keys(y)])
  for (const key of keys) if (!sameValue(x[key], y[key])) return false
  return true
}

// Writes only what differs: an equal reload changes nothing reactive.
const patchChanged = <T extends object>(target: T, source: Partial<T>): T => {
  for (const key of Object.keys(source) as (keyof T)[])
    if (!sameValue(target[key], source[key])) target[key] = source[key] as T[keyof T]
  return target
}

// Reconcile a freshly-loaded message list into the currently displayed one by id:
// reuse the existing (reactive) object for any id that persists so Vue's keyed diff
// patches it in place instead of unmounting+remounting the bubble (which re-parses
// markdown and drops scroll position — the visible "flicker/jank"). New ids use the
// loaded object; vanished ids drop out, except a trailing run error (below).
// Output order follows the loaded list.
export const reconcileMessageList = (
  existing: Message[],
  loaded: Message[],
  sessionId: string
): Message[] => {
  if (existing.length === 0) return loaded
  const byId = new Map(existing.map((m) => [m.id, m] as const))
  // Run errors are live-only. Keep the trailing error of this branch while its
  // history still ends at a message already on screen; a newer reply supersedes it.
  // So is a stopped run's trouble line on a reply that put out nothing.
  const tail = existing.at(-1)
  const loadedTail = loaded.at(-1)
  const ownTail =
    tail?.status === 'error'
      ? tail.runError?.sessionId === sessionId
      : tail?.trouble?.state === 'stopped' && (!tail.sessionId || tail.sessionId === sessionId)
  const errorTail = ownTail && loadedTail && byId.has(loadedTail.id) ? tail : undefined
  const reconciled = loaded.map((next) => {
    const prev = byId.get(next.id)
    if (!prev) return next
    const tools = new Map(prev.tool_calls?.map((tc) => [tc.id, tc]))
    const toolCalls = next.tool_calls?.map((tc) => {
      const existing = tools.get(tc.id)
      // Explicitly pass transient keys (`awaitingResult`, `meta` carrying `progress`/`askUser`)
      // so vanished live-only properties are cleared when absent on the authoritative row.
      return existing
        ? patchChanged(existing, {
            ...tc,
            awaitingResult: tc.awaitingResult,
            meta: tc.meta,
          })
        : tc
    })
    // The run's error is local, so it is kept; the answer is the persisted one when there is one.
    const keepStoppedTrouble = prev === errorTail && prev.trouble?.state === 'stopped'
    const kept =
      prev === errorTail && (errorTail.runError?.settled || !next.content)
        ? {
            status: prev.status,
            content: next.content || prev.content,
            errorText: prev.errorText,
            runError: prev.runError,
            trouble: next.trouble ?? prev.trouble,
          }
        : {
            runError: undefined,
            errorText: undefined,
            trouble: keepStoppedTrouble ? (next.trouble ?? prev.trouble) : next.trouble,
          }
    patchChanged(prev, {
      ...next,
      tool_calls: toolCalls,
      retryHint: undefined,
      retryInfo: undefined,
      ...kept,
    })
    return prev
  })
  if (errorTail && !reconciled.includes(errorTail)) reconciled.push(errorTail)
  return reconciled
}
