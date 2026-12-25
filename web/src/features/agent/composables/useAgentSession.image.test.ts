import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { ref } from 'vue'
import { useAgentSession } from './useAgentSession'
import type { Model } from '@/shared/types'

vi.mock('./useAgentManagement', () => ({
  useAgentManagement: () => ({
    loadAgents: vi.fn().mockResolvedValue(true),
    loadRegistry: vi.fn().mockResolvedValue(true),
    createAgent: vi.fn(),
    updateAgent: vi.fn(),
    patchAgent: vi.fn(),
  }),
}))

const toolModel: Model = {
  id: 'claude-sonnet',
  name: 'Claude Sonnet',
  description: '',
  modalities: { in: ['text', 'image'], out: ['text'] },
  supportsTools: true,
}

const pureImageModel: Model = {
  id: 'gpt-image',
  name: 'GPT Image',
  description: '',
  modalities: { in: ['text', 'image'], out: ['image'] },
  supportsTools: false,
  officialImageCapabilities: {
    aspect_ratios: ['1:1', '16:9'],
    qualities: ['medium', 'high'],
    max_n: 4,
    max_input_images: 4,
  },
}

const multimodalNoToolsModel: Model = {
  id: 'nano-banana',
  name: 'Nano Banana',
  description: '',
  modalities: { in: ['text', 'image'], out: ['text', 'image'] },
  supportsTools: false,
  officialImageCapabilities: {
    aspect_ratios: ['1:1', '4:3'],
    resolutions: ['1K', '2K'],
    max_n: 1,
    max_input_images: 4,
  },
}

describe('useAgentSession image capabilities & settings', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
  })

  it('remembers image params independently per modelId and emits top-level imageParams without preset overrides', () => {
    const models = ref<Model[]>([toolModel, pureImageModel, multimodalNoToolsModel])
    const session = useAgentSession(models, () => 'claude-sonnet')

    session.switchMode('chat')
    session.setField('model', 'gpt-image')
    session.setImageParams('gpt-image', { aspect_ratio: '16:9', n: 2, quality: 'high' })
    expect(session.currentImageParams.value).toEqual({
      aspect_ratio: '16:9',
      n: 2,
      quality: 'high',
    })

    // Switching to another image model keeps its own empty/independent params.
    session.setField('model', 'nano-banana')
    expect(session.currentImageParams.value).toEqual({})
    session.setImageParams('nano-banana', { aspect_ratio: '4:3', resolution: '2K' })
    expect(session.currentImageParams.value).toEqual({ aspect_ratio: '4:3', resolution: '2K' })

    // Switching back restores gpt-image params intact.
    session.setField('model', 'gpt-image')
    expect(session.currentImageParams.value).toEqual({
      aspect_ratio: '16:9',
      n: 2,
      quality: 'high',
    })

    const runSettings = session.settings()
    expect(runSettings.kind).toBe('temporary')
    expect(runSettings.chat).toBe(true)
    expect(runSettings.imageParams).toEqual({ aspect_ratio: '16:9', n: 2, quality: 'high' })
    if (runSettings.kind === 'temporary') {
      expect(runSettings.imageModel).toBeUndefined()
    }
    expect(session.modified.value).toBe(false)
    expect('overrides' in session).toBe(false)
  })

  it('auto-switches from a non-tool model to the last compatible Agent model on switchMode("agent")', () => {
    const models = ref<Model[]>([toolModel, pureImageModel, multimodalNoToolsModel])
    const session = useAgentSession(models, () => 'claude-sonnet')

    session.setField('model', 'claude-sonnet')
    session.switchMode('chat')
    session.setField('model', 'nano-banana')
    expect(session.draft.value.model).toBe('nano-banana')

    const res = session.switchMode('agent')
    expect(res.ok).toBe(true)
    expect(res.switchedModel?.id).toBe('claude-sonnet')
    expect(session.mode.value).toBe('agent')
    expect(session.draft.value.model).toBe('claude-sonnet')
  })

  it('refuses switching to agent mode when no tool-capable model exists', () => {
    const models = ref<Model[]>([pureImageModel])
    const session = useAgentSession(models, () => 'gpt-image')
    session.switchMode('chat')

    const res = session.switchMode('agent')
    expect(res).toEqual({ ok: false, reason: 'no_agent_model' })
    expect(session.mode.value).toBe('chat')
  })

  it('emits top-level imageModel on NativeAgentSelection (never inside inline) when image tool group is enabled', () => {
    const models = ref<Model[]>([toolModel, pureImageModel, multimodalNoToolsModel])
    const session = useAgentSession(models, () => 'claude-sonnet')
    session.setField('tools', ['web', 'image'])
    session.setImageModel('nano-banana')

    expect(session.effectiveImageModel.value).toBe('nano-banana')
    const runSettings = session.settings()
    expect(runSettings.kind).toBe('temporary')
    if (runSettings.kind === 'temporary') {
      expect(runSettings.imageModel).toBe('nano-banana')
      expect(runSettings.inline).toBeDefined()
      expect('image_model' in (runSettings.inline as unknown as Record<string, unknown>)).toBe(
        false
      )
    }
  })
})
