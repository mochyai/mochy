import { computed, onScopeDispose, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { t } from '@/shared/i18n'
import { debounce } from '@/shared/lib/debounce'
import { onRuntimeApiOriginChange } from '@/shared/api/base'
import { onTimeZoneSaved } from '@/shared/api/timeZoneApi'
import { onAccountReset } from '@/shared/lib/accountReset'
import { onModelPrefChanged } from '@/shared/lib/modelAccessEvents'
import { modelRefIndex, type ModelResolver } from '@/shared/lib/modelRef'
import {
  fetchModels,
  createModel,
  updateModel as apiUpdateModel,
  deleteModel as apiDeleteModel,
  reorderModels,
  resetModels,
  fetchModelPresets,
} from '@/features/provider/api/modelApi'
import type {
  CatalogModel,
  CompactionMode,
  ModelPreset,
  ProviderPriorityEntry,
} from '@/features/provider/types'
import { readJsonCache, writeJsonCache } from '@/shared/lib/storage/jsonCache'

// Bump when the cached CatalogModel shape changes, so stale-schema entries written
// by older code are discarded instead of seeding partial objects into the UI.
export const MODEL_CATALOG_CACHE_VERSION = 7

export const useModelCatalogStore = defineStore('modelCatalog', () => {
  // Stale-while-revalidate: seed from last-known catalog so the UI renders
  // instantly on load instead of flashing empty until the network responds.
  const models = ref<CatalogModel[]>(
    readJsonCache<CatalogModel[]>('modelCatalog', MODEL_CATALOG_CACHE_VERSION) ?? []
  )
  const syncing = ref(false)
  // The last load failed; with a warm cache the old list still stands in.
  const loadFailed = ref(false)

  let accountVersion = 0
  let skipResetPersist = false
  const persistCatalog = debounce((next: CatalogModel[], version: number) => {
    if (version !== accountVersion) return
    writeJsonCache('modelCatalog', next, MODEL_CATALOG_CACHE_VERSION)
  }, 300)

  // Mirror every catalog change back to the cache so the next load starts warm.
  // A deep, debounced watch covers all mutations (incl. nested edits) in one place
  // instead of scattering persist() calls across each action.
  watch(
    models,
    (next) => {
      if (skipResetPersist) {
        skipResetPersist = false
        if (next.length === 0) return
      }
      persistCatalog(next, accountVersion)
    },
    { deep: true }
  )

  let loadRevision = 0
  let requested = false
  const loadFromApi = async () => {
    requested = true
    const rev = ++loadRevision
    syncing.value = true
    try {
      const data = await fetchModels()
      if (rev !== loadRevision) return
      models.value = data
      loadFailed.value = false
    } catch (err) {
      if (rev === loadRevision) loadFailed.value = true
      console.warn('Failed to load models from API:', err)
    } finally {
      if (rev === loadRevision) syncing.value = false
    }
  }

  const refreshIfLoaded = () => {
    if (requested) void loadFromApi()
  }
  onScopeDispose(onTimeZoneSaved(refreshIfLoaded), true)
  onScopeDispose(onModelPrefChanged(refreshIfLoaded), true)

  /** A model's own fields as a page edits them; thinkingLevels null follows the official ladder. */
  type ModelFields = {
    name: string
    description: string
    contextWindow?: number
    maxOutput?: number
    compactionMode?: CompactionMode
    compactionThreshold?: number
    referenceModel?: string
    instructions?: string
    thinkingLevels?: string[] | null
  }

  // Errors reach the caller, which says so where the action was taken.
  const addModel = async (id: string, fields: ModelFields): Promise<CatalogModel> => {
    if (models.value.some((m) => m.id === id)) throw new Error(t('settings.models.idExists'))
    const created = await createModel({
      id,
      name: fields.name,
      description: fields.description,
      context_window: fields.contextWindow,
      max_output: fields.maxOutput,
      ...(fields.compactionMode !== undefined ? { compaction_mode: fields.compactionMode } : {}),
      compaction_threshold: fields.compactionThreshold,
      ...(fields.referenceModel !== undefined ? { reference_model: fields.referenceModel } : {}),
      ...(fields.instructions !== undefined ? { instructions: fields.instructions } : {}),
      thinking_levels: fields.thinkingLevels ?? undefined,
    })
    models.value.push(created)
    return created
  }

  const updateModel = async (
    id: string,
    updates: {
      name?: string
      description?: string
      providerPriorityEnabled?: boolean
      providerPriority?: ProviderPriorityEntry[]
      /** 0 clears it. */
      contextWindow?: number
      /** 0 clears it. */
      maxOutput?: number
      /** Compaction strategy: sweet, full, or custom. */
      compactionMode?: CompactionMode
      /** 0 resets to auto, >0 sets custom. */
      compactionThreshold?: number
      /** Empty string clears it. */
      referenceModel?: string
      /** Empty string clears it. */
      instructions?: string
      /** null goes back to the official ladder. */
      thinkingLevels?: string[] | null
    }
  ): Promise<CatalogModel> => {
    const model = models.value.find((m) => m.id === id)
    if (!model) throw new Error(t('settings.models.notFound'))
    const updated = await apiUpdateModel(model.catalogId ?? id, {
      ...(model.version !== undefined ? { version: model.version } : {}),
      name: updates.name,
      description: updates.description,
      provider_priority_enabled: updates.providerPriorityEnabled,
      provider_priority: updates.providerPriority,
      context_window: updates.contextWindow,
      max_output: updates.maxOutput,
      compaction_mode: updates.compactionMode,
      compaction_threshold: updates.compactionThreshold,
      reference_model: updates.referenceModel,
      instructions: updates.instructions,
      thinking_levels: updates.thinkingLevels,
    })
    const idx = models.value.findIndex((m) => m.id === id)
    if (idx !== -1) models.value[idx] = updated
    return updated
  }

  // A model's own channel order applies at once, as a drag does; its writes go one after
  // another, so the last one stands. A failed one reads the list again and passes on.
  const orderWrites = new Map<string, Promise<unknown>>()
  /** null follows the channel list again; `enabled` keeps a list that is not in use. */
  const setChannelOrder = (
    id: string,
    priority: ProviderPriorityEntry[] | null,
    enabled = !!priority
  ) => {
    const model = models.value.find((m) => m.id === id)
    if (!model) return Promise.reject(new Error(t('settings.models.notFound')))
    model.providerPriorityEnabled = enabled
    model.providerPriority = priority ?? undefined
    // The server's copy is not written back: a later drag may already stand locally.
    // Only the new version is chained forward so consecutive drags pass CAS.
    const fields = { providerPriorityEnabled: enabled, providerPriority: priority ?? [] }
    const write = (orderWrites.get(id) ?? Promise.resolve())
      .catch(() => undefined)
      .then(() => {
        const current = models.value.find((m) => m.id === id)
        return apiUpdateModel(current?.catalogId ?? id, {
          ...(current?.version !== undefined ? { version: current.version } : {}),
          provider_priority_enabled: fields.providerPriorityEnabled,
          provider_priority: fields.providerPriority,
        })
      })
      .then((updated) => {
        const current = models.value.find((m) => m.id === id)
        if (current && updated?.version !== undefined) current.version = updated.version
      })
    orderWrites.set(id, write)
    return write.then(
      () => {
        if (orderWrites.get(id) === write) orderWrites.delete(id)
      },
      async (err) => {
        if (orderWrites.get(id) === write) orderWrites.delete(id)
        await loadFromApi()
        throw err
      }
    )
  }

  // The server keeps the model's channel IDs, unlinked: the caller reads the channels again.
  const removeModel = async (id: string) => {
    const model = models.value.find((m) => m.id === id)
    await apiDeleteModel(model?.catalogId ?? id, model?.version)
    models.value = models.value.filter((m) => m.id !== id)
  }

  // --- The server's built-in catalog: matched after the user's own list ---
  const presets = ref<ModelPreset[]>([])
  let presetsLoad: Promise<void> | null = null
  /** Read once; a failed read leaves only the user's list until it is tried again. */
  const loadPresets = () =>
    (presetsLoad ??= fetchModelPresets().then(
      (list) => void (presets.value = list),
      () => void (presetsLoad = null)
    ))
  // Indexed once per catalog change, since chat rows resolve their model on every streamed token.
  const refIndex = computed(() => modelRefIndex(models.value))
  /** The model a model key or server catalogId (mdl_...) names. */
  const getModelById = (id: string) => refIndex.value(id)

  /** Resolves either a model key or server catalogId (mdl_...) to its canonical model key; a ref
   * no model matches resolves to itself. */
  const resolveModelKey: ModelResolver = (id) => (id ? (refIndex.value(id)?.id ?? id) : undefined)

  /** A model's name: the user's, else the built-in one's, else its ID. */
  const modelName = (id: string) =>
    getModelById(id)?.name ?? presets.value.find((m) => m.id === id)?.name ?? id
  /**
   * Makes sure a model a channel ID is linked to is in the list. One the site knows joins
   * with its own fields, following its official thinking ladder; any other is named by its ID.
   * Probed contextWindow (and silent maxOutput) take precedence over the builtin preset
   * when adopting a newly linked model, falling back to the preset window or unknown.
   */
  const adoptModel = async (
    id: string,
    probed?: { contextWindow?: number; maxOutput?: number }
  ) => {
    if (models.value.some((m) => m.id === id)) return
    const preset = presets.value.find((m) => m.id === id)
    const contextWindow = probed?.contextWindow || preset?.contextWindow || undefined
    const maxOutput = probed?.maxOutput || undefined
    await addModel(
      id,
      preset
        ? {
            name: preset.name,
            description: preset.description,
            ...(contextWindow ? { contextWindow } : {}),
            ...(maxOutput ? { maxOutput } : {}),
          }
        : {
            name: id,
            description: '',
            ...(contextWindow ? { contextWindow } : {}),
            ...(maxOutput ? { maxOutput } : {}),
          }
    )
  }

  const debouncedReorder = debounce((ids: string[], version: number) => {
    if (version !== accountVersion) return
    reorderModels(ids).catch((err) => console.warn('Failed to reorder models:', err))
  }, 300)

  const reorderModel = (fromIndex: number, toIndex: number): boolean => {
    if (
      fromIndex < 0 ||
      fromIndex >= models.value.length ||
      toIndex < 0 ||
      toIndex >= models.value.length ||
      fromIndex === toIndex
    )
      return false
    const [item] = models.value.splice(fromIndex, 1)
    if (!item) return false
    models.value.splice(toIndex, 0, item)
    debouncedReorder(
      models.value.map((m) => m.id),
      accountVersion
    )
    return true
  }

  const resetToDefaults = async () => {
    models.value = await resetModels()
  }

  // Another account's or server's models never show to the next one.
  const reset = () => {
    accountVersion++
    loadRevision++
    requested = false
    persistCatalog.cancel()
    debouncedReorder.cancel()
    syncing.value = false
    if (models.value.length > 0) {
      skipResetPersist = true
      models.value = []
    }
    loadFailed.value = false
  }
  const stopAccountReset = onAccountReset(reset)
  const stopOriginReset = onRuntimeApiOriginChange(reset)
  onScopeDispose(() => {
    stopAccountReset()
    stopOriginReset()
    persistCatalog.cancel()
    debouncedReorder.cancel()
  }, true)

  return {
    models,
    syncing,
    loadFailed,
    loadFromApi,
    addModel,
    updateModel,
    removeModel,
    setChannelOrder,
    presets,
    loadPresets,
    modelName,
    adoptModel,
    getModelById,
    resolveModelKey,
    reorderModel,
    resetToDefaults,
  }
})
