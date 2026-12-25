import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import {
  bindAccountStorage,
  isAccountTakenOver,
  unbindAccountStorage,
} from '@/shared/lib/storage/accountOwner'
import { writeAppStorage } from '@/shared/lib/storage/appStorage'
import { writeJsonCache } from '@/shared/lib/storage/jsonCache'
import { BRANCH_AGENT_DRAFT_PREFIX } from './branchDraftStorage'

describe('branchDraftStorage account reset isolation', () => {
  beforeEach(() => {
    localStorage.clear()
    sessionStorage.clear()
    unbindAccountStorage()
  })

  afterEach(() => {
    unbindAccountStorage()
  })

  it('clears branch agent drafts on account reset without touching another tab owner', () => {
    const keyA = BRANCH_AGENT_DRAFT_PREFIX + JSON.stringify(['http://origin', 'owner-a', 'b1'])
    const keyB = BRANCH_AGENT_DRAFT_PREFIX + JSON.stringify(['http://origin', 'owner-b', 'b2'])
    localStorage.setItem(keyA, JSON.stringify({ baseRunId: 'r1' }))
    localStorage.setItem(keyB, JSON.stringify({ baseRunId: 'r2' }))

    bindAccountStorage('owner-a')
    writeAppStorage('accountOwner', 'owner-b')
    writeJsonCache('authUser', { sub: 'owner-b' })
    expect(isAccountTakenOver()).toBe(true)

    notifyAccountReset()
    expect(localStorage.getItem(keyA)).toBeNull()
    expect(localStorage.getItem(keyB)).not.toBeNull()

    bindAccountStorage('owner-b')
    expect(isAccountTakenOver()).toBe(false)
    notifyAccountReset()
    expect(localStorage.getItem(keyB)).toBeNull()
  })
})
