<template>
  <div class="ms-body">
    <section class="ms-group" aria-labelledby="features-channel-switch-group">
      <div class="ms-group-head">
        <h3 id="features-channel-switch-group" class="ms-group-title">
          {{ t('settings.features.failoverGroup') }}
        </h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">{{ t('settings.features.channelSwitch') }}</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.features.channelSwitchDesc') }}
            </p>
          </div>
          <PillToggle
            ref="channelSwitchRef"
            class="settings-toggle"
            :aria-label="t('settings.features.channelSwitch')"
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
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useI18n } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import RoutingPolicySection from '../RoutingPolicySection.vue'

const { t, locale } = useI18n()
const preferenceStore = usePreferenceStore()
const { manualChannelSwitch } = storeToRefs(preferenceStore)

const channelSwitchOptions = computed<PillOption[]>(() => [
  { value: false, label: t('settings.features.auto') },
  { value: true, label: t('settings.features.manual') },
])

const featureError = ref('')
const setManualChannelSwitch = (value: boolean) => {
  featureError.value = ''
  void preferenceStore.setManualChannelSwitch(value).catch(() => {
    featureError.value = t('settings.features.saveFailed')
  })
}

const channelSwitchRef = ref<{ refreshRefs: () => void } | null>(null)
onMounted(() => {
  void nextTick(() => channelSwitchRef.value?.refreshRefs())
})
watch(locale, () => {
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
