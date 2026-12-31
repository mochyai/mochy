<script setup lang="ts">
import { useI18n } from '@/shared/i18n'
import { Loader2 } from '@/shared/icons'
import { useModelCatalogStore, useProviderStore } from '@/features/provider'

// Lives inside the surface it covers, so the surface's own clip and radius shape it;
// `top` is that surface's header height, keeping the header usable while syncing.
defineProps<{ top: string }>()

const { t } = useI18n()
const catalogStore = useModelCatalogStore()
const providerStore = useProviderStore()
</script>

<template>
  <div
    v-if="catalogStore.syncing || providerStore.syncing"
    data-testid="store-sync-overlay"
    role="status"
    aria-live="polite"
    class="absolute inset-x-0 bottom-0 z-40 flex items-center justify-center bg-background/60 backdrop-blur-sm"
    :style="{ top }"
  >
    <Loader2 class="w-5 h-5 animate-spin text-ink-3" aria-hidden="true" />
    <span class="sr-only">{{ t('layout.syncingConfig') }}</span>
  </div>
</template>
