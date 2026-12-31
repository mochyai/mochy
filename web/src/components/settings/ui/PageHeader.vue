<template>
  <!-- One header for every settings page: back to the parent page, the title, and the
       page's own action on the right, on the same centred column as the page body. -->
  <div class="shrink-0" :style="safeTop ? { paddingTop: 'env(safe-area-inset-top)' } : undefined">
    <div class="mx-auto flex w-full max-w-[42rem] items-center gap-1 px-2 h-[52px]">
      <button
        v-if="showBack"
        type="button"
        class="header-chip grid place-items-center w-11 h-11 rounded-full text-ink-2 hover:text-ink hover:bg-fill-1 transition-colors duration-150 shrink-0"
        :aria-label="backLabel ? t('common.backTo', { target: backLabel }) : t('common.back')"
        @click="$emit('back')"
      >
        <ChevronLeft class="w-5 h-5" />
      </button>
      <h2 class="min-w-0 flex-1 truncate px-2 text-lg font-medium text-ink">
        {{ title }}
      </h2>
      <div class="flex shrink-0 items-center gap-1 pr-1">
        <slot name="action" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from '@/shared/i18n'
import { ChevronLeft } from '@/shared/icons'

defineProps<{ title: string; showBack: boolean; backLabel?: string; safeTop?: boolean }>()
defineEmits<{ (e: 'back'): void }>()

const { t } = useI18n()
</script>
