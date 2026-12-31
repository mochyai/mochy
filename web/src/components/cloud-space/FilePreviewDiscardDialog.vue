<script setup lang="ts">
import { useI18n } from '@/shared/i18n'
import BaseDialog from '@/shared/ui/BaseDialog.vue'

defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  cancel: []
  confirm: []
}>()

const { t } = useI18n()
</script>

<template>
  <BaseDialog :is-open="open" max-width="md:max-w-sm" role="alertdialog" @close="emit('cancel')">
    <div class="space-y-4 px-5 pt-4 pb-5" data-testid="preview-discard-dialog">
      <h3 class="text-base font-medium text-ink">{{ t('preview.discardTitle') }}</h3>
      <p class="text-sm leading-6 text-ink-2">{{ t('preview.discardBody') }}</p>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button
          type="button"
          data-testid="preview-discard-cancel"
          class="ms-btn ms-btn-quiet"
          @click="emit('cancel')"
        >
          {{ t('preview.continueEditing') }}
        </button>
        <button
          type="button"
          data-testid="preview-discard-confirm"
          class="ms-btn ms-btn-danger-solid"
          @click="emit('confirm')"
        >
          {{ t('preview.discardChanges') }}
        </button>
      </div>
    </div>
  </BaseDialog>
</template>
