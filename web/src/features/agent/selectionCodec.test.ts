import { describe, expect, it } from 'vitest'
import { encodeAgentSelection } from '@/shared/lib/agentSelection'
import { findModelByRef } from '@/shared/lib/modelRef'
import type { NativeAgentSelection, WireAgentSelection } from '@/shared/types'
import { sessionFromSelection, type SessionDecodeContext } from './selectionCodec'
import type { Agent, AgentConfiguration } from './types'

const models = [
  { id: 'model-a', catalogId: 'mdl_a' },
  { id: 'model-b', catalogId: 'mdl_b' },
  { id: 'img-1', catalogId: 'mdl_img1' },
  { id: 'img-2', catalogId: 'mdl_img2' },
]

const savedPreset: Agent = {
  id: 'p1',
  version: 2,
  mode: 'agent',
  name: 'Helper',
  model: 'model-a',
  image_model: 'img-1',
  thinking: 'high',
  tools: ['web'],
  skills: ['sk1'],
  system_prompt: 'be helpful',
  created_at: '',
  updated_at: '',
}

const defaultConfig: AgentConfiguration = {
  model: 'model-a',
  image_model: 'img-1',
  thinking: 'off',
  system_prompt: '',
  tools: ['web'],
  skills: [],
}

const makeCtx = (overrides: Partial<SessionDecodeContext> = {}): SessionDecodeContext => ({
  savedAgents: [savedPreset],
  agentsLoaded: true,
  defaultConfig,
  resolveModelKey: (ref) => findModelByRef(models, ref)?.id,
  firstUsable: () => 'model-a',
  ...overrides,
})

describe('sessionFromSelection', () => {
  it('round-trips a preset with sparse overrides and resolves server catalog IDs', () => {
    const wire: WireAgentSelection = {
      preset_id: 'p1',
      model: 'mdl_b',
      thinking: 'low',
      tools: ['web', 'image'],
      skills: ['sk1', 'sk2'],
      image_model: 'mdl_img2',
      image_params: { aspect_ratio: '3:4', resolution: '2K' },
    }
    const decoded = sessionFromSelection(wire, makeCtx())
    expect(decoded.mode).toBe('agent')
    expect(decoded.activeId).toBe('p1')
    expect(decoded.presetOverride).toEqual({
      id: 'p1',
      override: {
        model: 'model-b',
        thinking: 'low',
        tools: ['web', 'image'],
        skills: ['sk1', 'sk2'],
        imageModel: 'img-2',
      },
    })
    expect(decoded.imageParams).toEqual({
      modelId: 'model-b',
      params: { aspect_ratio: '3:4', resolution: '2K' },
    })
  })

  it('distinguishes omitted fields (inherit) from explicit empty clears on presets', () => {
    const inherited = sessionFromSelection({ preset_id: 'p1' }, makeCtx())
    expect(inherited.presetOverride).toEqual({ id: 'p1', override: undefined })

    const cleared = sessionFromSelection(
      { preset_id: 'p1', tools: [], skills: [], image_model: '' },
      makeCtx()
    )
    expect(cleared.presetOverride).toEqual({
      id: 'p1',
      override: { tools: [], skills: [], imageModel: '' },
    })
  })

  it('decodes legacy preset chat mode into decoupled temporary Chat state', () => {
    const decoded = sessionFromSelection({ preset_id: 'p1', chat: true, model: 'mdl_b' }, makeCtx())
    expect(decoded.activeId).toBe('temporary')
    expect(decoded.mode).toBe('chat')
    expect(decoded.temporaryModel).toBe('model-b')
  })

  it('round-trips temporary agent selections including explicit empty imageModel', () => {
    const sel: NativeAgentSelection = {
      kind: 'temporary',
      chat: false,
      model: 'model-b',
      thinking: 'high',
      inline: { instructions: 'sys', tools: ['web', 'image'], skills: ['sk2'] },
    }
    const wire = encodeAgentSelection(sel, false)!
    const decoded = sessionFromSelection(wire, makeCtx())
    expect(decoded.activeId).toBe('temporary')
    expect(decoded.mode).toBe('agent')
    expect(decoded.temporaryModel).toBe('model-b')
    expect(decoded.temporaryOverride).toEqual({
      thinking: 'high',
      tools: ['web', 'image'],
      skills: ['sk2'],
      imageModel: '',
    })
  })

  it('decodes temporary chat selections', () => {
    const decoded = sessionFromSelection(
      { preset_id: 'builtin:chat', model: 'mdl_b', thinking: 'low' },
      makeCtx()
    )
    expect(decoded.activeId).toBe('temporary')
    expect(decoded.mode).toBe('chat')
    expect(decoded.temporaryModel).toBe('model-b')
    expect(decoded.temporaryOverride).toEqual({ thinking: 'low' })
  })

  it('defers unknown preset until agents finish loading, and degrades once loaded', () => {
    const waiting = sessionFromSelection(
      { preset_id: 'p-missing', model: 'mdl_b' },
      makeCtx({ savedAgents: [], agentsLoaded: false })
    )
    expect(waiting.pendingAgent).toBe('p-missing')

    const deleted = sessionFromSelection(
      { preset_id: 'p-missing', model: 'mdl_b' },
      makeCtx({ savedAgents: [], agentsLoaded: true })
    )
    expect(deleted.pendingAgent).toBeUndefined()
    expect(deleted.activeId).toBe('temporary')
    expect(deleted.temporaryModel).toBe('model-b')
  })
})
