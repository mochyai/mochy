import { computed, ref, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import {
  getImageCapabilities,
  hasImageParamOptions,
  imageInputLimit,
  isPureImageModel,
  outputsImage,
  type ModelCapabilityLike,
} from '@/shared/models/imageCapabilities'
import type { ComposerLimits } from '@/features/chat/types'

export function useAgentComposerImage<
  M extends { id: string; name: string } & ModelCapabilityLike,
>(options: {
  models: Readonly<Ref<M[]>>
  activeModelId: () => string
  allowAnyFile?: () => boolean
}) {
  const attachmentCount = ref(0)

  const activeModel = computed(() =>
    options.models.value.find((m) => m.id === options.activeModelId())
  )
  const pureImage = computed(() => isPureImageModel(activeModel.value))
  const imageCapabilities = computed(() => getImageCapabilities(activeModel.value))
  const showImageParams = computed(
    () => outputsImage(activeModel.value) && hasImageParamOptions(imageCapabilities.value)
  )
  const showThinking = computed(() => !pureImage.value)
  const maxImages = computed(() => imageInputLimit(activeModel.value))
  const allowAnyFile = computed(() => Boolean(options.allowAnyFile?.()) && !pureImage.value)
  const limits = computed<ComposerLimits>(() => ({
    requireText: pureImage.value,
    maxImages: maxImages.value,
    allowAnyFile: allowAnyFile.value,
  }))

  const placeholder = computed(() => {
    if (!pureImage.value) return undefined
    return attachmentCount.value > 0
      ? t('session.image.composerPlaceholderWithRef')
      : t('session.image.composerPlaceholderEmpty')
  })

  return {
    attachmentCount,
    activeModel,
    pureImage,
    imageCapabilities,
    showImageParams,
    showThinking,
    maxImages,
    allowAnyFile,
    limits,
    placeholder,
  }
}
