import { t } from '@/shared/i18n'
import { isPlainObject } from '../toolCall/toolCallFormat'
import {
  normalizeRunStartedImageParams,
  type ImageGenMeta,
  type ImageParams,
} from '@/shared/models/imageCapabilities'

export interface FriendlyImageGenView {
  kind: 'image-gen'
  displayName: string
  prompt: string
  modelName: string
  params?: ImageParams
  referenceImages: string[]
  revisedPrompt: string
}

export type { ImageGenMeta }

const IMAGE_GEN_NAMES = new Set(['generate_image', 'generateimage', 'generate-image'])

const normalizeName = (name: string) => name.trim().replace(/\s+/g, '').toLowerCase()

export const isImageGenToolName = (name: string): boolean =>
  IMAGE_GEN_NAMES.has(normalizeName(name))

const readString = (obj: Record<string, unknown> | null, key: string): string => {
  const val = obj?.[key]
  return typeof val === 'string' ? val.trim() : ''
}

const readStringArray = (obj: Record<string, unknown> | null, key: string): string[] => {
  const val = obj?.[key]
  if (!Array.isArray(val)) return []
  return val.filter((item): item is string => typeof item === 'string' && item.trim().length > 0)
}

export function buildImageToolView(
  toolName: string,
  parsedArgs: unknown,
  parsedResult: unknown,
  imageGenMeta?: ImageGenMeta
): FriendlyImageGenView | null {
  if (!isImageGenToolName(toolName)) return null
  const argsObj = isPlainObject(parsedArgs) ? parsedArgs : null
  const resultObj = isPlainObject(parsedResult) ? parsedResult : null
  const prompt = readString(argsObj, 'prompt')
  const referenceImages = readStringArray(argsObj, 'reference_images')
  const argsParams = normalizeRunStartedImageParams(argsObj)
  const params = imageGenMeta?.params ?? argsParams
  const modelName =
    imageGenMeta?.model_name ||
    imageGenMeta?.model ||
    readString(resultObj, 'model_name') ||
    readString(resultObj, 'model') ||
    ''
  const revisedPrompt = imageGenMeta?.revised_prompt || readString(resultObj, 'revised_prompt')
  return {
    kind: 'image-gen',
    displayName: t('tools.imageGen.name'),
    prompt,
    modelName,
    params,
    referenceImages,
    revisedPrompt,
  }
}
