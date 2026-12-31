<template>
  <!-- A channel page whose channel is gone (deleted elsewhere, or a stale link). -->
  <div class="ms-body">
    <p class="px-3 py-8 text-center text-sm text-ink-3">
      {{ loading ? t('settings.channels.missingLoading') : t('settings.channels.missingGone') }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { useOfficialChannelStore, useProviderStore } from '@/features/provider'

const providers = useProviderStore()
const officials = useOfficialChannelStore()
const loading = computed(() => providers.syncing || !officials.loaded)
</script>
