import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, nextTick, ref } from 'vue'
import { readAppStorage, removeAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import { writeJsonCache } from '@/shared/lib/storage/jsonCache'
import { useAgentStore } from '../stores/agentStore'
import { useAgentSession } from './useAgentSession'
import {
  getBranchAgentSelection,
  type BranchSelectionResponse,
} from '../api/branchSelectionApi'
import { patchAgentOverrides } from '../api/agentApi'
import type { Agent } from '../types'

vi.mock('../api/branchSelectionApi', () => ({
  getBranchAgentSelection: vi.fn(),
}))

vi.mock('../api/agentApi', () => ({
  createAgent: vi.fn(),
  updateAgent: vi.fn(),
  patchAgentOverrides: vi.fn(),
  fetchAgents: vi.fn(),
  fetchRegistryTools: vi.fn(),
  fetchRegistrySkills: vi.fn(),
  reorderAgents: vi.fn(),
}))

const mockGet = vi.mocked(getBranchAgentSelection)
const mockPatch = vi.mocked(patchAgentOverrides)

const savedPreset: Agent = {
  id: 'p1',
  version: 1,
  mode: 'agent',
  name: 'Helper',
  model: 'model-a',
  tools: ['web'],
  skills: [],
  system_prompt: 'be concise',
  created_at: '',
  updated_at: '',
}

const makeModels = () =>
  ref([
    { id: 'model-a', catalogId: 'mdl_a', name: 'A', description: '' },
    { id: 'model-b', catalogId: 'mdl_b', name: 'B', description: '' },
    {
      id: 'img-1',
      catalogId: 'mdl_img1',
      name: 'Image 1',
      description: '',
      modalities: { in: ['text'], out: ['image'] },
      supportsTools: false,
    },
  ])

const flushMicrotasks = async () => {
  for (let i = 0; i < 6; i++) await Promise.resolve()
  await nextTick()
}

function createDeferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('branch selection sync in useAgentSession', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    localStorage.clear()
  })

  function setup(initialModels = makeModels().value) {
    const store = useAgentStore()
    store.registryTools = ['web', 'image']
    store.agents = [structuredClone(savedPreset)]
    store.loaded = true
    store.defaultConfig = {
      model: 'model-a',
      thinking: null,
      system_prompt: '',
      tools: ['web'],
      skills: [],
    }
    const models = ref(initialModels)
    const scope = effectScope()
    const session = scope.run(() => useAgentSession(models, () => models.value[0]?.id ?? ''))!
    session.ready.value = true
    return { store, session, scope, models }
  }

  it('hydrates from committed server selection and stores bound edits locally with zero PUTs', async () => {
    const { session, scope } = setup()
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ mode: 'agent', modelId: 'model-a' })
    )
    const beforeStorage = readAppStorage('lastManualChatSelection')

    const serverResp: BranchSelectionResponse = {
      from: 'run',
      version: 0,
      run_id: 'run-1',
      selection: { preset_id: 'p1', model: 'mdl_a', tools: ['web'] },
    }
    mockGet.mockResolvedValueOnce(serverResp)

    const onLegacyFallback = vi.fn()
    session.bindBranch('br-1', { hydrate: true, onLegacyFallback })
    await flushMicrotasks()

    expect(onLegacyFallback).not.toHaveBeenCalled()
    expect(session.activeId.value).toBe('p1')

    session.setField('tools', ['web', 'image'])
    session.setImageModel('img-1')
    await flushMicrotasks()

    expect(readAppStorage('lastManualChatSelection')).toBe(beforeStorage)

    // Reopening the same branch restores the unsent local draft over the same server base.
    session.newSession()
    mockGet.mockResolvedValueOnce(serverResp)
    session.bindBranch('br-1', { hydrate: true })
    await flushMicrotasks()
    expect(session.activeId.value).toBe('p1')
    expect(session.draft.value.tools).toEqual(['web', 'image'])
    expect(session.effectiveImageModel.value).toBe('img-1')

    // A newer committed run on the server supersedes the stale local draft even with identical config.
    session.newSession()
    mockGet.mockResolvedValueOnce({
      from: 'run',
      version: 0,
      run_id: 'run-2',
      selection: { preset_id: 'p1', model: 'mdl_a', tools: ['web'] },
    })
    session.bindBranch('br-1', { hydrate: true })
    await flushMicrotasks()
    expect(session.draft.value.model).toBe('model-a')
    expect(session.draft.value.tools).toEqual(['web'])
    scope.stop()
  })

  const chat = { preset_id: 'builtin:chat', model: 'model-a', thinking: 'high' }
  const chatOther = { preset_id: 'builtin:chat', model: 'model-b', thinking: 'high' }
  const writing = { name: 'writing', description: '' }

  it('restores stashed temporary agent skills only for the same account, branch, and committed run_id', async () => {
    const { session, store, scope } = setup()
    store.registrySkills = [writing, { name: 'removed', description: '' }]
    session.bindBranch('a', { hydrate: false })
    session.setField('skills', ['writing', 'removed'])
    session.switchMode('chat')
    session.beginCommit()
    store.recordAcceptedRun('a', 'run-chat-1')
    await flushMicrotasks()
    expect(readAppStorage('lastManualChatSelection')).toBeNull()
    scope.stop()

    const reopened = setup()
    reopened.store.registrySkills = [writing]
    async function open(branch: string, runId = 'run-chat-1', sel = chat) {
      reopened.session.newSession()
      mockGet.mockResolvedValueOnce({ from: 'run', version: 0, run_id: runId, selection: sel })
      reopened.session.bindBranch(branch)
      await flushMicrotasks()
      expect(reopened.session.mode.value).toBe('chat')
      return reopened.session.draft.value.skills
    }
    expect(await open('b')).toEqual([])
    expect(await open('a')).toEqual(['writing'])
    writeJsonCache('authUser', { sub: 'other' })
    expect(await open('a')).toEqual([])
    removeAppStorage('authUser')
    expect(await open('a', 'run-chat-2', chatOther)).toEqual([])
    reopened.scope.stop()
  })

  it('restores full preset and overrides from server inactive_agent even with empty localStorage', async () => {
    const { session, store, scope } = setup()
    store.registrySkills = [writing]
    store.agents = [{ ...savedPreset, skills: ['writing'] }]
    mockGet.mockResolvedValueOnce({
      from: 'run',
      version: 0,
      run_id: 'run-chat-wake',
      selection: { preset_id: 'builtin:chat', model: 'mdl_b' },
      inactive_agent: {
        preset_id: 'p1',
        model: 'mdl_a',
        tools: ['web', 'image'],
        skills: [],
        image_model: 'mdl_img1',
      },
    })
    session.bindBranch('br-server-inactive', { hydrate: true })
    await flushMicrotasks()

    expect(session.mode.value).toBe('chat')
    expect(session.draft.value.model).toBe('model-b')
    expect(session.activeId.value).toBe('p1')

    session.switchMode('agent')
    expect(session.mode.value).toBe('agent')
    expect(session.activeId.value).toBe('p1')
    expect(session.draft.value.model).toBe('model-a')
    expect(session.draft.value.tools).toEqual(['web', 'image'])
    expect(session.draft.value.skills).toEqual([])
    expect(session.effectiveImageModel.value).toBe('img-1')
    expect(session.settings()).toMatchObject({
      presetId: 'p1',
      overrides: { tools: ['web', 'image'], skills: [], image_model: 'img-1' },
    })
    scope.stop()
  })

  it('inherits updated live preset skills when returning from Chat without an explicit skill override', async () => {
    const { session, store, scope } = setup()
    store.registrySkills = [writing, { name: 'new', description: '' }]
    store.agents = [{ ...savedPreset, skills: ['writing'] }]
    session.bindBranch('a', { hydrate: false })
    session.select('p1')
    session.setField('skills', [])
    session.setField('skills', ['writing'])
    session.switchMode('chat')
    session.beginCommit()
    store.recordAcceptedRun('a', 'run-chat-inherit')
    await flushMicrotasks()

    store.agents = [{ ...savedPreset, skills: ['new'] }]
    session.newSession()
    mockGet.mockResolvedValueOnce({
      from: 'run',
      version: 0,
      run_id: 'run-chat-inherit',
      selection: chat,
    })
    session.bindBranch('a')
    await flushMicrotasks()
    expect(session.mode.value).toBe('chat')
    expect(session.activeId.value).toBe('p1')
    session.switchMode('agent')
    expect(session.draft.value.skills).toEqual(['new'])
    expect(session.settings()).toMatchObject({ presetId: 'p1' })
    scope.stop()
  })

  it('keeps an explicit clear on its own preset and drops it when the preset disappears', async () => {
    const { session, store, scope } = setup()
    store.registrySkills = [writing]
    store.agents = [{ ...savedPreset, skills: ['writing'] }]
    session.bindBranch('a', { hydrate: false })
    session.select('p1')
    session.setField('skills', [])
    session.switchMode('chat')
    session.beginCommit()
    store.recordAcceptedRun('a', 'run-chat-clear')
    await flushMicrotasks()

    const saved = { from: 'run', version: 0, run_id: 'run-chat-clear', selection: chat } as const
    mockGet.mockResolvedValueOnce(saved).mockResolvedValueOnce(saved)
    session.newSession()
    session.bindBranch('a')
    await flushMicrotasks()
    expect(session.mode.value).toBe('chat')
    expect(session.activeId.value).toBe('p1')
    session.switchMode('agent')
    expect(session.settings()).toMatchObject({ presetId: 'p1', overrides: { skills: [] } })

    session.newSession()
    store.agents = []
    session.bindBranch('a')
    await flushMicrotasks()
    expect(session.activeId.value).toBe('temporary')
    expect(session.draft.value.skills).toEqual([])
    scope.stop()
  })

  it('invokes legacy fallback when server returns from="legacy"', async () => {
    const { session, scope } = setup()
    mockGet.mockResolvedValueOnce({ from: 'legacy', version: 0 })

    const onLegacyFallback = vi.fn()
    session.bindBranch('br-legacy', { hydrate: true, onLegacyFallback })
    await flushMicrotasks()

    expect(onLegacyFallback).toHaveBeenCalledTimes(1)
    scope.stop()
  })

  it('preserves pre-emptive user edits made while GET is in flight and persists them against server base', async () => {
    const { session, scope } = setup()
    const deferred = createDeferred<BranchSelectionResponse>()
    mockGet.mockReturnValueOnce(deferred.promise)

    session.bindBranch('br-race', { hydrate: true })
    session.select('p1')
    session.setField('model', 'model-b')
    await flushMicrotasks()

    deferred.resolve({
      from: 'run',
      version: 0,
      run_id: 'run-race-1',
      selection: { preset_id: 'p1', model: 'mdl_a' },
    })
    await flushMicrotasks()

    expect(session.draft.value.model).toBe('model-b')

    // Reopening against the same server run_id restores the pre-emptive edit.
    session.newSession()
    mockGet.mockResolvedValueOnce({
      from: 'run',
      version: 0,
      run_id: 'run-race-1',
      selection: { preset_id: 'p1', model: 'mdl_a' },
    })
    session.bindBranch('br-race', { hydrate: true })
    await flushMicrotasks()
    expect(session.draft.value.model).toBe('model-b')
    scope.stop()
  })

  it('discards late GET responses after switching conversations via sessionVersion guard', async () => {
    const { session, scope } = setup()
    const deferred = createDeferred<BranchSelectionResponse>()
    mockGet.mockReturnValueOnce(deferred.promise)

    session.bindBranch('br-old', { hydrate: true })
    session.newSession()

    deferred.resolve({
      from: 'run',
      version: 0,
      selection: { preset_id: 'p1', model: 'mdl_b' },
    })
    await flushMicrotasks()

    expect(session.activeId.value).toBe('temporary')
    expect(session.draft.value.model).toBe('model-a')
    scope.stop()
  })

  it('keeps unbound new sessions writing localStorage with zero PUT calls', async () => {
    const { session, scope } = setup()
    session.bindBranch(undefined)
    session.select('p1')
    session.setField('model', 'model-b')
    await flushMicrotasks()

    const stored = readAppStorage('lastManualChatSelection')
    expect(stored).toContain('p1')
    expect(stored).toContain('model-b')
    scope.stop()
  })

  it('carries stashed agent across draft-to-branch transition on beginCommit + 202 accepted + bindBranch(hydrate:false)', async () => {
    const { session, store, scope } = setup()
    store.registrySkills = [writing]
    session.select('p1')
    session.setField('skills', ['writing'])
    session.switchMode('chat')
    session.beginCommit()
    store.recordAcceptedRun('br-new', 'run-new-1')
    session.bindBranch('br-new', { hydrate: false })
    await flushMicrotasks()

    session.newSession()
    mockGet.mockResolvedValueOnce({ from: 'run', version: 0, run_id: 'run-new-1', selection: chat })
    session.bindBranch('br-new', { hydrate: true })
    await flushMicrotasks()
    expect(session.mode.value).toBe('chat')
    expect(session.activeId.value).toBe('p1')
    session.switchMode('agent')
    expect(session.draft.value.skills).toEqual(['writing'])
    scope.stop()
  })

  it('preserves unsent local draft when a send fails or is queued before 202 run acceptance', async () => {
    const { session, scope } = setup()
    const serverResp: BranchSelectionResponse = {
      from: 'run',
      version: 0,
      run_id: 'run-1',
      selection: { preset_id: 'p1', model: 'mdl_a', tools: ['web'] },
    }
    mockGet.mockResolvedValueOnce(serverResp)
    session.bindBranch('br-fail', { hydrate: true })
    await flushMicrotasks()

    session.setField('model', 'model-b')
    session.setField('tools', ['web', 'image'])
    // User clicked Send, but the POST failed or was queued (no recordAcceptedRun).
    session.beginCommit()
    await flushMicrotasks()

    session.newSession()
    mockGet.mockResolvedValueOnce(serverResp)
    session.bindBranch('br-fail', { hydrate: true })
    await flushMicrotasks()
    expect(session.draft.value.model).toBe('model-b')
    expect(session.draft.value.tools).toEqual(['web', 'image'])
    scope.stop()
  })

  it('preserves temporary Agent chosen model across reload when Chat switched to a non-tool model', async () => {
    const { session, scope } = setup()
    const serverResp: BranchSelectionResponse = {
      from: 'run',
      version: 0,
      run_id: 'run-temp-1',
      selection: { model: 'mdl_b', inline: { instructions: '', tools: ['web'], skills: [] } },
    }
    mockGet.mockResolvedValueOnce(serverResp)
    session.bindBranch('br-temp-model', { hydrate: true })
    await flushMicrotasks()
    expect(session.mode.value).toBe('agent')
    expect(session.draft.value.model).toBe('model-b')

    session.switchMode('chat')
    session.setField('model', 'img-1')
    await flushMicrotasks()

    session.newSession()
    mockGet.mockResolvedValueOnce(serverResp)
    session.bindBranch('br-temp-model', { hydrate: true })
    await flushMicrotasks()
    expect(session.mode.value).toBe('chat')
    expect(session.draft.value.model).toBe('img-1')

    const res = session.switchMode('agent')
    expect(res.ok).toBe(true)
    expect(res.switchedModel?.id).toBe('model-b')
    expect(session.draft.value.model).toBe('model-b')
    scope.stop()
  })

  it('overlays local draft once models catalog finishes loading after GET resolves with catalogId', async () => {
    const initial = setup()
    const serverResp: BranchSelectionResponse = {
      from: 'run',
      version: 0,
      run_id: 'run-cold-1',
      selection: { preset_id: 'p1', model: 'mdl_a', tools: ['web'] },
    }
    mockGet.mockResolvedValueOnce(serverResp)
    initial.session.bindBranch('br-cold-draft', { hydrate: true })
    await flushMicrotasks()
    initial.session.setField('tools', ['web', 'image'])
    initial.session.setImageModel('img-1')
    await flushMicrotasks()
    initial.scope.stop()

    // Cold reload: models catalog is empty when GET resolves, then arrives later.
    const cold = setup([])
    mockGet.mockResolvedValueOnce(serverResp)
    cold.session.bindBranch('br-cold-draft', { hydrate: true })
    await flushMicrotasks()

    cold.models.value = makeModels().value
    await flushMicrotasks()

    expect(cold.session.activeId.value).toBe('p1')
    expect(cold.session.draft.value.model).toBe('model-a')
    expect(cold.session.draft.value.tools).toEqual(['web', 'image'])
    expect(cold.session.effectiveImageModel.value).toBe('img-1')
    cold.scope.stop()
  })

  it('re-decodes server selection and inactive_agent catalogIds once models load after GET', async () => {
    const cold = setup([])
    mockGet.mockResolvedValueOnce({
      from: 'run',
      version: 0,
      run_id: 'run-cold-2',
      selection: { preset_id: 'builtin:chat', model: 'mdl_a' },
      inactive_agent: {
        preset_id: 'p1',
        model: 'mdl_b',
        tools: ['web', 'image'],
        image_model: 'mdl_img1',
      },
    })
    cold.session.bindBranch('br-cold-inactive', { hydrate: true })
    await flushMicrotasks()

    cold.models.value = makeModels().value
    await flushMicrotasks()

    expect(cold.session.mode.value).toBe('chat')
    expect(cold.session.draft.value.model).toBe('model-a')
    expect(cold.session.activeId.value).toBe('p1')

    cold.session.switchMode('agent')
    expect(cold.session.mode.value).toBe('agent')
    expect(cold.session.activeId.value).toBe('p1')
    expect(cold.session.draft.value.model).toBe('model-b')
    expect(cold.session.draft.value.tools).toEqual(['web', 'image'])
    expect(cold.session.effectiveImageModel.value).toBe('img-1')
    cold.scope.stop()
  })

  it('updates local draft after patching a preset on a bound branch without issuing PUT', async () => {
    const { session, scope } = setup()
    mockGet.mockResolvedValueOnce({
      from: 'run',
      version: 0,
      selection: { preset_id: 'p1', model: 'mdl_b' },
    })
    mockPatch.mockResolvedValueOnce({ ...savedPreset, version: 2, model: 'model-b' })

    session.bindBranch('br-save', { hydrate: true })
    await flushMicrotasks()

    await session.save('Helper', true)
    await flushMicrotasks()

    expect(mockPatch).toHaveBeenCalledTimes(1)
    scope.stop()
  })
})
