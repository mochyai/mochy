import { afterEach, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { removeAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import { writeJsonCache } from '@/shared/lib/storage/jsonCache'
import { writeComposerDrafts } from '@/features/chat/composerDraftStorage'
import { writeStoredDrafts } from '@/features/chat/draftStorage'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'

const getUserInfo = vi.fn(async () => ({ sub: 'writer' }))
const fetchCapabilities = vi.fn(async () => ({
  identity: 'oidc',
  sandboxes: [],
  cloudSpace: true,
}))

vi.mock('@/features/auth/api/authApi', () => ({
  getUserInfo: () => getUserInfo(),
  loginWithPassword: async () => undefined,
}))
vi.mock('@/shared/api/hostUiApi', () => ({ getHostUi: async () => ({}) }))
vi.mock('@/shared/api/capabilitiesApi', () => ({
  fetchCapabilities: () => fetchCapabilities(),
}))
vi.mock('@/features/auth/preferencesSync', () => ({ startPreferencesSync: vi.fn() }))
vi.mock('@/layout/LoginLayout.vue', () => ({ default: { render: () => null } }))
vi.mock('@/layout/ChatLayout.vue', async () => {
  const { useDraftStore: currentDraftStore } = await import('@/features/chat/stores/draftStore')
  return {
    default: {
      setup() {
        currentDraftStore().open('note')
        return () => null
      },
    },
  }
})

afterEach(() => {
  vi.resetModules()
  getUserInfo.mockReset()
  getUserInfo.mockResolvedValue({ sub: 'writer' })
  fetchCapabilities.mockReset()
  fetchCapabilities.mockResolvedValue({ identity: 'oidc', sandboxes: [], cloudSpace: true })
  vi.unstubAllEnvs()
  vi.unstubAllGlobals()
  document.body.replaceChildren()
  history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
})

it('restores the composer and draft row on the first page after signing back in', async () => {
  vi.stubEnv('VITE_ENABLE_CLIENT_EXECUTOR', 'false')
  vi.stubGlobal('requestIdleCallback', vi.fn())
  document.body.innerHTML = '<div id="app"></div>'
  history.replaceState(null, '', '/chat/draft/note')

  writeJsonCache('authUser', { sub: 'writer' })
  writeComposerDrafts({ note: 'unfinished' })
  writeStoredDrafts([{ key: 'note', listedAt: 123 }])
  // An expired login leaves the owner but no cached identity.
  writeAppStorage('accountOwner', 'writer')
  removeAppStorage('authUser')

  await import('./main')
  const { default: router } = await import('./router')
  await router.isReady()
  await nextTick()

  expect(useChatStore().drafts.note).toBe('unfinished')
  expect(useDraftStore().rows).toMatchObject([
    { id: 'note', updatedAt: 123, lastMessage: { content: 'unfinished' } },
  ])
})

it('preserves unsent drafts when builtin mode lands on /login first and signs in without reload', async () => {
  vi.stubEnv('VITE_ENABLE_CLIENT_EXECUTOR', 'false')
  vi.stubGlobal('requestIdleCallback', vi.fn())
  document.body.innerHTML = '<div id="app"></div>'
  history.replaceState(null, '', '/chat/draft/note')

  const { writeJsonCache: writeCache } = await import('@/shared/lib/storage/jsonCache')
  const { writeComposerDrafts: writeDrafts } = await import('@/features/chat/composerDraftStorage')
  const { writeStoredDrafts: writeRows } = await import('@/features/chat/draftStorage')
  const { removeAppStorage: removeStorage, writeAppStorage: writeStorage } =
    await import('@/shared/lib/storage/appStorage')
  const { ApiClientError } = await import('@/shared/api/errors')

  writeCache('authUser', { sub: 'writer' })
  writeDrafts({ note: 'unfinished' })
  writeRows([{ key: 'note', listedAt: 123 }])
  writeStorage('accountOwner', 'writer')
  removeStorage('authUser')

  fetchCapabilities.mockResolvedValue({ identity: 'builtin', sandboxes: [], cloudSpace: true })
  getUserInfo
    .mockRejectedValueOnce(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )
    .mockResolvedValueOnce({ sub: 'writer' })

  await import('./main')
  const { default: router } = await import('./router')
  await router.isReady()
  expect(router.currentRoute.value.name).toBe('login')

  const { useAuth } = await import('@/features/auth')
  await useAuth().loginWithPassword('secret')
  await router.replace('/chat/draft/note')
  await nextTick()

  const { useChatStore: getChatStore } = await import('@/features/chat/stores/chatStore')
  const { useDraftStore: getDraftStore } = await import('@/features/chat/stores/draftStore')
  expect(getChatStore().drafts.note).toBe('unfinished')
  expect(getDraftStore().rows).toMatchObject([
    { id: 'note', updatedAt: 123, lastMessage: { content: 'unfinished' } },
  ])
})
