<script setup lang="ts">
import BaseDialog from '@/shared/ui/BaseDialog.vue'

defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  cancel: []
  confirm: []
}>()
</script>

<template>
  <BaseDialog :is-open="open" max-width="md:max-w-sm" role="alertdialog" @close="emit('cancel')">
    <div class="space-y-4 px-5 pt-4 pb-5" data-testid="preview-discard-dialog">
      <h3 class="text-base font-medium text-ink">放弃未保存的修改？</h3>
      <p class="text-sm leading-6 text-ink-2">当前文件有未保存的编辑内容，切换或关闭后将丢失。</p>
      <div class="flex flex-col-reverse gap-2 md:flex-row md:justify-end">
        <button
          type="button"
          data-testid="preview-discard-cancel"
          class="ms-btn ms-btn-quiet"
          @click="emit('cancel')"
        >
          继续编辑
        </button>
        <button
          type="button"
          data-testid="preview-discard-confirm"
          class="ms-btn ms-btn-danger-solid"
          @click="emit('confirm')"
        >
          放弃修改
        </button>
      </div>
    </div>
  </BaseDialog>
</template>
