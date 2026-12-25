import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, nextTick, ref } from 'vue'
import { useAgentStore } from '../stores/agentStore'
import { useAgentSession } from './useAgentSession'
import {
  OVERRIDE_FIELD_SPECS,
  SESSION_OVERRIDE_KEYS,
  type OverrideValueMap,
  type SessionOverrideKey,
} from '../overrideSchema'
import { encodeAgentSelection } from '@/shared/lib/agentSelection'
import { readAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import {
  createAgent,
  patchAgentOverrides,
  updateAgent,
  fetchAgents,
  fetchRegistryTools,
  fetchRegistrySkills,
} from '../api/agentApi'
import type { Agent, AgentConfiguration } from '../types'

vi.mock('../api/agentApi', () => ({
  createAgent: vi.fn(),
  updateAgent: vi.fn(),
  patchAgentOverrides: vi.fn(),
  fetchAgents: vi.fn(),
  fetchRegistryTools: vi.fn(),
  fetchRegistrySkills: vi.fn(),
  reorderAgents: vi.fn(),
}))

const saved: Agent = {
  id: 'saved-1',
  version: 1,
  mode: 'agent',
  name: '写作',
  model: 'model-a',
  tools: ['web'],
  skills: [],
  system_prompt: '简洁',
  created_at: '',
  updated_at: '',
}

// The model a conversation starts on when none is remembered: the first that can send.
const usable = ref('model-a')
type TestModel = {
  id: string
  catalogId?: string
  name: string
  description: string
  modalities?: { in?: string[]; out?: string[] }
  supportsTools?: boolean
}
const defaultModels = (): TestModel[] => [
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
  {
    id: 'img-2',
    catalogId: 'mdl_img2',
    name: 'Image 2',
    description: '',
    modalities: { in: ['text'], out: ['image'] },
    supportsTools: false,
  },
]

function setup(
  agents: Agent[] = [structuredClone(saved)],
  initialModels: TestModel[] = defaultModels(),
  initialDefaultConfig: AgentConfiguration | null = {
    model: 'model-a',
    thinking: null,
    system_prompt: '',
    tools: ['web'],
    skills: [],
  }
) {
  const store = useAgentStore()
  store.registryTools = ['web', 'runner', 'image']
  store.defaultConfig = initialDefaultConfig
  store.agents = agents
  const modelsRef = ref<TestModel[]>(initialModels)
  const scope = effectScope()
  const session = scope.run(() => useAgentSession(modelsRef, () => usable.value))!
  return { store, session, modelsRef, scope }
}

describe('Agent working instances', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    usable.value = 'model-a'
  })

  it('starts on the first model that can send, with no default model', () => {
    usable.value = 'model-b'
    const { session: s, scope } = setup()
    expect(s.draft.value.model).toBe('model-b')
    scope.stop()
  })

  it('follows the first usable model while the temporary Agent is untouched', async () => {
    const { session: s, scope } = setup()
    usable.value = 'model-b'
    await nextTick()
    expect(s.draft.value.model).toBe('model-b')
    s.setField('tools', [])
    usable.value = 'model-a'
    await nextTick()
    expect(s.draft.value.model).toBe('model-b')
    scope.stop()
  })

  it('keeps a remembered model over the first usable one', () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ mode: 'agent', modelId: 'model-b' })
    )
    const { session: s, scope } = setup()
    expect(s.draft.value.model).toBe('model-b')
    scope.stop()
  })

  it('a saved Agent without a model starts on the first usable one and emits display model & thinking', () => {
    usable.value = 'model-b'
    const { session: s, scope } = setup([{ ...structuredClone(saved), model: '', thinking: null }])
    s.select('saved-1')
    expect(s.draft.value.model).toBe('model-b')
    expect(s.draft.value.thinking).toBe('high')
    expect(s.instances.value.find((i) => i.id === 'saved-1')?.model).toBe('model-b')
    expect(s.modified.value).toBe(false)
    expect(s.settings()).toEqual({
      kind: 'preset',
      presetId: 'saved-1',
      chat: false,
      overrides: {
        model: 'model-b',
        thinking: 'high',
      },
    })
    scope.stop()
  })

  it('starts temporary with only available default tools and never auto-saves', () => {
    const { session: s, scope } = setup()
    expect(s.activeId.value).toBe('temporary')
    expect(s.draft.value.tools).toEqual(['web'])
    s.setField('model', 'model-b')
    expect(createAgent).not.toHaveBeenCalled()
    expect(updateAgent).not.toHaveBeenCalled()
    expect(patchAgentOverrides).not.toHaveBeenCalled()
    scope.stop()
  })

  it('emits sparse preset overrides in Agent mode and pure Chat without saved preset ID or image_model', () => {
    const {
      store,
      session: s,
      scope,
    } = setup([{ ...structuredClone(saved), tools: ['web', 'image'], image_model: 'img-1' }])
    s.select('saved-1')
    // Unmodified preset omits tools/skills/image_model
    expect(s.settings()).toEqual({
      kind: 'preset',
      presetId: 'saved-1',
      chat: false,
      overrides: {
        model: 'model-a',
        thinking: 'high',
      },
    })
    // Override tools
    s.setField('tools', ['web', 'runner'])
    const a = s.settings()
    s.setField('tools', [])
    expect(a).toEqual({
      kind: 'preset',
      presetId: 'saved-1',
      chat: false,
      overrides: {
        model: 'model-a',
        thinking: 'high',
        tools: ['web', 'runner'],
      },
    })
    // Switching to Chat emits pure temporary Chat (never saved preset_id, inline, or image_model)
    s.switchMode('chat')
    expect(s.activeSaved.value).toBeUndefined()
    expect(s.effectiveInstruction.value).toBe('')
    const chatSelEmpty = s.settings()
    expect(chatSelEmpty).toEqual({
      kind: 'temporary',
      chat: true,
      model: 'model-a',
      thinking: 'high',
    })
    expect(encodeAgentSelection(chatSelEmpty, false)).toEqual({
      preset_id: 'builtin:chat',
      model: 'model-a',
      thinking: 'high',
    })
    expect('inline' in chatSelEmpty).toBe(false)
    expect('imageModel' in chatSelEmpty).toBe(false)

    // With non-empty default system_prompt, Chat trims and sends system_prompt (still no saved preset_id)
    store.defaultConfig = { ...store.defaultConfig!, system_prompt: '  be direct  ' }
    expect(s.effectiveInstruction.value).toBe('be direct')
    const chatSelPrompt = s.settings()
    expect(chatSelPrompt).toEqual({
      kind: 'temporary',
      chat: true,
      model: 'model-a',
      thinking: 'high',
      systemPrompt: 'be direct',
    })
    expect(encodeAgentSelection(chatSelPrompt, false)).toEqual({
      system_prompt: 'be direct',
      model: 'model-a',
      thinking: 'high',
    })

    // Back to Agent mode restores saved-1 with explicit empty tools override intact
    s.switchMode('agent')
    expect(s.activeSaved.value?.id).toBe('saved-1')
    expect(s.settings()).toEqual({
      kind: 'preset',
      presetId: 'saved-1',
      chat: false,
      overrides: {
        model: 'model-a',
        thinking: 'high',
        tools: [],
      },
    })
    scope.stop()
  })

  it('freezes resolved draft arrays at runtime and does not expose writable overrides ref', () => {
    const { store, session: s, scope } = setup()
    expect('overrides' in s).toBe(false)
    s.select('saved-1')
    expect(() => (s.draft.value.tools as string[]).push('runner')).toThrow(TypeError)
    expect(store.agents[0]?.tools).toEqual(['web'])
    expect(s.draft.value.tools).toEqual(['web'])
    expect(s.settings()).toEqual({
      kind: 'preset',
      presetId: 'saved-1',
      chat: false,
      overrides: { model: 'model-a', thinking: 'high' },
    })
    expect(s.modified.value).toBe(false)
    scope.stop()
  })

  it('tracks sparse overrides for all 5 whitelist fields, auto-pruning equal values and encoding every wireKey', () => {
    const { session: s, scope } = setup([
      { ...structuredClone(saved), tools: ['web', 'image'], image_model: 'img-1', skills: ['s1'] },
    ])
    s.select('saved-1')
    const sampleOverrides: { [K in SessionOverrideKey]: OverrideValueMap[K] } = {
      model: 'model-b',
      thinking: 'low',
      tools: ['web', 'runner', 'image'],
      skills: ['s1', 's2'],
      imageModel: 'img-2',
    }
    for (const key of SESSION_OVERRIDE_KEYS) {
      s.setField(key, sampleOverrides[key] as never)
      const wire = encodeAgentSelection(s.settings(), false)
      expect(wire?.[OVERRIDE_FIELD_SPECS[key].wireKey]).toEqual(sampleOverrides[key])
    }
    expect(s.captureSaveSnapshot().overrideSnapshot).toEqual(sampleOverrides)
    expect(s.modified.value).toBe(true)

    // Reverting each field back to saved removes its key; removing all marks unmodified.
    s.setField('model', 'model-a')
    expect(s.captureSaveSnapshot().overrideSnapshot.model).toBeUndefined()
    s.setField('thinking', 'high')
    s.setField('tools', ['web', 'image'])
    s.setField('skills', ['s1'])
    s.setField('imageModel', 'img-1')
    expect(s.captureSaveSnapshot().overrideSnapshot).toEqual({})
    expect(s.modified.value).toBe(false)
    scope.stop()
  })

  it('distinguishes explicit imageModel clear ("") from inherit (undefined) and never leaks temporary rememberedImageModel onto saved presets', () => {
    const secondSaved: Agent = {
      ...structuredClone(saved),
      id: 'saved-no-img',
      name: '无图模型预设',
      tools: ['web', 'image'],
    }
    const { session: s, scope } = setup([
      { ...structuredClone(saved), tools: ['web', 'image'], image_model: 'img-1' },
      secondSaved,
    ])
    // Temporary Agent picks img-1 globally
    s.setField('tools', ['web', 'image'])
    s.setImageModel('img-1')
    expect(s.effectiveImageModel.value).toBe('img-1')
    const tempSel = s.settings()
    expect(tempSel.kind === 'temporary' ? tempSel.imageModel : undefined).toBe('img-1')

    // Saved preset without image_model must NOT inherit temporary's rememberedImageModel
    s.select('saved-no-img')
    expect(s.effectiveImageModel.value).toBe('')
    expect(encodeAgentSelection(s.settings(), false)?.image_model).toBeUndefined()

    // Selecting image model on saved preset does not overwrite temporary's rememberedImageModel
    s.setImageModel('img-2')
    expect(s.effectiveImageModel.value).toBe('img-2')
    expect(encodeAgentSelection(s.settings(), false)?.image_model).toBe('img-2')
    s.setImageModel('')
    expect(s.effectiveImageModel.value).toBe('')
    expect(encodeAgentSelection(s.settings(), false)?.image_model).toBeUndefined()
    expect(s.modified.value).toBe(false)

    // Saved preset with configured image_model: inherit omits image_model, explicit clear sends ""
    s.select('saved-1')
    expect(s.effectiveImageModel.value).toBe('img-1')
    expect(encodeAgentSelection(s.settings(), false)?.image_model).toBeUndefined()
    s.setImageModel('')
    expect(s.effectiveImageModel.value).toBe('')
    expect(encodeAgentSelection(s.settings(), false)?.image_model).toBe('')
    s.setImageModel('img-2')
    expect(encodeAgentSelection(s.settings(), false)?.image_model).toBe('img-2')

    // Back to temporary Agent: its own rememberedImageModel is still img-1, and clearing sets ''
    s.select('temporary')
    expect(s.effectiveImageModel.value).toBe('img-1')
    s.setImageModel('')
    expect(s.effectiveImageModel.value).toBe('')
    expect(encodeAgentSelection(s.settings(), false)?.image_model).toBeUndefined()
    scope.stop()
  })

  it('excludes mode="chat" presets from the chat composer instances, select, resume, and reconcile', async () => {
    const chatPreset: Agent = {
      ...structuredClone(saved),
      id: 'chat-preset',
      name: '纯聊天预设',
      mode: 'chat',
      tools: [],
      skills: [],
    }
    const { store, session: s, scope } = setup([structuredClone(saved), chatPreset])
    expect(s.instances.value.map((i) => i.id)).toEqual(['temporary', 'saved-1'])

    s.select('chat-preset')
    expect(s.mode.value).toBe('agent')
    expect(s.activeId.value).toBe('temporary')

    // Resuming an Agent turn referencing a mode="chat" preset falls back to temporary.
    s.resume({ mode: 'agent', agent: 'chat-preset', model: 'model-b' })
    expect(s.activeId.value).toBe('temporary')
    expect(s.draft.value.model).toBe('model-b')

    // If an active Agent preset is converted to mode="chat" on the server, reconcile falls back to temporary.
    s.select('saved-1')
    expect(s.activeId.value).toBe('saved-1')
    store.agents = [{ ...structuredClone(saved), mode: 'chat' }]
    await nextTick()
    expect(s.activeId.value).toBe('temporary')
    expect(s.mode.value).toBe('agent')
    scope.stop()
  })

  it('keeps separate edits per instance without saving them', () => {
    const { store, session: s, scope } = setup()
    s.setField('model', 'model-b')
    s.select('saved-1')
    s.setField('tools', ['web', 'runner'])
    expect(s.modified.value).toBe(true)
    expect(store.agents[0]?.tools).toEqual(['web'])
    s.select('temporary')
    expect(s.draft.value.model).toBe('model-b')
    s.select('saved-1')
    expect(s.draft.value.tools).toEqual(['web', 'runner'])
    expect(createAgent).not.toHaveBeenCalled()
    expect(updateAgent).not.toHaveBeenCalled()
    expect(patchAgentOverrides).not.toHaveBeenCalled()
    scope.stop()
  })

  it('reconciles live store.agents updates: preserves distinct overrides, prunes equal ones, and updates activeInstruction live', async () => {
    const { store, session: s, scope } = setup()
    s.select('saved-1')
    s.setField('thinking', 'low')
    s.setField('tools', ['web', 'runner'])
    expect(s.activeInstruction.value).toBe('简洁')

    // Backend updates preset to v2: new persona + tools now match ['web', 'runner'], thinking still 'high'
    store.agents = [
      {
        ...structuredClone(saved),
        version: 2,
        system_prompt: '新版人设',
        tools: ['web', 'runner'],
        thinking: 'high',
      },
    ]
    await nextTick()

    expect(s.activeInstruction.value).toBe('新版人设')
    expect(s.effectiveInstruction.value).toBe('新版人设')
    // tools override auto-pruned because v2 matches; thinking override kept
    expect(s.captureSaveSnapshot().overrideSnapshot).toEqual({ thinking: 'low' })
    expect(s.draft.value.tools).toEqual(['web', 'runner'])
    expect(s.draft.value.thinking).toBe('low')
    expect(s.modified.value).toBe(true)
    scope.stop()
  })

  it('falls back to temporary Agent and cleans expired override when active preset is deleted', async () => {
    const { store, session: s, scope } = setup()
    s.select('saved-1')
    s.setField('thinking', 'off')
    expect(s.captureSaveSnapshot().overrideSnapshot).toEqual({ thinking: 'off' })

    store.agents = []
    await nextTick()

    expect(s.activeId.value).toBe('temporary')
    const stored = JSON.parse(readAppStorage('lastManualChatSelection')!)
    expect(stored.overrides?.['saved-1']).toBeUndefined()
    scope.stop()
  })

  it('does not wipe remembered overrides when agentStore.reset() clears store on account switch', async () => {
    const { store, session: s, scope } = setup()
    s.select('saved-1')
    s.setField('thinking', 'low')
    const before = readAppStorage('lastManualChatSelection')

    store.reset()
    await nextTick()

    expect(readAppStorage('lastManualChatSelection')).toBe(before)
    expect(JSON.parse(readAppStorage('lastManualChatSelection')!).overrides).toEqual({
      'saved-1': { thinking: 'low' },
    })
    scope.stop()
  })

  it('reconciles SSE updates while in a resumed conversation without leaking resumed mode/model to localStorage', async () => {
    const secondPreset: Agent = { ...structuredClone(saved), id: 'saved-2', name: '调研' }
    const { store, session: s, scope } = setup([structuredClone(saved), secondPreset])
    // Remember saved-1 with thinking='low' in Agent mode
    s.select('saved-1')
    s.setField('thinking', 'low')
    // Start a fresh session then resume a historical Agent conversation on saved-2 with model-b
    s.newSession()
    s.resume({ mode: 'agent', agent: 'saved-2', model: 'model-b' })
    expect(s.mode.value).toBe('agent')
    expect(s.activeId.value).toBe('saved-2')

    // SSE deletes saved-2 while user has not touched anything in the resumed conversation
    store.agents = [structuredClone(saved)]
    await nextTick()

    // UI fell back to temporary, while localStorage kept remembered Agent mode + saved-1 (never leaked resumed model-b)
    expect(s.activeId.value).toBe('temporary')
    const stored = JSON.parse(readAppStorage('lastManualChatSelection')!)
    expect(stored.mode).toBe('agent')
    expect(stored.agentId).toBe('saved-1')
    expect(stored.overrides).toEqual({ 'saved-1': { thinking: 'low' } })
    scope.stop()
  })

  it('persists only explicit save and retains temporary overrides if save fails', async () => {
    const { session: s, scope } = setup()
    s.setField('tools', ['web', 'runner'])
    vi.mocked(createAgent).mockRejectedValueOnce(new Error('offline'))
    await expect(s.save('My Agent', false)).rejects.toThrow('offline')
    expect(s.draft.value.tools).toEqual(['web', 'runner'])
    expect(s.activeId.value).toBe('temporary')

    vi.mocked(createAgent).mockResolvedValue({
      ...saved,
      id: 'new-1',
      name: 'My Agent',
      tools: ['web', 'runner'],
    })
    await s.save('My Agent', false)
    expect(createAgent).toHaveBeenLastCalledWith(
      expect.objectContaining({ name: 'My Agent', system_prompt: '', tools: ['web', 'runner'] })
    )
    expect(s.activeId.value).toBe('new-1')
    scope.stop()
  })

  it('does not let a delayed save replace a new conversation', async () => {
    const { session: s, scope } = setup()
    let resolve!: (a: Agent) => void
    vi.mocked(createAgent).mockImplementation(
      () =>
        new Promise((r) => {
          resolve = r
        })
    )
    const pending = s.save('Saved', false)
    s.newSession()
    resolve({ ...saved, id: 'new' })
    await pending
    expect(s.activeId.value).toBe('temporary')
    scope.stop()
  })

  it('updates late-loaded defaults without overwriting user edits', async () => {
    const { store, session: s, scope } = setup()
    store.defaultConfig = { ...store.defaultConfig!, tools: ['web', 'runner'] }
    await nextTick()
    expect(s.draft.value.tools).toEqual(['web', 'runner'])
    s.setField('tools', [])
    store.defaultConfig = { ...store.defaultConfig!, tools: ['web'] }
    await nextTick()
    expect(s.draft.value.tools).toEqual([])
    scope.stop()
  })

  it('updates existing preset via PATCH with locked version and sparse overrides', async () => {
    const { session: s, scope } = setup()
    s.select('saved-1')
    s.setField('thinking', 'off')
    s.setField('tools', [])
    expect(s.modified.value).toBe(true)

    const locked = s.captureSaveSnapshot()
    vi.mocked(patchAgentOverrides).mockImplementation(async (id, req) => ({
      ...saved,
      id,
      version: req.version + 1,
      name: req.name ?? saved.name,
      thinking: req.thinking ?? saved.thinking,
      tools: req.tools ?? saved.tools,
    }))
    await s.save('写作', true, locked)

    // Unchanged name is omitted from sparse PATCH payload
    expect(patchAgentOverrides).toHaveBeenCalledWith('saved-1', {
      version: 1,
      thinking: 'off',
      tools: [],
    })
    expect(updateAgent).not.toHaveBeenCalled()
    expect(s.modified.value).toBe(false)
    s.select('temporary')
    s.select('saved-1')
    expect(s.draft.value.thinking).toBe('off')
    expect(s.draft.value.tools).toEqual([])

    // Empty PATCH (no rename and no override) is rejected without calling API
    const unchanged = s.captureSaveSnapshot()
    await expect(s.save('写作', true, unchanged)).rejects.toThrow('没有需要保存的修改')
    expect(patchAgentOverrides).toHaveBeenCalledTimes(1)

    // Renaming sends `name` in PATCH
    await s.save('写作新版', true, unchanged)
    expect(patchAgentOverrides).toHaveBeenLastCalledWith('saved-1', {
      version: 2,
      name: '写作新版',
    })
    scope.stop()
  })

  it('preserves newer edits made while a PATCH save is in flight, including reverting back to old baseline', async () => {
    const { session: s, scope } = setup()
    s.select('saved-1')
    s.setField('thinking', 'off')
    s.setField('tools', [])
    const locked = s.captureSaveSnapshot()

    let resolvePatch!: (agent: Agent) => void
    vi.mocked(patchAgentOverrides).mockImplementationOnce(
      () =>
        new Promise((r) => {
          resolvePatch = r
        })
    )
    const pending = s.save('写作', true, locked)
    // User changes thinking to 'low' while PATCH is in flight
    s.setField('thinking', 'low')

    resolvePatch({
      ...saved,
      version: 2,
      thinking: 'off',
      tools: [],
    })
    await pending

    // tools was committed and untouched -> cleared; thinking was changed in flight -> preserved
    expect(s.captureSaveSnapshot().overrideSnapshot).toEqual({ thinking: 'low' })
    expect(s.draft.value.thinking).toBe('low')
    expect(s.draft.value.tools).toEqual([])

    // Now test reverting back to the old baseline ('high') while PATCH('off') is in flight:
    // baseline 'high' -> set 'off' -> submit PATCH -> revert to 'high' before reply -> still 'high' after reply.
    scope.stop()
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    const revertCase = setup([{ ...structuredClone(saved), thinking: 'high' }])
    revertCase.session.select('saved-1')
    revertCase.session.setField('thinking', 'off')
    const snap2 = revertCase.session.captureSaveSnapshot()

    let resolvePatch2!: (agent: Agent) => void
    vi.mocked(patchAgentOverrides).mockImplementationOnce(
      () =>
        new Promise((r) => {
          resolvePatch2 = r
        })
    )
    const pending2 = revertCase.session.save('写作', true, snap2)
    // Reverting to old baseline ('high') deletes the override key against v1 before PATCH lands
    revertCase.session.setField('thinking', 'high')
    expect(revertCase.session.draft.value.thinking).toBe('high')

    resolvePatch2({
      ...saved,
      version: 2,
      thinking: 'off',
    })
    await pending2

    // After PATCH v2 (thinking='off') lands, the in-flight edit back to 'high' is preserved!
    expect(revertCase.session.draft.value.thinking).toBe('high')
    expect(revertCase.session.modified.value).toBe(true)
    expect(revertCase.session.captureSaveSnapshot().overrideSnapshot).toEqual({ thinking: 'high' })
    revertCase.scope.stop()
  })

  it('blocks update save when locked target was deleted (never falls back to POST)', async () => {
    const { store, session: s, scope } = setup()
    s.select('saved-1')
    s.setField('thinking', 'low')
    const locked = s.captureSaveSnapshot()

    store.agents = []
    await nextTick()

    await expect(s.save('写作', true, locked)).rejects.toThrow('已被删除')
    expect(patchAgentOverrides).not.toHaveBeenCalled()
    expect(createAgent).not.toHaveBeenCalled()
    scope.stop()
  })

  it('saves as new preset by overlaying locked overrides onto live saved preset, falling back to snapshot imageModel if deleted', async () => {
    const { store, session: s, scope } = setup()
    s.select('saved-1')
    s.setField('thinking', 'low')
    const locked = s.captureSaveSnapshot()

    // Live preset gets updated persona before Save-As submits
    store.agents = [{ ...saved, version: 2, system_prompt: '最新人设' }]
    await nextTick()

    vi.mocked(createAgent).mockResolvedValueOnce({
      ...saved,
      id: 'saved-copy',
      name: '写作副本',
      system_prompt: '最新人设',
      thinking: 'low',
    })
    await s.save('写作副本', false, locked)

    expect(createAgent).toHaveBeenCalledWith(
      expect.objectContaining({
        name: '写作副本',
        system_prompt: '最新人设',
        thinking: 'low',
        tools: ['web'],
      })
    )
    scope.stop()

    // Source preset with image_model deleted while dialog is open -> Save-As preserves draftSnapshot.imageModel
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    const delCase = setup([{ ...structuredClone(saved), image_model: 'img-1' }])
    delCase.session.select('saved-1')
    const lockedDeleted = delCase.session.captureSaveSnapshot()
    delCase.store.agents = []
    await nextTick()

    vi.mocked(createAgent).mockResolvedValueOnce({
      ...saved,
      id: 'saved-from-deleted',
      name: '抢救副本',
      image_model: 'img-1',
    })
    await delCase.session.save('抢救副本', false, lockedDeleted)
    expect(createAgent).toHaveBeenCalledWith(
      expect.objectContaining({ name: '抢救副本', image_model: 'img-1' })
    )
    delCase.scope.stop()
  })
})

describe('Save-as and memory sections', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    usable.value = 'model-a'
  })

  const withSections = { ...structuredClone(saved), memory_sections: ['work', 'home'] }

  it('copies the live preset’s memory sections into the new one', async () => {
    const { store, session: s, scope } = setup([structuredClone(withSections)])
    s.select('saved-1')
    s.setField('thinking', 'low')
    const locked = s.captureSaveSnapshot()
    expect(locked.baseMemorySections).toEqual(['work', 'home'])

    // Changed on another device while the dialog is open: the live sections are copied.
    store.agents = [{ ...structuredClone(withSections), version: 2, memory_sections: ['work'] }]
    await nextTick()
    vi.mocked(createAgent).mockResolvedValueOnce({ ...withSections, id: 'copy', name: '副本' })
    await s.save('副本', false, locked)
    expect(createAgent).toHaveBeenCalledWith(
      expect.objectContaining({ name: '副本', thinking: 'low', memory_sections: ['work'] })
    )
    scope.stop()
  })

  it('falls back to the snapshot’s sections when the preset was deleted meanwhile', async () => {
    const { store, session: s, scope } = setup([structuredClone(withSections)])
    s.select('saved-1')
    const locked = s.captureSaveSnapshot()
    store.agents = []
    await nextTick()
    vi.mocked(createAgent).mockResolvedValueOnce({ ...withSections, id: 'copy', name: '抢救' })
    await s.save('抢救', false, locked)
    expect(createAgent).toHaveBeenCalledWith(
      expect.objectContaining({ name: '抢救', memory_sections: ['work', 'home'] })
    )
    scope.stop()
  })

  it('names no sections when saving the temporary agent', async () => {
    const { session: s, scope } = setup([structuredClone(withSections)])
    expect(s.captureSaveSnapshot().baseMemorySections).toBeUndefined()
    vi.mocked(createAgent).mockResolvedValueOnce({ ...saved, id: 'new-1', name: '新的' })
    await s.save('新的', false)
    expect(vi.mocked(createAgent).mock.calls[0]?.[0]).not.toHaveProperty('memory_sections')
    scope.stop()
  })
})

describe('Remembered selection & poisoned storage self-healing', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    usable.value = 'model-a'
  })

  it('drops legacy copies and temporary.instruction on read and immediately rewrites clean storage', () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({
        mode: 'agent',
        agentId: 'saved-1',
        modelId: 'model-b',
        lastAgentModelId: 'model-a',
        imageModelId: 'img-1',
        imageParamsByModel: { 'img-1': { aspect_ratio: '16:9' } },
        temporary: {
          tools: ['web', 'runner'],
          skills: [],
          thinking: 'on',
          instruction: 'POISONED_TEMP_PROMPT',
        },
        copies: {
          'saved-1': {
            model: 'model-b',
            thinking: 'off',
            tools: [],
            skills: [],
            instruction: '',
          },
        },
      })
    )
    const { session: s, scope } = setup()
    // Active preset starts clean from live store (poisoned copies dropped, live persona preserved)
    expect(s.activeId.value).toBe('saved-1')
    expect(s.modified.value).toBe(false)
    expect(s.activeInstruction.value).toBe('简洁')
    expect(s.draft.value.thinking).toBe('high')

    // Migration immediately rewrote storage without copies or temporary.instruction while preserving lastAgentModelId
    const migrated = JSON.parse(readAppStorage('lastManualChatSelection')!)
    expect(migrated.copies).toBeUndefined()
    expect(migrated.temporary?.instruction).toBeUndefined()
    expect(migrated.lastAgentModelId).toBe('model-a')
    expect(migrated.imageModelId).toBeUndefined()
    expect(migrated.imageParamsByModel).toEqual({ 'img-1': { aspect_ratio: '16:9' } })

    // Selecting temporary Agent with model-b keeps normalized thinking ('on' -> 'high') & tools,
    // drops poisoned instruction, and updates lastAgentModelId to 'model-b'.
    s.select('temporary')
    expect(s.draft.value.model).toBe('model-b')
    expect(s.draft.value.thinking).toBe('high')
    expect(s.draft.value.tools).toEqual(['web', 'runner'])

    const afterSelect = JSON.parse(readAppStorage('lastManualChatSelection')!)
    expect(afterSelect.copies).toBeUndefined()
    expect(afterSelect.temporary?.instruction).toBeUndefined()
    expect(afterSelect.lastAgentModelId).toBe('model-b')
    scope.stop()
  })

  it('derives temporary model on cold start even when temporary overrides like tools: [] are remembered, and skips pruning until defaultConfig loads', async () => {
    // 1) Remembered temporary: { tools: [] } with cold start (models=[], usable='', defaultConfig=null)
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({
        mode: 'agent',
        temporary: { tools: [] },
      })
    )
    usable.value = ''
    const { store, session: s, modelsRef, scope } = setup([], [], null)
    expect(s.draft.value.model).toBe('')
    expect(s.draft.value.tools).toEqual([])

    // 2) Models arrive BEFORE defaultConfig: model is derived AND temporary.tools: [] is NOT pruned against null defaultConfig
    usable.value = 'model-a'
    modelsRef.value = defaultModels()
    await nextTick()
    expect(s.draft.value.model).toBe('model-a')
    expect(s.draft.value.tools).toEqual([])

    // 3) defaultConfig arrives later with tools: ['web'] -> temporary.tools: [] remains intact and marked modified
    store.defaultConfig = {
      model: 'model-a',
      thinking: null,
      system_prompt: '',
      tools: ['web'],
      skills: [],
    }
    await nextTick()
    expect(s.draft.value.model).toBe('model-a')
    expect(s.draft.value.tools).toEqual([])
    expect(s.modified.value).toBe(true)
    scope.stop()
  })

  it('keeps resumed temporary Agent model when defaultConfig arrives late', async () => {
    const { store, session: s, scope } = setup([structuredClone(saved)], defaultModels(), null)
    s.resume({ mode: 'agent', model: 'model-b' })
    expect(s.draft.value.model).toBe('model-b')

    store.defaultConfig = {
      model: 'model-a',
      thinking: null,
      system_prompt: '',
      tools: ['web'],
      skills: [],
    }
    await nextTick()
    expect(s.draft.value.model).toBe('model-b')
    scope.stop()
  })

  it('starts the next conversation with the last chosen mode, preset and sparse overrides', () => {
    const { session: s, scope } = setup()
    s.select('saved-1')
    s.setField('tools', ['web', 'runner'])
    s.switchMode('chat')
    s.newSession()
    expect(s.mode.value).toBe('chat')
    expect(s.activeId.value).toBe('saved-1')
    expect(s.activeSaved.value).toBeUndefined()
    expect(s.activeInstruction.value).toBe('')
    expect(s.modified.value).toBe(false)
    expect(s.settings()).toEqual({
      kind: 'temporary',
      chat: true,
      model: 'model-a',
      thinking: 'high',
    })
    s.switchMode('agent')
    expect(s.draft.value.tools).toEqual(['web', 'runner'])
    expect(s.modified.value).toBe(true)
    scope.stop()

    // A fresh page reads the same sparse override record; Chat stays pure until returning to Agent.
    const again = setup()
    expect(again.session.activeId.value).toBe('saved-1')
    expect(again.session.draft.value.tools).toEqual(['web', 'runner'])
    expect(again.session.activeInstruction.value).toBe('简洁')
    again.scope.stop()
  })

  it("marks the temporary Agent's remembered edits until they are reset to the defaults", () => {
    const { session: s, scope } = setup()
    expect(s.modified.value).toBe(false)
    s.setField('tools', ['web', 'runner'])
    s.setField('thinking', 'xhigh')
    expect(s.modified.value).toBe(true)
    expect(s.instances.value[0]?.status).toBe('已修改')
    s.newSession()
    expect(s.draft.value).toMatchObject({ tools: ['web', 'runner'], thinking: 'xhigh' })
    expect(s.modified.value).toBe(true)
    s.resetCurrent()
    expect(s.modified.value).toBe(false)
    expect(s.instances.value[0]?.status).toBe('默认配置')
    s.newSession()
    expect(s.draft.value.tools).toEqual(['web'])
    scope.stop()
  })

  it("remembers the temporary Agent's model as a choice, not an edit, and apart from presets'", () => {
    const { session: s, scope } = setup()
    s.setField('model', 'model-b')
    expect(s.modified.value).toBe(false)
    s.select('saved-1')
    s.setField('model', 'model-a')
    s.select('temporary')
    s.newSession()
    expect(s.draft.value.model).toBe('model-b')
    // Resetting the abilities leaves the model on screen, even one a conversation continued with.
    s.resume({ mode: 'agent', model: 'model-a' })
    s.setField('tools', [])
    s.resetCurrent()
    expect(s.draft.value).toMatchObject({ model: 'model-a', tools: ['web'] })
    scope.stop()
  })

  it('reads the earlier model-only record, by ID or by name', () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ type: 'model', modelId: 'renamed', modelName: 'B' })
    )
    const { session: s, scope } = setup()
    expect(s.mode.value).toBe('agent')
    expect(s.activeId.value).toBe('temporary')
    expect(s.draft.value.model).toBe('model-b')
    scope.stop()
  })

  it('always sends and saves a level; none saved reads as high, unmodified', async () => {
    const { session: s, scope } = setup([{ ...structuredClone(saved), thinking: null }])
    expect(s.draft.value.thinking).toBe('high')
    expect(encodeAgentSelection(s.settings(), false)?.thinking).toBe('high')
    expect(s.modified.value).toBe(false)
    s.select('saved-1')
    expect(s.draft.value.thinking).toBe('high')
    expect(s.modified.value).toBe(false)
    s.select('temporary')
    s.setField('thinking', 'max')
    expect(encodeAgentSelection(s.settings(), false)?.thinking).toBe('max')
    vi.mocked(createAgent).mockImplementation(async (req) => ({ ...saved, ...req, id: 'new-1' }))
    await s.save('新的', false)
    expect(createAgent).toHaveBeenCalledWith(expect.objectContaining({ thinking: 'max' }))
    scope.stop()
  })

  it('a preset saved with a level starts from it, and a change to it is a modification', () => {
    const { session: s, scope } = setup([{ ...structuredClone(saved), thinking: 'xhigh' }])
    s.select('saved-1')
    expect(s.draft.value.thinking).toBe('xhigh')
    expect(s.modified.value).toBe(false)
    s.setField('thinking', 'low')
    expect(s.modified.value).toBe(true)
    scope.stop()
  })

  it('falls back to the temporary Agent when the remembered preset is gone', () => {
    writeAppStorage('lastManualChatSelection', JSON.stringify({ mode: 'agent', agentId: 'gone' }))
    const { session: s, scope } = setup()
    expect(s.activeId.value).toBe('temporary')
    scope.stop()
  })

  it('chooses the remembered preset once presets load, unless the user chose first', async () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ mode: 'agent', agentId: 'saved-1' })
    )
    const first = setup([])
    expect(first.session.activeId.value).toBe('temporary')
    first.store.agents = [structuredClone(saved)]
    await nextTick()
    expect(first.session.activeId.value).toBe('saved-1')
    first.scope.stop()

    setActivePinia(createPinia())
    const second = setup([])
    second.session.mode.value = 'chat'
    second.store.agents = [structuredClone(saved)]
    await nextTick()
    expect(second.session.activeId.value).toBe('temporary')
    second.scope.stop()
  })

  it("does not remember what continuing a conversation's last reply set up", () => {
    const { session: s, scope } = setup()
    s.resume({ mode: 'agent', agent: 'saved-1', model: 'model-b' })
    expect(s.mode.value).toBe('agent')
    expect(s.activeId.value).toBe('saved-1')
    expect(s.captureSaveSnapshot().overrideSnapshot).toEqual({ model: 'model-b' })
    s.newSession()
    expect(s.mode.value).toBe('agent')
    expect(s.activeId.value).toBe('temporary')
    expect(s.draft.value.model).toBe('model-a')
    scope.stop()
  })

  it('a change after continuing a conversation remembers the selector on screen', () => {
    const { session: s, scope } = setup()
    s.resume({ mode: 'agent', agent: 'saved-1', model: 'model-b' })
    s.setField('thinking', 'low')
    s.newSession()
    expect(s.mode.value).toBe('agent')
    expect(s.activeId.value).toBe('saved-1')
    expect(s.draft.value).toMatchObject({ model: 'model-b', thinking: 'low' })
    scope.stop()
  })

  it('a choice made before presets load is what the next conversation starts from', async () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ mode: 'agent', agentId: 'saved-1' })
    )
    const { store, session: s, scope } = setup([])
    s.mode.value = 'chat'
    store.agents = [structuredClone(saved)]
    await nextTick()
    expect(s.activeId.value).toBe('temporary')
    s.newSession()
    expect(s.mode.value).toBe('chat')
    expect(s.activeId.value).toBe('temporary')
    scope.stop()
  })

  it('forgets temporary edits once saved, and continues with the saved preset', async () => {
    const { session: s, scope } = setup()
    s.setField('tools', ['web', 'runner'])
    vi.mocked(createAgent).mockResolvedValue({
      ...saved,
      id: 'new-1',
      tools: ['web', 'runner'],
    })
    await s.save('My Agent', false)
    s.newSession()
    expect(s.activeId.value).toBe('new-1')
    expect(s.modified.value).toBe(false)
    s.select('temporary')
    expect(s.draft.value.tools).toEqual(['web'])
    expect(s.modified.value).toBe(false)
    scope.stop()
  })

  it('resolves catalogId on resume immediately and reactively when the catalog loads late', async () => {
    const loaded = setup()
    loaded.session.resume({ mode: 'chat', model: 'mdl_b' })
    expect(loaded.session.draft.value.model).toBe('model-b')
    loaded.scope.stop()

    // Catalog not loaded yet when conversation reopens: applies once catalog arrives.
    setActivePinia(createPinia())
    localStorage.clear()
    usable.value = ''
    const deferred = setup([structuredClone(saved)], [])
    deferred.session.resume({ mode: 'agent', model: 'mdl_b' })
    expect(deferred.session.draft.value.model).toBe('')
    usable.value = 'model-a'
    deferred.modelsRef.value = defaultModels()
    await nextTick()
    expect(deferred.session.draft.value.model).toBe('model-b')
    deferred.scope.stop()

    // Does not clobber a manual user change made before the catalog finishes loading.
    setActivePinia(createPinia())
    localStorage.clear()
    usable.value = ''
    const edited = setup([structuredClone(saved)], [])
    edited.session.resume({ mode: 'agent', model: 'mdl_b' })
    edited.session.setField('thinking', 'low')
    usable.value = 'model-a'
    edited.modelsRef.value = defaultModels()
    await nextTick()
    expect(edited.session.draft.value.model).toBe('')
    edited.scope.stop()

    // Starting a new session clears any pending resumed model from the prior conversation.
    setActivePinia(createPinia())
    localStorage.clear()
    usable.value = ''
    const switched = setup([structuredClone(saved)], [])
    switched.session.resume({ mode: 'agent', model: 'mdl_b' })
    switched.session.newSession()
    usable.value = 'model-a'
    switched.modelsRef.value = defaultModels()
    await nextTick()
    expect(switched.session.draft.value.model).toBe('model-a')
    switched.scope.stop()
  })
})

describe('Agent configuration readiness', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    usable.value = 'model-a'
  })

  it('waits for both defaults and registry before allowing use; the default model is not used', async () => {
    const { session, scope } = setup()
    let release!: (value: { tools: string[] }) => void
    vi.mocked(fetchAgents).mockResolvedValue({
      agents: [],
      default_config: {
        model: 'model-b',
        thinking: null,
        system_prompt: '',
        tools: ['web', 'runner'],
        skills: [],
      },
    })
    vi.mocked(fetchRegistryTools).mockReturnValue(
      new Promise((resolve) => {
        release = resolve
      })
    )
    vi.mocked(fetchRegistrySkills).mockResolvedValue({ skills: [] })
    const pending = session.load()
    await nextTick()
    expect(session.ready.value).toBe(false)
    expect(session.loading.value).toBe(true)
    release({ tools: ['web', 'runner'] })
    await pending
    expect(session.ready.value).toBe(true)
    expect(session.draft.value).toMatchObject({ model: 'model-a', tools: ['web', 'runner'] })
    scope.stop()
  })

  it('exposes a failed registry load and recovers on explicit retry', async () => {
    const { session, scope } = setup()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(fetchAgents).mockResolvedValue({
      agents: [],
      default_config: {
        model: 'model-a',
        thinking: null,
        system_prompt: '',
        tools: ['web'],
        skills: [],
      },
    })
    vi.mocked(fetchRegistrySkills).mockResolvedValue({ skills: [] })
    vi.mocked(fetchRegistryTools)
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ tools: ['web'] })
    await session.load()
    expect(session.ready.value).toBe(false)
    expect(session.loading.value).toBe(false)
    expect(session.loadError.value).toContain('重试')
    await session.load()
    expect(session.ready.value).toBe(true)
    expect(session.loadError.value).toBe('')
    scope.stop()
  })
})

describe('Chat mode decoupled from saved presets', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    usable.value = 'model-a'
  })

  it('carries preset model and thinking into temporary slot on switchMode("chat"), isolates Chat edits, and restores untouched preset on return', () => {
    const presetB: Agent = {
      ...structuredClone(saved),
      id: 'saved-b',
      name: '深度写作',
      model: 'model-b',
      thinking: 'low',
    }
    const { session: s, scope } = setup([presetB])
    s.select('saved-b')
    s.setField('tools', ['web', 'runner'])

    const toChat = s.switchMode('chat')
    expect(toChat).toEqual({ ok: true })
    expect(s.mode.value).toBe('chat')
    expect(s.activeId.value).toBe('saved-b')
    expect(s.activeSaved.value).toBeUndefined()
    expect(s.currentName.value).toBe('临时 Agent')
    expect(s.draft.value).toMatchObject({ model: 'model-b', thinking: 'low' })

    // Editing model and thinking in Chat writes only to temporary slot, never to overrides['saved-b'].
    s.setField('model', 'model-a')
    s.setField('thinking', 'off')
    expect(s.settings()).toEqual({
      kind: 'temporary',
      chat: true,
      model: 'model-a',
      thinking: 'off',
    })
    const stored = JSON.parse(readAppStorage('lastManualChatSelection')!)
    expect(stored.overrides?.['saved-b']).toEqual({ tools: ['web', 'runner'] })

    // Returning to Agent restores saved-b with its own model, thinking, and untouched tools override.
    expect(s.switchMode('agent')).toEqual({ ok: true })
    expect(s.activeSaved.value?.id).toBe('saved-b')
    expect(s.draft.value).toMatchObject({
      model: 'model-b',
      thinking: 'low',
      tools: ['web', 'runner'],
    })
    expect(s.captureSaveSnapshot().overrideSnapshot).toEqual({ tools: ['web', 'runner'] })
    scope.stop()
  })

  it('keeps remembered activeId across SSE store.agents refresh in Chat mode and falls back only when deleted', async () => {
    const { store, session: s, scope } = setup()
    s.select('saved-1')
    s.switchMode('chat')
    expect(s.activeId.value).toBe('saved-1')
    expect(s.activeSaved.value).toBeUndefined()

    // Live preset update while in Chat must not clear remembered activeId.
    store.agents = [{ ...structuredClone(saved), version: 2, system_prompt: '更新人设' }]
    await nextTick()
    expect(s.activeId.value).toBe('saved-1')
    expect(s.activeSaved.value).toBeUndefined()
    expect(s.effectiveInstruction.value).toBe('')

    // Deleting the preset while in Chat cleanly falls back to temporary.
    store.agents = []
    await nextTick()
    expect(s.activeId.value).toBe('temporary')
    scope.stop()
  })

  it('checks target Agent model on switchMode("agent"): no auto-switch when remembered preset supports tools, auto-switches when target lacks tools', () => {
    const imagePreset: Agent = {
      ...structuredClone(saved),
      id: 'saved-img',
      name: '画图预设',
      model: 'img-1',
    }
    const { session: s, scope } = setup([structuredClone(saved), imagePreset])

    // 1) Remembered preset has tool-capable model-a; choosing img-1 in Chat does NOT auto-switch or pollute preset.
    s.select('saved-1')
    s.switchMode('chat')
    s.setField('model', 'img-1')
    expect(s.switchMode('agent')).toEqual({ ok: true })
    expect(s.activeId.value).toBe('saved-1')
    expect(s.draft.value.model).toBe('model-a')
    expect(s.modified.value).toBe(false)

    // 2) Temporary Agent: choosing img-1 in Chat auto-switches back to compatible model.
    s.select('temporary')
    s.switchMode('chat')
    s.setField('model', 'img-1')
    const tempBack = s.switchMode('agent')
    expect(tempBack.ok).toBe(true)
    expect(tempBack.switchedModel?.id).toBe('model-a')
    expect(s.draft.value.model).toBe('model-a')

    // 3) Remembered preset whose OWN model lacks tools auto-switches on return to Agent.
    s.select('saved-img')
    s.switchMode('chat')
    s.setField('model', 'model-b')
    const imgPresetBack = s.switchMode('agent')
    expect(imgPresetBack.ok).toBe(true)
    expect(imgPresetBack.switchedModel?.id).toBe('model-a')
    expect(s.activeId.value).toBe('saved-img')
    expect(s.draft.value.model).toBe('model-a')
    scope.stop()
  })

  it('ignores last.agent when resuming a historical Chat turn and stores last.model in temporary slot', () => {
    const { session: s, scope } = setup()
    s.resume({ mode: 'chat', agent: 'saved-1', model: 'model-b' })
    expect(s.mode.value).toBe('chat')
    expect(s.activeId.value).toBe('temporary')
    expect(s.activeSaved.value).toBeUndefined()
    expect(s.draft.value.model).toBe('model-b')
    expect(s.settings()).toEqual({
      kind: 'temporary',
      chat: true,
      model: 'model-b',
      thinking: 'high',
    })
    // Editing in resumed Chat remembers temporary Chat, never saved-1.
    s.setField('thinking', 'low')
    s.newSession()
    expect(s.mode.value).toBe('chat')
    expect(s.activeId.value).toBe('temporary')
    expect(s.draft.value).toMatchObject({ model: 'model-b', thinking: 'low' })
    scope.stop()
  })

  it('self-heals legacy localStorage { mode: "chat", agentId } without migration and restores preset on Agent switch', () => {
    writeAppStorage(
      'lastManualChatSelection',
      JSON.stringify({ mode: 'chat', agentId: 'saved-1', modelId: 'model-b' })
    )
    const { session: s, scope } = setup([
      { ...structuredClone(saved), tools: ['web', 'image'], image_model: 'img-1' },
    ])
    expect(s.mode.value).toBe('chat')
    expect(s.activeId.value).toBe('saved-1')
    expect(s.activeSaved.value).toBeUndefined()
    expect(s.effectiveInstruction.value).toBe('')
    expect(encodeAgentSelection(s.settings(), false)).toEqual({
      preset_id: 'builtin:chat',
      model: 'model-b',
      thinking: 'high',
    })

    expect(s.switchMode('agent')).toEqual({ ok: true })
    expect(s.activeSaved.value?.id).toBe('saved-1')
    expect(s.effectiveInstruction.value).toBe('简洁')
    expect(s.draft.value.model).toBe('model-a')
    scope.stop()
  })

  it('guards in-flight PATCH and POST saves when switching to Chat mid-flight', async () => {
    // 1) In-flight PATCH: edits made after switching to Chat must not enter inFlightPatches or pollute saved-1.
    const patchCase = setup()
    patchCase.session.select('saved-1')
    patchCase.session.setField('thinking', 'off')
    const lockedPatch = patchCase.session.captureSaveSnapshot()
    let resolvePatch!: (a: Agent) => void
    vi.mocked(patchAgentOverrides).mockImplementationOnce(
      () =>
        new Promise((r) => {
          resolvePatch = r
        })
    )
    const pendingPatch = patchCase.session.save('写作', true, lockedPatch)
    patchCase.session.switchMode('chat')
    patchCase.session.setField('model', 'model-b')
    patchCase.session.setField('thinking', 'low')

    resolvePatch({ ...saved, version: 2, thinking: 'off' })
    await pendingPatch

    expect(patchCase.session.mode.value).toBe('chat')
    expect(patchCase.session.draft.value).toMatchObject({ model: 'model-b', thinking: 'low' })
    patchCase.session.switchMode('agent')
    expect(patchCase.session.draft.value).toMatchObject({ model: 'model-a', thinking: 'off' })
    expect(patchCase.session.modified.value).toBe(false)
    patchCase.scope.stop()

    // 2) In-flight POST: settling while in Chat must not wipe temporaryOverride or switch activeId.
    setActivePinia(createPinia())
    localStorage.clear()
    vi.clearAllMocks()
    const postCase = setup()
    postCase.session.setField('thinking', 'low')
    postCase.session.setField('tools', ['web', 'runner'])
    const lockedPost = postCase.session.captureSaveSnapshot()
    let resolvePost!: (a: Agent) => void
    vi.mocked(createAgent).mockImplementationOnce(
      () =>
        new Promise((r) => {
          resolvePost = r
        })
    )
    const pendingPost = postCase.session.save('新建', false, lockedPost)
    postCase.session.switchMode('chat')

    resolvePost({
      ...saved,
      id: 'new-post',
      name: '新建',
      thinking: 'low',
      tools: ['web', 'runner'],
    })
    await pendingPost

    expect(postCase.session.mode.value).toBe('chat')
    expect(postCase.session.activeId.value).toBe('temporary')
    expect(postCase.session.draft.value.thinking).toBe('low')
    postCase.scope.stop()
  })

  it('auto-falls back temporary image model when entering Temporary Agent via select() or SSE deletion', async () => {
    const { store, session: s, scope } = setup([structuredClone(saved)])
    s.select('saved-1')
    s.switchMode('chat')
    s.setField('model', 'img-1')
    expect(s.switchMode('agent')).toEqual({ ok: true })
    expect(s.activeId.value).toBe('saved-1')

    // Explicitly selecting Temporary Agent must fall back from img-1 to a tool-capable model.
    const switched = s.select('temporary')
    expect(switched?.id).toBe('model-a')
    expect(s.draft.value.model).toBe('model-a')

    // Same when saved preset is deleted via SSE while temporary slot still holds a pure-image model.
    s.select('saved-1')
    s.switchMode('chat')
    s.setField('model', 'img-1')
    s.switchMode('agent')
    store.agents = []
    await nextTick()
    expect(s.activeId.value).toBe('temporary')
    expect(s.draft.value.model).toBe('model-a')
    scope.stop()
  })

  it('ignores an unavailable historical Chat model and keeps the default usable model', async () => {
    const loaded = setup()
    loaded.session.resume({ mode: 'chat', agent: 'saved-1', model: 'retired-model' })
    expect(loaded.session.mode.value).toBe('chat')
    expect(loaded.session.draft.value.model).toBe('model-a')
    loaded.scope.stop()

    // Same when catalog loads after resume and does not contain the retired model.
    setActivePinia(createPinia())
    localStorage.clear()
    usable.value = ''
    const deferred = setup([structuredClone(saved)], [])
    deferred.session.resume({ mode: 'chat', agent: 'saved-1', model: 'retired-model' })
    expect(deferred.session.draft.value.model).toBe('')
    usable.value = 'model-a'
    deferred.modelsRef.value = defaultModels()
    await nextTick()
    expect(deferred.session.draft.value.model).toBe('model-a')
    deferred.scope.stop()
  })

  it('preserves remembered Agent mode/preset/model across SSE updates during an untouched resumed Chat', async () => {
    const secondPreset: Agent = { ...structuredClone(saved), id: 'saved-2', name: '调研' }
    const { store, session: s, scope } = setup([structuredClone(saved), secondPreset])
    s.select('saved-1')
    s.setField('thinking', 'low')

    s.newSession()
    s.resume({ mode: 'chat', model: 'model-b' })
    expect(s.mode.value).toBe('chat')
    expect(s.draft.value.model).toBe('model-b')

    // SSE updates agent list while user has not edited the resumed Chat conversation.
    store.agents = [structuredClone(saved)]
    await nextTick()

    s.newSession()
    expect(s.mode.value).toBe('agent')
    expect(s.activeId.value).toBe('saved-1')
    expect(s.draft.value.model).toBe('model-a')
    expect(s.draft.value.thinking).toBe('low')
    scope.stop()
  })
})
