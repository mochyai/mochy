import { onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { fetchOfficialChannels } from '@/features/provider/api/providerApi'
import type { OfficialChannel } from '@/features/provider/types'
import { onRuntimeApiOriginChange } from '@/shared/api/base'
import { onTimeZoneSaved } from '@/shared/api/timeZoneApi'
import { onAccountReset } from '@/shared/lib/accountReset'
import { onModelPrefChanged } from '@/shared/lib/modelAccessEvents'

// The deployment's channels and this user's balance and position on each; empty
// where the deployment configures none. Their order is saved by the provider store.
export const useOfficialChannelStore = defineStore('officialChannel', () => {
  const channels = ref<OfficialChannel[]>([])
  // A load has finished, with or without channels: until then an id may still be one.
  const loaded = ref(false)
  let requested = false
  let revision = 0

  const reset = () => {
    revision++
    channels.value = []
    loaded.value = false
    requested = false
  }

  onScopeDispose(onAccountReset(reset), true)
  onScopeDispose(onRuntimeApiOriginChange(reset), true)

  const loadFromApi = async () => {
    requested = true
    const rev = ++revision
    try {
      const next = await fetchOfficialChannels()
      if (rev === revision) {
        channels.value = next
      }
    } catch (err) {
      if (rev === revision) {
        console.warn('Failed to load official channels:', err)
      }
    } finally {
      if (rev === revision) {
        loaded.value = true
      }
    }
  }

  const refreshIfLoaded = () => {
    if (requested) void loadFromApi()
  }
  onScopeDispose(onTimeZoneSaved(refreshIfLoaded), true)
  onScopeDispose(onModelPrefChanged(refreshIfLoaded), true)

  // Mirror a saved order, as the server stores it: each channel's index in `ids`.
  const applyOrder = (ids: string[]) => {
    for (const ch of channels.value) {
      const idx = ids.indexOf(ch.id)
      ch.position = idx === -1 ? null : idx
    }
  }

  return { channels, loaded, loadFromApi, applyOrder, reset }
})
