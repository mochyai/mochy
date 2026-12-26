<template>
  <!-- A model ID field led by the icon the typed ID will show, as a model row leads with it. -->
  <div class="flex min-w-0 flex-1 items-center gap-2">
    <AgentAvatar :model-id="model ?? ''" size="md" :mark="false" aria-hidden="true" />
    <input
      v-bind="$attrs"
      v-model.trim="model"
      class="ms-input surface-input font-mono !text-code"
      type="text"
      autocomplete="off"
      spellcheck="false"
    />
  </div>
</template>

<script setup lang="ts">
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'

defineOptions({ inheritAttrs: false })
const model = defineModel<string>()
</script>
