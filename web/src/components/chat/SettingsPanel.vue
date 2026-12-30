<template>
  <!-- One settings detail section. On mobile this is a full-page layer slid into
       the content area (standalone: own back button + safe-area inset). On desktop
       it's the right column of the master-detail shell (no back button — the list
       is always visible alongside). -->
  <div
    class="h-full min-h-0 flex flex-col overflow-hidden relative"
    :class="
      standalone
        ? fullBleed
          ? 'workspace-material workspace-material-flat'
          : 'workspace-material rounded-2xl border'
        : ''
    "
  >
    <!-- Header: back (mobile only) + section title. 渠道, 模型 and Agent draw their own
         header (their pages have titles and actions of their own), back button included. -->
    <PageHeader
      v-if="!ownHeader"
      :title="sectionTitle"
      :show-back="standalone"
      :safe-top="standalone && fullBleed"
      @back="emit('back')"
    />

    <!-- Content -->
    <div class="flex-1 min-h-0 flex flex-col relative z-20 overflow-hidden">
      <!-- 功能, 渠道, 模型 and Agent: pages of their own, each with its header. -->
      <SettingsPages
        v-if="paged"
        :key="paged"
        :section="paged"
        :sub="sub"
        :mobile="standalone"
        :safe-top="standalone && fullBleed"
        class="flex-1 min-h-0"
        @back="emit('back')"
      />

      <component
        :is="extSection.component"
        v-else-if="extSection?.ownHeader"
        :sub="sub"
        :standalone="standalone"
        :full-bleed="fullBleed"
        class="flex-1 min-h-0"
        @back="emit('back')"
      />

      <div v-else class="flex-1 overflow-y-auto">
        <div class="mx-auto w-full max-w-2xl px-4 md:px-6">
          <component
            :is="extSection.component"
            v-if="extSection"
            :sub="sub"
            :standalone="standalone"
            :full-bleed="fullBleed"
            @back="emit('back')"
          />

          <!-- Usage statistics (admin-only) -->
          <UsageStatsView v-else-if="section === 'usage'" />

          <!-- Paired user machines -->
          <DevicesView v-else-if="section === 'devices'" />

          <!-- How WebSearch searches -->
          <WebSearchSettings v-else-if="section === 'search'" />

          <!-- Display: related preferences share a compact group, not another glass layer. -->
          <div v-else-if="section === 'display'" class="settings-display">
            <section
              v-for="group in displayGroups"
              :key="group.id"
              class="display-group"
              :aria-labelledby="`display-${group.id}`"
            >
              <h3 :id="`display-${group.id}`" class="display-group-title">{{ group.label }}</h3>
              <div v-if="group.id === 'appearance'" class="display-row">
                <span class="text-sm text-ink">{{ t('settings.display.theme') }}</span>
                <PillToggle
                  :ref="(el) => setPillToggleRef('theme', el)"
                  class="settings-toggle"
                  :aria-label="t('settings.display.theme')"
                  :model-value="theme"
                  :options="themeOptions"
                  @update:model-value="setTheme($event as ThemeMode)"
                >
                  <template #option="{ option }">
                    <span class="flex items-center gap-1.5">
                      <component :is="(option as ThemeOption).icon" class="w-3.5 h-3.5" />
                      {{ option.label }}
                    </span>
                  </template>
                </PillToggle>
              </div>
              <div v-if="group.id === 'appearance'" class="display-row">
                <span class="text-sm text-ink">{{ t('settings.display.language') }}</span>
                <PillToggle
                  :ref="(el) => setPillToggleRef('language', el)"
                  class="settings-toggle"
                  :aria-label="t('settings.display.language')"
                  :model-value="localePreference"
                  :options="languageOptions"
                  @update:model-value="setLocalePreference($event as LocalePreference)"
                />
              </div>
              <div v-if="group.id === 'appearance'" class="display-row">
                <span id="accent-preset-label" class="text-sm text-ink">{{
                  t('settings.display.accentColor')
                }}</span>
                <div
                  role="radiogroup"
                  aria-labelledby="accent-preset-label"
                  class="accent-swatches"
                >
                  <label
                    v-for="option in accentOptions"
                    :key="option.id"
                    class="accent-swatch"
                    :title="option.name"
                  >
                    <input
                      type="radio"
                      name="accent-preset"
                      class="sr-only"
                      :value="option.id"
                      :checked="accentPreset === option.id"
                      :aria-label="option.name"
                      @change="preferenceStore.setAccentPreset(option.id)"
                    />
                    <span class="accent-swatch-dot" :style="{ background: option.color }" />
                  </label>
                </div>
              </div>
              <div
                v-for="item in group.items"
                :key="item.key"
                class="display-row"
                :class="{ 'display-row-switch': !item.options }"
              >
                <div class="min-w-0">
                  <span class="text-sm text-ink">{{ item.label }}</span>
                  <p v-if="item.description" class="display-description">{{ item.description }}</p>
                </div>
                <button
                  v-if="!item.options"
                  type="button"
                  role="switch"
                  class="ui-switch"
                  :aria-checked="item.value.value"
                  :aria-label="item.label"
                  @click="item.setter(!item.value.value)"
                />
                <PillToggle
                  v-else
                  :ref="(el) => setPillToggleRef(item.key, el)"
                  class="settings-toggle"
                  :aria-label="item.label"
                  :model-value="item.value.value"
                  :options="item.options"
                  @update:model-value="item.setter($event as boolean)"
                />
              </div>
            </section>
          </div>

          <!-- Account -->
          <div
            v-else-if="section === 'account'"
            class="py-8 md:py-10 flex flex-col items-center gap-3"
          >
            <!-- Auth disabled (single-tenant) -->
            <template v-if="!isAuthEnabled">
              <div
                class="w-16 h-16 rounded-full bg-fill-1 flex items-center justify-center text-ink-3"
              >
                <User :size="28" />
              </div>
              <span class="text-sm font-medium text-ink">{{ t('settings.localUser') }}</span>
              <span class="text-xs text-ink-2 -mt-1">{{
                t('settings.multiUserAuthDisabled')
              }}</span>
            </template>

            <!-- Loading state -->
            <div v-else-if="authLoading" class="py-8 flex justify-center">
              <Loader2 :size="24" class="animate-spin text-ink-3" />
            </div>

            <!-- Not logged in -->
            <template v-else-if="!user">
              <p class="text-sm text-ink-2">{{ t('settings.notLoggedIn') }}</p>
              <button type="button" class="ms-btn ms-btn-quiet mt-2" @click="login">
                {{ t('settings.login') }}
              </button>
            </template>

            <!-- User info -->
            <template v-else>
              <input
                ref="fileInputRef"
                type="file"
                accept="image/png,image/jpeg,image/gif,image/webp"
                class="hidden"
                @change="handleAvatarUpload"
              />
              <button
                type="button"
                class="relative w-16 h-16 rounded-full group cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-mark focus-visible:ring-offset-2"
                :aria-label="t('settings.changeAvatar')"
                :aria-busy="uploading || undefined"
                :disabled="uploading"
                @click="fileInputRef?.click()"
              >
                <img
                  v-if="avatarUrl && !avatarFailed"
                  :src="avatarUrl"
                  :alt="userDisplayName"
                  class="w-16 h-16 rounded-full object-cover border border-edge"
                  @error="avatarFailed = true"
                />
                <div
                  v-else
                  class="w-16 h-16 rounded-full bg-accent-fill-1 flex items-center justify-center text-primary text-base font-semibold"
                >
                  {{ userInitials }}
                </div>
                <div
                  class="absolute inset-0 rounded-full bg-black/40 flex items-center justify-center opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100 transition-opacity duration-150"
                  aria-hidden="true"
                >
                  <Loader2 v-if="uploading" :size="20" class="animate-spin text-white" />
                  <Camera v-else :size="20" class="text-white" />
                </div>
              </button>

              <span v-if="uploading" role="status" class="sr-only">{{
                t('settings.uploadingAvatar')
              }}</span>
              <span v-if="uploadError" role="alert" class="text-xs text-danger-ink -mt-1">
                {{ uploadError }}
              </span>

              <span class="text-sm font-medium text-ink">{{ userDisplayName }}</span>

              <span v-if="user.email" class="text-xs text-ink-2 -mt-1">
                {{ user.email }}
              </span>

              <button
                type="button"
                class="mt-4 w-full max-w-xs py-2.5 rounded-lg bg-danger-soft text-danger-ink hover:bg-danger/18 transition-colors duration-200 text-sm font-medium flex items-center justify-center gap-2 disabled:opacity-50"
                :disabled="loggingOut"
                @click="handleLogout"
              >
                <Loader2 v-if="loggingOut" :size="14" class="animate-spin" aria-hidden="true" />
                <LogOut v-else :size="14" aria-hidden="true" />
                {{ t('settings.logout') }}
              </button>
            </template>
          </div>
        </div>
      </div>
    </div>
    <StoreSyncOverlay
      :top="standalone && fullBleed ? 'calc(env(safe-area-inset-top) + 52px)' : '52px'"
    />
  </div>
</template>

<script setup lang="ts">
import {
  ref,
  computed,
  nextTick,
  onMounted,
  onUnmounted,
  watch,
  type Ref,
  type Component,
} from 'vue'
import { Sun, Moon, Monitor, Loader2, LogOut, Camera, User } from '@/shared/icons'
import { storeToRefs } from 'pinia'
import { useI18n, type LocalePreference, type PlainMessageKey } from '@/shared/i18n'
import { useTheme } from '@/shared/composables/useTheme'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import PageHeader from '@/components/settings/ui/PageHeader.vue'
import { useAuth } from '@/features/auth/composables/useAuth'
import { useUserProfile } from '@/features/auth/composables/useUserProfile'
import { uploadAvatar } from '@/shared/api/auth'
import type { ThemeMode } from '@/shared/types'
import { ACCENT_PRESETS, derivePalette } from '@/shared/theme/palette'
import { resolveExtensionLabel, resolveStandalonePage, useDeploymentUI } from '@/extensions/ui'
import type {
  BuiltInSettingsSection,
  SettingsSection,
} from '@/shared/composables/useDestinationNav'
import PillToggle from '@/shared/ui/PillToggle.vue'
import type { PillOption } from '@/shared/ui/PillToggle.vue'
import SettingsPages from '@/components/settings/SettingsPages.vue'
import StoreSyncOverlay from './StoreSyncOverlay.vue'
import UsageStatsView from './UsageStatsView.vue'
import DevicesView from '@/features/machines/components/DevicesView.vue'
import WebSearchSettings from '@/components/settings/search/WebSearchSettings.vue'

const props = withDefaults(
  defineProps<{
    section: SettingsSection
    // Mobile full-page layer: render own back button + safe-area inset. Desktop
    // two-column shell leaves this false (the list stays visible alongside).
    standalone?: boolean
    fullBleed?: boolean
    /** The page within the section, for the sections that have pages of their own. */
    sub?: string[]
  }>(),
  { standalone: false, fullBleed: false, sub: () => [] }
)

const emit = defineEmits<{
  (e: 'back'): void
}>()

const { t, localePreference, setLocalePreference } = useI18n()
const ui = useDeploymentUI()
const extSection = computed(() =>
  !resolveStandalonePage(ui.value) && ui.value?.settingsSection?.section === props.section
    ? ui.value.settingsSection
    : undefined
)

const SECTION_TITLE_KEYS: Record<BuiltInSettingsSection, PlainMessageKey> = {
  account: 'settings.section.account',
  features: 'settings.section.features',
  display: 'settings.section.display',
  channels: 'settings.section.channels',
  models: 'settings.section.models',
  agents: 'settings.section.agents',
  search: 'settings.section.search',
  devices: 'settings.section.devices',
  usage: 'settings.section.usage',
}
const sectionTitle = computed(() => {
  if (extSection.value?.label) return resolveExtensionLabel(extSection.value.label)
  const key = SECTION_TITLE_KEYS[props.section as BuiltInSettingsSection]
  return key ? t(key) : ''
})
// The sections with pages of their own; each draws its own header.
const PAGED = ['features', 'channels', 'models', 'agents'] as const
const paged = computed(() =>
  (PAGED as readonly string[]).includes(props.section)
    ? (props.section as (typeof PAGED)[number])
    : null
)
const ownHeader = computed(() => !!paged.value || !!extSection.value?.ownHeader)

const { theme, setTheme } = useTheme()
const preferenceStore = usePreferenceStore()
const {
  secondaryLongContentAutoCollapse,
  reasoningShowHeader,
  hideTimestamp,
  immersiveChat,
  conversationListCompact,
  conversationRunningHalo,
  conversationPeek,
  hideSubagentConversations,
  showShadow,
  toolCallCompact,
  mergeToolCalls,
  autoExpandStreamingTools,
  fileInspectorStyle,
  accentPreset,
  isDark,
} = storeToRefs(preferenceStore)

// Each swatch shows its accent as it would render in the current scheme.
const accentOptions = computed(() =>
  ACCENT_PRESETS.map((preset) => ({
    id: preset.id,
    name: t(`accent.${preset.id}`),
    color: derivePalette(preset, isDark.value ? 'dark' : 'light')['--accent-color'],
  }))
)

const { isAuthEnabled, logout, login, isLoading: authLoading } = useAuth()
const { user, userDisplayName, userInitials, avatarUrl, bumpAvatarVersion } = useUserProfile()

const loggingOut = ref(false)
const avatarFailed = ref(false)
const uploading = ref(false)
const uploadErrorKey = ref<PlainMessageKey | null>(null)
const uploadError = computed(() => (uploadErrorKey.value ? t(uploadErrorKey.value) : ''))
const fileInputRef = ref<HTMLInputElement | null>(null)

interface ThemeOption extends PillOption {
  icon: Component
}

const themeOptions = computed<ThemeOption[]>(() => [
  { value: 'light', label: t('theme.light'), icon: Sun },
  { value: 'dark', label: t('theme.dark'), icon: Moon },
  { value: 'system', label: t('theme.system'), icon: Monitor },
])

// Endonyms stay in their own scripts so a user in the other language can always
// recognise their own option without translating back.
const languageOptions = computed<PillOption[]>(() => [
  { value: 'system', label: t('settings.display.languageSystem') },
  { value: 'zh-CN', label: t('settings.display.languageZhCN') },
  { value: 'en', label: t('settings.display.languageEn') },
])

// Yes/no items render as a switch; options are only for two named modes.
interface ToggleItem {
  description?: string
  key: string
  label: string
  value: Readonly<Ref<boolean>>
  options?: PillOption[]
  setter: (v: boolean) => void
}

const classicLight = computed(() => preferenceStore.lightStyle === 'classic')
const fileInspectorInset = computed(() => fileInspectorStyle.value === 'inset')
const showTimestamp = computed(() => !hideTimestamp.value)

const displayItems = computed<ToggleItem[]>(() => [
  {
    key: 'reasoning',
    label: t('settings.display.secondaryLongContent'),
    description: t('settings.display.secondaryLongContentDesc'),
    value: secondaryLongContentAutoCollapse,
    options: [
      { value: false, label: t('settings.display.alwaysExpand') },
      { value: true, label: t('settings.display.autoCollapse') },
    ],
    setter: preferenceStore.setSecondaryLongContentAutoCollapse,
  },
  {
    key: 'header',
    label: t('settings.display.reasoningHeader'),
    value: reasoningShowHeader,
    options: [
      { value: false, label: t('settings.display.compact') },
      { value: true, label: t('settings.display.withHeader') },
    ],
    setter: preferenceStore.setReasoningShowHeader,
  },
  {
    key: 'timestamp',
    label: t('settings.display.timestamp'),
    value: showTimestamp,
    setter: (value: boolean) => preferenceStore.setHideTimestamp(!value),
  },
  {
    key: 'lightStyle',
    label: t('settings.display.lightStyle'),
    value: classicLight,
    options: [
      { value: false, label: t('settings.display.lightClear') },
      { value: true, label: t('settings.display.lightClassic') },
    ],
    setter: (classic: boolean) => preferenceStore.setLightStyle(classic ? 'classic' : 'clear'),
  },
  {
    key: 'shadow',
    label: t('settings.display.shadow'),
    value: showShadow,
    setter: preferenceStore.setShowShadow,
  },
  {
    key: 'immersive',
    label: t('settings.display.mobileStyle'),
    value: immersiveChat,
    options: [
      { value: true, label: t('settings.display.immersive') },
      { value: false, label: t('settings.display.card') },
    ],
    setter: preferenceStore.setImmersiveChat,
  },
  {
    key: 'conversationListCompact',
    label: t('settings.display.conversationList'),
    description: t('settings.display.conversationListDesc'),
    value: conversationListCompact,
    options: [
      { value: false, label: t('settings.display.standard') },
      { value: true, label: t('settings.display.dense') },
    ],
    setter: preferenceStore.setConversationListCompact,
  },
  {
    key: 'hideSubagentConversations',
    label: t('settings.display.subagentConversations'),
    description: t('settings.display.subagentConversationsDesc'),
    value: hideSubagentConversations,
    options: [
      { value: false, label: t('settings.display.show') },
      { value: true, label: t('settings.display.hide') },
    ],
    setter: preferenceStore.setHideSubagentConversations,
  },
  {
    key: 'conversationRunningHalo',
    label: t('settings.display.runningStyle'),
    description: t('settings.display.runningStyleDesc'),
    value: conversationRunningHalo,
    options: [
      { value: true, label: t('settings.display.halo') },
      { value: false, label: t('settings.display.spinner') },
    ],
    setter: preferenceStore.setConversationRunningHalo,
  },
  {
    key: 'conversationPeek',
    label: t('settings.display.conversationPeek'),
    description: t('settings.display.conversationPeekDesc'),
    value: conversationPeek,
    setter: preferenceStore.setConversationPeek,
  },
  {
    key: 'fileInspectorStyle',
    label: t('settings.display.fileInspectorStyle'),
    value: fileInspectorInset,
    options: [
      { value: true, label: t('settings.display.fileInspectorInset') },
      { value: false, label: t('settings.display.fileInspectorTapered') },
    ],
    setter: (inset: boolean) => preferenceStore.setFileInspectorStyle(inset ? 'inset' : 'tapered'),
  },
  {
    key: 'toolCallCompact',
    label: t('settings.display.toolCallStyle'),
    options: [
      { value: true, label: t('settings.display.compact') },
      { value: false, label: t('settings.display.classic') },
    ],
    value: toolCallCompact,
    setter: preferenceStore.setToolCallCompact,
  },
  {
    key: 'mergeToolCalls',
    label: t('settings.display.mergeToolCalls'),
    description: t('settings.display.mergeToolCallsDesc'),
    value: mergeToolCalls,
    setter: preferenceStore.setMergeToolCalls,
  },
  {
    key: 'autoExpandStreamingTools',
    label: t('settings.display.autoExpandStreamingTools'),
    description: t('settings.display.autoExpandStreamingToolsDesc'),
    value: autoExpandStreamingTools,
    setter: preferenceStore.setAutoExpandStreamingTools,
  },
])

const displayGroups = computed(() =>
  [
    {
      id: 'appearance',
      label: t('settings.display.groupAppearance'),
      keys: [
        'lightStyle',
        'shadow',
        'immersive',
        'conversationListCompact',
        'hideSubagentConversations',
        'conversationRunningHalo',
        'conversationPeek',
        'fileInspectorStyle',
      ],
    },
    {
      id: 'reading',
      label: t('settings.display.groupReading'),
      keys: ['reasoning', 'header', 'timestamp'],
    },
    {
      id: 'tools',
      label: t('settings.display.groupTools'),
      keys: ['toolCallCompact', 'mergeToolCalls', 'autoExpandStreamingTools'],
    },
  ].map((group) => ({
    ...group,
    items: displayItems.value.filter((item) => group.keys.includes(item.key)),
  }))
)

// --- PillToggle refs: re-measure their sliding pills once visible. A toggle that
// mounted inside a hidden section measures offsetWidth=0; refreshing on mount /
// section change lets it re-measure against the real box. ---
const pillToggleRefs = ref<Record<string, { refreshRefs: () => void } | null>>({})

const setPillToggleRef = (key: string, el: unknown) => {
  pillToggleRefs.value[key] = el as { refreshRefs: () => void } | null
}

const refreshAllPills = () => {
  for (const instance of Object.values(pillToggleRefs.value)) {
    instance?.refreshRefs()
  }
}

const MAX_AVATAR_SIZE = 5 * 1024 * 1024 // 5 MB
const ALLOWED_TYPES = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp'])

let uploadErrorTimer: ReturnType<typeof setTimeout> | undefined
let unmounted = false
const clearUploadError = () => {
  clearTimeout(uploadErrorTimer)
  uploadErrorTimer = undefined
  uploadErrorKey.value = null
}
const showUploadError = (key: PlainMessageKey) => {
  if (unmounted) return
  clearTimeout(uploadErrorTimer)
  uploadErrorKey.value = key
  uploadErrorTimer = setTimeout(clearUploadError, 4000)
}

const handleAvatarUpload = async (event: Event) => {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = '' // reset so same file can be re-selected
  if (!file) return

  if (!ALLOWED_TYPES.has(file.type)) {
    showUploadError('settings.avatarFormatError')
    return
  }
  if (file.size > MAX_AVATAR_SIZE) {
    showUploadError('settings.avatarSizeError')
    return
  }

  uploading.value = true
  clearUploadError()
  try {
    await uploadAvatar(file)
    bumpAvatarVersion()
    avatarFailed.value = false
  } catch {
    showUploadError('settings.avatarUploadFailed')
  } finally {
    uploading.value = false
  }
}

const handleLogout = async () => {
  loggingOut.value = true
  try {
    await logout()
  } finally {
    loggingOut.value = false
  }
}

// Re-measure pills when the section becomes the display/features view (the toggles
// only exist then) and on mount.
watch(
  () => props.section,
  () => nextTick(refreshAllPills)
)

onMounted(() => {
  avatarFailed.value = false
  clearUploadError()
  uploading.value = false
  nextTick(refreshAllPills)
})
onUnmounted(() => {
  unmounted = true
  clearTimeout(uploadErrorTimer)
})
</script>

<style scoped>
.settings-display {
  padding: 12px 0 24px;
  container-type: inline-size;
}
.display-group + .display-group {
  margin-top: 28px;
}
.display-group-title {
  margin: 4px 0;
  color: var(--ink-3);
  font-size: var(--text-xs);
  line-height: var(--text-xs--line-height);
}
/* One setting per row: its label on the left, its control on the right. A row is not a
   control itself, so it has no hover. */
.display-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  min-height: 44px;
  padding: 4px 0;
}
.display-description {
  margin: 2px 0 0;
  font-size: var(--text-xs);
  color: var(--ink-2);
}
:deep(.settings-toggle) {
  flex-shrink: 0;
}
:deep(.settings-toggle > button) {
  min-height: 28px;
  white-space: nowrap;
}
.accent-swatches {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}
.accent-swatch {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: 9999px;
  cursor: pointer;
}
.accent-swatch-dot {
  width: 20px;
  height: 20px;
  border-radius: 9999px;
  box-shadow: inset 0 0 0 1px var(--line);
}
.accent-swatch:has(input:checked) {
  box-shadow: inset 0 0 0 2px var(--ink);
}
.accent-swatch:has(input:focus-visible) {
  outline: 2px solid var(--mark);
  outline-offset: 2px;
}
@container (max-width: 420px) {
  .display-row:not(.display-row-switch) {
    align-items: flex-start;
    flex-direction: column;
    gap: 8px;
    padding: 8px 0;
  }
}
@media (pointer: coarse) {
  .display-row {
    min-height: 48px;
  }
  :deep(.settings-toggle > button) {
    min-height: 44px;
  }
}
</style>
