import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import {
  OVERRIDE_FIELD_SPECS,
  SESSION_OVERRIDE_KEYS,
  SESSION_OVERRIDE_WIRE_KEYS,
  applyOverrideToCreateRequest,
  baseFromSavedAgent,
  buildPatchRequest,
  buildPresetWireOverrides,
  parsePresetOverride,
  pruneOverrideAgainstBase,
  resolveDraft,
  sameOverride,
  setOverrideField,
  type OverrideValueMap,
  type SessionOverrideKey,
} from './overrideSchema'
import { encodeAgentSelection } from '@/shared/lib/agentSelection'
import type { Agent, CreateAgentRequest } from './types'

const savedAgent: Agent = {
  id: 'a1',
  version: 2,
  mode: 'agent',
  name: 'Writer',
  description: 'Docs',
  system_prompt: 'Be concise.',
  model: 'model-a',
  image_model: 'img-1',
  thinking: 'high',
  tools: ['web', 'runner', 'image'],
  skills: ['review'],
  created_at: '',
  updated_at: '',
}

describe('overrideSchema contract and sparse operations', () => {
  it('matches backend run-overrides.json whitelist exactly', () => {
    const backendKeys = JSON.parse(
      readFileSync(
        join(process.cwd(), '../internal/agent/domain/testdata/run-overrides.json'),
        'utf8'
      )
    ) as string[]
    expect([...SESSION_OVERRIDE_WIRE_KEYS]).toEqual(backendKeys)
    expect(Object.keys(OVERRIDE_FIELD_SPECS)).toEqual([...SESSION_OVERRIDE_KEYS])
  })

  it('sets, clones, freezes resolved drafts, and auto-prunes sparse override fields against base', () => {
    const base = baseFromSavedAgent(savedAgent, 'fallback-model')
    expect(base).toEqual({
      model: 'model-a',
      thinking: 'high',
      tools: ['web', 'runner', 'image'],
      skills: ['review'],
      imageModel: 'img-1',
    })

    // Setting an equal value produces no override
    expect(setOverrideField(undefined, base, 'model', 'model-a')).toBeUndefined()
    expect(setOverrideField(undefined, base, 'tools', ['web', 'runner', 'image'])).toBeUndefined()

    // Explicit clears are distinct from undefined (inherit)
    const cleared = setOverrideField(
      setOverrideField(undefined, base, 'tools', []),
      base,
      'imageModel',
      ''
    )
    expect(cleared).toEqual({ tools: [], imageModel: '' })
    expect(sameOverride(cleared, { tools: [], imageModel: '' })).toBe(true)
    expect(sameOverride(cleared, { tools: [] })).toBe(false)

    const resolved = resolveDraft(base, cleared)
    expect(resolved).toEqual({
      model: 'model-a',
      thinking: 'high',
      tools: [],
      skills: ['review'],
      imageModel: '',
    })
    // Resolved draft and its arrays are runtime-frozen so callers cannot mutate them in place
    expect(Object.isFrozen(resolved)).toBe(true)
    expect(() => (resolved.tools as string[]).push('x')).toThrow(TypeError)
    expect(() => (resolved.skills as string[]).push('y')).toThrow(TypeError)
    expect(cleared?.tools).toEqual([])
    expect(base.skills).toEqual(['review'])

    // Pruning against a bumped base keeps non-equal keys and deletes equal ones
    const bumpedBase = { ...base, tools: [] }
    expect(pruneOverrideAgainstBase(cleared, bumpedBase)).toEqual({ imageModel: '' })
    expect(
      pruneOverrideAgainstBase(cleared, { ...base, tools: [], imageModel: '' })
    ).toBeUndefined()
  })

  it('parses storage overrides by whitelist only, dropping unknown fields like instruction', () => {
    const parsed = parsePresetOverride({
      model: 'model-b',
      thinking: 'on',
      tools: ['web'],
      skills: [],
      imageModel: '',
      instruction: 'SHOULD_BE_DROPPED',
      imageParams: { aspect_ratio: '16:9' },
    })
    expect(parsed).toEqual({
      model: 'model-b',
      thinking: 'high',
      tools: ['web'],
      skills: [],
      imageModel: '',
    })
    expect('instruction' in (parsed as Record<string, unknown>)).toBe(false)
    expect('imageParams' in (parsed as Record<string, unknown>)).toBe(false)
  })

  it('builds sparse PATCH requests and overlays overrides onto create requests', () => {
    expect(
      buildPatchRequest(3, { thinking: 'low', tools: [], imageModel: '' }, 'Writer v2')
    ).toEqual({
      version: 3,
      name: 'Writer v2',
      thinking: 'low',
      tools: [],
      image_model: '',
    })

    const baseCreate: CreateAgentRequest = {
      name: 'Copy',
      description: 'Docs',
      mode: 'agent',
      system_prompt: 'Live prompt',
      model: 'model-a',
      image_model: 'img-1',
      thinking: 'high',
      tools: ['web'],
      skills: ['review'],
    }
    const created = applyOverrideToCreateRequest(baseCreate, {
      thinking: 'off',
      tools: [],
      imageModel: '',
    })
    expect(created).toEqual({
      name: 'Copy',
      description: 'Docs',
      mode: 'agent',
      system_prompt: 'Live prompt',
      model: 'model-a',
      thinking: 'off',
      tools: [],
      skills: ['review'],
    })
    expect('image_model' in created).toBe(false)
    expect('memory_sections' in created).toBe(false)

    const sections = ['work']
    const withSections = applyOverrideToCreateRequest(
      { ...baseCreate, memory_sections: sections },
      { tools: [] }
    )
    expect(withSections.memory_sections).toEqual(['work'])
    expect(withSections.memory_sections).not.toBe(sections)
  })

  it('encodes every key in SESSION_OVERRIDE_KEYS to its exact wireKey through encodeAgentSelection', () => {
    const base = baseFromSavedAgent(savedAgent, 'fallback-model')
    const sampleOverrides: { [K in SessionOverrideKey]: OverrideValueMap[K] } = {
      model: 'model-b',
      thinking: 'low',
      tools: ['web', 'image'],
      skills: ['review', 'deploy'],
      imageModel: 'img-2',
    }
    for (const key of SESSION_OVERRIDE_KEYS) {
      const ov = setOverrideField(undefined, base, key, sampleOverrides[key] as never)
      const draft = resolveDraft(base, ov)
      const wireOverrides = buildPresetWireOverrides(draft, ov, {
        pureImage: false,
        hasImageTool: draft.tools.includes('image'),
      })
      const wire = encodeAgentSelection(
        {
          kind: 'preset',
          presetId: savedAgent.id,
          chat: false,
          overrides: wireOverrides,
        },
        false
      )
      const wireKey = OVERRIDE_FIELD_SPECS[key].wireKey
      expect(wire?.[wireKey]).toEqual(sampleOverrides[key])
    }
  })
})
