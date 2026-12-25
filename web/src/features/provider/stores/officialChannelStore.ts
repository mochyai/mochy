import { onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { fetchOfficialChannels } from '@/features/provider/api/providerApi'
import type { OfficialChannel } from '@/features/provider/types'
import { onAccountReset } from '@/shared/lib/accountReset'

// The deployment's channels and this user's balance and position on each; empty
// where the deployment configures none. Their order is saved by the provider store.
export const useOfficialChannelStore = defineStore('officialChannel', () => {
  const channels = ref<OfficialChannel[]>([])
  // A load has finished, with or without channels: until then an id may still be one.
  const loaded = ref(false)
  let accountVersion = 0

  const loadFromApi = async () => {
    const version = accountVersion
    try {
      const next = await fetchOfficialChannels()
      if (version !== accountVersion) return
      channels.value = next
    } catch (err) {
      console.warn('Failed to load official channels:', err)
    } finally {
      if (version === accountVersion) loaded.value = true
    }
  }

  // Mirror a saved order, as the server stores it: each channel's index in `ids`.
  const applyOrder = (ids: string[]) => {
    for (const ch of channels.value) {
      const idx = ids.indexOf(ch.id)
      ch.position = idx === -1 ? null : idx
    }
  }

  const reset = () => {
    accountVersion++
    channels.value = []
    loaded.value = false
  }
  onScopeDispose(onAccountReset(reset), true)

  return { channels, loaded, loadFromApi, applyOrder, reset }
})
