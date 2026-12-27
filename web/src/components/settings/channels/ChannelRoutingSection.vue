<template>
  <!-- Per-channel routing policy overrides: folded by default, inheriting user defaults unless set. -->
  <section class="ms-group" aria-labelledby="cf-routing">
    <div class="ms-group-head">
      <h3 id="cf-routing" class="ms-group-title flex items-center gap-2">
        <span>{{ t('settings.channels.routingTitle') }}</span>
        <span v-if="overrideCount" class="ms-badge">{{
          t('settings.channels.overrideCount', { count: overrideCount })
        }}</span>
      </h3>
      <button v-if="overrideCount" type="button" class="ms-link" @click="resetAll">
        {{ t('settings.channels.resetFollowDefault') }}
      </button>
    </div>

    <button type="button" class="ms-row ms-row-single" :aria-expanded="open" @click="open = !open">
      <span class="ms-row-main min-w-0">
        <span class="block truncate text-sm text-ink-2">{{ overrideSummary }}</span>
        <span class="ms-hint block truncate">{{
          t('settings.channels.globalDefaultLine', { summary: defaultSummary })
        }}</span>
      </span>
      <span class="ms-link shrink-0">{{
        open ? t('settings.channels.collapse') : t('settings.routing.custom')
      }}</span>
    </button>

    <Collapse :open="open">
      <div class="ms-fields pt-2">
        <!-- 缓存粘性窗口 -->
        <div class="ms-field">
          <span class="ms-label">{{ t('settings.routing.stickyLabel') }}</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                :aria-label="t('settings.channels.channelStickyModeAria')"
                :model-value="override.stickyTtlSec !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleField('stickyTtlSec', $event as boolean)"
              />
              <span v-if="override.stickyTtlSec === undefined" class="ms-hint">
                {{
                  t('settings.channels.followDefaultValue', {
                    value: formatStickySec(defaults.stickyTtlSec),
                  })
                }}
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
              :group-label="t('settings.channels.channelStickyGroupAria')"
              :input-label="t('settings.channels.channelStickyInputAria')"
              :unit-label="t('settings.channels.channelStickyUnitAria')"
              @update:model-value="setField('stickyTtlSec', $event)"
            />
          </div>
        </div>

        <!-- 慢首字响应阈值 -->
        <div class="ms-field">
          <span class="ms-label">{{ t('settings.routing.slowTtftLabel') }}</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                :aria-label="t('settings.channels.channelSlowModeAria')"
                :model-value="override.slowTtftSec !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleField('slowTtftSec', $event as boolean)"
              />
              <span v-if="override.slowTtftSec === undefined" class="ms-hint">
                {{
                  t('settings.channels.followDefaultValue', {
                    value: formatTimeoutSec(defaults.slowTtftSec),
                  })
                }}
              </span>
            </div>
            <RoutingDurationField
              v-if="override.slowTtftSec !== undefined"
              :model-value="override.slowTtftSec"
              :presets="SLOW_TTFT_PRESETS"
              :bounds="ROUTING_POLICY_BOUNDS.slowTtftSec"
              :custom-fallback="defaults.slowTtftSec || 60"
              compact-labels
              :group-label="t('settings.channels.channelSlowGroupAria')"
              :input-label="t('settings.channels.channelSlowInputAria')"
              @update:model-value="setField('slowTtftSec', $event)"
            />
          </div>
        </div>

        <!-- 慢首字处理方式 -->
        <div class="ms-field">
          <span class="ms-label">{{ t('settings.routing.slowActionLabel') }}</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                :aria-label="t('settings.channels.channelSlowActionModeAria')"
                :model-value="override.slowTtftAuto !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleSlowAuto($event as boolean)"
              />
              <span v-if="override.slowTtftAuto === undefined" class="ms-hint">
                {{
                  t('settings.channels.followDefaultValue', {
                    value: defaults.slowTtftAuto
                      ? t('settings.routing.autoSwitch')
                      : t('settings.routing.manualPrompt'),
                  })
                }}
              </span>
            </div>
            <div
              v-if="override.slowTtftAuto !== undefined"
              class="space-y-1"
              :data-veiled="slowAutoVeiled ? 'true' : undefined"
            >
              <PillToggle
                class="self-start inline-flex"
                :aria-label="t('settings.channels.channelSlowActionAria')"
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
          <span class="ms-label">{{ t('settings.routing.firstFrameLabel') }}</span>
          <div class="space-y-2">
            <div class="flex flex-wrap items-center gap-2">
              <PillToggle
                :aria-label="t('settings.channels.channelHardModeAria')"
                :model-value="override.firstFrameTimeoutSec !== undefined"
                :options="inheritOptions"
                @update:model-value="toggleField('firstFrameTimeoutSec', $event as boolean)"
              />
              <span v-if="override.firstFrameTimeoutSec === undefined" class="ms-hint">
                {{
                  t('settings.channels.followDefaultValue', {
                    value: formatTimeoutSec(defaults.firstFrameTimeoutSec),
                  })
                }}
              </span>
            </div>
            <RoutingDurationField
              v-if="override.firstFrameTimeoutSec !== undefined"
              :model-value="override.firstFrameTimeoutSec"
              :presets="FIRST_FRAME_TIMEOUT_PRESETS"
              :bounds="ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec"
              :custom-fallback="defaults.firstFrameTimeoutSec || 300"
              compact-labels
              :group-label="t('settings.channels.channelHardGroupAria')"
              :input-label="t('settings.channels.channelHardInputAria')"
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
import { t } from '@/shared/i18n'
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

const inheritOptions = computed<PillOption[]>(() => [
  { value: false, label: t('settings.channels.followDefault') },
  { value: true, label: t('settings.routing.custom') },
])
const slowActionOptions = computed<PillOption[]>(() => [
  { value: false, label: t('settings.routing.manualPrompt') },
  { value: true, label: t('settings.routing.autoSwitch') },
])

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
  if (effective.value.slowTtftSec === 0) return t('settings.channels.channelSlowActionOffReason')
  if (manualChannelSwitch.value) return t('settings.channels.channelSlowActionManualReason')
  return ''
})

const overrideSummary = computed(() => {
  const ov = override.value
  const parts: string[] = []
  if (ov.stickyTtlSec !== undefined) {
    const value =
      typeof ov.stickyTtlSec === 'number' &&
      validDuration(ov.stickyTtlSec, ROUTING_POLICY_BOUNDS.stickyTtlSec)
        ? formatStickySec(ov.stickyTtlSec)
        : t('settings.channels.needsFix')
    parts.push(t('settings.channels.ovSticky', { value }))
  }
  if (ov.slowTtftSec !== undefined) {
    const value =
      typeof ov.slowTtftSec === 'number' &&
      validDuration(ov.slowTtftSec, ROUTING_POLICY_BOUNDS.slowTtftSec)
        ? formatTimeoutSec(ov.slowTtftSec)
        : t('settings.channels.needsFix')
    parts.push(t('settings.channels.ovSlow', { value }))
  }
  if (ov.slowTtftAuto !== undefined)
    parts.push(
      t('settings.channels.ovSlowAction', {
        value: ov.slowTtftAuto
          ? t('settings.routing.autoSwitch')
          : t('settings.routing.manualPrompt'),
      })
    )
  if (ov.firstFrameTimeoutSec !== undefined) {
    const value =
      typeof ov.firstFrameTimeoutSec === 'number' &&
      validDuration(ov.firstFrameTimeoutSec, ROUTING_POLICY_BOUNDS.firstFrameTimeoutSec)
        ? formatTimeoutSec(ov.firstFrameTimeoutSec)
        : t('settings.channels.needsFix')
    parts.push(t('settings.channels.ovHard', { value }))
  }
  return parts.length
    ? t('settings.channels.customizedSummary', { items: parts.join(' · ') })
    : t('settings.channels.allFollowDefault')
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
