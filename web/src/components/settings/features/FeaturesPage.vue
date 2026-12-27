<template>
  <div class="ms-body">
    <!-- Group 1: AI & Capabilities -->
    <section class="ms-group" aria-labelledby="features-ai-group">
      <div class="ms-group-head">
        <h3 id="features-ai-group" class="ms-group-title">
          {{ t('settings.features.groupAi') }}
        </h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">{{ t('settings.features.agentMemory') }}</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.features.agentMemoryDesc') }}
            </p>
          </div>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="memoryEnabled"
            :aria-label="t('settings.features.agentMemory')"
            @click="saveFeature(preferenceStore.setMemoryEnabled(!memoryEnabled))"
          />
        </div>
        <div class="ms-row justify-between gap-4">
          <MemoryModelSetting @save="saveFeature" />
        </div>
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">{{ t('settings.features.titleSummary') }}</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.features.titleSummaryDesc') }}
            </p>
          </div>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="titleSummaryEnabled"
            :aria-label="t('settings.features.titleSummary')"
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
        <h3 id="features-routing-group" class="ms-group-title">
          {{ t('settings.features.groupRouting') }}
        </h3>
      </div>
      <div class="ms-rows">
        <button
          type="button"
          class="ms-row ms-row-link justify-between gap-4"
          data-testid="features-routing-entry"
          @click="nav.open(['routing'])"
        >
          <div class="min-w-0">
            <span class="text-sm text-ink">{{ t('settings.features.routingEntryTitle') }}</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.features.routingEntryDesc') }}
            </p>
          </div>
          <span class="flex shrink-0 items-center gap-1 text-sm text-ink-2">
            <span>{{
              manualChannelSwitch
                ? t('settings.features.manualSwitch')
                : t('settings.features.autoSwitch')
            }}</span>
            <ChevronRight :size="16" class="shrink-0 text-ink-3" aria-hidden="true" />
          </span>
        </button>
      </div>
    </section>

    <!-- Group 3: This Device -->
    <section class="ms-group" aria-labelledby="features-device-group">
      <div class="ms-group-head">
        <h3 id="features-device-group" class="ms-group-title">
          {{ t('settings.features.groupDevice') }}
        </h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">{{ t('settings.features.systemNotifications') }}</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.features.systemNotificationsDesc') }}
            </p>
          </div>
          <NotificationSwitch
            :label="t('settings.features.systemNotifications')"
            :checked="notificationsOn"
            :prompt="notificationPrompt"
            @toggle="(v) => void setNotifications(v)"
            @dismiss="dismissNotificationPrompt"
          />
        </div>
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm" :class="externalLinksVeil ? 'text-ink-3' : 'text-ink'">{{
              t('settings.features.externalLinks')
            }}</span>
            <p v-if="externalLinksVeil" class="mt-1 max-w-md text-xs text-ink-3">
              {{ externalLinksVeil }}
            </p>
            <p v-else class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.features.externalLinksDesc') }}
            </p>
          </div>
          <PillToggle
            ref="externalLinksRef"
            class="settings-toggle"
            :aria-label="t('settings.features.externalLinks')"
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
        <h3 id="features-privacy-group" class="ms-group-title">
          {{ t('settings.features.groupPrivacy') }}
        </h3>
      </div>
      <div class="ms-rows">
        <div class="ms-row justify-between gap-4">
          <div class="min-w-0">
            <span class="text-sm text-ink">{{ t('settings.features.experienceImprovement') }}</span>
            <p class="mt-1 max-w-md text-xs text-ink-2">
              {{ t('settings.features.experienceImprovementDesc') }}
            </p>
          </div>
          <button
            type="button"
            role="switch"
            class="ui-switch"
            :aria-checked="experienceImprovementEnabled"
            :aria-label="t('settings.features.experienceImprovement')"
            @click="
              saveFeature(
                preferenceStore.setExperienceImprovementEnabled(!experienceImprovementEnabled)
              )
            "
          />
        </div>
        <div v-if="isAdmin" class="ms-row ms-row-single justify-between gap-4">
          <span class="min-w-0 text-sm text-ink">{{ t('settings.features.motionLab') }}</span>
          <RouterLink
            to="/chat/experience"
            class="inline-flex h-6 shrink-0 items-center gap-1 rounded-md bg-fill-1 px-2 text-xs font-medium text-ink transition-colors duration-150 hover:bg-fill-2"
            >{{ t('settings.features.open') }}<ChevronRight class="h-3.5 w-3.5"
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
import { computed, nextTick, onMounted, onScopeDispose, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { ChevronRight } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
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

const { t, locale } = useI18n()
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

const externalLinksOptions = computed<PillOption[]>(() => [
  { value: true, label: t('settings.features.newTab') },
  { value: false, label: t('settings.features.currentTab') },
])
const externalLinksVeil = computed(() =>
  hostUi.available ? t('settings.features.externalLinksDesktopVeil') : undefined
)

const featureError = ref('')
const saveFeature = (save: Promise<void>) => {
  featureError.value = ''
  void save.catch(() => {
    featureError.value = t('settings.features.saveFailed')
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
  if (access === null) featureError.value = t('settings.features.notifPermissionFailed')
  else if (access === 'unsupported')
    featureError.value = hostUi.available
      ? t('settings.features.notifUnsupportedDesktop')
      : t('settings.features.notifUnsupportedBrowser')
  else if (access === 'denied')
    featureError.value = hostUi.available
      ? t('settings.features.notifDeniedDesktop')
      : t('settings.features.notifDeniedBrowser')
}

const externalLinksRef = ref<{ refreshRefs: () => void } | null>(null)
onMounted(() => {
  void nextTick(() => externalLinksRef.value?.refreshRefs())
})
watch(locale, () => {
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
