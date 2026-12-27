import { computed, ref, onScopeDispose } from 'vue'
import { ChannelReadError, listedModels } from '../api/fetchProviderModels'
import { probeChannel } from '../api/providerApi'
import { normalizeApiError } from '@/shared/api/errors'
import { t, type PlainMessageKey } from '@/shared/i18n'
import type { ChannelModel, ProbeError, ProbeResult, ProbeTarget } from '../types'

const PROBE_ERROR_KEYS: Record<ProbeError['kind'], PlainMessageKey> = {
  auth: 'settings.provider.probeAuth',
  network: 'settings.provider.probeNetwork',
  region: 'settings.provider.probeRegion',
  quota: 'settings.provider.probeQuota',
  http: 'settings.provider.probeHttp',
}

/** What a failed read of a channel's model list says to the user. */
export function remoteModelsError(error: unknown): string {
  if (error instanceof ChannelReadError) {
    const { kind, status } = error.probe
    const base = t(PROBE_ERROR_KEYS[kind])
    return kind === 'http' && status
      ? t('settings.provider.probeHttpStatus', { base, status })
      : base
  }
  const normalized = normalizeApiError(error)
  switch (normalized.kind) {
    case 'network':
      return t('settings.provider.remoteNetwork')
    case 'timeout':
      return t('settings.provider.remoteTimeout')
    case 'forbidden':
      return t('settings.provider.remoteForbidden')
    default:
      return normalized.message || t('settings.provider.remoteFetchFailed')
  }
}

/**
 * A channel's model list, read through the server. The whole read is kept too: the key's
 * check and the balance come with it.
 */
export function useRemoteModels() {
  const result = ref<ProbeResult | null>(null)
  const remoteModels = ref<ChannelModel[]>([])
  const isLoading = ref(false)
  const error = ref<string | null>(null)
  // The request itself failed: nothing is known of the channel.
  const failed = ref(false)
  let controller: AbortController | null = null

  const abort = () => {
    if (controller) {
      controller.abort()
      controller = null
    }
  }

  const fetchModels = async (target: ProbeTarget) => {
    abort()
    isLoading.value = true
    error.value = null
    failed.value = false
    result.value = null
    remoteModels.value = []

    const own = (controller = new AbortController())
    try {
      const r = await probeChannel(target, own.signal)
      if (own.signal.aborted) return
      result.value = r
      remoteModels.value = listedModels(r)
    } catch (err) {
      if (own.signal.aborted) return
      failed.value = !(err instanceof ChannelReadError)
      error.value = remoteModelsError(err)
    } finally {
      if (controller === own) {
        isLoading.value = false
        controller = null
      }
    }
  }

  const clear = () => {
    abort()
    result.value = null
    remoteModels.value = []
    isLoading.value = false
    error.value = null
    failed.value = false
  }

  onScopeDispose(abort)

  return {
    result,
    remoteModels,
    isLoading,
    error,
    failed,
    fetchModels,
    clear,
    loaded: computed(() => !!result.value || !!error.value),
  }
}
