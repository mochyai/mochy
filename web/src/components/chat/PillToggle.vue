<script lang="ts">
export type { PillOption } from '@/shared/ui/PillToggle.vue'
</script>

<script setup lang="ts">
import { ref } from 'vue'
import SharedPillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'

type PillValue = string | number | boolean

defineProps<{
  modelValue: PillValue
  options: PillOption[]
  disabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: PillValue): void
}>()

const innerRef = ref<InstanceType<typeof SharedPillToggle> | null>(null)
const refreshRefs = () => {
  innerRef.value?.refreshRefs()
}

defineExpose({ refreshRefs })
</script>

<template>
  <SharedPillToggle
    ref="innerRef"
    :model-value="modelValue"
    :options="options"
    :disabled="disabled"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <template v-if="$slots.option" #option="slotProps">
      <slot name="option" v-bind="slotProps" />
    </template>
  </SharedPillToggle>
</template>
