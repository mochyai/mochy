<template>
  <!-- In-app confirmation for destructive actions: says exactly what goes away. -->
  <BaseDialog
    :is-open="!!request"
    max-width="md:max-w-sm"
    role="alertdialog"
    :labelledby="titleId"
    @close="answer(false)"
  >
    <div v-if="request" class="px-5 pt-4 pb-5">
      <h3 :id="titleId" class="text-base font-medium text-ink">{{ request.title }}</h3>
      <p v-if="request.body" class="mt-2 text-sm leading-6 text-ink-2">
        {{ request.body }}
      </p>
      <div class="mt-5 flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button type="button" class="ms-btn ms-btn-quiet" @click="answer(false)">
          {{ t('settings.ui.cancel') }}
        </button>
        <button
          type="button"
          class="ms-btn"
          :class="request.danger ? 'ms-btn-danger-solid' : 'ms-btn-primary'"
          @click="answer(true)"
        >
          {{ request.confirm }}
        </button>
      </div>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { useId } from 'vue'
import { t } from '@/shared/i18n'
import BaseDialog from '@/shared/ui/BaseDialog.vue'
import { answer, request } from './confirm'

const titleId = useId()
</script>
