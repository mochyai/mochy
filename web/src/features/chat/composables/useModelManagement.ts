import { computed } from 'vue'
import { useModelCatalogStore } from '@/features/provider/stores/modelCatalogStore'
import type { Model } from '@/shared/types'

export type { Model } from '@/shared/types'

export function useModelManagement() {
  const catalogStore = useModelCatalogStore()

  const models = computed<Model[]>(() =>
    catalogStore.models.map((cm) => ({
      id: cm.id,
      ...(cm.catalogId ? { catalogId: cm.catalogId } : {}),
      name: cm.name,
      description: cm.description,
      contextWindow: cm.contextWindow,
      ...(cm.effectiveCompactionThreshold !== undefined
        ? { effectiveCompactionThreshold: cm.effectiveCompactionThreshold }
        : {}),
      ...(cm.modalities !== undefined ? { modalities: cm.modalities } : {}),
      ...(cm.supportsTools !== undefined ? { supportsTools: cm.supportsTools } : {}),
      ...(cm.officialImageCapabilities !== undefined
        ? { officialImageCapabilities: cm.officialImageCapabilities }
        : {}),
    }))
  )

  const getModelById: (id: string) => Model | undefined = catalogStore.getModelById

  const resolveModelKey = catalogStore.resolveModelKey

  return { models, getModelById, resolveModelKey }
}
