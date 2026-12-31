<script setup lang="ts">
import { computed, ref } from 'vue'
import { t } from '@/shared/i18n'
import {
  backgroundTaskLabels,
  useBackgroundTask,
} from '@/features/chat/composables/backgroundTasks'

// A background task's state and stop control, at the end of its call's header.
const props = defineProps<{ taskId: string }>()
const { context, task, running } = useBackgroundTask(() => props.taskId)
const stopping = ref(false)
const error = ref('')
const label = computed(() =>
  running.value && task.value?.cancel_requested_at
    ? t('tools.bg.stopping')
    : backgroundTaskLabels[task.value?.status ?? 'running']
)
const stop = async () => {
  if (!context) return
  stopping.value = true
  error.value = ''
  try {
    await context.cancel(props.taskId)
  } catch {
    error.value = t('tools.bg.stopFailed')
  } finally {
    stopping.value = false
  }
}
</script>

<template>
  <span class="flex shrink-0 items-center gap-1 pl-1" data-testid="background-tool">
    <span v-if="error" role="alert" class="text-xs text-destructive">{{ error }}</span>
    <span v-else role="status" class="text-meta text-ink-2">{{ label }}</span>
    <button
      v-if="running && context && !task?.cancel_requested_at"
      type="button"
      class="tool-header-action w-auto px-2 text-xs"
      :disabled="stopping"
      @click="stop"
    >
      {{ stopping ? t('tools.bg.stopping') : t('tools.bg.stop') }}
    </button>
  </span>
</template>
