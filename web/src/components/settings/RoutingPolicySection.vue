<template>
  <section class="py-4 space-y-4" aria-labelledby="routing-policy-heading">
    <div>
      <h3 id="routing-policy-heading" class="text-xs text-ink-3">
        {{ t('settings.routing.sectionTitle') }}
      </h3>
      <p class="text-xs text-ink-2 mt-1">{{ t('settings.routing.sectionDesc') }}</p>
    </div>

    <RoutingDurationField
      :model-value="policy.stickyTtlSec"
      :label="t('settings.routing.stickyLabel')"
      :value-text="formatStickySec(policy.stickyTtlSec)"
      :description="t('settings.routing.stickyDesc')"
      :presets="STICKY_TTL_PRESETS"
      :bounds="ROUTING_POLICY_BOUNDS.stickyTtlSec"
      :custom-fallback="300"
      allow-minutes
      apply-mode
      :busy="saving"
      :group-label="t('settings.routing.stickyLabel')"
      :input-label="t('settings.routing.stickyInputAria')"
      :unit-label="t('settings.routing.stickyUnitAria')"
      @update:model-value="commitDuration('stickyTtlSec', $event)"
    />

    <RoutingDurationField
      :model-value="policy.slowTtftSec"
      :label="t('settings.routing.slowTtftLabel')"
      :value-text="formatTimeoutSec(policy.slowTtftSec)"
      :description="t('settings.routing.slowTtftDesc')"
      :presets="SLOW_TTFT_PRESETS"
      :bounds="ROUTING_POLICY_BOUNDS.slowTtftSec"
      :custom-fallback="60"
      apply-mode
      :busy="saving"
      :group-label="t('settings.routing.slowTtftLabel')"
      :input-label="t('settings.routing.slowTtftInputAria')"
      @update:model-value="commitDuration('slowTtftSec', $event)"
    />

    <!-- 慢首字处理方式：不可用时原地淡化禁用并说明原因，绝不删除重排 -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="min-w-[12rem] flex-1 pr-2">
        <span class="text-sm" :class="slowActionVeiled ? 'text-ink-3' : 'text-ink'">
          {{ t('settings.routing.slowActionLabel') }}
        </span>
        <p v-if="slowActionReason" class="text-xs text-ink-3 mt-1">
          {{ slowActionReason }}
        </p>
        <p v-else class="text-xs text-ink-2 mt-1">
          {{ t('settings.routing.slowActionDesc') }}
        </p>
      </div>
      <div
        class="shrink-0"
        :class="slowActionVeiled && 'opacity-75'"
        :data-veiled="slowActionVeiled ? 'true' : undefined"
      >
        <PillToggle
          class="settings-toggle"
          :aria-label="t('settings.routing.slowActionLabel')"
          :model-value="policy.slowTtftAuto"
          :options="slowActionOptions"
          :disabled="slowActionVeiled || saving"
          @update:model-value="updateSlowAuto($event as boolean)"
        />
      </div>
    </div>

    <RoutingDurationField
      :model-value="policy.firstFrameTimeoutSec"
      :label="t('settings.routing.firstFrameLabel')"
      :value-text="formatTimeoutSec(policy.firstFrameTimeoutSec)"
      :description="t('settings.routing.firstFrameDesc')"
      :presets="FIRST_FRAME_TIMEOUT_PRESETS"
      :bounds="ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec"
      :custom-fallback="300"
      apply-mode
      :busy="saving"
      :group-label="t('settings.routing.firstFrameLabel')"
      :input-label="t('settings.routing.firstFrameInputAria')"
      @update:model-value="commitDuration('firstFrameTimeoutSec', $event)"
    />

    <p v-if="errorMessage" role="alert" class="flex items-center gap-1 text-xs text-danger-ink">
      <AlertCircle :size="14" class="shrink-0" aria-hidden="true" />
      <span>{{ errorMessage }}</span>
    </p>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { AlertCircle } from '@/shared/icons'
import { t } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import {
  FIRST_FRAME_TIMEOUT_PRESETS,
  formatStickySec,
  formatTimeoutSec,
  ROUTING_POLICY_BOUNDS,
  routingPolicyProblem,
  SLOW_TTFT_PRESETS,
  STICKY_TTL_PRESETS,
  useProviderStore,
  type DurationDraftValue,
  type RoutingPolicyDraft,
  type RoutingPolicyOverride,
} from '@/features/provider'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import RoutingDurationField from './RoutingDurationField.vue'

type DurationKey = 'stickyTtlSec' | 'slowTtftSec' | 'firstFrameTimeoutSec'
type ErrorState = { kind: 'save' } | { kind: 'policy'; draft: RoutingPolicyDraft } | null

const providerStore = useProviderStore()
const preferenceStore = usePreferenceStore()
const { routingPolicy: policy } = storeToRefs(providerStore)
const { manualChannelSwitch } = storeToRefs(preferenceStore)

const saving = ref(false)
const errorState = ref<ErrorState>(null)
const errorMessage = computed(() => {
  const err = errorState.value
  if (!err) return ''
  return err.kind === 'save' ? t('settings.routing.saveFailed') : routingPolicyProblem(err.draft)
})

const slowActionOptions = computed<PillOption[]>(() => [
  { value: false, label: t('settings.routing.manualPrompt') },
  { value: true, label: t('settings.routing.autoSwitch') },
])

const slowActionVeiled = computed(() => policy.value.slowTtftSec === 0 || manualChannelSwitch.value)

const slowActionReason = computed(() => {
  if (policy.value.slowTtftSec === 0) return t('settings.routing.slowActionDisabledOff')
  if (manualChannelSwitch.value) return t('settings.routing.slowActionDisabledManual')
  return ''
})

const commitPatch = async (patch: RoutingPolicyOverride): Promise<void> => {
  errorState.value = null
  const merged = {
    stickyTtlSec: patch.stickyTtlSec ?? policy.value.stickyTtlSec,
    slowTtftSec: patch.slowTtftSec ?? policy.value.slowTtftSec,
    slowTtftAuto: patch.slowTtftAuto ?? policy.value.slowTtftAuto,
    firstFrameTimeoutSec: patch.firstFrameTimeoutSec ?? policy.value.firstFrameTimeoutSec,
  }
  if (routingPolicyProblem(merged)) {
    errorState.value = { kind: 'policy', draft: merged }
    return
  }
  saving.value = true
  try {
    await providerStore.saveRoutingPolicy(patch)
  } catch {
    errorState.value = { kind: 'save' }
  } finally {
    saving.value = false
  }
}

const commitDuration = (key: DurationKey, value: DurationDraftValue) => {
  if (typeof value !== 'number') {
    const draft = { ...policy.value, [key]: value }
    errorState.value = routingPolicyProblem(draft) ? { kind: 'policy', draft } : null
    return
  }
  if (value === policy.value[key]) {
    errorState.value = null
    return
  }
  void commitPatch({ [key]: value })
}

const updateSlowAuto = async (auto: boolean) => {
  if (slowActionVeiled.value || auto === policy.value.slowTtftAuto) return
  await commitPatch({ slowTtftAuto: auto })
}

onMounted(() => {
  void providerStore.fetchRoutingPolicy(true)
})
</script>
