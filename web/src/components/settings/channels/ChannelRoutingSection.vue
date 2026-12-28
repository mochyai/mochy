<template>
  <!-- Per-channel routing policy overrides: folded by default, inheriting user defaults unless set. -->
  <section class="ms-group" aria-labelledby="cf-routing">
    <div class="ms-group-head">
      <h3 id="cf-routing" class="ms-group-title flex items-center gap-2">
        <span>路由策略</span>
        <span v-if="overrideCount" class="ms-badge">已覆盖 {{ overrideCount }} 项</span>
      </h3>
      <button v-if="overrideCount" type="button" class="ms-link" @click="resetAll">
        恢复跟随默认
      </button>
    </div>

    <button type="button" class="ms-row ms-row-single" :aria-expanded="open" @click="open = !open">
      <span class="ms-row-main min-w-0">
        <span class="block truncate text-sm text-ink-2">{{ overrideSummary }}</span>
        <span class="ms-hint block truncate">全局默认：{{ defaultSummary }}</span>
      </span>
      <span class="ms-link shrink-0">{{ open ? '收起' : '自定义' }}</span>
    </button>

    <Collapse :open="open">
      <div class="ms-fields pt-2">
        <!-- 缓存粘性窗口 -->
        <div class="ms-field">
          <span class="ms-label">缓存粘性窗口</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                aria-label="单渠道缓存粘性窗口模式"
                :model-value="override.stickyTtlSec !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleField('stickyTtlSec', $event as boolean)"
              />
              <span v-if="override.stickyTtlSec === undefined" class="ms-hint">
                跟随默认（{{ formatStickySec(defaults.stickyTtlSec) }}）
              </span>
            </div>
            <RoutingDurationField
              v-if="override.stickyTtlSec !== undefined"
              :model-value="override.stickyTtlSec"
              :presets="STICKY_TTL_PRESETS"
              :bounds="ROUTING_POLICY_BOUNDS.stickyTtlSec"
              :custom-fallback="defaults.stickyTtlSec || 300"
              allow-minutes
              compact-labels
              group-label="单渠道缓存粘性窗口"
              input-label="单渠道自定义缓存粘性窗口"
              unit-label="单渠道缓存粘性窗口单位"
              @update:model-value="setField('stickyTtlSec', $event)"
            />
          </div>
        </div>

        <!-- 慢首字响应阈值 -->
        <div class="ms-field">
          <span class="ms-label">慢首字响应阈值</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                aria-label="单渠道慢首字响应阈值模式"
                :model-value="override.slowTtftSec !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleField('slowTtftSec', $event as boolean)"
              />
              <span v-if="override.slowTtftSec === undefined" class="ms-hint">
                跟随默认（{{ formatTimeoutSec(defaults.slowTtftSec) }}）
              </span>
            </div>
            <RoutingDurationField
              v-if="override.slowTtftSec !== undefined"
              :model-value="override.slowTtftSec"
              :presets="SLOW_TTFT_PRESETS"
              :bounds="ROUTING_POLICY_BOUNDS.slowTtftSec"
              :custom-fallback="defaults.slowTtftSec || 20"
              compact-labels
              group-label="单渠道慢首字响应阈值"
              input-label="单渠道自定义慢首字响应阈值"
              @update:model-value="setField('slowTtftSec', $event)"
            />
          </div>
        </div>

        <!-- 慢首字处理方式 -->
        <div class="ms-field">
          <span class="ms-label">慢首字处理方式</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                aria-label="单渠道慢首字处理方式模式"
                :model-value="override.slowTtftAuto !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleSlowAuto($event as boolean)"
              />
              <span v-if="override.slowTtftAuto === undefined" class="ms-hint">
                跟随默认（{{ defaults.slowTtftAuto ? '自动切换' : '提示手动切换' }}）
              </span>
            </div>
            <div
              v-if="override.slowTtftAuto !== undefined"
              class="space-y-1"
              :data-veiled="slowAutoVeiled ? 'true' : undefined"
            >
              <PillToggle
                class="self-start inline-flex"
                aria-label="单渠道慢首字处理方式"
                :model-value="override.slowTtftAuto"
                :options="slowActionOptions"
                :disabled="slowAutoVeiled"
                @update:model-value="setField('slowTtftAuto', $event as boolean)"
              />
              <p v-if="slowAutoReason" class="ms-hint">{{ slowAutoReason }}</p>
            </div>
          </div>
        </div>

        <!-- 首字超时红线 -->
        <div class="ms-field">
          <span class="ms-label">首字超时红线</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                aria-label="单渠道首字超时红线模式"
                :model-value="override.firstFrameTimeoutSec !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleField('firstFrameTimeoutSec', $event as boolean)"
              />
              <span v-if="override.firstFrameTimeoutSec === undefined" class="ms-hint">
                跟随默认（{{ formatTimeoutSec(defaults.firstFrameTimeoutSec) }}）
              </span>
            </div>
            <RoutingDurationField
              v-if="override.firstFrameTimeoutSec !== undefined"
              :model-value="override.firstFrameTimeoutSec"
              :presets="FIRST_FRAME_TIMEOUT_PRESETS"
              :bounds="ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec"
              :custom-fallback="defaults.firstFrameTimeoutSec || 120"
              compact-labels
              group-label="单渠道首字超时红线"
              input-label="单渠道自定义首字超时红线"
              @update:model-value="setField('firstFrameTimeoutSec', $event)"
            />
          </div>
        </div>

        <p v-if="validationError" role="alert" class="ms-error flex items-center gap-1">
          <AlertCircle :size="14" class="shrink-0" aria-hidden="true" />
          <span>{{ validationError }}</span>
        </p>

        <div v-if="warnings.length" class="space-y-1">
          <p
            v-for="warn in warnings"
            :key="warn"
            class="flex items-start gap-1 text-xs text-warn-ink"
          >
            <AlertCircle :size="14" class="shrink-0 mt-0.5" aria-hidden="true" />
            <span>{{ warn }}</span>
          </p>
        </div>
      </div>
    </Collapse>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { AlertCircle } from '@/shared/icons'
import Collapse from '@/shared/ui/Collapse.vue'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import {
  channelRoutingWarnings,
  cloneRoutingDraft,
  countRoutingOverrides,
  FIRST_FRAME_TIMEOUT_PRESETS,
  formatStickySec,
  formatTimeoutSec,
  keptRoutingPolicy,
  mergeRoutingPolicy,
  ROUTING_POLICY_BOUNDS,
  routingPolicyProblem,
  SLOW_TTFT_PRESETS,
  STICKY_TTL_PRESETS,
  summarizeRoutingPolicy,
  useProviderStore,
  validDuration,
  type RoutingPolicyDraft,
} from '@/features/provider'
import RoutingDurationField from '../RoutingDurationField.vue'

type DurationKey = 'stickyTtlSec' | 'slowTtftSec' | 'firstFrameTimeoutSec'

const override = defineModel<RoutingPolicyDraft>({ required: true })

const providerStore = useProviderStore()
const preferenceStore = usePreferenceStore()
const { routingPolicy: defaults } = storeToRefs(providerStore)
const { manualChannelSwitch } = storeToRefs(preferenceStore)

const inheritOptions: PillOption[] = [
  { value: false, label: '跟随默认' },
  { value: true, label: '自定义' },
]
const slowActionOptions: PillOption[] = [
  { value: false, label: '提示手动切换' },
  { value: true, label: '自动切换' },
]

const overrideCount = computed(() => countRoutingOverrides(override.value))
const effective = computed(() =>
  mergeRoutingPolicy(defaults.value, keptRoutingPolicy(override.value))
)
const defaultSummary = computed(() => summarizeRoutingPolicy(defaults.value))
const validationError = computed(() => routingPolicyProblem(override.value))
const warnings = computed(() =>
  channelRoutingWarnings(override.value, defaults.value, manualChannelSwitch.value)
)

const slowAutoVeiled = computed(
  () => effective.value.slowTtftSec === 0 || manualChannelSwitch.value
)
const slowAutoReason = computed(() => {
  if (effective.value.slowTtftSec === 0) return '当前生效的慢首字阈值为关闭，此项暂不生效。'
  if (manualChannelSwitch.value) return '全局手动模式下仅提示不自动切换。'
  return ''
})

const overrideSummary = computed(() => {
  const ov = override.value
  const parts: string[] = []
  if (ov.stickyTtlSec !== undefined) {
    const label =
      typeof ov.stickyTtlSec === 'number' &&
      validDuration(ov.stickyTtlSec, ROUTING_POLICY_BOUNDS.stickyTtlSec)
        ? formatStickySec(ov.stickyTtlSec)
        : '待修正'
    parts.push(`粘性 ${label}`)
  }
  if (ov.slowTtftSec !== undefined) {
    const label =
      typeof ov.slowTtftSec === 'number' &&
      validDuration(ov.slowTtftSec, ROUTING_POLICY_BOUNDS.slowTtftSec)
        ? formatTimeoutSec(ov.slowTtftSec)
        : '待修正'
    parts.push(`慢首字 ${label}`)
  }
  if (ov.slowTtftAuto !== undefined)
    parts.push(`慢首字处理 ${ov.slowTtftAuto ? '自动切换' : '提示手动切换'}`)
  if (ov.firstFrameTimeoutSec !== undefined) {
    const label =
      typeof ov.firstFrameTimeoutSec === 'number' &&
      validDuration(ov.firstFrameTimeoutSec, ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec)
        ? formatTimeoutSec(ov.firstFrameTimeoutSec)
        : '待修正'
    parts.push(`超时红线 ${label}`)
  }
  return parts.length ? `已自定义：${parts.join(' · ')}` : '全部跟随全局默认'
})

const open = ref(!!routingPolicyProblem(override.value))

const setField = <K extends keyof RoutingPolicyDraft>(key: K, value: RoutingPolicyDraft[K]) => {
  const next: RoutingPolicyDraft = { ...override.value }
  if (value === undefined) delete next[key]
  else next[key] = value
  override.value = cloneRoutingDraft(next)
}

const toggleField = (key: DurationKey, custom: boolean) => {
  setField(key, custom ? defaults.value[key] : undefined)
}

const toggleSlowAuto = (custom: boolean) => {
  setField('slowTtftAuto', custom ? defaults.value.slowTtftAuto : undefined)
}

const resetAll = () => {
  override.value = {}
}

onMounted(() => {
  void providerStore.fetchRoutingPolicy()
})
</script>
