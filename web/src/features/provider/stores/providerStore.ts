import { onScopeDispose, reactive, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { normalizeApiError } from '@/shared/api/errors'
import { t } from '@/shared/i18n'
import { debounce } from '@/shared/lib/debounce'
import { onAccountReset } from '@/shared/lib/accountReset'
import { readJsonCache, writeJsonCache } from '@/shared/lib/storage/jsonCache'
import { randomUUID } from '@/shared/utils/randomUUID'
import {
  fetchProviders,
  createProvider as apiCreateProvider,
  updateProvider as apiUpdateProvider,
  deleteProvider as apiDeleteProvider,
  reorderProviders,
  resetProviders,
  addBinding as apiAddBinding,
  replaceBinding as apiReplaceBinding,
  updateBinding as apiUpdateBinding,
  deleteBinding as apiDeleteBinding,
  fetchRequestFormats,
  fetchProviderPresets,
  fetchBalance,
  getRoutingPolicy,
  updateRoutingPolicy,
} from '@/features/provider/api/providerApi'
import { useOfficialChannelStore } from '@/features/provider/stores/officialChannelStore'
import { useModelCatalogStore } from '@/features/provider/stores/modelCatalogStore'
import {
  bindingKey,
  bindingRef,
  channelIdProblem,
  formatFor,
  renamedInPriority,
} from '@/features/provider/bindings'
import { hasRoutingOverrides, routingOverrideToApi } from '@/features/provider/routingPolicy'
import {
  DEFAULT_ROUTING_POLICY,
  type CatalogModel,
  type ChannelBalance,
  type ChannelPreset,
  type Provider,
  type ProviderEndpoints,
  type ProviderExecution,
  type ProviderModelBinding,
  type RoutingPolicy,
  type RoutingPolicyOverride,
} from '@/features/provider/types'

// The machine is only sent in the machine mode; the server drops it otherwise.
const executionFields = (execution: ProviderExecution) => ({
  execution_mode: execution.mode,
  ...(execution.mode === 'machine' ? { machine_id: execution.machineId } : {}),
  inline_images: execution.inlineImages,
})

// Bump when the cached Provider / requestFormats shape changes, so stale-schema
// entries from older code are discarded instead of seeding partial objects.
const CACHE_VERSION = 8

// A channel's balance is read again after this long.
const BALANCE_TTL = 5 * 60_000

/** A channel's balance as last read: when, and whether the read is under way or failed. */
export interface BalanceEntry {
  value: ChannelBalance | null
  at: number
  loading: boolean
  failed: boolean
}

export const useProviderStore = defineStore('provider', () => {
  // Stale-while-revalidate: seed from the last-known data so the settings UI
  // renders instantly instead of flashing empty until the network responds.
  // Safe to cache — Provider only carries `hasApiKey: boolean`, never the key.
  const providers = ref<Provider[]>(readJsonCache<Provider[]>('providerData', CACHE_VERSION) ?? [])
  const requestFormats = ref<string[]>(
    readJsonCache<string[]>('requestFormats', CACHE_VERSION) ?? []
  )
  const syncing = ref(false)

  let accountVersion = 0
  let skipResetPersist = false
  const persistProviders = debounce((next: Provider[], version: number) => {
    if (version !== accountVersion) return
    writeJsonCache('providerData', next, CACHE_VERSION)
  }, 300)

  // Mirror changes back to cache in one place (deep + debounced) rather than
  // scattering writes across every mutation, including nested binding edits.
  watch(
    providers,
    (next) => {
      if (skipResetPersist) {
        skipResetPersist = false
        if (next.length === 0) return
      }
      persistProviders(next, accountVersion)
    },
    { deep: true }
  )

  const loadRequestFormats = async () => {
    try {
      const version = accountVersion
      const formats = await fetchRequestFormats()
      if (version !== accountVersion) return
      requestFormats.value = formats
      writeJsonCache('requestFormats', requestFormats.value, CACHE_VERSION)
    } catch (err) {
      console.warn('Failed to load request formats:', err)
    }
  }

  // --- Known channels: the server's list, read once per session ---
  const presets = ref<ChannelPreset[]>([])
  const presetsState = ref<'idle' | 'loading' | 'ready' | 'failed'>('idle')
  const loadPresets = async (again = false) => {
    if (presetsState.value === 'loading' || (presetsState.value === 'ready' && !again)) return
    presetsState.value = 'loading'
    try {
      presets.value = await fetchProviderPresets()
      presetsState.value = 'ready'
    } catch (err) {
      console.warn('Failed to load channel presets:', err)
      presetsState.value = 'failed'
    }
  }
  const presetOf = (id: string | undefined) =>
    id ? presets.value.find((x) => x.id === id) : undefined

  // --- Balances: channels that report one, kept a few minutes ---
  const balances = reactive<Record<string, BalanceEntry>>({})
  /** Whether a channel reports a balance: a known one that does, or a detected custom adapter. */
  const reportsBalance = (p: Provider) =>
    p.hasApiKey &&
    (!!presetOf(p.presetId)?.balance || (!!p.balanceAdapter && p.balanceAdapter !== 'none'))
  const loadBalance = async (p: Provider, force = false) => {
    const old = balances[p.id]
    if (old?.loading) return
    if (!force && old?.value && Date.now() - old.at < BALANCE_TTL) return
    const nextEntry = { value: old?.value ?? null, at: old?.at ?? 0, loading: true, failed: false }
    balances[p.id] = nextEntry
    // The reactive entry, not the object assigned: its changes must reach the pages.
    const entry = balances[p.id] ?? nextEntry
    try {
      entry.value = await fetchBalance(p.channelId ?? p.id)
      entry.at = Date.now()
    } catch {
      entry.failed = true
    } finally {
      entry.loading = false
    }
  }
  const seedBalance = (id: string, value: ChannelBalance) => {
    balances[id] = { value, at: Date.now(), loading: false, failed: false }
  }
  const detectingBalance = new Map<string, number | undefined>()
  /** Silently probes an unprobed custom channel once to discover relay balance support. */
  const detectCustomBalance = async (p: Provider) => {
    if (p.presetId || !p.hasApiKey || p.balanceAdapter) return
    const snapVersion = p.version
    if (detectingBalance.has(p.id) && detectingBalance.get(p.id) === snapVersion) return
    detectingBalance.set(p.id, snapVersion)
    const version = accountVersion
    try {
      const value = await fetchBalance(p.channelId ?? p.id)
      if (version !== accountVersion) return
      const current = providers.value.find((x) => x.id === p.id)
      if (!current || current.version !== snapVersion || current.balanceAdapter) return
      seedBalance(current.id, value)
      if (value.balanceAdapter) current.balanceAdapter = value.balanceAdapter
    } catch (err) {
      if (version !== accountVersion) return
      if (normalizeApiError(err).code === 'no_balance') {
        const current = providers.value.find((x) => x.id === p.id)
        if (current && current.version === snapVersion && !current.balanceAdapter) {
          current.balanceAdapter = 'none'
        }
      }
    } finally {
      if (detectingBalance.has(p.id) && detectingBalance.get(p.id) === snapVersion) {
        detectingBalance.delete(p.id)
      }
    }
  }

  const routingPolicy = ref<RoutingPolicy>({ ...DEFAULT_ROUTING_POLICY })
  const routingPolicyLoaded = ref(false)
  let routingPolicyPromise: Promise<void> | null = null
  // Monotonic write counter so an older in-flight fetch or save never overwrites a newer save.
  let routingPolicyVersion = 0

  const fetchRoutingPolicy = async (force = false) => {
    if (routingPolicyLoaded.value && !force) return
    if (routingPolicyPromise) return routingPolicyPromise
    const account = accountVersion
    const version = routingPolicyVersion
    routingPolicyPromise = (async () => {
      try {
        const data = await getRoutingPolicy()
        if (version === routingPolicyVersion) {
          routingPolicy.value = data
          routingPolicyLoaded.value = true
        }
      } catch (err) {
        console.warn('Failed to load routing policy:', err)
      } finally {
        if (account === accountVersion) routingPolicyPromise = null
      }
    })()
    return routingPolicyPromise
  }

  const saveRoutingPolicy = async (patch: RoutingPolicyOverride): Promise<RoutingPolicy> => {
    const version = ++routingPolicyVersion
    const updated = await updateRoutingPolicy(patch)
    if (version === routingPolicyVersion) {
      routingPolicy.value = updated
      routingPolicyLoaded.value = true
    }
    return updated
  }

  const loadFromApi = async () => {
    const version = accountVersion
    syncing.value = true
    try {
      const data = await fetchProviders()
      if (version !== accountVersion) return
      providers.value = data
    } catch (err) {
      console.warn('Failed to load providers from API:', err)
    } finally {
      if (version === accountVersion) syncing.value = false
    }
  }

  const addProvider = async (
    name: string,
    supportedFormats: string[],
    baseUrl?: string,
    apiKey?: string,
    execution: ProviderExecution = { mode: 'server', machineId: '', inlineImages: false },
    endpoints: ProviderEndpoints = {},
    routingPolicyOverride?: RoutingPolicyOverride,
    balanceAdapter?: string
  ): Promise<Provider> => {
    const id = randomUUID()
    const created = await apiCreateProvider({
      id,
      name,
      enabled: true,
      ...executionFields(execution),
      base_url: baseUrl || '',
      api_key: apiKey || undefined,
      supported_formats: supportedFormats,
      endpoints,
      ...(routingPolicyOverride && hasRoutingOverrides(routingPolicyOverride)
        ? { routing_policy: routingOverrideToApi(routingPolicyOverride) }
        : {}),
      ...(balanceAdapter ? { balance_adapter: balanceAdapter } : {}),
    })
    providers.value.push(created)
    return created
  }

  const updateProvider = async (
    id: string,
    name: string,
    supportedFormats: string[],
    baseUrl?: string,
    apiKey?: string,
    execution: ProviderExecution = { mode: 'server', machineId: '', inlineImages: false },
    endpoints: ProviderEndpoints = {},
    routingPolicyOverride?: RoutingPolicyOverride
  ) => {
    const provider = providers.value.find((p) => p.id === id)
    if (!provider) return
    const nextBaseUrl = baseUrl || ''
    const nextMachineId = execution.mode === 'machine' ? execution.machineId : ''
    const updated = await apiUpdateProvider(provider.channelId ?? id, {
      ...(provider.version !== undefined ? { version: provider.version } : {}),
      name,
      ...executionFields(execution),
      base_url: nextBaseUrl,
      api_key: apiKey || undefined,
      supported_formats: supportedFormats,
      endpoints,
      ...(routingPolicyOverride !== undefined
        ? { routing_policy: routingOverrideToApi(routingPolicyOverride) }
        : {}),
    })
    // Another key, endpoint or execution target may belong to a different account or relay.
    if (
      apiKey ||
      nextBaseUrl !== provider.baseUrl ||
      execution.mode !== provider.executionMode ||
      nextMachineId !== provider.machineId
    ) {
      delete balances[id]
    }
    replace(updated)
    // Changing a channel's formats can cascade onto its linked models and bump their versions.
    const hasLinkedBindings =
      provider.bindings.some((b) => !!b.modelId) || updated.bindings.some((b) => !!b.modelId)
    const formatsChanged =
      provider.supportedFormats.join() !== updated.supportedFormats.join() ||
      updated.bindings.some((b) => {
        if (!b.modelId) return false
        const prev = provider.bindings.find(
          (x) => x.modelId === b.modelId && x.overrideApiId === b.overrideApiId
        )
        return !!prev && prev.supportedFormats.join() !== b.supportedFormats.join()
      })
    if (hasLinkedBindings && formatsChanged) {
      await useModelCatalogStore().loadFromApi()
    }
  }

  const replace = (updated: Provider) => {
    const idx = providers.value.findIndex((p) => p.id === updated.id)
    if (idx !== -1) providers.value[idx] = updated
  }

  // Errors reach the caller, which says so where the action was taken.
  const removeProvider = async (id: string) => {
    const provider = providers.value.find((p) => p.id === id)
    await apiDeleteProvider(provider?.channelId ?? id, provider?.version)
    providers.value = providers.value.filter((p) => p.id !== id)
  }

  const setProviderEnabled = async (id: string, enabled: boolean) => {
    const provider = providers.value.find((p) => p.id === id)
    if (!provider) return
    replace(
      await apiUpdateProvider(provider.channelId ?? id, {
        ...(provider.version !== undefined ? { version: provider.version } : {}),
        enabled,
      })
    )
  }

  const setProviderInlineImages = async (id: string, inlineImages: boolean) => {
    const provider = providers.value.find((p) => p.id === id)
    if (!provider) return
    replace(
      await apiUpdateProvider(provider.channelId ?? id, {
        ...(provider.version !== undefined ? { version: provider.version } : {}),
        inline_images: inlineImages,
      })
    )
  }

  const debouncedReorder = debounce((ids: string[], version: number) => {
    if (version !== accountVersion) return
    reorderProviders(ids).catch((err) => console.warn('Failed to reorder providers:', err))
  }, 300)

  // Save the user's whole channel order: every own provider, plus the official
  // channels it places. Positions mirror what the server stores (the index in
  // `ids`), so lists merged by position keep this order before any reload.
  const saveOrder = (ids: string[]) => {
    for (const p of providers.value) p.position = ids.indexOf(p.id)
    providers.value.sort((a, b) => a.position - b.position)
    debouncedReorder(ids, accountVersion)
  }

  const bindingContext = (provider: Provider, modelId: string) => {
    const model = modelId ? useModelCatalogStore().getModelById(modelId) : undefined
    return {
      model,
      target: {
        channelId: provider.channelId ?? provider.id,
        channelVersion: provider.version ?? 1,
        catalogId: model?.catalogId ?? modelId,
        modelVersion: model?.version ?? 1,
      },
    }
  }

  const applyBindingVersion = (
    provider: Provider,
    modelId: string,
    model: CatalogModel | undefined,
    res?: { version?: number } | void
  ) => {
    if (!res || res.version === undefined) return
    if (modelId === '') provider.version = res.version
    else if (model) model.version = res.version
  }

  const addBinding = async (provider: Provider, b: ProviderModelBinding) => {
    const ctx = bindingContext(provider, b.modelId)
    const res = await apiAddBinding(
      provider.id,
      {
        model_id: b.modelId,
        override_api_id: b.overrideApiId,
        supported_formats: b.supportedFormats,
      },
      ctx.target
    )
    applyBindingVersion(provider, b.modelId, ctx.model, res)
    provider.bindings.push(b)
  }

  const replaceBinding = async (
    provider: Provider,
    old: ProviderModelBinding,
    next: ProviderModelBinding
  ) => {
    const side = (b: ProviderModelBinding) => {
      const { model, target } = bindingContext(provider, b.modelId)
      const ref = {
        model: target.catalogId,
        upstream: bindingKey(b),
        version: b.modelId ? target.modelVersion : target.channelVersion,
      }
      return { model, ref }
    }
    const from = side(old)
    const to = side(next)
    const res = await apiReplaceBinding(provider.channelId ?? provider.id, {
      from: from.ref,
      to: to.ref,
      formats: next.supportedFormats,
    })
    applyBindingVersion(provider, old.modelId, from.model, { version: res.from_version })
    applyBindingVersion(provider, next.modelId, to.model, { version: res.to_version })
    if (from.model && old.modelId === next.modelId) {
      const order = renamedInPriority(
        from.model.providerPriority,
        provider.id,
        from.ref.upstream,
        to.ref.upstream
      )
      if (order) from.model.providerPriority = order
    }
    const index = provider.bindings.indexOf(old)
    if (index >= 0) provider.bindings[index] = next
  }

  /**
   * Puts an ID on a channel, linked to a model ('' none). The model is made sure of first:
   * one not in the list yet is created under its ID. The binding it replaces — `replaces`
   * (renamed or relinked), else one the channel holds of that ID unlinked — is replaced;
   * otherwise the ID is added. A new binding's format is `format`, else the model's native
   * one where the channel speaks it.
   */
  const attach = async (
    providerId: string,
    apiId: string,
    modelId: string,
    {
      format,
      replaces,
      probed,
    }: {
      format?: string
      replaces?: string
      probed?: { contextWindow?: number; maxOutput?: number }
    } = {}
  ) => {
    const provider = providers.value.find((p) => p.id === providerId)
    if (!provider) throw new Error(t('settings.provider.channelNotFound'))
    const old = provider.bindings.find((b) =>
      replaces === undefined ? !b.modelId && bindingKey(b) === apiId : bindingKey(b) === replaces
    )
    if (replaces !== undefined && !old) throw new Error(t('settings.provider.bindingNotFound'))
    const problem = channelIdProblem(provider, apiId, old)
    if (problem) throw new Error(problem)
    if (modelId) await useModelCatalogStore().adoptModel(modelId, probed)
    const next: ProviderModelBinding = {
      ...bindingRef(apiId, modelId),
      supportedFormats: [format ?? formatFor(provider.supportedFormats, modelId || apiId)],
    }
    if (!old) return addBinding(provider, next)
    if (old.modelId !== modelId || bindingKey(old) !== apiId)
      return replaceBinding(provider, old, next)
    // The same binding: only a format asked for changes it.
    if (format && format !== old.supportedFormats[0])
      await updateBinding(providerId, apiId, [format])
  }

  const updateBinding = async (providerId: string, key: string, supportedFormats: string[]) => {
    const provider = providers.value.find((p) => p.id === providerId)
    const binding = provider?.bindings.find((b) => bindingKey(b) === key)
    if (!provider || !binding) return
    const ctx = bindingContext(provider, binding.modelId)
    const res = await apiUpdateBinding(
      providerId,
      binding.modelId,
      binding.overrideApiId || '',
      { supported_formats: supportedFormats },
      ctx.target
    )
    applyBindingVersion(provider, binding.modelId, ctx.model, res)
    binding.supportedFormats = supportedFormats
  }

  const removeBinding = async (providerId: string, key: string) => {
    const provider = providers.value.find((p) => p.id === providerId)
    if (!provider) return
    const binding = provider.bindings.find((b) => bindingKey(b) === key)
    if (!binding) return
    const ctx = bindingContext(provider, binding.modelId)
    const res = await apiDeleteBinding(
      providerId,
      binding.modelId,
      binding.overrideApiId,
      ctx.target
    )
    applyBindingVersion(provider, binding.modelId, ctx.model, res)
    provider.bindings = provider.bindings.filter((b) => bindingKey(b) !== key)
  }

  // The reset also clears the user's saved official-channel positions and bumps affected
  // catalog models' versions on the server: reload both stores.
  const resetToDefaults = async () => {
    providers.value = await resetProviders()
    for (const id of Object.keys(balances)) delete balances[id]
    await Promise.all([
      useOfficialChannelStore().loadFromApi(),
      useModelCatalogStore().loadFromApi(),
    ])
  }

  // Another account's channels, balances and routing never show to the next one. The
  // known channels are the server's, the same for everyone, and stay.
  const reset = () => {
    accountVersion++
    persistProviders.cancel()
    debouncedReorder.cancel()
    syncing.value = false
    if (providers.value.length > 0) {
      skipResetPersist = true
      providers.value = []
    }
    requestFormats.value = []
    for (const id of Object.keys(balances)) delete balances[id]
    detectingBalance.clear()
    routingPolicyVersion++
    routingPolicyPromise = null
    routingPolicy.value = { ...DEFAULT_ROUTING_POLICY }
    routingPolicyLoaded.value = false
  }
  const stopAccountReset = onAccountReset(reset)
  onScopeDispose(() => {
    stopAccountReset()
    persistProviders.cancel()
    debouncedReorder.cancel()
  }, true)

  return {
    providers,
    requestFormats,
    syncing,
    routingPolicy,
    routingPolicyLoaded,
    fetchRoutingPolicy,
    saveRoutingPolicy,
    presets,
    presetsState,
    loadPresets,
    presetOf,
    balances,
    reportsBalance,
    loadBalance,
    seedBalance,
    detectCustomBalance,
    loadFromApi,
    loadRequestFormats,
    addProvider,
    updateProvider,
    removeProvider,
    attach,
    updateBinding,
    removeBinding,
    saveOrder,
    setProviderEnabled,
    setProviderInlineImages,
    resetToDefaults,
  }
})
