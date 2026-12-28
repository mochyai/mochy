<template>
  <div class="ms-body">
    <section class="ms-group" aria-labelledby="features-channel-switch-group">
      <div class="ms-group-head">
        <h3 id="features-channel-switch-group" class="ms-group-title">失败切换</h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">渠道切换</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              请求失败先在当前渠道重试，重试用完后换下一个渠道。
            </p>
          </div>
          <PillToggle
            ref="channelSwitchRef"
            class="settings-toggle"
            aria-label="渠道切换"
            :model-value="manualChannelSwitch"
            :options="channelSwitchOptions"
            @update:model-value="setManualChannelSwitch($event as boolean)"
          />
        </div>
      </div>
      <p v-if="featureError" role="alert" class="mt-2 px-2 text-sm text-danger-ink">
        {{ featureError }}
      </p>
    </section>

    <div class="mx-2 mt-4 border-t border-line" />
    <div class="px-2">
      <RoutingPolicySection />
    </div>
  </div>
</template>

<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import RoutingPolicySection from '../RoutingPolicySection.vue'

const preferenceStore = usePreferenceStore()
const { manualChannelSwitch } = storeToRefs(preferenceStore)

const channelSwitchOptions: PillOption[] = [
  { value: false, label: '自动' },
  { value: true, label: '手动' },
]

const featureError = ref('')
const setManualChannelSwitch = (value: boolean) => {
  featureError.value = ''
  void preferenceStore.setManualChannelSwitch(value).catch(() => {
    featureError.value = '设置保存失败，请重试'
  })
}

const channelSwitchRef = ref<{ refreshRefs: () => void } | null>(null)
onMounted(() => {
  void nextTick(() => channelSwitchRef.value?.refreshRefs())
})
</script>

<style scoped>
:deep(.settings-toggle) {
  flex-shrink: 0;
}
:deep(.settings-toggle > button) {
  min-height: 28px;
  white-space: nowrap;
}
@media (pointer: coarse) {
  :deep(.settings-toggle > button) {
    min-height: 44px;
  }
}
</style>
