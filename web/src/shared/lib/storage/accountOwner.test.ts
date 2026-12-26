import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import {
  accountStorageKey,
  bindAccountStorage,
  departingAccountForReset,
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

  it('reports departingAccountForReset scope for taken-over vs owned tabs', () => {
    bindAccountStorage('owner-a')
    writeAppStorage('accountOwner', 'owner-b')
    writeJsonCache('authUser', { sub: 'owner-b' })
    expect(isAccountTakenOver()).toBe(true)
    expect(departingAccountForReset()).toBe('owner-a')

    bindAccountStorage(null)
    expect(isAccountTakenOver()).toBe(true)
    expect(departingAccountForReset()).toBeNull()

    bindAccountStorage('owner-b')
    expect(isAccountTakenOver()).toBe(false)
    expect(departingAccountForReset()).toBeUndefined()
  })
})
