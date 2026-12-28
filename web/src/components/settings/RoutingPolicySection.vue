<template>
  <section class="py-4 space-y-4" aria-labelledby="routing-policy-heading">
    <div>
      <h3 id="routing-policy-heading" class="text-xs text-ink-3">路由与首字响应策略</h3>
      <p class="text-xs text-ink-2 mt-1">作为全部渠道的默认值，也可在单个渠道详情页单独覆盖。</p>
    </div>

    <RoutingDurationField
      :model-value="policy.stickyTtlSec"
      label="缓存粘性窗口"
      :value-text="formatStickySec(policy.stickyTtlSec)"
      description="回退到非第一优先渠道后，在窗口期内沿用该渠道以命中提示词缓存；仅对非第一优先渠道生效。"
      :presets="STICKY_TTL_PRESETS"
      :bounds="ROUTING_POLICY_BOUNDS.stickyTtlSec"
      :custom-fallback="300"
      allow-minutes
      apply-mode
      :busy="saving"
      group-label="缓存粘性窗口"
      input-label="自定义缓存粘性窗口"
      unit-label="缓存粘性窗口单位"
      @update:model-value="commitDuration('stickyTtlSec', $event)"
    />

    <RoutingDurationField
      :model-value="policy.slowTtftSec"
      label="慢首字响应阈值"
      :value-text="formatTimeoutSec(policy.slowTtftSec)"
      description="等待模型输出首个实质字超过该时间后触发慢首字处理；不会打入失败观察期。"
      :presets="SLOW_TTFT_PRESETS"
      :bounds="ROUTING_POLICY_BOUNDS.slowTtftSec"
      :custom-fallback="20"
      apply-mode
      :busy="saving"
      group-label="慢首字响应阈值"
      input-label="自定义慢首字响应阈值"
      @update:model-value="commitDuration('slowTtftSec', $event)"
    />

    <!-- 慢首字处理方式：不可用时原地淡化禁用并说明原因，绝不删除重排 -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="min-w-0 flex-1 pr-2">
        <span class="text-sm" :class="slowActionVeiled ? 'text-ink-3' : 'text-ink'">
          慢首字处理方式
        </span>
        <p v-if="slowActionReason" class="text-xs text-ink-3 mt-1">
          {{ slowActionReason }}
        </p>
        <p v-else class="text-xs text-ink-2 mt-1">
          达到慢首字阈值时，在回复下方提示手动切换，或直接自动切换至下一渠道。
        </p>
      </div>
      <div
        class="shrink-0"
        :class="slowActionVeiled && 'opacity-75'"
        :data-veiled="slowActionVeiled ? 'true' : undefined"
      >
        <PillToggle
          class="settings-toggle"
          aria-label="慢首字处理方式"
          :model-value="policy.slowTtftAuto"
          :options="slowActionOptions"
          :disabled="slowActionVeiled || saving"
          @update:model-value="updateSlowAuto($event as boolean)"
        />
      </div>
    </div>

    <RoutingDurationField
      :model-value="policy.firstFrameTimeoutSec"
      label="首字超时红线"
      :value-text="formatTimeoutSec(policy.firstFrameTimeoutSec)"
      description="超过该时间仍未收到实质首字将终止当前尝试并切换渠道；非关闭时须大于慢首字阈值。"
      :presets="FIRST_FRAME_TIMEOUT_PRESETS"
      :bounds="ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec"
      :custom-fallback="120"
      apply-mode
      :busy="saving"
      group-label="首字超时红线"
      input-label="自定义首字超时红线"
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
  type RoutingPolicyOverride,
} from '@/features/provider'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import RoutingDurationField from './RoutingDurationField.vue'

type DurationKey = 'stickyTtlSec' | 'slowTtftSec' | 'firstFrameTimeoutSec'

const providerStore = useProviderStore()
const preferenceStore = usePreferenceStore()
const { routingPolicy: policy } = storeToRefs(providerStore)
const { manualChannelSwitch } = storeToRefs(preferenceStore)

const saving = ref(false)
const errorMessage = ref('')

const slowActionOptions: PillOption[] = [
  { value: false, label: '提示手动切换' },
  { value: true, label: '自动切换' },
]

const slowActionVeiled = computed(() => policy.value.slowTtftSec === 0 || manualChannelSwitch.value)

const slowActionReason = computed(() => {
  if (policy.value.slowTtftSec === 0) return '已关闭慢首字响应检测，当前不生效。'
  if (manualChannelSwitch.value)
    return '全局「渠道切换」为手动模式，慢首字时仅提示手动切换，不会自动切换。'
  return ''
})

const commitPatch = async (patch: RoutingPolicyOverride): Promise<void> => {
  errorMessage.value = ''
  const merged = {
    stickyTtlSec: patch.stickyTtlSec ?? policy.value.stickyTtlSec,
    slowTtftSec: patch.slowTtftSec ?? policy.value.slowTtftSec,
    slowTtftAuto: patch.slowTtftAuto ?? policy.value.slowTtftAuto,
    firstFrameTimeoutSec: patch.firstFrameTimeoutSec ?? policy.value.firstFrameTimeoutSec,
  }
  const problem = routingPolicyProblem(merged)
  if (problem) {
    errorMessage.value = problem
    return
  }
  saving.value = true
  try {
    await providerStore.saveRoutingPolicy(patch)
  } catch {
    errorMessage.value = '路由策略保存失败，请重试'
  } finally {
    saving.value = false
  }
}

const commitDuration = (key: DurationKey, value: DurationDraftValue) => {
  if (typeof value !== 'number') {
    errorMessage.value = routingPolicyProblem({ ...policy.value, [key]: value })
    return
  }
  if (value === policy.value[key]) {
    errorMessage.value = ''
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
