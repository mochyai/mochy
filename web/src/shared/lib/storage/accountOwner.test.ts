import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import {
  BRANCH_AGENT_DRAFT_PREFIX,
  accountStorageKey,
  bindAccountStorage,
  isAccountTakenOver,
  unbindAccountStorage,
} from '@/shared/lib/storage/accountOwner'
import {
  clearAccountCaches,
  readAppStorage,
  removeAppStorage,
  writeAppStorage,
} from '@/shared/lib/storage/appStorage'
import { writeJsonCache } from '@/shared/lib/storage/jsonCache'

describe('accountOwner multi-tab isolation vs explicit logout', () => {
  beforeEach(() => {
    localStorage.clear()
    sessionStorage.clear()
    unbindAccountStorage()
  })

  afterEach(() => {
    unbindAccountStorage()
  })

  it('distinguishes explicit logout (sub === null) from takeover by another tab', () => {
    writeAppStorage('accountOwner', 'owner-a')
    writeAppStorage('conversationList', 'stale-a')

    // Explicit logout / unauthenticated tab with no active authUser in another tab.
    bindAccountStorage(null)
    expect(accountStorageKey()).toBe('anonymous')
    expect(isAccountTakenOver()).toBe(false)
    expect(readAppStorage('conversationList')).toBeNull()
    writeAppStorage('conversationList', 'anon-write')
    expect(localStorage.getItem('eino_flow_ui:v1:conversation_list')).toBe('stale-a')

    // Explicit clearAccountCaches() is permitted when no other tab holds an active session.
    clearAccountCaches()
    expect(localStorage.getItem('eino_flow_ui:v1:conversation_list')).toBeNull()

    // Once another tab signs in, this logged-out tab is taken over and cannot clear B's caches.
    writeAppStorage('accountOwner', 'owner-b')
    writeJsonCache('authUser', { sub: 'owner-b' })
    localStorage.setItem('eino_flow_ui:v1:conversation_list', 'live-b')
    expect(isAccountTakenOver()).toBe(true)
    clearAccountCaches()
    expect(localStorage.getItem('eino_flow_ui:v1:conversation_list')).toBe('live-b')
    removeAppStorage('conversationList')
    expect(localStorage.getItem('eino_flow_ui:v1:conversation_list')).toBe('live-b')
  })

  it('restores unrestricted cache access after unbindAccountStorage (local mode)', () => {
    bindAccountStorage(null)
    writeAppStorage('conversationList', 'blocked')
    expect(readAppStorage('conversationList')).toBeNull()

    unbindAccountStorage()
    writeAppStorage('conversationList', 'local-data')
    expect(readAppStorage('conversationList')).toBe('local-data')
  })

  it('clears branch agent drafts on account reset without touching another tab owner', () => {
    const keyA = BRANCH_AGENT_DRAFT_PREFIX + JSON.stringify(['http://origin', 'owner-a', 'b1'])
    const keyB = BRANCH_AGENT_DRAFT_PREFIX + JSON.stringify(['http://origin', 'owner-b', 'b2'])
    localStorage.setItem(keyA, JSON.stringify({ baseRunId: 'r1' }))
    localStorage.setItem(keyB, JSON.stringify({ baseRunId: 'r2' }))

    // Tab A taken over by Tab B: reset only removes A's drafts, preserving B's.
    bindAccountStorage('owner-a')
    writeAppStorage('accountOwner', 'owner-b')
    writeJsonCache('authUser', { sub: 'owner-b' })
    expect(isAccountTakenOver()).toBe(true)

    notifyAccountReset()
    expect(localStorage.getItem(keyA)).toBeNull()
    expect(localStorage.getItem(keyB)).not.toBeNull()

    // Normal logout when Tab B owns storage clears remaining drafts.
    bindAccountStorage('owner-b')
    expect(isAccountTakenOver()).toBe(false)
    notifyAccountReset()
    expect(localStorage.getItem(keyB)).toBeNull()
  })
})
