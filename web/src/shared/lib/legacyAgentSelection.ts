import type { ImageParams } from '@/shared/models/imageCapabilities'
import type { NativeAgentSelection, WirePresetOverrides } from '@/shared/types'

const isNativeSelection = (value: unknown): value is NativeAgentSelection =>
  !!value &&
  typeof value === 'object' &&
  !Array.isArray(value) &&
  (((value as { kind?: unknown; overrides?: unknown }).kind === 'preset' &&
    typeof (value as { overrides?: unknown }).overrides === 'object') ||
    (value as { kind?: unknown }).kind === 'temporary')

/**
 * Translates pre-NativeAgentSelection flat settings fields (stored in older recordings
 * or persisted queued items) into a typed NativeAgentSelection.
 */
export function legacyToSelection(raw: unknown): NativeAgentSelection | undefined {
  if (raw == null) return undefined
  if (isNativeSelection(raw)) return raw
  if (typeof raw !== 'object' || Array.isArray(raw)) return undefined
  const obj = raw as Record<string, unknown>
  const mode = typeof obj.mode === 'string' ? obj.mode : ''
  const model = typeof obj.model === 'string' ? obj.model.trim() : undefined
  const agent = typeof obj.agent === 'string' ? obj.agent.trim() : undefined
  const rawPrompt = obj.systemPrompt ?? obj.system_prompt
  const systemPrompt = typeof rawPrompt === 'string' ? rawPrompt : undefined
  const rawImageModel = obj.imageModel ?? obj.image_model
  const imageModel = typeof rawImageModel === 'string' ? rawImageModel : undefined
  const rawImageParams = obj.imageParams ?? obj.image_params
  const imageParams =
    rawImageParams && typeof rawImageParams === 'object' && !Array.isArray(rawImageParams)
      ? (rawImageParams as ImageParams)
      : undefined
  const rawThinking = obj.thinking
  const thinking =
    typeof rawThinking === 'string' && rawThinking.trim()
      ? rawThinking.trim()
      : typeof rawThinking === 'boolean'
        ? rawThinking
          ? 'high'
          : 'off'
        : undefined
  const rawCfg = obj.agentConfig ?? obj.agent_config
  const rawConfig =
    rawCfg && typeof rawCfg === 'object' && !Array.isArray(rawCfg)
      ? (rawCfg as { system_prompt?: unknown; tools?: unknown; skills?: unknown })
      : undefined

  if (
    !mode &&
    !model &&
    !agent &&
    !systemPrompt &&
    !thinking &&
    !rawConfig &&
    !imageModel &&
    !imageParams
  ) {
    return undefined
  }
  const list = (v: unknown) =>
    Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : undefined
  if (agent) {
    const chat = mode === 'chat'
    const tools = list(rawConfig?.tools)
    const skills = list(rawConfig?.skills)
    const overrides: WirePresetOverrides = {
      ...(model ? { model } : {}),
      ...(thinking ? { thinking } : {}),
      ...(!chat && tools !== undefined ? { tools } : {}),
      ...(!chat && skills !== undefined ? { skills } : {}),
      ...(!chat && imageModel !== undefined ? { image_model: imageModel } : {}),
    }
    return {
      kind: 'preset',
      presetId: agent,
      chat,
      overrides,
      ...(imageParams ? { imageParams } : {}),
    }
  }
  // Legacy model-only or prompt-only recordings (without mode='agent' or agentConfig) ran in Chat mode.
  const chat = mode === 'chat' || (mode !== 'agent' && !rawConfig)
  const promptText =
    systemPrompt || (typeof rawConfig?.system_prompt === 'string' ? rawConfig.system_prompt : '')
  const inline =
    !chat && rawConfig
      ? {
          instructions:
            typeof rawConfig.system_prompt === 'string'
              ? rawConfig.system_prompt
              : (systemPrompt ?? ''),
          tools: list(rawConfig.tools) ?? [],
          skills: list(rawConfig.skills) ?? [],
        }
      : undefined
  return {
    kind: 'temporary',
    chat,
    ...(model ? { model } : {}),
    ...(thinking ? { thinking } : {}),
    ...(chat
      ? promptText
        ? { systemPrompt: promptText }
        : {}
      : inline
        ? { inline }
        : systemPrompt
          ? { systemPrompt }
          : {}),
    ...(!chat && imageModel ? { imageModel } : {}),
    ...(imageParams ? { imageParams } : {}),
  }
}
