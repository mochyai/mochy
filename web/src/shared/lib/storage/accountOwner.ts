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

onAccountReset(clearAccountSessionStorage)

// The account whose data the account-scoped storage holds; null when nobody's. It
// outlives an expired session, so the same account signing back in finds its data.
// Storage written before owners were recorded belongs to the identity it last confirmed.
export const readAccountOwner = (): string | null =>
  readAppStorage('accountOwner') ?? readJsonCache<{ sub: string }>('authUser')?.sub ?? null

// Storage writes may run after another tab has changed the shared login.
// Their owner is the identity this page loaded, until this page switches too.
let tabAccount: string | undefined
export const bindAccountStorage = (sub: string | null) => {
  tabAccount = sub ?? 'anonymous'
  setAccountCacheAccess(() => sub !== null && readAccountOwner() === sub)
}

export const accountStorageKey = (): string =>
  tabAccount ?? readJsonCache<{ sub: string }>('authUser')?.sub ?? 'anonymous'
