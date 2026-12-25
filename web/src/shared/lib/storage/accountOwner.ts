import { onAccountReset } from '../accountReset'
import { readAppStorage, setAccountCacheAccess } from './appStorage'
import { readJsonCache } from './jsonCache'

// Per-tab account-scoped sessionStorage prefixes cleared unconditionally on
// account switch/logout even before lazy Pinia stores are instantiated.
const SESSION_ACCOUNT_PREFIXES = [
  'eino_flow_ui:v1:new_chat_drafts:',
  'eino_flow_ui:v1:composer_drafts:',
  'eino_flow_ui:v1:inbox_recovery:',
  'eino_flow_ui:v1:question_recovery:',
  'eino_flow_ui:v1:followed_entries:',
] as const

export const BRANCH_AGENT_DRAFT_PREFIX = 'eino_flow_ui:v1:branch_agent_draft:'

export const clearAccountSessionStorage = (): void => {
  try {
    if (typeof sessionStorage === 'undefined') return
    for (const key of Object.keys(sessionStorage)) {
      if (SESSION_ACCOUNT_PREFIXES.some((prefix) => key.startsWith(prefix))) {
        sessionStorage.removeItem(key)
      }
    }
  } catch {
    return
  }
}

// The account whose data the account-scoped storage holds; null when nobody's. It
// outlives an expired session, so the same account signing back in finds its data.
// Storage written before owners were recorded belongs to the identity it last confirmed.
export const readAccountOwner = (): string | null =>
  readAppStorage('accountOwner') ?? readJsonCache<{ sub: string }>('authUser')?.sub ?? null

// Storage writes may run after another tab has changed the shared login.
// Their owner is the identity this page loaded, until this page switches too.
// undefined = auth disabled / unbound; null = explicitly logged out or unauthenticated.
let tabAccount: string | null | undefined

const hasActiveSharedSession = (): boolean => readJsonCache<{ sub: string }>('authUser') !== null

/**
 * True when another tab has claimed shared browser storage for a different active
 * account, as opposed to this tab being explicitly logged out (`sub === null`) with
 * no active session in another tab.
 */
export const isAccountTakenOver = (): boolean => {
  const owner = readAccountOwner()
  if (owner === null) return false
  if (typeof tabAccount === 'string') return owner !== tabAccount
  if (tabAccount === null) return hasActiveSharedSession()
  return false
}

export const clearAccountLocalDrafts = (): void => {
  try {
    if (typeof localStorage === 'undefined') return
    const takenOver = isAccountTakenOver()
    // When another tab took over, only scrub drafts owned by this tab's departing
    // account so the new owner's drafts in shared localStorage remain untouched.
    const onlyAccount = takenOver ? (typeof tabAccount === 'string' ? tabAccount : null) : undefined
    if (takenOver && onlyAccount === null) return
    for (const key of Object.keys(localStorage)) {
      if (!key.startsWith(BRANCH_AGENT_DRAFT_PREFIX)) continue
      if (onlyAccount !== undefined) {
        try {
          const parsed: unknown = JSON.parse(key.slice(BRANCH_AGENT_DRAFT_PREFIX.length))
          if (!Array.isArray(parsed) || parsed[1] !== onlyAccount) continue
        } catch {
          continue
        }
      }
      localStorage.removeItem(key)
    }
  } catch {
    return
  }
}

onAccountReset(() => {
  clearAccountSessionStorage()
  clearAccountLocalDrafts()
})

export const bindAccountStorage = (sub: string | null) => {
  tabAccount = sub
  setAccountCacheAccess((op) => {
    if (sub !== null) return readAccountOwner() === sub
    // Explicit logout / unauthenticated tab: block reads, writes, and single-key
    // removes, but allow clearAccountCaches() to scrub stale caches when no other
    // tab currently holds an active authenticated session.
    return op === 'clear' && !hasActiveSharedSession()
  })
}

export const unbindAccountStorage = (): void => {
  tabAccount = undefined
  setAccountCacheAccess(undefined)
}

export const accountStorageKey = (): string => {
  if (tabAccount === null) return 'anonymous'
  return tabAccount ?? readJsonCache<{ sub: string }>('authUser')?.sub ?? 'anonymous'
}
