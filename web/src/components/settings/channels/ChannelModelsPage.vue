<template>
  <div v-if="provider" class="ms-body">
    <p class="ms-lead">
      {{ t('settings.channels.selectModelsLead', { name: provider.name }) }}
    </p>
    <ChannelModelList
      :channel="provider"
      :base-url="provider.baseUrl"
      :list="{ models: remoteModels, loading: isLoading, error }"
      :lists-none="listsNone"
      :add="
        (a) => store.attach(id, a.apiId, a.modelId, a.probed ? { probed: a.probed } : undefined)
      "
      :remove="(key) => store.removeBinding(id, key)"
      @reload="load"
    />
  </div>
  <ChannelMissing v-else />
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { t } from '@/shared/i18n'
import { useProviderStore, useRemoteModels } from '@/features/provider'
import { hostName } from '@/features/settings/channels/channelRules'
import ChannelModelList from './ChannelModelList.vue'
import ChannelMissing from './ChannelMissing.vue'

const props = defineProps<{ id: string }>()
const store = useProviderStore()
const provider = computed(() => store.providers.find((p) => p.id === props.id))

// The list is read by the server with the channel's stored key.
const { remoteModels, isLoading, error, fetchModels } = useRemoteModels()
const listsNone = computed(() => store.presetOf(provider.value?.presetId)?.modelList === 'none')
const load = () => {
  if (provider.value && hostName(provider.value.baseUrl) && !listsNone.value)
    void fetchModels({ providerId: provider.value.id, channelId: provider.value.channelId })
}
// Read once the channel is in (a link opens the page before the channels load). One that
// lists none reads as empty, and says so once the known channels are in.
void store.loadPresets()
watch(
  () => provider.value?.id,
  (id) => id && load(),
  { immediate: true }
)
</script>
