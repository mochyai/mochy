import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { getRuntimeApiOrigin } from '@/shared/api/base'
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

  it('clears branch agent drafts on account reset without touching another tab owner or other API origin', () => {
    const origin = getRuntimeApiOrigin()
    const keyA = BRANCH_AGENT_DRAFT_PREFIX + JSON.stringify([origin, 'owner-a', 'b1'])
    const keyB = BRANCH_AGENT_DRAFT_PREFIX + JSON.stringify([origin, 'owner-b', 'b2'])
    const keyOtherOrigin =
      BRANCH_AGENT_DRAFT_PREFIX + JSON.stringify(['https://other-backend.example', 'owner-b', 'b3'])
    localStorage.setItem(keyA, JSON.stringify({ baseRunId: 'r1' }))
    localStorage.setItem(keyB, JSON.stringify({ baseRunId: 'r2' }))
    localStorage.setItem(keyOtherOrigin, JSON.stringify({ baseRunId: 'r3' }))

    bindAccountStorage('owner-a')
    writeAppStorage('accountOwner', 'owner-b')
    writeJsonCache('authUser', { sub: 'owner-b' })
    expect(isAccountTakenOver()).toBe(true)

    notifyAccountReset()
    expect(localStorage.getItem(keyA)).toBeNull()
    expect(localStorage.getItem(keyB)).not.toBeNull()
    expect(localStorage.getItem(keyOtherOrigin)).not.toBeNull()

    bindAccountStorage('owner-b')
    expect(isAccountTakenOver()).toBe(false)
    notifyAccountReset()
    expect(localStorage.getItem(keyB)).toBeNull()
    expect(localStorage.getItem(keyOtherOrigin)).not.toBeNull()
  })
})
