<template>
  <div class="ms-body">
    <!-- Group 1: AI & Capabilities -->
    <section class="ms-group" aria-labelledby="features-ai-group">
      <div class="ms-group-head">
        <h3 id="features-ai-group" class="ms-group-title">智能与能力</h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">Agent 记忆</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">跨对话记住你的偏好与重要上下文。</p>
          </div>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="memoryEnabled"
            aria-label="Agent 记忆"
            @click="saveFeature(preferenceStore.setMemoryEnabled(!memoryEnabled))"
          />
        </div>
        <div class="ms-row justify-between gap-4">
          <MemoryModelSetting @save="saveFeature" />
        </div>
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">会话标题总结</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              首轮对话自动生成标题，后续随话题演进自动更新。
            </p>
          </div>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="titleSummaryEnabled"
            aria-label="会话标题总结"
            @click="saveFeature(preferenceStore.setTitleSummaryEnabled(!titleSummaryEnabled))"
          />
        </div>
        <div class="ms-row justify-between gap-4">
          <TitleModelSetting @save="saveFeature" />
        </div>
        <div class="ms-row justify-between gap-4">
          <ImageModelSetting @save="saveFeature" />
        </div>
      </div>
    </section>

    <!-- Group 2: Channel & Routing (Level 3 entry) -->
    <section class="ms-group" aria-labelledby="features-routing-group">
      <div class="ms-group-head">
        <h3 id="features-routing-group" class="ms-group-title">渠道与路由</h3>
      </div>
      <div class="ms-rows">
        <button
          type="button"
          class="ms-row ms-row-link justify-between gap-4"
          data-testid="features-routing-entry"
          @click="nav.open(['routing'])"
        >
          <div class="min-w-0">
            <span class="text-sm text-ink">渠道切换与路由策略</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">失败切换方式、缓存粘性与首字超时默认策略</p>
          </div>
          <span class="flex shrink-0 items-center gap-1 text-sm text-ink-2">
            <span>{{ manualChannelSwitch ? '手动切换' : '自动切换' }}</span>
            <ChevronRight :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
          </span>
        </button>
      </div>
    </section>

    <!-- Group 3: This Device -->
    <section class="ms-group" aria-labelledby="features-device-group">
      <div class="ms-group-head">
        <h3 id="features-device-group" class="ms-group-title">本设备</h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">系统通知</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              任务完成、提问或请求授权时通知你；正在看这个会话时不通知。只对这台设备生效，页面需保持打开。
            </p>
          </div>
          <NotificationSwitch
            label="系统通知"
            :checked="notificationsOn"
            :prompt="notificationPrompt"
            @toggle="(v) => void setNotifications(v)"
            @dismiss="dismissNotificationPrompt"
          />
        </div>
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm" :class="externalLinksVeil ? 'text-ink-3' : 'text-ink'"
              >外部链接</span
            >
            <p v-if="externalLinksVeil" class="mt-1 max-w-md text-xs text-ink-3">
              {{ externalLinksVeil }}
            </p>
            <p v-else class="mt-1 max-w-md text-xs text-ink-2">
              点开指向其他网站的链接时，在新标签页打开还是替换当前页面。只对这台设备生效。
            </p>
          </div>
          <PillToggle
            ref="externalLinksRef"
            class="settings-toggle"
            aria-label="外部链接"
            :model-value="openLinksInNewTab"
            :options="externalLinksOptions"
            :disabled="!!externalLinksVeil"
            :data-veiled="externalLinksVeil ? 'true' : undefined"
            @update:model-value="preferenceStore.setOpenLinksInNewTab($event as boolean)"
          />
        </div>
      </div>
    </section>

    <!-- Group 4: Privacy & Diagnostics -->
    <section class="ms-group" aria-labelledby="features-privacy-group">
      <div class="ms-group-head">
        <h3 id="features-privacy-group" class="ms-group-title">隐私与诊断</h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">参与体验改进计划</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              开启后，将长期保存会话的模型请求、响应和聊天流原文，用于问题分析与体验改进。
            </p>
          </div>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="experienceImprovementEnabled"
            aria-label="参与体验改进计划"
            @click="
              saveFeature(
                preferenceStore.setExperienceImprovementEnabled(!experienceImprovementEnabled)
              )
            "
          />
        </div>
        <div v-if="isAdmin" class="ms-row ms-row-single justify-between gap-4">
          <span class="min-w-0 text-sm text-ink">Motion Lab 开发分析工具</span>
          <RouterLink
            to="/chat/experience"
            class="inline-flex h-6 shrink-0 items-center gap-1 rounded-md bg-fill-1 px-2 text-xs font-medium text-ink transition-colors duration-150 hover:bg-fill-2"
            >打开<ChevronRight class="h-3.5 w-3.5"
          /></RouterLink>
        </div>
      </div>
    </section>

    <p v-if="featureError" role="alert" class="mt-3 px-2 text-sm text-danger-ink">
      {{ featureError }}
    </p>
    <p v-if="recordingError" role="alert" class="mt-3 px-2 text-sm text-danger-ink">
      {{ recordingError }}
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onScopeDispose, ref } from 'vue'
import { storeToRefs } from 'pinia'
import { ChevronRight } from '@/shared/icons'
import { recordingError } from '@/shared/experience/recorder'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useEventListener } from '@/shared/composables/useEventListener'
import { hostUi, loadHostUi } from '@/shared/services/hostUi'
import {
  requestSystemNotificationAccess,
  systemNotificationAccess,
} from '@/shared/services/systemNotification'
import { useAuth } from '@/features/auth/composables/useAuth'
import PillToggle, { type PillOption } from '@/shared/ui/PillToggle.vue'
import NotificationSwitch from '../ui/NotificationSwitch.vue'
import MemoryModelSetting from '../MemoryModelSetting.vue'
import TitleModelSetting from '../TitleModelSetting.vue'
import ImageModelSetting from '../ImageModelSetting.vue'
import { useSettingsNav } from '../useSettingsNav'

const nav = useSettingsNav()
const preferenceStore = usePreferenceStore()
const {
  memoryEnabled,
  titleSummaryEnabled,
  experienceImprovementEnabled,
  manualChannelSwitch,
  systemNotifications,
  openLinksInNewTab,
} = storeToRefs(preferenceStore)
const { isAdmin } = useAuth()

const externalLinksOptions: PillOption[] = [
  { value: true, label: '新标签页' },
  { value: false, label: '当前页' },
]
const externalLinksVeil = computed(() =>
  hostUi.available ? '这个窗口里，其他网站的链接都用电脑的默认浏览器打开。' : undefined
)

const featureError = ref('')
const saveFeature = (save: Promise<void>) => {
  featureError.value = ''
  void save.catch(() => {
    featureError.value = '设置保存失败，请重试'
  })
}

const notificationFocusTick = ref(0)
const notificationAccess = computed(() => {
  void notificationFocusTick.value
  return systemNotificationAccess()
})
useEventListener(window, 'focus', () => {
  notificationFocusTick.value++
  if (hostUi.available) void loadHostUi()
})
const notificationsOn = computed(
  () => systemNotifications.value && notificationAccess.value === 'granted'
)
const notificationPrompt = ref<'asking' | 'granted' | null>(null)
const GRANTED_SHOWN_MS = 1200
let notificationAsk = 0
let notificationGrantTimer: ReturnType<typeof setTimeout> | undefined
const clearNotificationGrantTimer = () => {
  if (notificationGrantTimer !== undefined) {
    clearTimeout(notificationGrantTimer)
    notificationGrantTimer = undefined
  }
}
const dismissNotificationPrompt = () => {
  notificationAsk++
  clearNotificationGrantTimer()
  notificationPrompt.value = null
}
onScopeDispose(dismissNotificationPrompt)

const setNotifications = async (value: boolean) => {
  featureError.value = ''
  dismissNotificationPrompt()
  preferenceStore.setSystemNotifications(false)
  if (!value) return
  const ask = notificationAsk
  if (notificationAccess.value === 'default') notificationPrompt.value = 'asking'
  const access = await requestSystemNotificationAccess().catch(() => null)
  notificationFocusTick.value++
  if (ask !== notificationAsk) return
  if (access === 'granted') {
    preferenceStore.setSystemNotifications(true)
    if (notificationPrompt.value === 'asking') {
      notificationPrompt.value = 'granted'
      clearNotificationGrantTimer()
      notificationGrantTimer = setTimeout(() => {
        notificationGrantTimer = undefined
        notificationPrompt.value = null
      }, GRANTED_SHOWN_MS)
    }
    return
  }
  notificationPrompt.value = null
  if (access === null) featureError.value = '请求通知权限失败，请重试'
  else if (access === 'unsupported')
    featureError.value = hostUi.available
      ? '这台电脑发不了系统通知'
      : '这个浏览器不支持通知；iPhone 上需先添加到主屏幕'
  else if (access === 'denied')
    featureError.value = hostUi.available
      ? '系统未允许通知，请在系统设置的“通知”里允许 Mochy'
      : '浏览器未允许通知，请在浏览器的网站设置里允许'
}

const externalLinksRef = ref<{ refreshRefs: () => void } | null>(null)
onMounted(() => {
  void nextTick(() => externalLinksRef.value?.refreshRefs())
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
