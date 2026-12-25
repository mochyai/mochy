import { normalizeRunStartedImageParams } from '@/shared/models/imageCapabilities'
import type {
  NativeAgentSelection,
  WireAgentSelection,
  WirePresetOverrideKey,
  WirePresetOverrides,
} from '@/shared/types'

export const encodeAgentSelection = (
  selection: NativeAgentSelection | undefined,
  forContinue: boolean
): WireAgentSelection | undefined => {
  if (!selection) return forContinue ? undefined : { preset_id: 'builtin:chat' }
  const imageParams = normalizeRunStartedImageParams(selection.imageParams)
  const out: WireAgentSelection = {}

  if (selection.kind === 'preset') {
    out.preset_id = selection.presetId
    if (selection.chat) out.chat = true
    for (const [key, value] of Object.entries(selection.overrides) as [
      WirePresetOverrideKey,
      WirePresetOverrides[WirePresetOverrideKey],
    ][]) {
      if (value === undefined || (selection.chat && key !== 'model' && key !== 'thinking')) {
        continue
      }
      if (Array.isArray(value)) {
        ;(out as Record<string, unknown>)[key] = [...value]
      } else {
        const trimmed = value.trim()
        if (trimmed || (key !== 'model' && key !== 'thinking')) {
          ;(out as Record<string, unknown>)[key] = trimmed
        }
      }
    }
  } else {
    if (selection.chat) {
      if (selection.systemPrompt) out.system_prompt = selection.systemPrompt
      else out.preset_id = 'builtin:chat'
    } else {
      out.inline = selection.inline
        ? {
            instructions: selection.inline.instructions,
            tools: [...selection.inline.tools],
            skills: [...selection.inline.skills],
          }
        : { instructions: selection.systemPrompt ?? '', tools: [], skills: [] }
      if (selection.imageModel?.trim()) out.image_model = selection.imageModel.trim()
    }
    const model = selection.model?.trim()
    const thinking = selection.thinking?.trim()
    if (model) out.model = model
    if (thinking) out.thinking = thinking
  }

  if (imageParams) out.image_params = imageParams
  return out
}
