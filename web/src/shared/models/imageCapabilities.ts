import { t, type PlainMessageKey } from '@/shared/i18n'

export const MAX_IMAGE_COUNT = 4

export type ModelModality = 'text' | 'image' | 'file' | (string & {})

export interface ModelModalities {
  in?: ModelModality[]
  out?: ModelModality[]
}

export interface ImageCapabilities {
  aspect_ratios?: string[]
  resolutions?: string[]
  qualities?: string[]
  backgrounds?: string[]
  max_n?: number
  max_input_images?: number
}

export interface ImageParams {
  aspect_ratio?: string
  resolution?: string
  quality?: string
  background?: string
  n?: number
}

export interface WireRunStartedImageParams {
  aspectRatio?: string
  aspect_ratio?: string
  resolution?: string
  quality?: string
  background?: string
  n?: number
}

export interface ImageGenMeta {
  model?: string
  model_name?: string
  params?: ImageParams
  revised_prompt?: string
  /** History images the reply's request left out as too large to inline. */
  oversized_count?: number
  requested_count?: number
  /** The round ran on a model that only outputs images: it read its own prompt, not the conversation. */
  pure_image?: boolean
}

export interface MessageImageItem {
  src: string
  s3Key?: string
  fileId?: string
  mimeType?: string
  name?: string
  size?: number
  ref?: string
  sourceRef?: string
  // The server's key shared by every copy of the same picture.
  originKey?: string
  alt?: string
  deleted?: boolean
  envStatus?: 'online' | 'loading' | 'sleeping' | 'offline' | 'unavailable'
  unavailableReason?: string
}

export interface ModelCapabilityLike {
  id?: string
  modalities?: ModelModalities | null
  supportsTools?: boolean
  supports_tools?: boolean
  officialImageCapabilities?: ImageCapabilities | null
  official_image_capabilities?: ImageCapabilities | null
}

export const getImageCapabilities = (
  model: ModelCapabilityLike | null | undefined
): ImageCapabilities | null =>
  model?.officialImageCapabilities ?? model?.official_image_capabilities ?? null

export const outputsImage = (model: ModelCapabilityLike | null | undefined): boolean =>
  !!model?.modalities?.out?.includes('image')

export const outputsText = (model: ModelCapabilityLike | null | undefined): boolean => {
  const out = model?.modalities?.out
  return !out || out.length === 0 || out.includes('text')
}

export const isPureImageModel = (model: ModelCapabilityLike | null | undefined): boolean =>
  outputsImage(model) && !outputsText(model)

export const supportsAgentTools = (model: ModelCapabilityLike | null | undefined): boolean => {
  if (!model) return true
  if (isPureImageModel(model)) return false
  if (typeof model.supportsTools === 'boolean') return model.supportsTools
  if (typeof model.supports_tools === 'boolean') return model.supports_tools
  if (outputsImage(model)) return false
  return true
}

export const acceptsImageInput = (model: ModelCapabilityLike | null | undefined): boolean => {
  const inputs = model?.modalities?.in
  if (!inputs || inputs.length === 0) return true
  return inputs.includes('image')
}

export const imageInputLimit = (model: ModelCapabilityLike | null | undefined): number => {
  if (!acceptsImageInput(model)) {
    return isPureImageModel(model) ? 0 : MAX_IMAGE_COUNT
  }
  const caps = getImageCapabilities(model)
  if (typeof caps?.max_input_images === 'number' && Number.isFinite(caps.max_input_images)) {
    return Math.max(0, Math.min(MAX_IMAGE_COUNT, Math.floor(caps.max_input_images)))
  }
  return MAX_IMAGE_COUNT
}

export const maxImageOutputs = (caps: ImageCapabilities | null | undefined): number => {
  if (!caps || typeof caps.max_n !== 'number' || !Number.isFinite(caps.max_n)) return 1
  return Math.max(1, Math.min(MAX_IMAGE_COUNT, Math.floor(caps.max_n)))
}

export const hasImageParamOptions = (caps: ImageCapabilities | null | undefined): boolean => {
  if (!caps) return false
  return (
    (caps.aspect_ratios?.length ?? 0) > 0 ||
    (caps.resolutions?.length ?? 0) > 0 ||
    (caps.qualities?.length ?? 0) > 0 ||
    (caps.backgrounds?.length ?? 0) > 0 ||
    maxImageOutputs(caps) > 1
  )
}

export const sanitizeImageParams = (
  params: ImageParams | null | undefined,
  caps: ImageCapabilities | null | undefined
): ImageParams | undefined => {
  if (!params || !caps) return undefined
  const clean: ImageParams = {}
  if (params.aspect_ratio && caps.aspect_ratios?.includes(params.aspect_ratio)) {
    clean.aspect_ratio = params.aspect_ratio
  }
  if (params.resolution && caps.resolutions?.includes(params.resolution)) {
    clean.resolution = params.resolution
  }
  if (params.quality && caps.qualities?.includes(params.quality)) {
    clean.quality = params.quality
  }
  if (params.background && caps.backgrounds?.includes(params.background)) {
    clean.background = params.background
  }
  const declaredMaxN =
    typeof caps.max_n === 'number' && Number.isInteger(caps.max_n) && caps.max_n > 0
      ? caps.max_n
      : 1
  if (
    declaredMaxN > 1 &&
    typeof params.n === 'number' &&
    Number.isInteger(params.n) &&
    params.n >= 1 &&
    params.n <= declaredMaxN
  ) {
    clean.n = params.n
  }
  return Object.keys(clean).length > 0 ? clean : undefined
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value)

export const normalizeRunStartedImageParams = (raw: unknown): ImageParams | undefined => {
  if (!isRecord(raw)) return undefined
  const out: ImageParams = {}
  const aspectRatio =
    typeof raw.aspectRatio === 'string' && raw.aspectRatio
      ? raw.aspectRatio
      : typeof raw.aspect_ratio === 'string' && raw.aspect_ratio
        ? raw.aspect_ratio
        : undefined
  if (aspectRatio) out.aspect_ratio = aspectRatio
  if (typeof raw.resolution === 'string' && raw.resolution) out.resolution = raw.resolution
  if (typeof raw.quality === 'string' && raw.quality) out.quality = raw.quality
  if (typeof raw.background === 'string' && raw.background) out.background = raw.background
  if (typeof raw.n === 'number' && Number.isInteger(raw.n) && raw.n > 0) {
    out.n = raw.n
  }
  return Object.keys(out).length > 0 ? out : undefined
}

const BACKGROUND_LABEL_KEYS: Record<string, PlainMessageKey> = {
  opaque: 'common.imageBackground.opaque',
  transparent: 'common.imageBackground.transparent',
}

export const imageBackgroundLabel = (value: string): string => {
  const key = BACKGROUND_LABEL_KEYS[value]
  return key ? t(key) : value
}

export const formatImageParamsSummary = (params: ImageParams | null | undefined): string => {
  if (!params) return ''
  const parts: string[] = []
  if (params.aspect_ratio) parts.push(params.aspect_ratio)
  if (params.resolution) parts.push(params.resolution)
  if (params.quality) parts.push(params.quality)
  if (params.background) parts.push(imageBackgroundLabel(params.background))
  if (typeof params.n === 'number' && params.n > 0) {
    parts.push(t('common.imageCount', { count: params.n }))
  }
  return parts.join(' · ')
}

export const countActiveImageParams = (params: ImageParams | null | undefined): number => {
  if (!params) return 0
  let count = 0
  if (params.aspect_ratio) count++
  if (params.resolution) count++
  if (params.quality) count++
  if (params.background) count++
  if (typeof params.n === 'number' && params.n > 0) count++
  return count
}

const ASPECT_RATIO_RE = /^(\d+)\s*:\s*(\d+)$/

/** Width over height of a "w:h" aspect ratio parameter; a square when it reads as none. */
export const aspectRatioValue = (aspectRatio?: string): number => {
  const match = aspectRatio ? ASPECT_RATIO_RE.exec(aspectRatio.trim()) : null
  const w = Number(match?.[1])
  const h = Number(match?.[2])
  return w > 0 && h > 0 ? w / h : 1
}
